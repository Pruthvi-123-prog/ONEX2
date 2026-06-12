package flowbrowser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pentagi/pkg/database"
)

type stubTaskReader struct {
	tasks []database.Task
	err   error
}

func (s stubTaskReader) GetFlowTasks(ctx context.Context, flowID int64) ([]database.Task, error) {
	if s.err != nil {
		return nil, s.err
	}

	return append([]database.Task(nil), s.tasks...), nil
}

func TestResolveInitialURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		want     string
		eligible bool
	}{
		{
			name:     "explicit https url",
			input:    "https://testasp.vulnweb.com/login.php",
			want:     "https://testasp.vulnweb.com/login.php",
			eligible: true,
		},
		{
			name: "normalized bare host prompt",
			input: "Conduct an authorized penetration test against testasp.vulnweb.com.\n" +
				"Normalized target: origin=http://testasp.vulnweb.com, host=testasp.vulnweb.com, path=/",
			want:     "http://testasp.vulnweb.com",
			eligible: true,
		},
		{
			name:     "non web request",
			input:    "enumerate ssh service banners on the host",
			want:     "",
			eligible: false,
		},
		{
			name:     "empty input",
			input:    "",
			want:     "",
			eligible: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, eligible := ResolveInitialURL(tt.input)
			if got != tt.want {
				t.Fatalf("ResolveInitialURL() = %q, want %q", got, tt.want)
			}
			if eligible != tt.eligible {
				t.Fatalf("ResolveInitialURL() eligible = %v, want %v", eligible, tt.eligible)
			}
		})
	}
}

func TestEnsureSessionBootstrapsEligibleFlowTarget(t *testing.T) {
	t.Parallel()

	var (
		lastMethod string
		lastPath   string
		lastBody   map[string]string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/session/42/state":
			_ = json.NewEncoder(w).Encode(Response{
				Success:      true,
				Connected:    false,
				Bootstrapped: false,
				URL:          "about:blank",
			})
		case "/session/42/init":
			if err := json.NewDecoder(r.Body).Decode(&lastBody); err != nil {
				t.Fatalf("failed to decode init body: %v", err)
			}
			_ = json.NewEncoder(w).Encode(Response{
				Success:      true,
				Connected:    true,
				Bootstrapped: true,
				URL:          "http://testasp.vulnweb.com",
				Title:        "Target",
			})
		default:
			t.Fatalf("unexpected request path %q", r.URL.Path)
		}
	}))
	defer server.Close()

	svc := NewService(stubTaskReader{
		tasks: []database.Task{
			{
				ID:     7,
				Status: database.TaskStatusRunning,
				Input:  "testasp.vulnweb.com",
			},
		},
	}, server.URL)

	state, err := svc.EnsureSession(context.Background(), 42, nil)
	if err != nil {
		t.Fatalf("EnsureSession() unexpected error: %v", err)
	}
	if !state.Success || !state.Connected || !state.Bootstrapped {
		t.Fatalf("EnsureSession() returned unexpected state: %+v", state)
	}
	if !state.Eligible {
		t.Fatalf("EnsureSession() should mark bare target as eligible")
	}
	if state.URL != "http://testasp.vulnweb.com" {
		t.Fatalf("EnsureSession() url = %q, want %q", state.URL, "http://testasp.vulnweb.com")
	}
	if lastMethod != http.MethodPost || lastPath != "/session/42/init" {
		t.Fatalf("EnsureSession() last request = %s %s, want POST /session/42/init", lastMethod, lastPath)
	}
	if got := lastBody["url"]; got != "http://testasp.vulnweb.com" {
		t.Fatalf("init body url = %q, want %q", got, "http://testasp.vulnweb.com")
	}
}
