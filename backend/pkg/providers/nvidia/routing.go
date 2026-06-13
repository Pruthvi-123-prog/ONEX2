package nvidia

import (
	"sort"
	"strings"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/providers/pconfig"
)

type ModelClass string

const (
	ModelClassUtility  ModelClass = "utility"
	ModelClassPlanner  ModelClass = "planner"
	ModelClassExecutor ModelClass = "executor"
)

const (
	DefaultPlannerModel  = "nvidia/llama-3.3-nemotron-super-49b-v1.5"
	DefaultExecutorModel = "nvidia/llama-3.3-nemotron-super-49b-v1.5"
	DefaultFallbackModel = "meta/llama-3.3-70b-instruct"
	DefaultModelCooldown = 45 * time.Second
	modelLatencySamples  = 16
)

type RoutingPolicy string

const (
	RoutingPolicyReliabilityFirst RoutingPolicy = "reliability_first"
)

type RouteDecision struct {
	AgentType       string   `json:"agent_type"`
	Class           string   `json:"class"`
	Candidates      []string `json:"candidates,omitempty"`
	ChosenModel     string   `json:"chosen_model,omitempty"`
	Fallbacks       []string `json:"fallbacks,omitempty"`
	Policy          string   `json:"policy,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	LastEvaluatedAt string   `json:"last_evaluated_at,omitempty"`
}

type ModelHealth struct {
	Model          string  `json:"model"`
	SuccessCount   int     `json:"success_count"`
	TimeoutCount   int     `json:"timeout_count"`
	RateLimitCount int     `json:"rate_limit_count"`
	FailureCount   int     `json:"failure_count"`
	LastError      string  `json:"last_error,omitempty"`
	LastSuccessAt  string  `json:"last_success_at,omitempty"`
	CooldownUntil  string  `json:"cooldown_until,omitempty"`
	P50LatencyMS   float64 `json:"p50_latency_ms,omitempty"`
	P95LatencyMS   float64 `json:"p95_latency_ms,omitempty"`
}

type modelHealthState struct {
	successCount   int
	timeoutCount   int
	rateLimitCount int
	failureCount   int
	lastError      string
	lastSuccessAt  time.Time
	cooldownUntil  time.Time
	latencies      []time.Duration
}

type routeRuntimeState struct {
	health        map[string]*modelHealthState
	lastDecisions map[ModelClass]RouteDecision
	qualifying    map[string]bool
	lastQualified map[string]time.Time
	// unavailable holds models that returned a definitive "model not found / not
	// usable for this request" error (HTTP 404 / 422 / "not a multimodal model").
	// They are excluded from all future candidate lists for the session so the
	// router never re-picks a model the account cannot actually call.
	unavailable map[string]struct{}
	policy      RoutingPolicy
}

type routeConfig struct {
	reasoningModel string
	fastModel      string
	plannerModel   string
	utilityModel   string
	executorModel  string
	policy         RoutingPolicy
}

func buildRouteConfig(cfg *config.Config) routeConfig {
	if cfg == nil {
		return routeConfig{
			reasoningModel: DefaultNvidiaAgentModel,
			fastModel:      DefaultNvidiaFastModel,
			plannerModel:   DefaultPlannerModel,
			utilityModel:   DefaultNvidiaFastModel,
			executorModel:  DefaultExecutorModel,
			policy:         RoutingPolicyReliabilityFirst,
		}
	}

	policy := RoutingPolicy(strings.TrimSpace(cfg.NvidiaRoutingMode))
	if policy == "" {
		policy = RoutingPolicyReliabilityFirst
	}

	reasoningModel := strings.TrimSpace(cfg.NvidiaModel)
	if reasoningModel == "" {
		reasoningModel = DefaultNvidiaAgentModel
	}
	fastModel := strings.TrimSpace(cfg.NvidiaFastModel)
	if fastModel == "" {
		fastModel = DefaultNvidiaFastModel
	}
	plannerModel := strings.TrimSpace(cfg.NvidiaPlannerModel)
	if plannerModel == "" {
		plannerModel = reasoningModel
	}
	utilityModel := strings.TrimSpace(cfg.NvidiaUtilityModel)
	if utilityModel == "" {
		utilityModel = fastModel
	}
	executorModel := strings.TrimSpace(cfg.NvidiaExecutorModel)
	if executorModel == "" {
		executorModel = reasoningModel
	}

	return routeConfig{
		reasoningModel: reasoningModel,
		fastModel:      fastModel,
		plannerModel:   plannerModel,
		utilityModel:   utilityModel,
		executorModel:  executorModel,
		policy:         policy,
	}
}

func modelClassForAgent(opt pconfig.ProviderOptionsType) ModelClass {
	switch opt {
	case pconfig.OptionsTypeSimple,
		pconfig.OptionsTypeSimpleJSON,
		pconfig.OptionsTypeReflector,
		pconfig.OptionsTypeSearcher,
		pconfig.OptionsTypeEnricher:
		return ModelClassUtility
	case pconfig.OptionsTypeGenerator,
		pconfig.OptionsTypeRefiner,
		pconfig.OptionsTypeAdviser:
		return ModelClassPlanner
	default:
		return ModelClassExecutor
	}
}

func candidateModelsForClass(class ModelClass, routeCfg routeConfig, available []string) []string {
	curatedAvailable := curatedAvailableModels(routeCfg, available)
	availableSet := make(map[string]struct{}, len(available))
	for _, model := range available {
		availableSet[strings.TrimSpace(model)] = struct{}{}
	}

	addIfAvailable := func(target *[]string, seen map[string]struct{}, model string) {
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
		*target = append(*target, model)
	}

	reasoningModels := []string{
		routeCfg.executorModel,
		routeCfg.plannerModel,
		routeCfg.reasoningModel,
		DefaultPlannerModel,
		DefaultExecutorModel,
		DefaultFallbackModel,
		DefaultNvidiaAgentModel,
	}
	utilityModels := []string{
		routeCfg.utilityModel,
		routeCfg.fastModel,
		DefaultNvidiaFastModel,
		"meta/llama-3.1-70b-instruct",
	}

	seen := make(map[string]struct{}, len(curatedAvailable))
	ordered := make([]string, 0, len(curatedAvailable))

	switch class {
	case ModelClassUtility:
		for _, model := range utilityModels {
			addIfAvailable(&ordered, seen, model)
		}
		for _, model := range available {
			if isLikelyUtilityModel(model) {
				addIfAvailable(&ordered, seen, model)
			}
		}
		for _, model := range curatedAvailable {
			addIfAvailable(&ordered, seen, model)
		}
	case ModelClassPlanner, ModelClassExecutor:
		reasoningCurated := make([]string, 0, len(curatedAvailable))
		for _, model := range curatedAvailable {
			if isLikelyUtilityModel(model) {
				continue
			}
			reasoningCurated = append(reasoningCurated, model)
		}

		for _, model := range reasoningModels {
			addIfAvailable(&ordered, seen, model)
		}
		for _, model := range reasoningCurated {
			if strings.Contains(strings.ToLower(model), "70b") || strings.Contains(strings.ToLower(model), "49b") || strings.Contains(strings.ToLower(model), "super") {
				addIfAvailable(&ordered, seen, model)
			}
		}
		for _, model := range reasoningCurated {
			addIfAvailable(&ordered, seen, model)
		}
		if len(ordered) == 0 {
			for _, model := range utilityModels {
				addIfAvailable(&ordered, seen, model)
			}
		}
	default:
		for _, model := range curatedAvailable {
			addIfAvailable(&ordered, seen, model)
		}
	}

	return ordered
}

func isLikelyUtilityModel(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" || !isLikelyChatModel(name) {
		return false
	}

	// Require an explicit text-instruct/chat signal in addition to the small-size
	// hint. A bare "8b" match is too broad — it swept in non-text small models
	// (e.g. adept/fuyu-8b) that then 400/404 on plain text summary calls.
	hasInstructSignal := strings.Contains(name, "instruct") ||
		strings.Contains(name, "nemotron") ||
		strings.Contains(name, "chat") ||
		strings.Contains(name, "llama") ||
		strings.Contains(name, "mistral") ||
		strings.Contains(name, "qwen") ||
		strings.Contains(name, "granite") ||
		strings.Contains(name, "gemma") ||
		strings.Contains(name, "phi")
	if !hasInstructSignal {
		return false
	}

	if strings.Contains(name, "8b") || strings.Contains(name, "7b") || strings.Contains(name, "9b") {
		return true
	}

	return strings.Contains(name, "nano") && (strings.Contains(name, "instruct") || strings.Contains(name, "nemotron"))
}

func curatedAvailableModels(routeCfg routeConfig, available []string) []string {
	availableSet := make(map[string]struct{}, len(available))
	for _, model := range available {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		availableSet[model] = struct{}{}
	}

	curated := make([]string, 0, len(availableSet))
	seen := make(map[string]struct{}, len(availableSet))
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
		curated = append(curated, model)
	}

	for _, model := range []string{
		routeCfg.utilityModel,
		routeCfg.fastModel,
		routeCfg.plannerModel,
		routeCfg.executorModel,
		routeCfg.reasoningModel,
		DefaultNvidiaFastModel,
		DefaultPlannerModel,
		DefaultExecutorModel,
		DefaultFallbackModel,
		DefaultNvidiaAgentModel,
		"meta/llama-3.1-70b-instruct",
	} {
		add(model)
	}

	for _, model := range preferredNvidiaModels {
		add(model)
	}

	if defaults, err := DefaultModels(); err == nil {
		for _, model := range defaults {
			add(model.Name)
		}
	}

	return curated
}

func summarizeLatency(samples []time.Duration) (float64, float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	copySamples := append([]time.Duration(nil), samples...)
	sort.Slice(copySamples, func(i, j int) bool { return copySamples[i] < copySamples[j] })
	p50Idx := len(copySamples) / 2
	p95Idx := int(float64(len(copySamples)-1) * 0.95)
	return float64(copySamples[p50Idx].Milliseconds()), float64(copySamples[p95Idx].Milliseconds())
}
