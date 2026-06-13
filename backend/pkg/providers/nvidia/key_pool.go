package nvidia

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/system"

	"github.com/sirupsen/logrus"
)

type NvidiaKeyStatus struct {
	CoolingDownUntil *time.Time `json:"cooling_down_until,omitempty"`
	Healthy          bool       `json:"healthy"`
	Label            string     `json:"label"`
	LastError        string     `json:"last_error,omitempty"`
	LastRetryAfter   string     `json:"last_retry_after,omitempty"`
	LastStatusCode   int        `json:"last_status_code,omitempty"`
	LastUsedAt       *time.Time `json:"last_used_at,omitempty"`
}

type NvidiaPoolStatus struct {
	ActiveRoutes   map[string]RouteDecision `json:"active_routes,omitempty"`
	BaseURL        string                   `json:"base_url"`
	Configured     bool                     `json:"configured"`
	DefaultModel   string                   `json:"default_model"`
	ExecutorModel  string                   `json:"executor_model,omitempty"`
	FastModel      string                   `json:"fast_model"`
	KeyCount       int                      `json:"key_count"`
	Keys           []NvidiaKeyStatus        `json:"keys"`
	LastError      string                   `json:"last_error,omitempty"`
	ModelHealth    []ModelHealth            `json:"model_health,omitempty"`
	PlannerModel   string                   `json:"planner_model,omitempty"`
	ProviderStatus string                   `json:"provider_status"`
	ReasoningMode  string                   `json:"reasoning_mode"`
	RoutingMode    string                   `json:"routing_mode,omitempty"`
	UtilityModel   string                   `json:"utility_model,omitempty"`
}

type NvidiaRateLimitError struct {
	Endpoint string
	RetryAt  time.Time
}

func (e *NvidiaRateLimitError) Error() string {
	if e == nil {
		return "rate limited by NVIDIA NIM"
	}
	if e.RetryAt.IsZero() {
		return fmt.Sprintf("rate limited by NVIDIA NIM while calling %s", e.Endpoint)
	}
	return fmt.Sprintf(
		"rate limited by NVIDIA NIM while calling %s; retry after %s",
		e.Endpoint,
		e.RetryAt.Format(time.RFC3339),
	)
}

type nvidiaCredential struct {
	apiKey string
	label  string
}

type nvidiaKeyState struct {
	credential       nvidiaCredential
	coolingDownUntil time.Time
	lastError        string
	lastRetryAfter   time.Duration
	lastStatusCode   int
	lastUsedAt       time.Time
}

type modelsCacheState struct {
	expiresAt time.Time
	loading   bool
	models    pconfig.ModelsConfig
	waiters   []chan struct{}
}

type probeCacheEntry struct {
	expiresAt time.Time
	ok        bool
}

type nvidiaKeyPool struct {
	baseDelay      time.Duration
	baseURL        string
	cooldownMax    time.Duration
	cursor         int
	defaultModel   string
	keys           []nvidiaKeyState
	maxDelay       time.Duration
	maxRetries     int
	modelsCacheTTL time.Duration
	probeCache     map[string]probeCacheEntry
	routes         routeRuntimeState
	modelsCache    modelsCacheState
	mx             sync.Mutex
	rnd            *rand.Rand
}

type nvidiaRoundTripper struct {
	base http.RoundTripper
	pool *nvidiaKeyPool
}

var (
	nvidiaPoolsMu sync.Mutex
	nvidiaPools   = make(map[string]*nvidiaKeyPool)
)

func sharedNvidiaPool(cfg *config.Config) (*nvidiaKeyPool, error) {
	credentials := cfg.NvidiaCredentials()
	if len(credentials) == 0 {
		return nil, fmt.Errorf("missing NVIDIA_NIM_API_KEY or NVIDIA_NIM_API_KEYS")
	}

	key := nvidiaPoolRegistryKey(cfg, credentials)

	nvidiaPoolsMu.Lock()
	defer nvidiaPoolsMu.Unlock()

	if pool, ok := nvidiaPools[key]; ok {
		return pool, nil
	}

	keys := make([]nvidiaKeyState, 0, len(credentials))
	for _, credential := range credentials {
		keys = append(keys, nvidiaKeyState{
			credential: nvidiaCredential{
				apiKey: credential.APIKey,
				label:  credential.Label,
			},
		})
	}

	pool := &nvidiaKeyPool{
		baseDelay:      time.Duration(max(cfg.NvidiaRateLimitBaseDelay, 1)) * time.Second,
		baseURL:        strings.TrimRight(cfg.NvidiaBaseURL, "/"),
		cooldownMax:    time.Duration(max(cfg.NvidiaKeyCooldownMax, 1)) * time.Second,
		defaultModel:   strings.TrimSpace(cfg.NvidiaModel),
		keys:           keys,
		maxDelay:       time.Duration(max(cfg.NvidiaRateLimitMaxDelay, 1)) * time.Second,
		maxRetries:     max(cfg.NvidiaRateLimitMaxRetries, 1),
		modelsCacheTTL: time.Duration(max(cfg.NvidiaModelsCacheTTL, 1)) * time.Second,
		probeCache:     make(map[string]probeCacheEntry),
		routes: routeRuntimeState{
			health:        make(map[string]*modelHealthState),
			lastDecisions: make(map[ModelClass]RouteDecision),
			qualifying:    make(map[string]bool),
			lastQualified: make(map[string]time.Time),
			unavailable:   make(map[string]struct{}),
			policy:        RoutingPolicyReliabilityFirst,
		},
		rnd: rand.New(rand.NewSource(time.Now().UnixNano())),
	}
	if pool.defaultModel == "" {
		pool.defaultModel = DefaultNvidiaAgentModel
	}

	nvidiaPools[key] = pool
	return pool, nil
}

func nvidiaPoolRegistryKey(cfg *config.Config, credentials []config.NvidiaCredential) string {
	hasher := sha256.New()
	hasher.Write([]byte(strings.TrimRight(cfg.NvidiaBaseURL, "/")))
	hasher.Write([]byte{0})
	for _, credential := range credentials {
		hasher.Write([]byte(credential.Label))
		hasher.Write([]byte{0})
		hasher.Write([]byte(credential.APIKey))
		hasher.Write([]byte{0})
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func nvidiaHTTPClient(cfg *config.Config) (*http.Client, *nvidiaKeyPool, error) {
	baseClient, err := system.GetHTTPClient(cfg)
	if err != nil {
		return nil, nil, err
	}

	pool, err := sharedNvidiaPool(cfg)
	if err != nil {
		return nil, nil, err
	}

	transport := baseClient.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}

	client := *baseClient
	client.Transport = &nvidiaRoundTripper{
		base: transport,
		pool: pool,
	}

	return &client, pool, nil
}

func NVIDIAPoolStatus(cfg *config.Config) NvidiaPoolStatus {
	pool, err := sharedNvidiaPool(cfg)
	if err != nil {
		defaultModel := strings.TrimSpace(cfg.NvidiaModel)
		if defaultModel == "" {
			defaultModel = DefaultNvidiaAgentModel
		}
		return NvidiaPoolStatus{
			BaseURL:        strings.TrimRight(cfg.NvidiaBaseURL, "/"),
			Configured:     false,
			DefaultModel:   defaultModel,
			ExecutorModel:  strings.TrimSpace(cfg.NvidiaExecutorModel),
			FastModel:      strings.TrimSpace(cfg.NvidiaFastModel),
			PlannerModel:   strings.TrimSpace(cfg.NvidiaPlannerModel),
			ProviderStatus: "not_configured",
			ReasoningMode:  strings.TrimSpace(cfg.OnexReasoningMode),
			RoutingMode:    strings.TrimSpace(cfg.NvidiaRoutingMode),
			UtilityModel:   strings.TrimSpace(cfg.NvidiaUtilityModel),
		}
	}

	return pool.status(cfg)
}

func (p *nvidiaKeyPool) status(cfg *config.Config) NvidiaPoolStatus {
	p.mx.Lock()
	now := time.Now()
	keys := make([]NvidiaKeyStatus, 0, len(p.keys))
	lastError := ""
	for _, key := range p.keys {
		status := NvidiaKeyStatus{
			Healthy:        key.coolingDownUntil.IsZero() || !key.coolingDownUntil.After(now),
			Label:          key.credential.label,
			LastError:      key.lastError,
			LastStatusCode: key.lastStatusCode,
		}
		if key.lastRetryAfter > 0 {
			status.LastRetryAfter = key.lastRetryAfter.String()
		}
		if !key.lastUsedAt.IsZero() {
			lastUsed := key.lastUsedAt
			status.LastUsedAt = &lastUsed
		}
		if !key.coolingDownUntil.IsZero() && key.coolingDownUntil.After(now) {
			coolingDownUntil := key.coolingDownUntil
			status.CoolingDownUntil = &coolingDownUntil
			status.Healthy = false
		}
		if lastError == "" && key.lastError != "" {
			lastError = key.lastError
		}
		keys = append(keys, status)
	}

	providerStatus := "healthy"
	if len(keys) == 0 {
		providerStatus = "not_configured"
	} else {
		for _, key := range keys {
			if !key.Healthy {
				providerStatus = "degraded"
				break
			}
		}
	}

	routeCfg := buildRouteConfig(cfg)
	activeRoutes := make(map[string]RouteDecision, 3)
	for _, class := range []ModelClass{ModelClassUtility, ModelClassPlanner, ModelClassExecutor} {
		decision := p.computeRouteDecisionLocked(class, routeCfg, now)
		if decision.ChosenModel != "" {
			activeRoutes[string(class)] = decision
		}
	}

	modelHealth := make([]ModelHealth, 0, len(p.routes.health))
	for model, health := range p.routes.health {
		entry := ModelHealth{
			Model:          model,
			SuccessCount:   health.successCount,
			TimeoutCount:   health.timeoutCount,
			RateLimitCount: health.rateLimitCount,
			FailureCount:   health.failureCount,
			LastError:      health.lastError,
		}
		if !health.lastSuccessAt.IsZero() {
			entry.LastSuccessAt = health.lastSuccessAt.Format(time.RFC3339)
		}
		if !health.cooldownUntil.IsZero() && health.cooldownUntil.After(now) {
			entry.CooldownUntil = health.cooldownUntil.Format(time.RFC3339)
		}
		entry.P50LatencyMS, entry.P95LatencyMS = summarizeLatency(health.latencies)
		modelHealth = append(modelHealth, entry)
	}
	sort.Slice(modelHealth, func(i, j int) bool { return modelHealth[i].Model < modelHealth[j].Model })
	p.mx.Unlock()

	return NvidiaPoolStatus{
		ActiveRoutes:   activeRoutes,
		BaseURL:        strings.TrimRight(cfg.NvidiaBaseURL, "/"),
		Configured:     len(keys) > 0,
		DefaultModel:   p.defaultModel,
		ExecutorModel:  routeCfg.executorModel,
		FastModel:      strings.TrimSpace(cfg.NvidiaFastModel),
		KeyCount:       len(keys),
		Keys:           keys,
		LastError:      lastError,
		ModelHealth:    modelHealth,
		PlannerModel:   routeCfg.plannerModel,
		ProviderStatus: providerStatus,
		ReasoningMode:  strings.TrimSpace(cfg.OnexReasoningMode),
		RoutingMode:    string(routeCfg.policy),
		UtilityModel:   routeCfg.utilityModel,
	}
}

func (p *nvidiaKeyPool) loadModels(ctx context.Context, httpClient *http.Client) (pconfig.ModelsConfig, error) {
	if models := p.cachedModels(); len(models) > 0 {
		return models, nil
	}

	waiter, shouldLoad := p.beginModelsLoad()
	if !shouldLoad {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-waiter:
			return p.cachedModels(), nil
		}
	}

	models, err := p.fetchModels(ctx, httpClient)
	p.finishModelsLoad(models, err == nil)
	if err != nil {
		return nil, err
	}

	return models, nil
}

func (p *nvidiaKeyPool) cachedModels() pconfig.ModelsConfig {
	p.mx.Lock()
	defer p.mx.Unlock()

	if time.Now().After(p.modelsCache.expiresAt) || len(p.modelsCache.models) == 0 {
		return nil
	}

	return append(pconfig.ModelsConfig(nil), p.modelsCache.models...)
}

func (p *nvidiaKeyPool) beginModelsLoad() (chan struct{}, bool) {
	p.mx.Lock()
	defer p.mx.Unlock()

	if time.Now().Before(p.modelsCache.expiresAt) && len(p.modelsCache.models) > 0 {
		ch := make(chan struct{})
		close(ch)
		return ch, false
	}

	if !p.modelsCache.loading {
		p.modelsCache.loading = true
		return nil, true
	}

	waiter := make(chan struct{})
	p.modelsCache.waiters = append(p.modelsCache.waiters, waiter)
	return waiter, false
}

func (p *nvidiaKeyPool) finishModelsLoad(models pconfig.ModelsConfig, success bool) {
	p.mx.Lock()
	defer p.mx.Unlock()

	if success {
		p.modelsCache.models = append(pconfig.ModelsConfig(nil), models...)
		p.modelsCache.expiresAt = time.Now().Add(p.modelsCacheTTL)
	}
	p.modelsCache.loading = false
	for _, waiter := range p.modelsCache.waiters {
		close(waiter)
	}
	p.modelsCache.waiters = nil
}

func (p *nvidiaKeyPool) fetchModels(ctx context.Context, httpClient *http.Client) (pconfig.ModelsConfig, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to build NVIDIA models request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		logrus.WithError(err).Warnf("failed to fetch NVIDIA models, falling back to default list")
		return pconfig.ModelsConfig{
			{Name: DefaultPlannerModel},
			{Name: DefaultNvidiaAgentModel},
			{Name: DefaultNvidiaFastModel},
			{Name: DefaultFallbackModel},
		}, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyPreview, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusPaymentRequired {
			return pconfig.ModelsConfig{
				{Name: DefaultPlannerModel},
				{Name: DefaultNvidiaAgentModel},
				{Name: DefaultNvidiaFastModel},
				{Name: DefaultFallbackModel},
			}, nil
		}
		return nil, fmt.Errorf("failed to fetch NVIDIA models: unexpected status %s: %s", resp.Status, strings.TrimSpace(string(bodyPreview)))
	}

	var payload modelListResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("failed to decode NVIDIA models response: %w", err)
	}
	if len(payload.Data) == 0 {
		return nil, fmt.Errorf("no NVIDIA models were returned by %s", p.baseURL)
	}

	fallbackModels, _ := DefaultModels()
	fallbackByName := make(map[string]pconfig.ModelConfig, len(fallbackModels))
	for _, model := range fallbackModels {
		fallbackByName[model.Name] = model
	}

	models := make(pconfig.ModelsConfig, 0, len(payload.Data))
	seen := make(map[string]struct{}, len(payload.Data))
	for _, item := range payload.Data {
		modelName := strings.TrimSpace(item.ID)
		if modelName == "" {
			continue
		}
		if _, ok := seen[modelName]; ok {
			continue
		}
		seen[modelName] = struct{}{}

		if fallback, ok := fallbackByName[modelName]; ok {
			models = append(models, fallback)
			continue
		}

		models = append(models, pconfig.ModelConfig{Name: modelName})
	}

	if len(models) == 0 {
		return nil, fmt.Errorf("no usable NVIDIA models were returned by %s", p.baseURL)
	}

	return models, nil
}

func (p *nvidiaKeyPool) probeModel(ctx context.Context, httpClient *http.Client, model string) (bool, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return false, nil
	}

	p.mx.Lock()
	if entry, ok := p.probeCache[model]; ok && time.Now().Before(entry.expiresAt) {
		p.mx.Unlock()
		return entry.ok, nil
	}
	p.mx.Unlock()

	body, err := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": 1,
		"messages": []map[string]string{
			{
				"role":    "user",
				"content": "ping",
			},
		},
	})
	if err != nil {
		return false, fmt.Errorf("failed to build NVIDIA chat probe request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("failed to build NVIDIA chat probe request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "rate limited") {
			p.cacheProbeResult(model, true)
			return true, nil
		}
		return false, fmt.Errorf("failed to probe NVIDIA chat model %q: %w", model, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusPaymentRequired || resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout:
		p.cacheProbeResult(model, true)
		return true, nil
	case resp.StatusCode == http.StatusBadRequest ||
		resp.StatusCode == http.StatusNotFound ||
		resp.StatusCode == http.StatusMethodNotAllowed ||
		resp.StatusCode == http.StatusUnprocessableEntity:
		p.cacheProbeResult(model, false)
		return false, nil
	default:
		bodyPreview, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return false, fmt.Errorf(
			"unexpected status from NVIDIA chat model probe for %q: %s: %s",
			model,
			resp.Status,
			strings.TrimSpace(string(bodyPreview)),
		)
	}
}

func (p *nvidiaKeyPool) cacheProbeResult(model string, ok bool) {
	p.mx.Lock()
	defer p.mx.Unlock()
	p.probeCache[model] = probeCacheEntry{
		expiresAt: time.Now().Add(p.modelsCacheTTL),
		ok:        ok,
	}
}

func (p *nvidiaKeyPool) computeRouteDecisionLocked(class ModelClass, routeCfg routeConfig, now time.Time) RouteDecision {
	candidates := candidateModelsForClass(class, routeCfg, p.availableChatModelsLocked())
	// Drop models quarantined this session (404/422/modality mismatch).
	if len(p.routes.unavailable) > 0 {
		filtered := candidates[:0:0]
		for _, c := range candidates {
			if _, bad := p.routes.unavailable[c]; bad {
				continue
			}
			filtered = append(filtered, c)
		}
		candidates = filtered
	}
	scored := make([]struct {
		model  string
		score  int
		reason string
	}, 0, len(candidates))

	for idx, candidate := range candidates {
		health := p.routes.health[candidate]
		score := 1000 - idx*10
		reason := "preferred healthy candidate"
		if health != nil {
			score += health.successCount * 5
			score -= health.timeoutCount * 25
			score -= health.rateLimitCount * 30
			score -= health.failureCount * 15
			if !health.cooldownUntil.IsZero() && health.cooldownUntil.After(now) {
				score -= 500
				reason = "cooling down after recent failure"
			} else if len(health.latencies) > 0 {
				p50, _ := summarizeLatency(health.latencies)
				score -= int(p50 / 100)
				reason = "selected from healthy latency history"
			}
		}
		scored = append(scored, struct {
			model  string
			score  int
			reason string
		}{
			model:  candidate,
			score:  score,
			reason: reason,
		})
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return i < j
		}
		return scored[i].score > scored[j].score
	})

	ordered := make([]string, 0, len(scored))
	for _, candidate := range scored {
		ordered = append(ordered, candidate.model)
	}

	chosen := ""
	reason := "no compatible candidate available"
	if len(scored) > 0 {
		chosen = scored[0].model
		reason = scored[0].reason
	}

	decision := RouteDecision{
		Class:           string(class),
		Candidates:      ordered,
		ChosenModel:     chosen,
		Policy:          string(routeCfg.policy),
		Reason:          reason,
		LastEvaluatedAt: now.Format(time.RFC3339),
	}
	if len(ordered) > 1 {
		decision.Fallbacks = append([]string(nil), ordered[1:]...)
	}

	p.routes.lastDecisions[class] = decision
	return decision
}

func (p *nvidiaKeyPool) selectRoute(class ModelClass, routeCfg routeConfig) RouteDecision {
	p.mx.Lock()
	defer p.mx.Unlock()
	return p.computeRouteDecisionLocked(class, routeCfg, time.Now())
}

func (p *nvidiaKeyPool) availableChatModelsLocked() []string {
	models := make([]string, 0, len(p.modelsCache.models))
	for _, model := range p.modelsCache.models {
		name := strings.TrimSpace(model.Name)
		if name == "" || !isLikelyChatModel(name) {
			continue
		}
		models = append(models, name)
	}
	return models
}

func (p *nvidiaKeyPool) ensureHealthEntryLocked(model string) *modelHealthState {
	health, ok := p.routes.health[model]
	if !ok {
		health = &modelHealthState{}
		p.routes.health[model] = health
	}
	return health
}

func (p *nvidiaKeyPool) recordModelSuccess(model string, latency time.Duration) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}

	p.mx.Lock()
	defer p.mx.Unlock()

	health := p.ensureHealthEntryLocked(model)
	health.successCount++
	health.lastError = ""
	health.lastSuccessAt = time.Now()
	health.cooldownUntil = time.Time{}
	if latency > 0 {
		health.latencies = append(health.latencies, latency)
		if len(health.latencies) > modelLatencySamples {
			health.latencies = append([]time.Duration(nil), health.latencies[len(health.latencies)-modelLatencySamples:]...)
		}
	}
}

func (p *nvidiaKeyPool) recordModelFailure(model string, err error) {
	model = strings.TrimSpace(model)
	if model == "" || err == nil {
		return
	}

	p.mx.Lock()
	defer p.mx.Unlock()

	health := p.ensureHealthEntryLocked(model)
	health.failureCount++
	health.lastError = err.Error()
	cooldown := DefaultModelCooldown
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests"):
		health.rateLimitCount++
		cooldown = p.cooldownMax
	case strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "timeout"):
		health.timeoutCount++
	case strings.Contains(lower, "context canceled"):
		health.timeoutCount++
	case isModelUnavailableError(lower):
		// Definitive "this account cannot call this model" — quarantine it for
		// the whole session so it is never re-selected as a route candidate.
		if p.routes.unavailable == nil {
			p.routes.unavailable = make(map[string]struct{})
		}
		p.routes.unavailable[model] = struct{}{}
	}
	health.cooldownUntil = time.Now().Add(cooldown)
}

// isModelUnavailableError reports whether a (lowercased) error string indicates
// the model itself is not usable for this request (as opposed to a transient
// failure), e.g. HTTP 404, 422, or a modality mismatch on a text/vision call.
func isModelUnavailableError(lower string) bool {
	return strings.Contains(lower, "status code: 404") ||
		strings.Contains(lower, "status code: 422") ||
		strings.Contains(lower, "not found") ||
		strings.Contains(lower, "unprocessable") ||
		strings.Contains(lower, "is not a multimodal model") ||
		strings.Contains(lower, "does not support") ||
		strings.Contains(lower, "unknown model") ||
		strings.Contains(lower, "model_not_found")
}

func (p *nvidiaKeyPool) startQualification(httpClient *http.Client, models []string) {
	ordered := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if _, ok := seen[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		ordered = append(ordered, model)
	}

	if len(ordered) == 0 {
		return
	}

	p.mx.Lock()
	for _, model := range ordered {
		if inProgress := p.routes.qualifying[model]; inProgress {
			p.mx.Unlock()
			return
		}
	}
	for _, model := range ordered {
		p.routes.qualifying[model] = true
	}
	p.mx.Unlock()

	go func(targets []string) {
		for _, target := range targets {
			start := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			ok, err := p.probeModel(ctx, httpClient, target)
			cancel()

			p.mx.Lock()
			delete(p.routes.qualifying, target)
			p.routes.lastQualified[target] = time.Now()
			p.mx.Unlock()

			if err != nil {
				p.recordModelFailure(target, err)
				continue
			}
			if ok {
				p.recordModelSuccess(target, time.Since(start))
			}
		}
	}(ordered)
}

func (rt *nvidiaRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if !rt.pool.matches(req) {
		return rt.base.RoundTrip(req)
	}

	tried := make(map[int]struct{}, len(rt.pool.keys))
	var lastErr error
	maxAttempts := rt.pool.maxRetries

	var lastRateLimitResp *http.Response
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}

		keyIndex, waitUntil, ok := rt.pool.acquireKey(tried)
		if !ok {
			if waitUntil.IsZero() {
				if lastRateLimitResp != nil {
					return lastRateLimitResp, nil
				}
				return nil, &NvidiaRateLimitError{Endpoint: req.URL.Path}
			}
			if err := sleepUntil(req.Context(), waitUntil); err != nil {
				return nil, err
			}
			tried = make(map[int]struct{}, len(rt.pool.keys))
			continue
		}

		tried[keyIndex] = struct{}{}

		clone, err := cloneRetryableRequest(req)
		if err != nil {
			return nil, err
		}

		key := rt.pool.key(keyIndex)
		clone.Header.Set("Authorization", "Bearer "+key.apiKey)

		resp, err := rt.base.RoundTrip(clone)
		if err != nil {
			rt.pool.recordTransportError(keyIndex, req.URL.Path, err)
			return nil, err
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusPaymentRequired {
			if lastRateLimitResp != nil {
				lastRateLimitResp.Body.Close()
			}
			lastRateLimitResp = resp

			retryAt := time.Now().Add(24 * time.Hour) // Exhaust this key for a day
			rt.pool.mx.Lock()
			rt.pool.keys[keyIndex].coolingDownUntil = retryAt
			rt.pool.keys[keyIndex].lastError = fmt.Sprintf("NVIDIA returned %s - key exhausted/invalid", resp.Status)
			rt.pool.keys[keyIndex].lastStatusCode = resp.StatusCode
			rt.pool.mx.Unlock()

			lastErr = &NvidiaRateLimitError{Endpoint: req.URL.Path, RetryAt: retryAt}
			continue
		}

		if !isNvidiaRateLimitResponse(resp) && resp.StatusCode != http.StatusBadGateway && resp.StatusCode != http.StatusServiceUnavailable && resp.StatusCode != http.StatusGatewayTimeout {
			rt.pool.recordSuccess(keyIndex)
			return resp, nil
		}

		if lastRateLimitResp != nil {
			lastRateLimitResp.Body.Close()
		}
		lastRateLimitResp = resp

		retryAt := rt.pool.recordRateLimit(keyIndex, req.URL.Path, attempt+1, resp)
		lastErr = &NvidiaRateLimitError{Endpoint: req.URL.Path, RetryAt: retryAt}
	}

	if lastRateLimitResp != nil {
		return lastRateLimitResp, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}

	return nil, &NvidiaRateLimitError{Endpoint: req.URL.Path}
}

func (p *nvidiaKeyPool) matches(req *http.Request) bool {
	if req == nil || req.URL == nil {
		return false
	}
	return strings.TrimRight(req.URL.Scheme+"://"+req.URL.Host, "/") == strings.TrimRight(strings.TrimSuffix(p.baseURL, "/v1"), "/") ||
		strings.HasPrefix(req.URL.String(), p.baseURL)
}

func (p *nvidiaKeyPool) key(index int) nvidiaCredential {
	p.mx.Lock()
	defer p.mx.Unlock()
	return p.keys[index].credential
}

func (p *nvidiaKeyPool) acquireKey(tried map[int]struct{}) (int, time.Time, bool) {
	p.mx.Lock()
	defer p.mx.Unlock()

	now := time.Now()
	var earliest time.Time
	for offset := 0; offset < len(p.keys); offset++ {
		index := (p.cursor + offset) % len(p.keys)
		if _, ok := tried[index]; ok {
			continue
		}

		key := p.keys[index]
		if !key.coolingDownUntil.IsZero() && key.coolingDownUntil.After(now) {
			if earliest.IsZero() || key.coolingDownUntil.Before(earliest) {
				earliest = key.coolingDownUntil
			}
			continue
		}

		p.cursor = (index + 1) % len(p.keys)
		return index, time.Time{}, true
	}

	return -1, earliest, false
}

func (p *nvidiaKeyPool) recordSuccess(index int) {
	p.mx.Lock()
	defer p.mx.Unlock()

	p.keys[index].lastError = ""
	p.keys[index].lastRetryAfter = 0
	p.keys[index].lastStatusCode = 0
	p.keys[index].lastUsedAt = time.Now()
}

func (p *nvidiaKeyPool) recordTransportError(index int, endpoint string, err error) {
	p.mx.Lock()
	defer p.mx.Unlock()

	p.keys[index].lastError = err.Error()
	p.keys[index].lastStatusCode = 0
	p.keys[index].lastUsedAt = time.Now()
	logrus.WithFields(logrus.Fields{
		"endpoint":  endpoint,
		"key_label": p.keys[index].credential.label,
	}).WithError(err).Warn("nvidia transport request failed")
}

func (p *nvidiaKeyPool) recordRateLimit(index int, endpoint string, attempt int, resp *http.Response) time.Time {
	retryAfter := rateLimitDelay(resp, p.backoffDelay(attempt), p.cooldownMax)
	retryAt := time.Now().Add(retryAfter)

	bodyPreview, _ := readBodyPreview(resp)
	_ = resp.Body.Close()

	p.mx.Lock()
	defer p.mx.Unlock()

	p.keys[index].coolingDownUntil = retryAt
	p.keys[index].lastError = strings.TrimSpace(string(bodyPreview))
	if p.keys[index].lastError == "" {
		p.keys[index].lastError = "rate limited by NVIDIA NIM"
	}
	p.keys[index].lastRetryAfter = retryAfter
	p.keys[index].lastStatusCode = resp.StatusCode
	p.keys[index].lastUsedAt = time.Now()

	logrus.WithFields(logrus.Fields{
		"cooldown_until": retryAt.Format(time.RFC3339),
		"endpoint":       endpoint,
		"key_label":      p.keys[index].credential.label,
		"retry_after":    retryAfter.String(),
		"status_code":    resp.StatusCode,
	}).Warn("nvidia key rate limited; cooling down")

	return retryAt
}

func (p *nvidiaKeyPool) backoffDelay(attempt int) time.Duration {
	multiplier := 1 << max(attempt-1, 0)
	delay := time.Duration(multiplier) * p.baseDelay
	if delay > p.maxDelay {
		delay = p.maxDelay
	}

	p.mx.Lock()
	defer p.mx.Unlock()
	if delay <= time.Second {
		return delay
	}
	jitter := time.Duration(p.rnd.Int63n(int64(delay / 2)))
	return delay/2 + jitter
}

func cloneRetryableRequest(req *http.Request) (*http.Request, error) {
	clone := req.Clone(req.Context())
	if req.Body == nil {
		return clone, nil
	}
	if req.GetBody == nil {
		return nil, fmt.Errorf("nvidia request body is not retryable")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, fmt.Errorf("failed to clone nvidia request body: %w", err)
	}
	clone.Body = body
	return clone, nil
}

func isNvidiaRateLimitResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if resp.StatusCode < 400 {
		return false
	}

	bodyPreview, err := readBodyPreview(resp)
	if err != nil {
		return false
	}

	lowerPreview := strings.ToLower(string(bodyPreview))
	return strings.Contains(lowerPreview, "rate limit") || strings.Contains(lowerPreview, "too many requests")
}

func readBodyPreview(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return body, nil
}

func rateLimitDelay(resp *http.Response, fallback, maxDelay time.Duration) time.Duration {
	if resp != nil {
		if parsed := parseRetryAfter(resp.Header.Get("Retry-After")); parsed > 0 {
			if parsed > maxDelay {
				return maxDelay
			}
			return parsed
		}
	}
	if fallback > maxDelay {
		return maxDelay
	}
	return fallback
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if retryAt, err := http.ParseTime(raw); err == nil {
		if delay := time.Until(retryAt); delay > 0 {
			return delay
		}
	}
	return 0
}

func sleepUntil(ctx context.Context, retryAt time.Time) error {
	delay := time.Until(retryAt)
	if delay <= 0 {
		return nil
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
