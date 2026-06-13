package nvidia

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/templates"

	"github.com/sirupsen/logrus"
	"github.com/vxcontrol/langchaingo/llms"
	"github.com/vxcontrol/langchaingo/llms/openai"
	"github.com/vxcontrol/langchaingo/llms/streaming"
)

//go:embed config.yml models.yml
var configFS embed.FS

const ProviderName provider.ProviderName = provider.DefaultProviderNameNVIDIA
const ProviderType provider.ProviderType = provider.ProviderNVIDIA
const DefaultNvidiaAgentModel = DefaultPlannerModel
const DefaultNvidiaFastModel = "meta/llama-3.1-8b-instruct"
const LegacyNvidiaAgentModel = "qwen/qwen3-next-80b-a3b-instruct"
const NvidiaToolCallIDTemplate = "call_{r:24:b}"

var preferredNvidiaModels = []string{
	DefaultPlannerModel,
	DefaultNvidiaFastModel,
	DefaultFallbackModel,
	"meta/llama-3.1-70b-instruct",
}

type modelListResponse struct {
	Data []modelListItem `json:"data"`
}

type modelListItem struct {
	ID string `json:"id"`
}

func BuildProviderConfig(configData []byte) (*pconfig.ProviderConfig, error) {
	defaultOptions := []llms.CallOption{
		llms.WithModel(DefaultNvidiaAgentModel),
		llms.WithN(1),
		llms.WithMaxTokens(4000),
	}

	providerConfig, err := pconfig.LoadConfigData(configData, defaultOptions)
	if err != nil {
		return nil, err
	}

	return providerConfig, nil
}

func DefaultProviderConfig() (*pconfig.ProviderConfig, error) {
	configData, err := configFS.ReadFile("config.yml")
	if err != nil {
		return nil, err
	}

	return BuildProviderConfig(configData)
}

func DefaultModels() (pconfig.ModelsConfig, error) {
	configData, err := configFS.ReadFile("models.yml")
	if err != nil {
		return nil, err
	}

	return pconfig.LoadModelsConfigData(configData)
}

type nvidiaProvider struct {
	llm            *openai.LLM
	httpClient     *http.Client
	models         pconfig.ModelsConfig
	pool           *nvidiaKeyPool
	providerName   provider.ProviderName
	providerConfig *pconfig.ProviderConfig
	routeCfg       routeConfig
}

func New(
	cfg *config.Config,
	providerName provider.ProviderName,
	providerConfig *pconfig.ProviderConfig,
) (provider.Provider, error) {
	httpClient, pool, err := nvidiaHTTPClient(cfg)
	if err != nil {
		return nil, err
	}

	initCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	models, err := loadAvailableModels(initCtx, pool, httpClient)
	if err != nil {
		return nil, err
	}

	selectedModel, fastModel, usableModels, err := resolveModels(initCtx, cfg, pool, httpClient, providerConfig, models)
	if err != nil {
		return nil, err
	}

	routeCfg := buildRouteConfig(cfg)
	routeCfg.reasoningModel = selectedModel
	if strings.TrimSpace(cfg.NvidiaPlannerModel) == "" {
		routeCfg.plannerModel = selectedModel
	}
	if strings.TrimSpace(cfg.NvidiaExecutorModel) == "" {
		routeCfg.executorModel = selectedModel
	}
	routeCfg.fastModel = fastModel
	if strings.TrimSpace(cfg.NvidiaUtilityModel) == "" {
		routeCfg.utilityModel = fastModel
	}

	providerConfig = applyModelToProviderConfig(providerConfig, routeCfg)

	client, err := openai.New(
		openai.WithToken(cfg.NvidiaCredentials()[0].APIKey),
		openai.WithModel(selectedModel),
		openai.WithBaseURL(cfg.NvidiaBaseURL),
		openai.WithHTTPClient(httpClient),
		// Preserve reasoning_content for multi-turn tool-calling agents while
		// utility agents disable thinking via extra_body in config.yml.
		openai.WithPreserveReasoningContent(),
	)
	if err != nil {
		return nil, err
	}

	qualificationCandidates := []string{
		routeCfg.utilityModel,
		routeCfg.plannerModel,
		routeCfg.executorModel,
	}
	pool.startQualification(httpClient, qualificationCandidates)

	return &nvidiaProvider{
		llm:            client,
		httpClient:     httpClient,
		models:         usableModels,
		pool:           pool,
		providerName:   providerName,
		providerConfig: providerConfig,
		routeCfg:       routeCfg,
	}, nil
}

func (p *nvidiaProvider) Type() provider.ProviderType {
	return ProviderType
}

func (p *nvidiaProvider) Name() provider.ProviderName {
	return p.providerName
}

func (p *nvidiaProvider) GetRawConfig() []byte {
	return p.providerConfig.GetRawConfig()
}

func (p *nvidiaProvider) GetProviderConfig() *pconfig.ProviderConfig {
	return p.providerConfig
}

func (p *nvidiaProvider) GetPriceInfo(opt pconfig.ProviderOptionsType) *pconfig.PriceInfo {
	return p.providerConfig.GetPriceInfoForType(opt)
}

func (p *nvidiaProvider) GetModels() pconfig.ModelsConfig {
	return p.models
}

func (p *nvidiaProvider) Model(opt pconfig.ProviderOptionsType) string {
	model := DefaultNvidiaAgentModel
	opts := llms.CallOptions{Model: &model}
	for _, option := range p.providerConfig.GetOptionsForType(opt) {
		option(&opts)
	}

	return opts.GetModel()
}

func (p *nvidiaProvider) ModelWithPrefix(opt pconfig.ProviderOptionsType) string {
	return p.Model(opt)
}

func (p *nvidiaProvider) Call(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	prompt string,
) (string, error) {
	result, err := executeWithRouting(ctx, p, opt, func(view provider.Provider) (string, error) {
		return provider.WrapGenerateFromSinglePrompt(
			ctx, view, opt, p.llm, prompt,
			p.getCallOptions(opt)...,
		)
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

func (p *nvidiaProvider) CallEx(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	streamCb streaming.Callback,
) (*llms.ContentResponse, error) {
	return executeWithRouting(ctx, p, opt, func(view provider.Provider) (*llms.ContentResponse, error) {
		return provider.WrapGenerateContent(
			ctx, view, opt, p.llm.GenerateContent, chain,
			append([]llms.CallOption{
				llms.WithStreamingFunc(streamCb),
			}, p.getCallOptions(opt)...)...,
		)
	})
}

func (p *nvidiaProvider) CallWithTools(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	tools []llms.Tool,
	streamCb streaming.Callback,
) (*llms.ContentResponse, error) {
	return executeWithRouting(ctx, p, opt, func(view provider.Provider) (*llms.ContentResponse, error) {
		return provider.WrapGenerateContent(
			ctx, view, opt, p.llm.GenerateContent, chain,
			append([]llms.CallOption{
				llms.WithTools(tools),
				llms.WithStreamingFunc(streamCb),
			}, p.getCallOptions(opt)...)...,
		)
	})
}

func (p *nvidiaProvider) GetUsage(info map[string]any) pconfig.CallUsage {
	return pconfig.NewCallUsage(info)
}

func (p *nvidiaProvider) getCallOptions(opt pconfig.ProviderOptionsType) []llms.CallOption {
	return append([]llms.CallOption{}, p.providerConfig.GetOptionsForType(opt)...)
}

func (p *nvidiaProvider) GetToolCallIDTemplate(ctx context.Context, prompter templates.Prompter) (string, error) {
	return NvidiaToolCallIDTemplate, nil
}

type routedProviderView struct {
	base  *nvidiaProvider
	model string
}

func (v *routedProviderView) Type() provider.ProviderType { return v.base.Type() }
func (v *routedProviderView) Name() provider.ProviderName { return v.base.Name() }
func (v *routedProviderView) GetUsage(info map[string]any) pconfig.CallUsage {
	return v.base.GetUsage(info)
}
func (v *routedProviderView) GetRawConfig() []byte { return v.base.GetRawConfig() }
func (v *routedProviderView) GetProviderConfig() *pconfig.ProviderConfig {
	return v.base.GetProviderConfig()
}
func (v *routedProviderView) GetPriceInfo(opt pconfig.ProviderOptionsType) *pconfig.PriceInfo {
	return v.base.GetPriceInfo(opt)
}
func (v *routedProviderView) GetModels() pconfig.ModelsConfig { return v.base.GetModels() }
func (v *routedProviderView) GetToolCallIDTemplate(ctx context.Context, prompter templates.Prompter) (string, error) {
	return v.base.GetToolCallIDTemplate(ctx, prompter)
}
func (v *routedProviderView) Model(opt pconfig.ProviderOptionsType) string           { return v.model }
func (v *routedProviderView) ModelWithPrefix(opt pconfig.ProviderOptionsType) string { return v.model }
func (v *routedProviderView) Call(ctx context.Context, opt pconfig.ProviderOptionsType, prompt string) (string, error) {
	return v.base.Call(ctx, opt, prompt)
}
func (v *routedProviderView) CallEx(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	streamCb streaming.Callback,
) (*llms.ContentResponse, error) {
	return v.base.CallEx(ctx, opt, chain, streamCb)
}
func (v *routedProviderView) CallWithTools(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	tools []llms.Tool,
	streamCb streaming.Callback,
) (*llms.ContentResponse, error) {
	return v.base.CallWithTools(ctx, opt, chain, tools, streamCb)
}

func executeWithRouting[T any](ctx context.Context, p *nvidiaProvider, opt pconfig.ProviderOptionsType, fn func(view provider.Provider) (T, error)) (T, error) {
	var zero T
	class := modelClassForAgent(opt)
	decision := p.pool.selectRoute(class, p.routeCfg)
	if len(decision.Candidates) == 0 {
		return zero, fmt.Errorf("no NVIDIA route candidates available for %s", class)
	}

	logger := logrus.WithContext(ctx).WithFields(logrus.Fields{
		"agent_type":  opt,
		"model_class": class,
		"policy":      p.routeCfg.policy,
	})

	var lastErr error
	for idx, model := range decision.Candidates {
		view := &routedProviderView{base: p, model: model}
		start := time.Now()
		logger.WithFields(logrus.Fields{
			"candidate_index":     idx,
			"model":               model,
			"fallbacks_remaining": max(len(decision.Candidates)-idx-1, 0),
		}).Info("selected nvidia route candidate")

		result, err := fn(view)
		if err == nil {
			p.pool.recordModelSuccess(model, time.Since(start))
			return result, nil
		}

		p.pool.recordModelFailure(model, err)
		if !isRetryableRouteError(err) || idx == len(decision.Candidates)-1 {
			return zero, err
		}
		select {
		case <-time.After(p.pool.backoffDelay(idx + 1)):
		case <-ctx.Done():
			return zero, fmt.Errorf("context canceled while waiting for NVIDIA route retry: %w", ctx.Err())
		}
		logger.WithFields(logrus.Fields{
			"candidate_index": idx,
			"model":           model,
			"error":           err.Error(),
			"next_model":      decision.Candidates[idx+1],
		}).Warn("nvidia route candidate failed; trying fallback")
	}

	if lastErr != nil {
		return zero, lastErr
	}
	return zero, fmt.Errorf("no NVIDIA route candidate produced a result for %s", class)
}

func isRetryableRouteError(err error) bool {
	if err == nil {
		return false
	}
	if strings.Contains(strings.ToLower(err.Error()), "deadline exceeded") ||
		strings.Contains(strings.ToLower(err.Error()), "timeout") ||
		strings.Contains(strings.ToLower(err.Error()), "rate limit") ||
		strings.Contains(strings.ToLower(err.Error()), "too many requests") ||
		strings.Contains(strings.ToLower(err.Error()), "single tool-calls at once") ||
		strings.Contains(strings.ToLower(err.Error()), "single tool call") ||
		strings.Contains(strings.ToLower(err.Error()), "network error") ||
		strings.Contains(strings.ToLower(err.Error()), "failed to reach api server") ||
		strings.Contains(strings.ToLower(err.Error()), "status code: 504") ||
		strings.Contains(strings.ToLower(err.Error()), "unexpected status code: 504") ||
		strings.Contains(strings.ToLower(err.Error()), "gateway timeout") ||
		strings.Contains(strings.ToLower(err.Error()), "service unavailable") ||
		strings.Contains(strings.ToLower(err.Error()), "bad gateway") ||
		strings.Contains(strings.ToLower(err.Error()), "transport request failed") ||
		strings.Contains(strings.ToLower(err.Error()), "context canceled while waiting for retry") {
		return true
	}
	// A model the account cannot call (404/422/modality mismatch) is not a
	// transient error, but we still want to ADVANCE to the next route candidate
	// rather than fail the whole call — the offending model is quarantined in
	// recordModelFailure so it won't be re-selected.
	if isModelUnavailableError(strings.ToLower(err.Error())) {
		return true
	}
	return false
}

func modelNames(models pconfig.ModelsConfig) []string {
	names := make([]string, 0, len(models))
	for _, model := range models {
		if trimmed := strings.TrimSpace(model.Name); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	return names
}

func loadAvailableModels(ctx context.Context, pool *nvidiaKeyPool, httpClient *http.Client) (pconfig.ModelsConfig, error) {
	return pool.loadModels(ctx, httpClient)
}

func resolveModels(
	ctx context.Context,
	cfg *config.Config,
	pool *nvidiaKeyPool,
	httpClient *http.Client,
	providerConfig *pconfig.ProviderConfig,
	models pconfig.ModelsConfig,
) (string, string, pconfig.ModelsConfig, error) {
	available := make([]string, 0, len(models))
	availableSet := make(map[string]struct{}, len(models))
	modelByName := make(map[string]pconfig.ModelConfig, len(models))
	displayModels := make(pconfig.ModelsConfig, 0, len(models))
	for _, model := range models {
		if model.Name != "" {
			available = append(available, model.Name)
			availableSet[model.Name] = struct{}{}
			modelByName[model.Name] = model
			if isLikelyChatModel(model.Name) {
				displayModels = append(displayModels, model)
			}
		}
	}

	candidates := orderedReasoningCandidateModels(cfg, providerConfig, available)
	selectedModel := ""

	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if _, ok := availableSet[candidate]; !ok {
			continue
		}
		if !isLikelyChatModel(candidate) {
			continue
		}

		ok, err := pool.probeModel(ctx, httpClient, candidate)
		if err != nil {
			selectedModel = candidate
			break
		}
		if !ok {
			continue
		}

		if selectedModel == "" {
			selectedModel = candidate
			break
		}
	}

	if selectedModel == "" {
		return "", "", nil, fmt.Errorf("no usable NVIDIA chat model is available for this API key")
	}

	if len(displayModels) == 0 {
		displayModels = append(displayModels, modelByName[selectedModel])
	}

	fastModel := selectedModel
	utilityCandidates := candidateModelsForClass(ModelClassUtility, buildRouteConfig(cfg), available)
	for _, candidate := range utilityCandidates {
		if _, ok := availableSet[candidate]; ok && isLikelyChatModel(candidate) {
			fastModel = candidate
			break
		}
	}

	return selectedModel, fastModel, displayModels, nil
}

func configuredModel(providerConfig *pconfig.ProviderConfig, opt pconfig.ProviderOptionsType) string {
	if providerConfig == nil {
		return ""
	}

	var options llms.CallOptions
	for _, option := range providerConfig.GetOptionsForType(opt) {
		option(&options)
	}

	return strings.TrimSpace(options.GetModel())
}

func orderedCandidateModels(
	cfg *config.Config,
	providerConfig *pconfig.ProviderConfig,
	available []string,
) []string {
	candidates := make([]string, 0, len(available)+len(preferredNvidiaModels)+2)
	seen := make(map[string]struct{}, len(available)+len(preferredNvidiaModels)+2)
	availableSet := make(map[string]struct{}, len(available))
	for _, model := range available {
		availableSet[model] = struct{}{}
	}

	add := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" {
			return
		}
		if _, ok := availableSet[model]; !ok {
			return
		}
		if _, ok := seen[model]; ok {
			return
		}

		seen[model] = struct{}{}
		candidates = append(candidates, model)
	}

	add(cfg.NvidiaModel)

	configured := configuredModel(providerConfig, pconfig.OptionsTypePrimaryAgent)
	if configured != LegacyNvidiaAgentModel {
		add(configured)
	}

	for _, model := range preferredNvidiaModels {
		add(model)
	}

	for _, model := range available {
		add(model)
	}

	return candidates
}

func orderedReasoningCandidateModels(
	cfg *config.Config,
	providerConfig *pconfig.ProviderConfig,
	available []string,
) []string {
	candidates := orderedCandidateModels(cfg, providerConfig, available)
	fastModels := map[string]struct{}{
		strings.TrimSpace(cfg.NvidiaFastModel): {},
		DefaultNvidiaFastModel:                 {},
	}

	filtered := make([]string, 0, len(candidates))
	deferredFast := make([]string, 0, 2)
	seenDeferred := make(map[string]struct{}, 2)
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if _, isFast := fastModels[candidate]; isFast {
			if _, alreadyDeferred := seenDeferred[candidate]; !alreadyDeferred {
				deferredFast = append(deferredFast, candidate)
				seenDeferred[candidate] = struct{}{}
			}
			continue
		}
		filtered = append(filtered, candidate)
	}

	return append(filtered, deferredFast...)
}

func isLikelyChatModel(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return false
	}

	blockedFragments := []string{
		"embed",
		"embedqa",
		"bge-",
		"bge_",
		"rerank",
		"parse",
		"guard",
		"safety",
		"reward",
		"vision",
		"video",
		"-vl",
		"gliner",
		"nvclip",
		"clip",
		"neva",
		"cosmos",
		"vila",
		"translate",
		"deplot",
		"pii",
		"segmentation",
		"detection",
		// vision / multimodal model families that do NOT advertise "vision" in
		// their identifier and therefore slipped through (e.g. adept/fuyu-8b was
		// being routed to text-only "utility" calls and returning HTTP 400/404).
		"fuyu",
		"adept/",
		"kosmos",
		"paligemma",
		"florence",
		"phi-3.5-vision",
		"phi-3-vision",
		"ocr",
		"layout",
		"donut",
		"nemoretriever",
	}
	for _, fragment := range blockedFragments {
		if strings.Contains(name, fragment) {
			return false
		}
	}

	return true
}

func applyModelToProviderConfig(providerConfig *pconfig.ProviderConfig, routeCfg routeConfig) *pconfig.ProviderConfig {
	if providerConfig == nil {
		return providerConfig
	}

	setAgentModel := func(agent *pconfig.AgentConfig, agentModel string) {
		if agent == nil {
			return
		}
		agent.Model = agentModel
		agent.SyncRawFromStruct()
	}

	setAgentModel(providerConfig.Simple, routeCfg.utilityModel)
	setAgentModel(providerConfig.SimpleJSON, routeCfg.utilityModel)
	setAgentModel(providerConfig.PrimaryAgent, routeCfg.executorModel)
	setAgentModel(providerConfig.Assistant, routeCfg.executorModel)
	setAgentModel(providerConfig.Generator, routeCfg.plannerModel)
	setAgentModel(providerConfig.Refiner, routeCfg.plannerModel)
	setAgentModel(providerConfig.Adviser, routeCfg.plannerModel)
	setAgentModel(providerConfig.Reflector, routeCfg.utilityModel)
	setAgentModel(providerConfig.Searcher, routeCfg.utilityModel)
	setAgentModel(providerConfig.Enricher, routeCfg.utilityModel)
	setAgentModel(providerConfig.Coder, routeCfg.executorModel)
	setAgentModel(providerConfig.Installer, routeCfg.executorModel)
	setAgentModel(providerConfig.Pentester, routeCfg.executorModel)

	providerConfig.SetDefaultOptions([]llms.CallOption{
		llms.WithModel(routeCfg.executorModel),
		llms.WithN(1),
		llms.WithMaxTokens(4000),
	})
	if rawConfig, err := json.Marshal(providerConfig); err == nil {
		providerConfig.SetRawConfig(rawConfig)
	}

	return providerConfig
}
