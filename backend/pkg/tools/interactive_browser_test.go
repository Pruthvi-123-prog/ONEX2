package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

func TestInteractiveBrowserUsesFlowScopedSessions(t *testing.T) {
	t.Parallel()

	var (
		mu    sync.Mutex
		paths []string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, fmt.Sprintf("%s %s", r.Method, r.URL.Path))
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"connected":true,"bootstrapped":true,"url":"https://example.com","title":"Example"}`))
	}))
	defer server.Close()

	toolOne := NewInteractiveBrowserTool(101, nil, nil, t.TempDir(), server.URL, nil)
	toolTwo := NewInteractiveBrowserTool(202, nil, nil, t.TempDir(), server.URL, nil)

	var wg sync.WaitGroup
	for _, tc := range []struct {
		tool Tool
		url  string
	}{
		{tool: toolOne, url: "https://one.example"},
		{tool: toolTwo, url: "https://two.example"},
	} {
		wg.Add(1)
		go func(tc struct {
			tool Tool
			url  string
		}) {
			defer wg.Done()
			_, err := tc.tool.Handle(context.Background(), BrowserNavigateToolName, json.RawMessage(fmt.Sprintf(`{"url":%q}`, tc.url)))
			if err != nil {
				t.Errorf("Handle() unexpected error: %v", err)
			}
		}(tc)
	}

	wg.Wait()

	mu.Lock()
	defer mu.Unlock()

	if !slices.Contains(paths, "POST /session/101/navigate") {
		t.Fatalf("missing flow-scoped navigate path for flow 101: %v", paths)
	}
	if !slices.Contains(paths, "POST /session/202/navigate") {
		t.Fatalf("missing flow-scoped navigate path for flow 202: %v", paths)
	}
}
