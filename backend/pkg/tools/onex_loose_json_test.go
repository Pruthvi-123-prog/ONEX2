package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestEvidenceRecordToolAcceptsStringifiedEvidence(t *testing.T) {
	tool := NewEvidenceRecordTool(9, t.TempDir())

	args := json.RawMessage(`{
		"operation": "record",
		"evidence": "{\"id\":\"e-1\",\"target\":\"https://example.test\",\"endpoint\":\"/login\",\"method\":\"POST\",\"request_summary\":\"test\",\"tool_used\":\"http_extract\",\"confidence_contribution\":\"25\"}"
	}`)

	result, err := tool.Handle(context.Background(), EvidenceRecordToolName, args)
	if err != nil {
		t.Fatalf("record with stringified evidence failed: %v", err)
	}

	if !strings.Contains(result, `"confidence_contribution": 25`) {
		t.Fatalf("expected numeric confidence contribution, got %s", result)
	}
}

func TestReportGateToolAcceptsStringBooleanFlags(t *testing.T) {
	tool := NewReportGateTool(10, t.TempDir())

	args := json.RawMessage(`{
		"mode": "full_report",
		"include_evidence": "true",
		"include_commands": "true",
		"output_format": "markdown"
	}`)

	result, err := tool.Handle(context.Background(), ReportGateToolName, args)
	if err != nil {
		t.Fatalf("report gate with string booleans failed: %v", err)
	}

	if !strings.Contains(result, "ONEX MYTHOS WEB PENTEST REPORT") {
		t.Fatalf("expected report output, got %s", result)
	}
}
