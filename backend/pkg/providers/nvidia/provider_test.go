package nvidia

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"pentagi/pkg/config"
	"pentagi/pkg/providers/pconfig"
)

type testNvidiaServer struct {
	mu             sync.Mutex
	chatModels     []string
	failingModels  map[string]int
	modelsResponse []string
}

func newTestNvidiaServer(models []string, failingModels map[string]int) *testNvidiaServer {
	return &testNvidiaServer{
		failingModels:  failingModels,
		modelsResponse: models,
	}
}

func (s *testNvidiaServer) handler(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/models":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": func() []map[string]string {
				items := make([]map[string]string, 0, len(s.modelsResponse))
				for _, model := range s.modelsResponse {
					items = append(items, map[string]string{"id": model})
				}
				return items
			}(),
		})
	case "/v1/chat/completions":
		var payload struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		s.mu.Lock()
		s.chatModels = append(s.chatModels, payload.Model)
		status := s.failingModels[payload.Model]
		s.mu.Unlock()

		if status != 0 {
			http.Error(w, "model unavailable", status)
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": 1,
			"model":   payload.Model,
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": "ok",
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     1,
				"completion_tokens": 1,
				"total_tokens":      2,
			},
		})
	default:
		http.NotFound(w, r)
	}
}

func (s *testNvidiaServer) recordedModels() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.chatModels...)
}

func testConfig(t *testing.T, baseURL string) *config.Config {
	t.Helper()

	return &config.Config{
		NvidiaAPIKey:    "test-nvidia-key",
		NvidiaBaseURL:   baseURL + "/v1",
		NvidiaFastModel: DefaultNvidiaFastModel,
	}
}

func buildProviderConfig(t *testing.T, model string) *pconfig.ProviderConfig {
	t.Helper()

	raw := []byte(`
simple:
  model: "` + model + `"
  temperature: 0.3
  n: 1
  max_tokens: 16
primary_agent:
  model: "` + model + `"
  temperature: 0.7
  n: 1
  max_tokens: 32
`)

	cfg, err := BuildProviderConfig(raw)
	if err != nil {
		t.Fatalf("BuildProviderConfig() error = %v", err)
	}

	return cfg
}

func TestNewResolvesLegacyAliasAndUsesLiveModel(t *testing.T) {
	srvState := newTestNvidiaServer(
		[]string{
			LegacyNvidiaAgentModel,
			"nvidia/nemotron-3-super-120b-a12b",
			"nvidia/llama-3.1-nemotron-nano-8b-v1",
		},
		map[string]int{
			LegacyNvidiaAgentModel: http.StatusNotFound,
		},
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	providerConfig := buildProviderConfig(t, LegacyNvidiaAgentModel)
	prov, err := New(testConfig(t, server.URL), ProviderName, providerConfig)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if got := prov.Model(pconfig.OptionsTypePrimaryAgent); got != "nvidia/nemotron-3-super-120b-a12b" {
		t.Fatalf("resolved primary model = %q, want %q", got, "nvidia/nemotron-3-super-120b-a12b")
	}

	if _, err := prov.Call(context.Background(), pconfig.OptionsTypeSimple, "ping"); err != nil {
		t.Fatalf("Call() error = %v", err)
	}

	recorded := srvState.recordedModels()
	if len(recorded) < 2 {
		t.Fatalf("expected probe + call models, got %v", recorded)
	}
	if !containsModel(recorded, "nvidia/llama-3.1-nemotron-nano-8b-v1") {
		t.Fatalf("utility route models = %v, want fast utility candidate", recorded)
	}
}

func TestNewFallsBackWhenFirstModelFailsProbe(t *testing.T) {
	firstChoice := DefaultPlannerModel
	secondChoice := "meta/llama-3.3-70b-instruct"
	srvState := newTestNvidiaServer(
		[]string{
			firstChoice,
			secondChoice,
		},
		map[string]int{
			firstChoice: http.StatusNotFound,
		},
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	cfg := testConfig(t, server.URL)
	cfg.NvidiaModel = firstChoice

	prov, err := New(cfg, ProviderName, buildProviderConfig(t, firstChoice))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if got := prov.Model(pconfig.OptionsTypePrimaryAgent); got != secondChoice {
		t.Fatalf("resolved primary model = %q, want %q", got, secondChoice)
	}
}

func TestNewRejectsWhenNoUsableChatModelExists(t *testing.T) {
	srvState := newTestNvidiaServer(
		[]string{
			"nvidia/nemotron-3-super-120b-a12b",
			"nvidia/llama-3.1-nemotron-nano-8b-v1",
		},
		map[string]int{
			"nvidia/nemotron-3-super-120b-a12b":    http.StatusNotFound,
			"nvidia/llama-3.1-nemotron-nano-8b-v1": http.StatusNotFound,
		},
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	_, err := New(testConfig(t, server.URL), ProviderName, buildProviderConfig(t, LegacyNvidiaAgentModel))
	if err == nil {
		t.Fatal("New() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "no usable NVIDIA chat model is available") {
		t.Fatalf("New() error = %v, want no usable model message", err)
	}
}

func TestResolvedModelIsUsedForAllAgentTypes(t *testing.T) {
	reasoningModel := "meta/llama-3.3-70b-instruct"
	srvState := newTestNvidiaServer(
		[]string{
			DefaultNvidiaFastModel,
			reasoningModel,
		},
		nil,
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	providerConfig, err := DefaultProviderConfig()
	if err != nil {
		t.Fatalf("DefaultProviderConfig() error = %v", err)
	}

	prov, err := New(testConfig(t, server.URL), ProviderName, providerConfig)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	reasoningAgents := []pconfig.ProviderOptionsType{
		pconfig.OptionsTypePrimaryAgent,
		pconfig.OptionsTypeAssistant,
		pconfig.OptionsTypeGenerator,
		pconfig.OptionsTypeRefiner,
		pconfig.OptionsTypeAdviser,
		pconfig.OptionsTypeCoder,
		pconfig.OptionsTypeInstaller,
		pconfig.OptionsTypePentester,
	}
	for _, agentType := range reasoningAgents {
		if got := prov.Model(agentType); got != reasoningModel {
			t.Fatalf("reasoning agent %s model = %q, want %q", agentType, got, reasoningModel)
		}
	}

	utilityAgents := []pconfig.ProviderOptionsType{
		pconfig.OptionsTypeSimple,
		pconfig.OptionsTypeSimpleJSON,
		pconfig.OptionsTypeReflector,
		pconfig.OptionsTypeSearcher,
		pconfig.OptionsTypeEnricher,
	}
	for _, agentType := range utilityAgents {
		if got := prov.Model(agentType); got != DefaultNvidiaFastModel {
			t.Fatalf("utility agent %s model = %q, want %q", agentType, got, DefaultNvidiaFastModel)
		}
	}
}

func TestGetModelsIncludesAllChatCapableAvailableModels(t *testing.T) {
	srvState := newTestNvidiaServer(
		[]string{
			"baai/bge-m3",
			"nvidia/llama-3.3-nemotron-super-49b-v1.5",
			"nvidia/nemotron-3-super-120b-a12b",
			"meta/llama-3.1-70b-instruct",
			"nvidia/embed-qa-4",
		},
		nil,
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	prov, err := New(testConfig(t, server.URL), ProviderName, buildProviderConfig(t, LegacyNvidiaAgentModel))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	models := prov.GetModels()
	gotNames := make([]string, 0, len(models))
	for _, model := range models {
		gotNames = append(gotNames, model.Name)
	}

	wantNames := []string{
		"nvidia/llama-3.3-nemotron-super-49b-v1.5",
		"nvidia/nemotron-3-super-120b-a12b",
		"meta/llama-3.1-70b-instruct",
	}

	if len(gotNames) != len(wantNames) {
		t.Fatalf("GetModels() len = %d, want %d (%v)", len(gotNames), len(wantNames), gotNames)
	}

	for i, want := range wantNames {
		if gotNames[i] != want {
			t.Fatalf("GetModels()[%d] = %q, want %q (all=%v)", i, gotNames[i], want, gotNames)
		}
	}
}

func TestGetModelsExposeExplicitWebCapabilityFlags(t *testing.T) {
	srvState := newTestNvidiaServer(
		[]string{
			DefaultPlannerModel,
			DefaultNvidiaFastModel,
		},
		nil,
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	prov, err := New(testConfig(t, server.URL), ProviderName, buildProviderConfig(t, DefaultNvidiaAgentModel))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	models := prov.GetModels()
	if len(models) == 0 {
		t.Fatal("GetModels() returned no models")
	}

	for _, model := range models {
		if model.NativeWebSearch == nil || *model.NativeWebSearch {
			t.Fatalf("model %s native web search flag = %v, want explicit false", model.Name, model.NativeWebSearch)
		}
		if model.NativeWebFetch == nil || *model.NativeWebFetch {
			t.Fatalf("model %s native web fetch flag = %v, want explicit false", model.Name, model.NativeWebFetch)
		}
	}
}

func TestDefaultModelIsPinnedWhenAvailable(t *testing.T) {
	srvState := newTestNvidiaServer(
		[]string{
			DefaultNvidiaAgentModel,
			"meta/llama-3.1-70b-instruct",
		},
		nil,
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	prov, err := New(testConfig(t, server.URL), ProviderName, buildProviderConfig(t, DefaultNvidiaAgentModel))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if got := prov.Model(pconfig.OptionsTypePrimaryAgent); got != DefaultNvidiaAgentModel {
		t.Fatalf("resolved primary model = %q, want %q", got, DefaultNvidiaAgentModel)
	}
}

func TestUtilityRoutingFallsBackToNextHealthyCandidate(t *testing.T) {
	srvState := newTestNvidiaServer(
		[]string{
			DefaultNvidiaFastModel,
			"meta/llama-3.1-70b-instruct",
			DefaultPlannerModel,
		},
		map[string]int{
			DefaultNvidiaFastModel: http.StatusGatewayTimeout,
		},
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	providerConfig, err := DefaultProviderConfig()
	if err != nil {
		t.Fatalf("DefaultProviderConfig() error = %v", err)
	}

	prov, err := New(testConfig(t, server.URL), ProviderName, providerConfig)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if _, err := prov.Call(context.Background(), pconfig.OptionsTypeSimple, "ping"); err != nil {
		t.Fatalf("Call() error = %v", err)
	}

	recorded := srvState.recordedModels()
	if !containsModel(recorded, DefaultNvidiaFastModel) {
		t.Fatalf("recorded models = %v, want initial fast candidate attempt", recorded)
	}
	if len(recorded) < 2 {
		t.Fatalf("recorded models = %v, want at least one fallback attempt", recorded)
	}
}

func TestExecutorRoutingIgnoresUncuratedCatalogFallbacks(t *testing.T) {
	srvState := newTestNvidiaServer(
		[]string{
			DefaultPlannerModel,
			DefaultFallbackModel,
			"abacusai/dracarys-llama-3.1-70b-instruct",
			"meta/codellama-70b",
			"writer/palmyra-med-70b",
		},
		map[string]int{
			DefaultPlannerModel: http.StatusGatewayTimeout,
		},
	)
	server := httptest.NewServer(http.HandlerFunc(srvState.handler))
	defer server.Close()

	providerConfig, err := DefaultProviderConfig()
	if err != nil {
		t.Fatalf("DefaultProviderConfig() error = %v", err)
	}

	prov, err := New(testConfig(t, server.URL), ProviderName, providerConfig)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if _, err := prov.Call(context.Background(), pconfig.OptionsTypePrimaryAgent, "ping"); err != nil {
		t.Fatalf("Call() error = %v", err)
	}

	recorded := srvState.recordedModels()
	if !containsModel(recorded, DefaultPlannerModel) {
		t.Fatalf("recorded models = %v, want initial executor model", recorded)
	}
	if !containsModel(recorded, DefaultFallbackModel) {
		t.Fatalf("recorded models = %v, want curated executor fallback", recorded)
	}

	disallowed := []string{
		"abacusai/dracarys-llama-3.1-70b-instruct",
		"meta/codellama-70b",
		"writer/palmyra-med-70b",
	}
	for _, model := range disallowed {
		if containsModel(recorded, model) {
			t.Fatalf("recorded models = %v, unexpected uncurated fallback %q", recorded, model)
		}
	}
}

func TestDefaultProviderConfigUsesStartupSafePlannerSettings(t *testing.T) {
	cfg, err := DefaultProviderConfig()
	if err != nil {
		t.Fatalf("DefaultProviderConfig() error = %v", err)
	}

	if cfg.Generator == nil {
		t.Fatal("Generator config is nil")
	}
	if cfg.Generator.MaxTokens != 8192 {
		t.Fatalf("Generator.MaxTokens = %d, want %d", cfg.Generator.MaxTokens, 8192)
	}

	if cfg.Refiner == nil {
		t.Fatal("Refiner config is nil")
	}
	if cfg.Refiner.MaxTokens != 8192 {
		t.Fatalf("Refiner.MaxTokens = %d, want %d", cfg.Refiner.MaxTokens, 8192)
	}

}

func nestedBool(raw map[string]any, parent, child string) (bool, bool) {
	parentMap, ok := raw[parent].(map[string]any)
	if !ok {
		return false, false
	}

	value, ok := parentMap[child].(bool)
	if !ok {
		return false, false
	}

	return value, true
}

func containsModel(models []string, want string) bool {
	for _, model := range models {
		if model == want {
			return true
		}
	}
	return false
}
