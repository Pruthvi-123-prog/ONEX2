package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPExtractTool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Powered-By", "PHP/8.2")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html><head><title>Demo</title><meta name="generator" content="WordPress 6.5"></head><body><form action="/login" method="post"><input name="username"><input type="hidden" name="redirect_to" value="/admin"></form><a href="/wp-json/wp/v2/users">api</a></body></html>`))
	}))
	defer server.Close()

	tool := NewHTTPExtractTool(0)
	args, _ := json.Marshal(HTTPExtractAction{
		URL:      server.URL,
		Patterns: []string{`wp-json/[^\s"']+`},
	})

	result, err := tool.Handle(context.Background(), HTTPExtractToolName, args)
	if err != nil {
		t.Fatalf("http_extract failed: %v", err)
	}

	if !strings.Contains(result, `"Title": "Demo"`) && !strings.Contains(result, `"title": "Demo"`) {
		t.Fatalf("expected title in result, got %s", result)
	}
	if !strings.Contains(strings.ToLower(result), "wordpress") {
		t.Fatalf("expected wordpress detection, got %s", result)
	}
}
