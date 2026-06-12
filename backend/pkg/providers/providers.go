package providers

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/csum"
	"pentagi/pkg/database"
	"pentagi/pkg/docker"
	"pentagi/pkg/graphiti"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/providers/anthropic"
	"pentagi/pkg/providers/bedrock"
	"pentagi/pkg/providers/custom"
	"pentagi/pkg/providers/deepseek"
	"pentagi/pkg/providers/embeddings"
	"pentagi/pkg/providers/gemini"
	"pentagi/pkg/providers/glm"
	"pentagi/pkg/providers/kimi"
	"pentagi/pkg/providers/nvidia"
	"pentagi/pkg/providers/ollama"
	"pentagi/pkg/providers/openai"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/qwen"
	"pentagi/pkg/providers/tester"
	"pentagi/pkg/templates"
	"pentagi/pkg/tools"

	lru "github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/sirupsen/logrus"
)

const deltaCallCounter = 10000

const defaultTestParallelWorkersNumber = 16

const (
	summarizerCacheMaxSize = 1000
	summarizerCacheTTL     = 4 * time.Hour
)

const pentestDockerImage = "onex-runtime:latest"

const nvidiaStateFileName = "nvidia-provider.json"
const nvidiaModelProviderSeparator = "::"

var bareTargetPattern = regexp.MustCompile(`^(?i)(https?://)?[a-z0-9][a-z0-9.-]*\.[a-z]{2,}([/:?#][^\s]*)?$`)

type persistedNvidiaState struct {
	APIKeys        []string `json:"api_keys,omitempty"`
	BaseURL        string   `json:"base_url,omitempty"`
	Configured     bool     `json:"configured"`
	FastModel      string   `json:"fast_model,omitempty"`
	ReasoningModel string   `json:"reasoning_model,omitempty"`
	ResolvedModel  string   `json:"resolved_model,omitempty"`
}

type ProviderController interface {
	NewFlowProvider(
		ctx context.Context,
		prvname provider.ProviderName,
		prompter templates.Prompter,
		executor tools.FlowToolsExecutor,
		flowID, userID int64,
		askUser bool,
		input string,
	) (FlowProvider, error)
	LoadFlowProvider(
		ctx context.Context,
		prvname provider.ProviderName,
		prompter templates.Prompter,
		executor tools.FlowToolsExecutor,
		flowID, userID int64,
		askUser bool,
		image, language, title, tcIDTemplate string,
	) (FlowProvider, error)
	NewAssistantProvider(
		ctx context.Context,
		prvname provider.ProviderName,
		prompter templates.Prompter,
		executor tools.FlowToolsExecutor,
		assistantID, flowID, userID int64,
		image, input string,
		streamCb StreamMessageHandler,
	) (AssistantProvider, error)
	LoadAssistantProvider(
		ctx context.Context,
		prvname provider.ProviderName,
		prompter templates.Prompter,
		executor tools.FlowToolsExecutor,
		assistantID, flowID, userID int64,
		image, language, title, tcIDTemplate string,
		streamCb StreamMessageHandler,
	) (AssistantProvider, error)

	Embedder() embeddings.Embedder
	GraphitiClient() *graphiti.Client
	DefaultProviders() provider.Providers
	DefaultProvidersConfig() provider.ProvidersConfig
	GetProvider(
		ctx context.Context,
		prvname provider.ProviderName,
		userID int64,
	) (provider.Provider, error)
	GetProviders(
		ctx context.Context,
		userID int64,
	) (provider.Providers, error)
	GetNvidiaStatus() nvidia.NvidiaPoolStatus
	GetRuntimeStatus(ctx context.Context) tools.RuntimeInventory
	SetNvidiaSettings(baseURL, reasoningModel, fastModel string) error
	SetNvidiaAPIKey(apiKey string) error
	SetNvidiaAPIKeys(apiKeys []string) error

	NewProvider(prv database.Provider) (provider.Provider, error)
	CreateProvider(
		ctx context.Context,
		userID int64,
		prvname provider.ProviderName,
		prvtype provider.ProviderType,
		config *pconfig.ProviderConfig,
	) (database.Provider, error)
	UpdateProvider(
		ctx context.Context,
		userID int64,
		prvID int64,
		prvname provider.ProviderName,
		config *pconfig.ProviderConfig,
	) (database.Provider, error)
	DeleteProvider(
		ctx context.Context,
		userID int64,
		prvID int64,
	) (database.Provider, error)

	TestAgent(
		ctx context.Context,
		prvtype provider.ProviderType,
		agentType pconfig.ProviderOptionsType,
		config *pconfig.AgentConfig,
	) (tester.AgentTestResults, error)
	TestProvider(
		ctx context.Context,
		prvtype provider.ProviderType,
		config *pconfig.ProviderConfig,
	) (tester.ProviderTestResults, error)
}

type providerController struct {
	db             database.Querier
	cfg            *config.Config
	docker         docker.DockerClient
	publicIP       string
	dockerNetwork  string
	embedder       embeddings.Embedder
	graphitiClient *graphiti.Client

	startCallNumber *atomic.Int64

	defaultDockerImageForPentest string
	onexRuntimeStatusContainer   string
	runtimeStatusMu              sync.RWMutex
	runtimeStatus                tools.RuntimeInventory

	summarizerAgent     csum.Summarizer
	summarizerAssistant csum.Summarizer

	defaultConfigs provider.ProvidersConfig

	providersMu sync.RWMutex
	provider.Providers
}

func NewProviderController(
	cfg *config.Config,
	db database.Querier,
	docker docker.DockerClient,
) (ProviderController, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}

	if state, err := loadPersistedNvidiaState(cfg.DataDir); err == nil {
		applyPersistedNvidiaState(cfg, state)
	}

	embedder, err := embeddings.New(cfg)
	if err != nil {
		logrus.WithError(err).Errorf("failed to create embedder '%s'", cfg.EmbeddingProvider)
	}

	providers := make(provider.Providers)
	defaultConfigs := make(provider.ProvidersConfig)

	if config, err := openai.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create openai provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderOpenAI] = config
	}

	if config, err := anthropic.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create anthropic provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderAnthropic] = config
	}

	if config, err := gemini.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create gemini provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderGemini] = config
	}

	if config, err := bedrock.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create bedrock provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderBedrock] = config
	}

	if config, err := ollama.DefaultProviderConfig(cfg); err != nil {
		return nil, fmt.Errorf("failed to create ollama provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderOllama] = config
	}

	if config, err := custom.DefaultProviderConfig(cfg); err != nil {
		return nil, fmt.Errorf("failed to create custom provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderCustom] = config
	}

	if config, err := deepseek.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create deepseek provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderDeepSeek] = config
	}

	if config, err := glm.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create glm provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderGLM] = config
	}

	if config, err := kimi.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create kimi provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderKimi] = config
	}

	if config, err := qwen.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create qwen provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderQwen] = config
	}

	if config, err := nvidia.DefaultProviderConfig(); err != nil {
		return nil, fmt.Errorf("failed to create nvidia provider config: %w", err)
	} else {
		defaultConfigs[provider.ProviderNVIDIA] = config
	}

	if cfg.OpenAIKey != "" {
		p, err := openai.New(cfg, provider.DefaultProviderNameOpenAI, defaultConfigs[provider.ProviderOpenAI])
		if err != nil {
			return nil, fmt.Errorf("failed to create openai provider: %w", err)
		}

		providers[provider.DefaultProviderNameOpenAI] = p
	}

	if cfg.AnthropicAPIKey != "" {
		p, err := anthropic.New(cfg, provider.DefaultProviderNameAnthropic, defaultConfigs[provider.ProviderAnthropic])
		if err != nil {
			return nil, fmt.Errorf("failed to create anthropic provider: %w", err)
		}

		providers[provider.DefaultProviderNameAnthropic] = p
	}

	if cfg.GeminiAPIKey != "" {
		p, err := gemini.New(cfg, provider.DefaultProviderNameGemini, defaultConfigs[provider.ProviderGemini])
		if err != nil {
			return nil, fmt.Errorf("failed to create gemini provider: %w", err)
		}

		providers[provider.DefaultProviderNameGemini] = p
	}

	// Bedrock supports three authentication strategies:
	// 1. Default AWS SDK auth (BedrockDefaultAuth=true)
	// 2. Bearer token (BedrockBearerToken set)
	// 3. Static credentials (BedrockAccessKey + BedrockSecretKey)
	if cfg.BedrockDefaultAuth || cfg.BedrockBearerToken != "" ||
		(cfg.BedrockAccessKey != "" && cfg.BedrockSecretKey != "") {
		p, err := bedrock.New(cfg, provider.DefaultProviderNameBedrock, defaultConfigs[provider.ProviderBedrock])
		if err != nil {
			return nil, fmt.Errorf("failed to create bedrock provider: %w", err)
		}
		providers[provider.DefaultProviderNameBedrock] = p
	}

	if cfg.OllamaServerURL != "" {
		p, err := ollama.New(cfg, provider.DefaultProviderNameOllama, defaultConfigs[provider.ProviderOllama])
		if err != nil {
			return nil, fmt.Errorf("failed to create ollama provider: %w", err)
		}
		providers[provider.DefaultProviderNameOllama] = p
	}

	if cfg.LLMServerURL != "" && (cfg.LLMServerModel != "" || cfg.LLMServerConfig != "") {
		p, err := custom.New(cfg, provider.DefaultProviderNameCustom, defaultConfigs[provider.ProviderCustom])
		if err != nil {
			return nil, fmt.Errorf("failed to create custom provider: %w", err)
		}

		providers[provider.DefaultProviderNameCustom] = p
	}

	if cfg.DeepSeekAPIKey != "" {
		p, err := deepseek.New(cfg, provider.DefaultProviderNameDeepSeek, defaultConfigs[provider.ProviderDeepSeek])
		if err != nil {
			return nil, fmt.Errorf("failed to create deepseek provider: %w", err)
		}

		providers[provider.DefaultProviderNameDeepSeek] = p
	}

	if cfg.GLMAPIKey != "" {
		p, err := glm.New(cfg, provider.DefaultProviderNameGLM, defaultConfigs[provider.ProviderGLM])
		if err != nil {
			return nil, fmt.Errorf("failed to create glm provider: %w", err)
		}

		providers[provider.DefaultProviderNameGLM] = p
	}

	if cfg.KimiAPIKey != "" {
		p, err := kimi.New(cfg, provider.DefaultProviderNameKimi, defaultConfigs[provider.ProviderKimi])
		if err != nil {
			return nil, fmt.Errorf("failed to create kimi provider: %w", err)
		}

		providers[provider.DefaultProviderNameKimi] = p
	}

	if cfg.QwenAPIKey != "" {
		p, err := qwen.New(cfg, provider.DefaultProviderNameQwen, defaultConfigs[provider.ProviderQwen])
		if err != nil {
			return nil, fmt.Errorf("failed to create qwen provider: %w", err)
		}

		providers[provider.DefaultProviderNameQwen] = p
	}

	// NVIDIA NIM provider
	if cfg.NvidiaAPIKey != "" {
		p, err := nvidia.New(cfg, provider.DefaultProviderNameNVIDIA, defaultConfigs[provider.ProviderNVIDIA])
		if err != nil {
			return nil, fmt.Errorf("failed to create nvidia provider: %w", err)
		}

		providers[provider.DefaultProviderNameNVIDIA] = p
	}

	summarizerAgent := csum.NewSummarizer(csum.SummarizerConfig{
		PreserveLast:   cfg.SummarizerPreserveLast,
		UseQA:          cfg.SummarizerUseQA,
		SummHumanInQA:  cfg.SummarizerSumHumanInQA,
		LastSecBytes:   cfg.SummarizerLastSecBytes,
		MaxBPBytes:     cfg.SummarizerMaxBPBytes,
		MaxQASections:  cfg.SummarizerMaxQASections,
		MaxQABytes:     cfg.SummarizerMaxQABytes,
		KeepQASections: cfg.SummarizerKeepQASections,
	})

	summarizerAssistant := csum.NewSummarizer(csum.SummarizerConfig{
		PreserveLast:   cfg.AssistantSummarizerPreserveLast,
		UseQA:          true,
		SummHumanInQA:  false,
		LastSecBytes:   cfg.AssistantSummarizerLastSecBytes,
		MaxBPBytes:     cfg.AssistantSummarizerMaxBPBytes,
		MaxQASections:  cfg.AssistantSummarizerMaxQASections,
		MaxQABytes:     cfg.AssistantSummarizerMaxQABytes,
		KeepQASections: cfg.AssistantSummarizerKeepQASections,
	})

	graphitiClient, err := graphiti.NewClient(
		cfg.GraphitiURL,
		time.Duration(cfg.GraphitiTimeout)*time.Second,
		cfg.GraphitiEnabled && cfg.GraphitiURL != "",
	)
	if err != nil {
		logrus.WithError(err).Warn("failed to initialize graphiti client, continuing without it")
		graphitiClient = &graphiti.Client{}
	}

	controller := &providerController{
		db:             db,
		cfg:            cfg,
		docker:         docker,
		publicIP:       cfg.DockerPublicIP,
		dockerNetwork:  cfg.DockerNetwork,
		embedder:       embedder,
		graphitiClient: graphitiClient,

		startCallNumber: newAtomicInt64(0), // 0 means to make it random

		defaultDockerImageForPentest: cfg.DockerDefaultImageForPentest,
		onexRuntimeStatusContainer:   cfg.OnexRuntimeStatusContainer,

		summarizerAgent:     summarizerAgent,
		summarizerAssistant: summarizerAssistant,

		defaultConfigs: defaultConfigs,

		Providers: providers,
	}

	if docker != nil && cfg.OnexRuntimeStatusContainer != "" {
		if inventory, err := tools.CollectRuntimeInventory(context.Background(), docker, cfg.OnexRuntimeStatusContainer, cfg.DockerDefaultImageForPentest); err != nil {
			controller.runtimeStatus = inventory
			logrus.WithError(err).Warn("failed to collect ONEX runtime inventory during startup")
		} else {
			controller.runtimeStatus = inventory
		}
	}

	return controller, nil
}

func (pc *providerController) GetRuntimeStatus(ctx context.Context) tools.RuntimeInventory {
	if pc.docker == nil || pc.onexRuntimeStatusContainer == "" {
		pc.runtimeStatusMu.RLock()
		defer pc.runtimeStatusMu.RUnlock()
		return pc.runtimeStatus
	}

	inventory, err := tools.CollectRuntimeInventory(ctx, pc.docker, pc.onexRuntimeStatusContainer, pc.defaultDockerImageForPentest)
	pc.runtimeStatusMu.Lock()
	defer pc.runtimeStatusMu.Unlock()
	if err == nil {
		pc.runtimeStatus = inventory
		return pc.runtimeStatus
	}

	if pc.runtimeStatus.LastHealthcheckAt.IsZero() {
		pc.runtimeStatus = inventory
	}
	return pc.runtimeStatus
}

func (pc *providerController) NewFlowProvider(
	ctx context.Context,
	prvname provider.ProviderName,
	prompter templates.Prompter,
	executor tools.FlowToolsExecutor,
	flowID, userID int64,
	askUser bool,
	input string,
) (FlowProvider, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.NewFlowProvider")
	defer span.End()

	prv, err := pc.GetProvider(ctx, prvname, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider: %w", err)
	}

	image, language, title, err := pc.resolveFlowBootstrap(ctx, prv, prompter, normalizeAuthorizedPentestInput(input))
	if err != nil {
		return nil, err
	}

	tcIDTemplate, err := prv.GetToolCallIDTemplate(ctx, prompter)
	if err != nil {
		return nil, wrapToolCallIDTemplateError(err)
	}

	fp := &flowProvider{
		db:              pc.db,
		mx:              &sync.RWMutex{},
		cfg:             pc.cfg,
		embedder:        pc.embedder,
		graphitiClient:  pc.graphitiClient,
		flowID:          flowID,
		dataDir:         pc.cfg.DataDir,
		publicIP:        pc.publicIP,
		dockerNetwork:   pc.dockerNetwork,
		callCounter:     newAtomicInt64(pc.startCallNumber.Add(deltaCallCounter)),
		image:           image,
		title:           title,
		language:        language,
		askUser:         askUser,
		planning:        pc.cfg.AgentPlanningStepEnabled,
		tcIDTemplate:    tcIDTemplate,
		prompter:        prompter,
		executor:        executor,
		summarizer:      pc.summarizerAgent,
		summarizerCache: lru.NewLRU[[32]byte, string](summarizerCacheMaxSize, nil, summarizerCacheTTL),
		Provider:        prv,
		maxGACallsLimit: pc.cfg.MaxGeneralAgentToolCalls,
		maxLACallsLimit: pc.cfg.MaxLimitedAgentToolCalls,
		buildMonitor: func() *executionMonitor {
			return &executionMonitor{
				enabled:        pc.cfg.ExecutionMonitorEnabled,
				sameThreshold:  pc.cfg.ExecutionMonitorSameToolLimit,
				totalThreshold: pc.cfg.ExecutionMonitorTotalToolLimit,
			}
		},
	}

	return fp, nil
}

func (pc *providerController) LoadFlowProvider(
	ctx context.Context,
	prvname provider.ProviderName,
	prompter templates.Prompter,
	executor tools.FlowToolsExecutor,
	flowID, userID int64,
	askUser bool,
	image, language, title, tcIDTemplate string,
) (FlowProvider, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.LoadFlowProvider")
	defer span.End()

	prv, err := pc.GetProvider(ctx, prvname, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider: %w", err)
	}

	fp := &flowProvider{
		db:              pc.db,
		mx:              &sync.RWMutex{},
		cfg:             pc.cfg,
		embedder:        pc.embedder,
		graphitiClient:  pc.graphitiClient,
		flowID:          flowID,
		dataDir:         pc.cfg.DataDir,
		publicIP:        pc.publicIP,
		dockerNetwork:   pc.dockerNetwork,
		callCounter:     newAtomicInt64(pc.startCallNumber.Add(deltaCallCounter)),
		image:           image,
		title:           title,
		language:        language,
		askUser:         askUser,
		planning:        pc.cfg.AgentPlanningStepEnabled,
		tcIDTemplate:    tcIDTemplate,
		prompter:        prompter,
		executor:        executor,
		summarizer:      pc.summarizerAgent,
		summarizerCache: lru.NewLRU[[32]byte, string](summarizerCacheMaxSize, nil, summarizerCacheTTL),
		Provider:        prv,
		maxGACallsLimit: pc.cfg.MaxGeneralAgentToolCalls,
		maxLACallsLimit: pc.cfg.MaxLimitedAgentToolCalls,
		buildMonitor: func() *executionMonitor {
			return &executionMonitor{
				enabled:        pc.cfg.ExecutionMonitorEnabled,
				sameThreshold:  pc.cfg.ExecutionMonitorSameToolLimit,
				totalThreshold: pc.cfg.ExecutionMonitorTotalToolLimit,
			}
		},
	}

	return fp, nil
}

func (pc *providerController) Embedder() embeddings.Embedder {
	return pc.embedder
}

func (pc *providerController) GraphitiClient() *graphiti.Client {
	return pc.graphitiClient
}

func (pc *providerController) NewAssistantProvider(
	ctx context.Context,
	prvname provider.ProviderName,
	prompter templates.Prompter,
	executor tools.FlowToolsExecutor,
	assistantID, flowID, userID int64,
	image, input string,
	streamCb StreamMessageHandler,
) (AssistantProvider, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.NewAssistantProvider")
	defer span.End()

	prv, err := pc.GetProvider(ctx, prvname, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider: %w", err)
	}

	_, language, title, err := pc.resolveFlowBootstrap(ctx, prv, prompter, input)
	if err != nil {
		return nil, err
	}

	tcIDTemplate, err := prv.GetToolCallIDTemplate(ctx, prompter)
	if err != nil {
		return nil, wrapToolCallIDTemplateError(err)
	}

	ap := &assistantProvider{
		id:         assistantID,
		summarizer: pc.summarizerAssistant,
		fp: flowProvider{
			db:              pc.db,
			mx:              &sync.RWMutex{},
			cfg:             pc.cfg,
			embedder:        pc.embedder,
			graphitiClient:  pc.graphitiClient,
			flowID:          flowID,
			dataDir:         pc.cfg.DataDir,
			publicIP:        pc.publicIP,
			dockerNetwork:   pc.dockerNetwork,
			callCounter:     newAtomicInt64(pc.startCallNumber.Add(deltaCallCounter)),
			image:           image,
			title:           title,
			language:        language,
			tcIDTemplate:    tcIDTemplate,
			prompter:        prompter,
			executor:        executor,
			streamCb:        streamCb,
			summarizer:      pc.summarizerAgent,
			summarizerCache: lru.NewLRU[[32]byte, string](summarizerCacheMaxSize, nil, summarizerCacheTTL),
			Provider:        prv,
			maxGACallsLimit: pc.cfg.MaxGeneralAgentToolCalls,
			maxLACallsLimit: pc.cfg.MaxLimitedAgentToolCalls,
			buildMonitor: func() *executionMonitor {
				return &executionMonitor{
					enabled:        pc.cfg.ExecutionMonitorEnabled,
					sameThreshold:  pc.cfg.ExecutionMonitorSameToolLimit,
					totalThreshold: pc.cfg.ExecutionMonitorTotalToolLimit,
				}
			},
		},
	}

	return ap, nil
}

func (pc *providerController) resolveFlowBootstrap(
	ctx context.Context,
	prv provider.Provider,
	prompter templates.Prompter,
	input string,
) (string, string, string, error) {
	if prv.Type() == provider.ProviderNVIDIA {
		return inferBootstrapImage(pc, input), "English", inferFlowTitle(input), nil
	}

	imageTmpl, err := prompter.RenderTemplate(templates.PromptTypeImageChooser, map[string]any{
		"DefaultImage":           pc.docker.GetDefaultImage(),
		"DefaultImageForPentest": pc.defaultDockerImageForPentest,
		"Input":                  input,
	})
	if err != nil {
		return "", "", "", fmt.Errorf("failed to get primary docker image template: %w", err)
	}

	image, err := prv.Call(ctx, pconfig.OptionsTypeSimple, imageTmpl)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to select primary docker image via llm call: %w", err)
	}
	image = strings.ToLower(strings.TrimSpace(image))

	languageTmpl, err := prompter.RenderTemplate(templates.PromptTypeLanguageChooser, map[string]any{
		"Input": input,
	})
	if err != nil {
		return "", "", "", fmt.Errorf("failed to get language template: %w", err)
	}

	language, err := prv.Call(ctx, pconfig.OptionsTypeSimple, languageTmpl)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to get language: %w", err)
	}
	language = strings.TrimSpace(language)

	titleTmpl, err := prompter.RenderTemplate(templates.PromptTypeFlowDescriptor, map[string]any{
		"Input":       input,
		"Lang":        language,
		"CurrentTime": getCurrentTime(),
		"N":           20,
	})
	if err != nil {
		return "", "", "", fmt.Errorf("failed to get flow title template: %w", err)
	}

	title, err := prv.Call(ctx, pconfig.OptionsTypeSimple, titleTmpl)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to get flow title: %w", err)
	}

	return image, language, strings.TrimSpace(title), nil
}

func inferBootstrapImage(pc *providerController, input string) string {
	lowerInput := strings.ToLower(input)
	if strings.Contains(lowerInput, "pentest") ||
		strings.Contains(lowerInput, "penetration test") ||
		strings.Contains(lowerInput, "security test") ||
		strings.Contains(lowerInput, "scan ") ||
		strings.Contains(lowerInput, "vuln") ||
		strings.Contains(lowerInput, "http://") ||
		strings.Contains(lowerInput, "https://") {
		if pc.defaultDockerImageForPentest != "" {
			return pc.defaultDockerImageForPentest
		}
		return pentestDockerImage
	}

	return pc.docker.GetDefaultImage()
}

func normalizeAuthorizedPentestInput(input string) string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return trimmed
	}

	if len(strings.Fields(trimmed)) != 1 {
		return trimmed
	}

	if !bareTargetPattern.MatchString(trimmed) {
		return trimmed
	}

	target := trimmed
	if !strings.Contains(target, "://") {
		target = "https://" + target
	}

	parsedTarget, err := url.Parse(target)
	if err != nil || parsedTarget.Host == "" {
		return fmt.Sprintf(
			"Conduct an authorized penetration test against %s to identify vulnerabilities, security bugs, exposed attack surface, and validation evidence. Do not treat this as a content download, mirroring, or archival task.",
			target,
		)
	}

	origin := fmt.Sprintf("%s://%s", parsedTarget.Scheme, parsedTarget.Host)
	path := parsedTarget.EscapedPath()
	if path == "" {
		path = "/"
	}

	return fmt.Sprintf(
		"Conduct an authorized penetration test against %s to identify vulnerabilities, security bugs, exposed attack surface, and validation evidence. Normalized target: origin=%s, host=%s, path=%s. Do not pass the raw input URL directly to tools. Use the host for host-only tools (for example nmap), use the origin for site-wide HTTP tooling, and append the path only for URL-native endpoint checks. Do not treat this as a content download, mirroring, or archival task.",
		target,
		origin,
		parsedTarget.Host,
		path,
	)
}

func taskNumberLimitForInput(input string) int {
	normalized := strings.ToLower(strings.TrimSpace(input))
	if strings.HasPrefix(normalized, "conduct an authorized penetration test against ") &&
		strings.Contains(normalized, "do not treat this as a content download") {
		return 6
	}
	return TasksNumberLimit
}

func ShouldUseSequentialSubtaskExecution(input string) bool {
	normalized := strings.ToLower(strings.TrimSpace(normalizeAuthorizedPentestInput(input)))
	if strings.HasPrefix(normalized, "conduct an authorized penetration test against ") &&
		strings.Contains(normalized, "do not treat this as a content download") {
		return true
	}

	raw := strings.ToLower(strings.TrimSpace(input))
	return strings.Contains(raw, "penetration test") ||
		strings.Contains(raw, "pentest") ||
		strings.Contains(raw, "red team") ||
		strings.Contains(raw, "attack surface")
}

func inferFlowTitle(input string) string {
	trimmedInput := strings.TrimSpace(input)
	if trimmedInput == "" {
		return "untitled"
	}

	for _, token := range strings.Fields(trimmedInput) {
		if parsedURL, err := url.Parse(token); err == nil && parsedURL.Host != "" {
			host := strings.TrimPrefix(parsedURL.Hostname(), "www.")
			if host != "" {
				return fmt.Sprintf("Test %s", host)
			}
		}
	}

	words := strings.Fields(trimmedInput)
	if len(words) > 4 {
		words = words[:4]
	}

	title := strings.Join(words, " ")
	title = strings.Trim(title, " .,;:-")
	if title == "" {
		return "untitled"
	}

	runes := []rune(title)
	if len(runes) > 48 {
		title = string(runes[:48])
	}

	return title
}

func (pc *providerController) LoadAssistantProvider(
	ctx context.Context,
	prvname provider.ProviderName,
	prompter templates.Prompter,
	executor tools.FlowToolsExecutor,
	assistantID, flowID, userID int64,
	image, language, title, tcIDTemplate string,
	streamCb StreamMessageHandler,
) (AssistantProvider, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.LoadAssistantProvider")
	defer span.End()

	prv, err := pc.GetProvider(ctx, prvname, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider: %w", err)
	}

	ap := &assistantProvider{
		id:         assistantID,
		summarizer: pc.summarizerAssistant,
		fp: flowProvider{
			db:              pc.db,
			mx:              &sync.RWMutex{},
			cfg:             pc.cfg,
			embedder:        pc.embedder,
			graphitiClient:  pc.graphitiClient,
			flowID:          flowID,
			dataDir:         pc.cfg.DataDir,
			publicIP:        pc.publicIP,
			dockerNetwork:   pc.dockerNetwork,
			callCounter:     newAtomicInt64(pc.startCallNumber.Add(deltaCallCounter)),
			image:           image,
			title:           title,
			language:        language,
			tcIDTemplate:    tcIDTemplate,
			prompter:        prompter,
			executor:        executor,
			streamCb:        streamCb,
			summarizer:      pc.summarizerAgent,
			summarizerCache: lru.NewLRU[[32]byte, string](summarizerCacheMaxSize, nil, summarizerCacheTTL),
			Provider:        prv,
			maxGACallsLimit: pc.cfg.MaxGeneralAgentToolCalls,
			maxLACallsLimit: pc.cfg.MaxLimitedAgentToolCalls,
			buildMonitor: func() *executionMonitor {
				return &executionMonitor{
					enabled:        pc.cfg.ExecutionMonitorEnabled,
					sameThreshold:  pc.cfg.ExecutionMonitorSameToolLimit,
					totalThreshold: pc.cfg.ExecutionMonitorTotalToolLimit,
				}
			},
		},
	}

	return ap, nil
}

func (pc *providerController) DefaultProviders() provider.Providers {
	return pc.Providers
}

func (pc *providerController) GetNvidiaStatus() nvidia.NvidiaPoolStatus {
	return nvidia.NVIDIAPoolStatus(pc.cfg)
}

func (pc *providerController) SetNvidiaSettings(baseURL, reasoningModel, fastModel string) error {
	if trimmed := strings.TrimSpace(baseURL); trimmed != "" {
		pc.cfg.NvidiaBaseURL = trimmed
	}
	if trimmed := strings.TrimSpace(reasoningModel); trimmed != "" {
		pc.cfg.NvidiaModel = trimmed
	}
	if trimmed := strings.TrimSpace(fastModel); trimmed != "" {
		pc.cfg.NvidiaFastModel = trimmed
	}

	pc.providersMu.Lock()
	for k := range pc.Providers {
		if k == provider.DefaultProviderNameNVIDIA || isNvidiaModelProviderName(k) {
			delete(pc.Providers, k)
		}
	}
	pc.providersMu.Unlock()

	return pc.persistCurrentNvidiaState("")
}

func (pc *providerController) SetNvidiaAPIKey(apiKey string) error {
	return pc.SetNvidiaAPIKeys([]string{apiKey})
}

func (pc *providerController) SetNvidiaAPIKeys(apiKeys []string) error {
	trimmedKeys := make([]string, 0, len(apiKeys))
	for _, apiKey := range apiKeys {
		if trimmed := strings.TrimSpace(apiKey); trimmed != "" {
			trimmedKeys = append(trimmedKeys, trimmed)
		}
	}
	if len(trimmedKeys) == 0 {
		return fmt.Errorf("nvidia api key is required")
	}

	pc.cfg.NvidiaAPIKeys = strings.Join(trimmedKeys, "\n")
	pc.cfg.NvidiaAPIKey = trimmedKeys[0]
	pc.cfg.NvidiaModel = strings.TrimSpace(pc.cfg.NvidiaModel)
	if pc.cfg.NvidiaModel == "" {
		pc.cfg.NvidiaModel = nvidia.DefaultNvidiaAgentModel
	}
	if strings.TrimSpace(pc.cfg.NvidiaFastModel) == "" {
		pc.cfg.NvidiaFastModel = nvidia.DefaultNvidiaFastModel
	}

	pc.providersMu.Lock()
	for k := range pc.Providers {
		if k == provider.DefaultProviderNameNVIDIA || isNvidiaModelProviderName(k) {
			delete(pc.Providers, k)
		}
	}
	pc.providersMu.Unlock()

	nvidiaProvider, err := pc.ensureNvidiaProvider(provider.DefaultProviderNameNVIDIA)
	if err != nil {
		return err
	}

	pc.Providers[provider.DefaultProviderNameNVIDIA] = nvidiaProvider
	if err := pc.persistNvidiaProviderState(nvidiaProvider); err != nil {
		return err
	}

	return nil
}

func (pc *providerController) ensureNvidiaProvider(prvname provider.ProviderName) (provider.Provider, error) {
	pc.providersMu.RLock()
	prv, ok := pc.Providers[prvname]
	pc.providersMu.RUnlock()
	if ok && prv != nil {
		return prv, nil
	}

	if len(pc.cfg.NvidiaCredentials()) == 0 {
		return nil, fmt.Errorf("nvidia api key is not configured")
	}

	requestedModel, _ := parseNvidiaModelProviderName(prvname)

	nvidiaConfig, ok := pc.defaultConfigs[provider.ProviderNVIDIA]
	if !ok || nvidiaConfig == nil {
		return nil, fmt.Errorf("nvidia provider config is not available")
	}

	providerConfig, err := nvidia.BuildProviderConfig(nvidiaConfig.GetRawConfig())
	if err != nil {
		return nil, fmt.Errorf("failed to clone nvidia provider config: %w", err)
	}

	cfgCopy := *pc.cfg
	if requestedModel != "" {
		cfgCopy.NvidiaModel = requestedModel
	}

	nvidiaProvider, err := nvidia.New(&cfgCopy, prvname, providerConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize nvidia provider: %w", err)
	}

	pc.providersMu.Lock()
	pc.Providers[prvname] = nvidiaProvider
	pc.providersMu.Unlock()

	return nvidiaProvider, nil
}

func (pc *providerController) DefaultProvidersConfig() provider.ProvidersConfig {
	return pc.defaultConfigs
}

func (pc *providerController) GetProvider(
	ctx context.Context,
	prvname provider.ProviderName,
	userID int64,
) (provider.Provider, error) {
	if prvname != provider.DefaultProviderNameNVIDIA && !isNvidiaModelProviderName(prvname) {
		return nil, fmt.Errorf("provider '%s' is not available in NVIDIA-only mode", prvname)
	}

	prv, err := pc.ensureNvidiaProvider(prvname)
	if err != nil {
		return nil, err
	}

	return prv, nil
}

func (pc *providerController) GetProviders(
	ctx context.Context,
	userID int64,
) (provider.Providers, error) {
	providersMap := make(provider.Providers)

	nvidiaProvider, err := pc.ensureNvidiaProvider(provider.DefaultProviderNameNVIDIA)
	if err == nil {
		providersMap[provider.DefaultProviderNameNVIDIA] = nvidiaProvider
	}

	return providersMap, nil
}

func loadPersistedNvidiaState(dataDir string) (persistedNvidiaState, error) {
	statePath := filepath.Join(dataDir, nvidiaStateFileName)
	stateData, err := os.ReadFile(statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return persistedNvidiaState{}, nil
		}

		return persistedNvidiaState{}, err
	}

	var state persistedNvidiaState
	if err := json.Unmarshal(stateData, &state); err != nil {
		return persistedNvidiaState{}, err
	}

	state.ResolvedModel = strings.TrimSpace(state.ResolvedModel)
	state.ReasoningModel = strings.TrimSpace(state.ReasoningModel)
	state.FastModel = strings.TrimSpace(state.FastModel)
	state.BaseURL = strings.TrimSpace(state.BaseURL)
	for i := range state.APIKeys {
		state.APIKeys[i] = strings.TrimSpace(state.APIKeys[i])
	}

	return state, nil
}

func persistNvidiaState(dataDir string, state persistedNvidiaState) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}

	state.ResolvedModel = strings.TrimSpace(state.ResolvedModel)
	state.ReasoningModel = strings.TrimSpace(state.ReasoningModel)
	state.FastModel = strings.TrimSpace(state.FastModel)
	state.BaseURL = strings.TrimSpace(state.BaseURL)
	trimmedKeys := make([]string, 0, len(state.APIKeys))
	for _, key := range state.APIKeys {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			trimmedKeys = append(trimmedKeys, trimmed)
		}
	}
	state.APIKeys = trimmedKeys
	state.Configured = len(state.APIKeys) > 0

	stateData, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(dataDir, nvidiaStateFileName), stateData, 0o600)
}

func makeNvidiaModelProviderName(model string) provider.ProviderName {
	model = strings.TrimSpace(model)
	if model == "" {
		return provider.DefaultProviderNameNVIDIA
	}

	return provider.ProviderName(provider.DefaultProviderNameNVIDIA.String() + nvidiaModelProviderSeparator + model)
}

func parseNvidiaModelProviderName(prvname provider.ProviderName) (string, bool) {
	rawName := strings.TrimSpace(prvname.String())
	prefix := provider.DefaultProviderNameNVIDIA.String() + nvidiaModelProviderSeparator
	if !strings.HasPrefix(rawName, prefix) {
		return "", false
	}

	model := strings.TrimSpace(strings.TrimPrefix(rawName, prefix))
	if model == "" {
		return "", false
	}

	return model, true
}

func isNvidiaModelProviderName(prvname provider.ProviderName) bool {
	_, ok := parseNvidiaModelProviderName(prvname)
	return ok
}

func (pc *providerController) persistNvidiaProviderState(prv provider.Provider) error {
	resolvedModel := strings.TrimSpace(prv.Model(pconfig.OptionsTypePrimaryAgent))
	if resolvedModel == "" {
		return fmt.Errorf("nvidia provider did not resolve a primary model")
	}

	if err := pc.persistCurrentNvidiaState(resolvedModel); err != nil {
		return fmt.Errorf("failed to persist nvidia provider state: %w", err)
	}

	return nil
}

func (pc *providerController) persistCurrentNvidiaState(resolvedModel string) error {
	keys := make([]string, 0)
	for _, credential := range pc.cfg.NvidiaCredentials() {
		if strings.TrimSpace(credential.APIKey) == "" {
			continue
		}
		keys = append(keys, credential.Label+"="+credential.APIKey)
	}

	return persistNvidiaState(pc.cfg.DataDir, persistedNvidiaState{
		APIKeys:        keys,
		BaseURL:        pc.cfg.NvidiaBaseURL,
		Configured:     len(keys) > 0,
		FastModel:      pc.cfg.NvidiaFastModel,
		ReasoningModel: pc.cfg.NvidiaModel,
		ResolvedModel:  resolvedModel,
	})
}

func applyPersistedNvidiaState(cfg *config.Config, state persistedNvidiaState) {
	if cfg == nil {
		return
	}

	if strings.TrimSpace(cfg.NvidiaAPIKeys) == "" && strings.TrimSpace(cfg.NvidiaAPIKey) == "" && len(state.APIKeys) > 0 {
		cfg.NvidiaAPIKeys = strings.Join(state.APIKeys, "\n")
	}
	if state.BaseURL != "" {
		cfg.NvidiaBaseURL = state.BaseURL
	}
	if state.FastModel != "" {
		cfg.NvidiaFastModel = state.FastModel
	}
	if state.ReasoningModel != "" {
		cfg.NvidiaModel = state.ReasoningModel
	}
}

func (pc *providerController) NewProvider(prv database.Provider) (provider.Provider, error) {
	if len(prv.Config) == 0 {
		prv.Config = []byte(pconfig.EmptyProviderConfigRaw)
	}

	// Check if the provider type is available via check default one
	providerName := provider.ProviderName(prv.Name)
	providerType := provider.ProviderType(prv.Type)
	if !pc.ListTypes().Contains(providerType) {
		return nil, fmt.Errorf("provider type '%s' is not available", prv.Type)
	}

	switch providerType {
	case provider.ProviderOpenAI:
		openaiConfig, err := openai.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build openai provider config: %w", err)
		}
		return openai.New(pc.cfg, providerName, openaiConfig)
	case provider.ProviderAnthropic:
		anthropicConfig, err := anthropic.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build anthropic provider config: %w", err)
		}
		return anthropic.New(pc.cfg, providerName, anthropicConfig)
	case provider.ProviderGemini:
		geminiConfig, err := gemini.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build gemini provider config: %w", err)
		}
		return gemini.New(pc.cfg, providerName, geminiConfig)
	case provider.ProviderBedrock:
		bedrockConfig, err := bedrock.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build bedrock provider config: %w", err)
		}
		return bedrock.New(pc.cfg, providerName, bedrockConfig)
	case provider.ProviderOllama:
		ollamaConfig, err := ollama.BuildProviderConfig(pc.cfg, prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build ollama provider config: %w", err)
		}
		return ollama.New(pc.cfg, providerName, ollamaConfig)
	case provider.ProviderCustom:
		customConfig, err := custom.BuildProviderConfig(pc.cfg, prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build custom provider config: %w", err)
		}
		return custom.New(pc.cfg, providerName, customConfig)
	case provider.ProviderDeepSeek:
		deepseekConfig, err := deepseek.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build deepseek provider config: %w", err)
		}
		return deepseek.New(pc.cfg, providerName, deepseekConfig)
	case provider.ProviderGLM:
		glmConfig, err := glm.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build glm provider config: %w", err)
		}
		return glm.New(pc.cfg, providerName, glmConfig)
	case provider.ProviderKimi:
		kimiConfig, err := kimi.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build kimi provider config: %w", err)
		}
		return kimi.New(pc.cfg, providerName, kimiConfig)
	case provider.ProviderQwen:
		qwenConfig, err := qwen.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build qwen provider config: %w", err)
		}
		return qwen.New(pc.cfg, providerName, qwenConfig)
	case provider.ProviderNVIDIA:
		nvidiaConfig, err := nvidia.BuildProviderConfig(prv.Config)
		if err != nil {
			return nil, fmt.Errorf("failed to build nvidia provider config: %w", err)
		}
		return nvidia.New(pc.cfg, providerName, nvidiaConfig)
	default:
		return nil, fmt.Errorf("unknown provider type: %s", prv.Type)
	}
}

func (pc *providerController) CreateProvider(
	ctx context.Context,
	userID int64,
	prvname provider.ProviderName,
	prvtype provider.ProviderType,
	config *pconfig.ProviderConfig,
) (database.Provider, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.CreateProvider")
	defer span.End()

	var (
		err    error
		result database.Provider
	)

	if config, err = pc.patchProviderConfig(prvtype, config); err != nil {
		return result, fmt.Errorf("failed to patch provider config: %w", err)
	}

	rawConfig, err := json.Marshal(config)
	if err != nil {
		return result, fmt.Errorf("failed to marshal provider config: %w", err)
	}

	result, err = pc.db.CreateProvider(ctx, database.CreateProviderParams{
		UserID: userID,
		Type:   database.ProviderType(prvtype),
		Name:   string(prvname),
		Config: rawConfig,
	})
	if err != nil {
		return result, fmt.Errorf("failed to create provider: %w", err)
	}

	return result, nil
}

func (pc *providerController) UpdateProvider(
	ctx context.Context,
	userID int64,
	prvID int64,
	prvname provider.ProviderName,
	config *pconfig.ProviderConfig,
) (database.Provider, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.UpdateProvider")
	defer span.End()

	var (
		err    error
		result database.Provider
	)

	prv, err := pc.db.GetUserProvider(ctx, database.GetUserProviderParams{
		ID:     prvID,
		UserID: userID,
	})
	if err != nil {
		return result, fmt.Errorf("failed to get provider: %w", err)
	}
	prvtype := provider.ProviderType(prv.Type)

	if config, err = pc.patchProviderConfig(prvtype, config); err != nil {
		return result, fmt.Errorf("failed to patch provider config: %w", err)
	}

	rawConfig, err := json.Marshal(config)
	if err != nil {
		return result, fmt.Errorf("failed to marshal provider config: %w", err)
	}

	result, err = pc.db.UpdateUserProvider(ctx, database.UpdateUserProviderParams{
		ID:     prvID,
		UserID: userID,
		Name:   string(prvname),
		Config: rawConfig,
	})
	if err != nil {
		return result, fmt.Errorf("failed to update provider: %w", err)
	}

	return result, nil
}

func (pc *providerController) DeleteProvider(
	ctx context.Context,
	userID int64,
	prvID int64,
) (database.Provider, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.DeleteProvider")
	defer span.End()

	result, err := pc.db.DeleteUserProvider(ctx, database.DeleteUserProviderParams{
		ID:     prvID,
		UserID: userID,
	})
	if err != nil {
		return result, fmt.Errorf("failed to delete provider: %w", err)
	}

	return result, nil
}

func (pc *providerController) TestAgent(
	ctx context.Context,
	prvtype provider.ProviderType,
	agentType pconfig.ProviderOptionsType,
	config *pconfig.AgentConfig,
) (tester.AgentTestResults, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.TestAgent")
	defer span.End()

	var result tester.AgentTestResults

	// Create provider config with single agent configuration
	testConfig := &pconfig.ProviderConfig{}

	// Set the agent config to the appropriate field based on agent type
	switch agentType {
	case pconfig.OptionsTypeSimple:
		testConfig.Simple = config
	case pconfig.OptionsTypeSimpleJSON:
		testConfig.SimpleJSON = config
	case pconfig.OptionsTypePrimaryAgent:
		testConfig.PrimaryAgent = config
	case pconfig.OptionsTypeAssistant:
		testConfig.Assistant = config
	case pconfig.OptionsTypeGenerator:
		testConfig.Generator = config
	case pconfig.OptionsTypeRefiner:
		testConfig.Refiner = config
	case pconfig.OptionsTypeAdviser:
		testConfig.Adviser = config
	case pconfig.OptionsTypeReflector:
		testConfig.Reflector = config
	case pconfig.OptionsTypeSearcher:
		testConfig.Searcher = config
	case pconfig.OptionsTypeEnricher:
		testConfig.Enricher = config
	case pconfig.OptionsTypeCoder:
		testConfig.Coder = config
	case pconfig.OptionsTypeInstaller:
		testConfig.Installer = config
	case pconfig.OptionsTypePentester:
		testConfig.Pentester = config
	default:
		return result, fmt.Errorf("unsupported agent type: %s", agentType)
	}

	// Patch with defaults
	patchedConfig, err := pc.patchProviderConfig(prvtype, testConfig)
	if err != nil {
		return result, fmt.Errorf("failed to patch provider config: %w", err)
	}

	// Create temporary provider for testing using existing provider logic
	providerName := provider.ProviderName("test-provider")
	tempProvider, err := pc.buildProviderFromConfig(prvtype, providerName, patchedConfig)
	if err != nil {
		return result, fmt.Errorf("failed to create provider for testing: %w", err)
	}

	// Run tests for specific agent type only
	results, err := tester.TestProvider(
		ctx,
		tempProvider,
		tester.WithAgentTypes(agentType),
		tester.WithVerbose(false),
		tester.WithParallelWorkers(defaultTestParallelWorkersNumber),
	)
	if err != nil {
		return result, fmt.Errorf("failed to test agent: %w", err)
	}

	// Extract results for the specific agent type
	switch agentType {
	case pconfig.OptionsTypeSimple:
		result = results.Simple
	case pconfig.OptionsTypeSimpleJSON:
		result = results.SimpleJSON
	case pconfig.OptionsTypePrimaryAgent:
		result = results.PrimaryAgent
	case pconfig.OptionsTypeAssistant:
		result = results.Assistant
	case pconfig.OptionsTypeGenerator:
		result = results.Generator
	case pconfig.OptionsTypeRefiner:
		result = results.Refiner
	case pconfig.OptionsTypeAdviser:
		result = results.Adviser
	case pconfig.OptionsTypeReflector:
		result = results.Reflector
	case pconfig.OptionsTypeSearcher:
		result = results.Searcher
	case pconfig.OptionsTypeEnricher:
		result = results.Enricher
	case pconfig.OptionsTypeCoder:
		result = results.Coder
	case pconfig.OptionsTypeInstaller:
		result = results.Installer
	case pconfig.OptionsTypePentester:
		result = results.Pentester
	default:
		return result, fmt.Errorf("unexpected agent type: %s", agentType)
	}

	return result, nil
}

func (pc *providerController) TestProvider(
	ctx context.Context,
	prvtype provider.ProviderType,
	config *pconfig.ProviderConfig,
) (tester.ProviderTestResults, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.TestProvider")
	defer span.End()

	var results tester.ProviderTestResults

	// Patch config with defaults
	patchedConfig, err := pc.patchProviderConfig(prvtype, config)
	if err != nil {
		return results, fmt.Errorf("failed to patch provider config: %w", err)
	}

	// Create provider for testing
	providerName := provider.ProviderName("test-provider")
	testProvider, err := pc.buildProviderFromConfig(prvtype, providerName, patchedConfig)
	if err != nil {
		return results, fmt.Errorf("failed to create provider for testing: %w", err)
	}

	// Run full provider testing
	results, err = tester.TestProvider(
		ctx,
		testProvider,
		tester.WithVerbose(false),
		tester.WithParallelWorkers(defaultTestParallelWorkersNumber),
	)
	if err != nil {
		return results, fmt.Errorf("failed to test provider: %w", err)
	}

	return results, nil
}

func (pc *providerController) patchProviderConfig(
	prvtype provider.ProviderType,
	config *pconfig.ProviderConfig,
) (*pconfig.ProviderConfig, error) {
	var (
		defaultCfg *pconfig.ProviderConfig
		ok         bool
	)

	if defaultCfg, ok = pc.defaultConfigs[prvtype]; !ok {
		return nil, fmt.Errorf("default provider config not found for type: %s", prvtype.String())
	}

	if config == nil {
		return defaultCfg, nil
	}

	if config.Simple == nil {
		config.Simple = defaultCfg.Simple
	}
	if config.SimpleJSON == nil {
		config.SimpleJSON = defaultCfg.SimpleJSON
	}
	if config.PrimaryAgent == nil {
		config.PrimaryAgent = defaultCfg.PrimaryAgent
	}
	if config.Assistant == nil {
		config.Assistant = defaultCfg.Assistant
	}
	if config.Generator == nil {
		config.Generator = defaultCfg.Generator
	}
	if config.Refiner == nil {
		config.Refiner = defaultCfg.Refiner
	}
	if config.Adviser == nil {
		config.Adviser = defaultCfg.Adviser
	}
	if config.Reflector == nil {
		config.Reflector = defaultCfg.Reflector
	}
	if config.Searcher == nil {
		config.Searcher = defaultCfg.Searcher
	}
	if config.Enricher == nil {
		config.Enricher = defaultCfg.Enricher
	}
	if config.Coder == nil {
		config.Coder = defaultCfg.Coder
	}
	if config.Installer == nil {
		config.Installer = defaultCfg.Installer
	}
	if config.Pentester == nil {
		config.Pentester = defaultCfg.Pentester
	}

	config.SetDefaultOptions(defaultCfg.GetDefaultOptions())

	return config, nil
}

func (pc *providerController) buildProviderFromConfig(
	prvtype provider.ProviderType,
	prvname provider.ProviderName,
	config *pconfig.ProviderConfig,
) (provider.Provider, error) {
	switch prvtype {
	case provider.ProviderOpenAI:
		return openai.New(pc.cfg, prvname, config)
	case provider.ProviderAnthropic:
		return anthropic.New(pc.cfg, prvname, config)
	case provider.ProviderCustom:
		return custom.New(pc.cfg, prvname, config)
	case provider.ProviderGemini:
		return gemini.New(pc.cfg, prvname, config)
	case provider.ProviderBedrock:
		return bedrock.New(pc.cfg, prvname, config)
	case provider.ProviderOllama:
		return ollama.New(pc.cfg, prvname, config)
	case provider.ProviderDeepSeek:
		return deepseek.New(pc.cfg, prvname, config)
	case provider.ProviderGLM:
		return glm.New(pc.cfg, prvname, config)
	case provider.ProviderKimi:
		return kimi.New(pc.cfg, prvname, config)
	case provider.ProviderQwen:
		return qwen.New(pc.cfg, prvname, config)
	case provider.ProviderNVIDIA:
		return nvidia.New(pc.cfg, prvname, config)
	default:
		return nil, fmt.Errorf("unknown provider type: %s", prvtype)
	}
}

func newAtomicInt64(seed int64) *atomic.Int64 {
	var number atomic.Int64

	if seed == 0 {
		bigID, err := rand.Int(rand.Reader, big.NewInt(math.MaxInt64))
		if err != nil {
			return &number
		}
		seed = bigID.Int64()
	}

	number.Store(seed)
	return &number
}
