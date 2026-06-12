package providers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"pentagi/pkg/config"
	"pentagi/pkg/providers/nvidia"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
)

func nvidiaTestServer(models []string, failingModels map[string]int) *httptest.Server {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			items := make([]map[string]string, 0, len(models))
			for _, model := range models {
				items = append(items, map[string]string{"id": model})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": items})
		case "/v1/chat/completions":
			var payload struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if status := failingModels[payload.Model]; status != 0 {
				http.Error(w, "model unavailable", status)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "chatcmpl-test",
				"object": "chat.completion",
				"model":  payload.Model,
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
			})
		default:
			http.NotFound(w, r)
		}
	})

	return httptest.NewServer(handler)
}

func TestPersistedNvidiaStateRoundTrip(t *testing.T) {
	tempDir := t.TempDir()

	want := persistedNvidiaState{
		APIKeys:        []string{"key-1=nvapi-1", "key-2=nvapi-2"},
		BaseURL:        "https://integrate.api.nvidia.com/v1",
		Configured:     true,
		FastModel:      "nvidia/nemotron-3-nano",
		ReasoningModel: "qwen/qwen3-next-80b-a3b-instruct",
		ResolvedModel:  "nvidia/nemotron-3-super-120b-a12b",
	}
	if err := persistNvidiaState(tempDir, want); err != nil {
		t.Fatalf("persistNvidiaState() error = %v", err)
	}

	got, err := loadPersistedNvidiaState(tempDir)
	if err != nil {
		t.Fatalf("loadPersistedNvidiaState() error = %v", err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip state = %#v, want %#v", got, want)
	}

	if _, err := filepath.Abs(filepath.Join(tempDir, nvidiaStateFileName)); err != nil {
		t.Fatalf("state path should be valid: %v", err)
	}
}

func TestLoadPersistedNvidiaStateMissingFile(t *testing.T) {
	got, err := loadPersistedNvidiaState(t.TempDir())
	if err != nil {
		t.Fatalf("loadPersistedNvidiaState() error = %v", err)
	}

	if !reflect.DeepEqual(got, persistedNvidiaState{}) {
		t.Fatalf("missing state = %#v, want empty state", got)
	}
}

func TestEnsureNvidiaProviderIgnoresPersistedResolvedModelForDefaultProvider(t *testing.T) {
	t.Helper()

	srvState := nvidiaTestServer(
		[]string{
			nvidia.DefaultNvidiaAgentModel,
			"nvidia/llama-3.3-nemotron-super-49b-v1.5",
		},
		nil,
	)
	defer srvState.Close()

	tempDir := t.TempDir()
	if err := persistNvidiaState(tempDir, persistedNvidiaState{
		APIKeys:        []string{"key-1=test-nvidia-key"},
		BaseURL:        srvState.URL + "/v1",
		Configured:     true,
		FastModel:      nvidia.DefaultNvidiaFastModel,
		ReasoningModel: "nvidia/llama-3.3-nemotron-super-49b-v1.5",
		ResolvedModel:  "nvidia/llama-3.3-nemotron-super-49b-v1.5",
	}); err != nil {
		t.Fatalf("persistNvidiaState() error = %v", err)
	}

	defaultConfig, err := nvidia.DefaultProviderConfig()
	if err != nil {
		t.Fatalf("DefaultProviderConfig() error = %v", err)
	}

	pc := &providerController{
		cfg: &config.Config{
			DataDir:       tempDir,
			NvidiaAPIKey:  "test-nvidia-key",
			NvidiaBaseURL: srvState.URL + "/v1",
		},
		defaultConfigs: provider.ProvidersConfig{
			provider.ProviderNVIDIA: defaultConfig,
		},
		Providers: make(provider.Providers),
	}

	prv, err := pc.ensureNvidiaProvider(provider.DefaultProviderNameNVIDIA)
	if err != nil {
		t.Fatalf("ensureNvidiaProvider() error = %v", err)
	}

	if got := prv.Model(pconfig.OptionsTypePrimaryAgent); got != nvidia.DefaultNvidiaAgentModel {
		t.Fatalf("resolved primary model = %q, want %q", got, nvidia.DefaultNvidiaAgentModel)
	}
}

func TestApplyPersistedNvidiaStateLoadsSavedCredentialsAndSettings(t *testing.T) {
	cfg := &config.Config{
		DataDir: t.TempDir(),
	}

	applyPersistedNvidiaState(cfg, persistedNvidiaState{
		APIKeys:        []string{"primary=nvapi-primary", "secondary=nvapi-secondary"},
		BaseURL:        "https://integrate.api.nvidia.com/v1",
		Configured:     true,
		FastModel:      "nvidia/nemotron-3-nano",
		ReasoningModel: "qwen/qwen3-next-80b-a3b-instruct",
	})

	if got := cfg.NvidiaAPIKeys; got != "primary=nvapi-primary\nsecondary=nvapi-secondary" {
		t.Fatalf("NvidiaAPIKeys = %q, want persisted keys", got)
	}
	if got := cfg.NvidiaBaseURL; got != "https://integrate.api.nvidia.com/v1" {
		t.Fatalf("NvidiaBaseURL = %q", got)
	}
	if got := cfg.NvidiaFastModel; got != "nvidia/nemotron-3-nano" {
		t.Fatalf("NvidiaFastModel = %q", got)
	}
	if got := cfg.NvidiaModel; got != "qwen/qwen3-next-80b-a3b-instruct" {
		t.Fatalf("NvidiaModel = %q", got)
	}
}

func TestEnsureNvidiaProviderUsesRequestedModelProviderName(t *testing.T) {
	srvState := nvidiaTestServer(
		[]string{
			nvidia.DefaultNvidiaAgentModel,
			"meta/llama-3.1-70b-instruct",
		},
		nil,
	)
	defer srvState.Close()

	defaultConfig, err := nvidia.DefaultProviderConfig()
	if err != nil {
		t.Fatalf("DefaultProviderConfig() error = %v", err)
	}

	pc := &providerController{
		cfg: &config.Config{
			DataDir:       t.TempDir(),
			NvidiaAPIKey:  "test-nvidia-key",
			NvidiaBaseURL: srvState.URL + "/v1",
		},
		defaultConfigs: provider.ProvidersConfig{
			provider.ProviderNVIDIA: defaultConfig,
		},
		Providers: make(provider.Providers),
	}

	requestedName := provider.ProviderName("nvidia_nim::meta/llama-3.1-70b-instruct")
	prv, err := pc.ensureNvidiaProvider(requestedName)
	if err != nil {
		t.Fatalf("ensureNvidiaProvider() error = %v", err)
	}

	if got := prv.Name(); got != requestedName {
		t.Fatalf("provider name = %q, want %q", got, requestedName)
	}
	if got := prv.Model(pconfig.OptionsTypePrimaryAgent); got != "meta/llama-3.1-70b-instruct" {
		t.Fatalf("resolved primary model = %q, want %q", got, "meta/llama-3.1-70b-instruct")
	}
}
