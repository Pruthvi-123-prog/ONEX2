package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAttackSurfaceTool(t *testing.T) {
	dir := t.TempDir()
	tool := NewAttackSurfaceTool(1, dir)

	extract := HTTPExtractResult{
		URL:          "https://example.test",
		FinalURL:     "https://example.test",
		Technologies: []string{"WordPress", "PHP"},
		Forms: []ExtractedForm{{
			Action: "/login",
			Method: "POST",
			Inputs: []FormInput{{Name: "redirect_to", Type: "hidden"}, {Name: "user_id"}},
		}},
		Links: []string{"/wp-json/wp/v2/users", "/wp-admin/"},
	}
	rawExtract, _ := json.Marshal(extract)
	args, _ := json.Marshal(AttackSurfaceMapAction{
		TargetURL:      "https://example.test",
		ExtractResults: string(rawExtract),
	})

	result, err := tool.Handle(context.Background(), AttackSurfaceMapToolName, args)
	if err != nil {
		t.Fatalf("attack_surface_map failed: %v", err)
	}

	if !strings.Contains(strings.ToLower(result), "wordpress-rest-users") {
		t.Fatalf("expected wordpress hypothesis, got %s", result)
	}
	if !strings.Contains(result, "redirect_to") {
		t.Fatalf("expected vulnerable param, got %s", result)
	}
}

func TestAttackSurfaceToolAcceptsLooseStringInputs(t *testing.T) {
	dir := t.TempDir()
	tool := NewAttackSurfaceTool(1, dir)

	args := json.RawMessage(`{
		"target_url": "https://example.test",
		"crawl_results": "https://example.test/login\nhttps://example.test/api/users",
		"extract_results": "None"
	}`)

	result, err := tool.Handle(context.Background(), AttackSurfaceMapToolName, args)
	if err != nil {
		t.Fatalf("attack_surface_map failed on loose input: %v", err)
	}

	if !strings.Contains(result, "/api/users") {
		t.Fatalf("expected crawl-derived API route, got %s", result)
	}
	if !strings.Contains(result, "/login") {
		t.Fatalf("expected crawl-derived login/admin path, got %s", result)
	}
}

func TestAttackSurfaceToolRejectsOutOfScopeAndDocumentationHosts(t *testing.T) {
	dir := t.TempDir()
	tool := NewAttackSurfaceTool(1, dir)

	extract := HTTPExtractResult{
		URL:      "https://example.test",
		FinalURL: "https://example.test",
		Forms: []ExtractedForm{
			{Action: "https://evil.test/login", Method: "POST"},
			{Action: "/login", Method: "POST"},
		},
		Links: []string{
			"https://192.0.2.10/admin",
			"https://cdn.cloudflare.com/library.js",
			"https://example.test/api/users",
		},
	}
	rawExtract, _ := json.Marshal(extract)
	args, _ := json.Marshal(AttackSurfaceMapAction{
		TargetURL:      "https://example.test",
		ExtractResults: string(rawExtract),
	})

	result, err := tool.Handle(context.Background(), AttackSurfaceMapToolName, args)
	if err != nil {
		t.Fatalf("attack_surface_map failed: %v", err)
	}

	if strings.Contains(result, "evil.test/login") {
		t.Fatalf("out-of-scope form action should not persist, got %s", result)
	}
	if strings.Contains(result, "192.0.2.10") {
		t.Fatalf("documentation IP should not persist into attack surface, got %s", result)
	}
	if !strings.Contains(result, "cdn.cloudflare.com") {
		t.Fatalf("expected third-party host to be retained as third-party service, got %s", result)
	}
	if !strings.Contains(result, "https://example.test/api/users") {
		t.Fatalf("expected in-scope absolute link to remain, got %s", result)
	}
}
