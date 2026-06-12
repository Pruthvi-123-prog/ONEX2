package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestHypothesisBoardTool(t *testing.T) {
	tool := NewHypothesisBoardTool(7, t.TempDir())

	addArgs, _ := json.Marshal(HypothesisBoardAction{
		Operation: "add",
		Hypothesis: &Hypothesis{
			ID:                 "h-1",
			VulnerabilityClass: "idor",
			Endpoint:           "/profile",
			Method:             "GET",
			PayloadFamily:      "sequential-id",
			WhyLikely:          "object identifiers exposed",
			ExpectedSignal:     "cross-user data access",
			Confidence:         70,
		},
	})
	if _, err := tool.Handle(context.Background(), HypothesisBoardToolName, addArgs); err != nil {
		t.Fatalf("add failed: %v", err)
	}

	promoteArgs, _ := json.Marshal(HypothesisBoardAction{Operation: "promote", HypothesisID: "h-1"})
	result, err := tool.Handle(context.Background(), HypothesisBoardToolName, promoteArgs)
	if err != nil {
		t.Fatalf("promote failed: %v", err)
	}
	if !strings.Contains(result, `"status": "testing"`) {
		t.Fatalf("expected testing status after promote, got %s", result)
	}
}

func TestHypothesisBoardToolAcceptsStringifiedHypothesisAndConfidence(t *testing.T) {
	tool := NewHypothesisBoardTool(7, t.TempDir())

	args := json.RawMessage(`{
		"operation": "add",
		"hypothesis": "{\"id\":\"h-2\",\"vulnerability_class\":\"sqli\",\"endpoint\":\"/login\",\"method\":\"POST\",\"payload_family\":\"boolean\",\"why_likely\":\"login form\",\"expected_signal\":\"error\",\"confidence\":\"50\",\"status\":\"new\"}"
	}`)

	result, err := tool.Handle(context.Background(), HypothesisBoardToolName, args)
	if err != nil {
		t.Fatalf("add with stringified hypothesis failed: %v", err)
	}

	if !strings.Contains(result, `"confidence": 50`) {
		t.Fatalf("expected numeric confidence after coercion, got %s", result)
	}
}
