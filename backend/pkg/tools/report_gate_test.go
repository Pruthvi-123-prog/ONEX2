package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestReportGateDowngradesSearchOnlyConfirmedFinding(t *testing.T) {
	dir := t.TempDir()
	evidenceTool := NewEvidenceRecordTool(1, dir)
	findingTool := NewFindingSubmitTool(1, dir)
	reportTool := NewReportGateTool(1, dir)

	evidenceArgs := json.RawMessage(`{
		"operation": "record",
		"evidence": {
			"id": "e-search",
			"target": "https://example.test",
			"endpoint": "/",
			"method": "GET",
			"request_summary": "search results mention SQL injection",
			"tool_used": "duckduckgo",
			"confidence_contribution": 20
		}
	}`)
	if _, err := evidenceTool.Handle(context.Background(), EvidenceRecordToolName, evidenceArgs); err != nil {
		t.Fatalf("failed to seed evidence: %v", err)
	}

	findingArgs := json.RawMessage(`{
		"title": "Potential SQL Injection",
		"severity": "high",
		"class": "sqli",
		"endpoint": "/auth",
		"method": "POST",
		"parameter": "username",
		"payload": "OR 1=1 --",
		"evidence_ids": ["e-search"],
		"confidence": 90,
		"type": "confirmed",
		"impact": "database access",
		"reproduction": "curl -X POST https://example.test/auth -d 'username=OR 1=1 --'",
		"remediation": "sanitize input"
	}`)
	if _, err := findingTool.Handle(context.Background(), FindingSubmitToolName, findingArgs); err != nil {
		t.Fatalf("failed to submit finding: %v", err)
	}

	report, err := reportTool.Handle(context.Background(), ReportGateToolName, json.RawMessage(`{
		"mode": "full_report",
		"output_format": "markdown"
	}`))
	if err != nil {
		t.Fatalf("report_gate failed: %v", err)
	}

	if !strings.Contains(report, "LIKELY VULNERABILITIES:\n- none") && !strings.Contains(report, "INFORMATIONAL FINDINGS:\n- [high] Potential SQL Injection") {
		t.Fatalf("expected downgraded non-confirmed output, got %s", report)
	}
	if strings.Contains(report, "CONFIRMED VULNERABILITIES:\n- [high] Potential SQL Injection") {
		t.Fatalf("search-only finding should not remain confirmed: %s", report)
	}
}

func TestReportGateIncludesTestedNoEvidenceAndBlockedSections(t *testing.T) {
	dir := t.TempDir()
	attackSurfaceTool := NewHypothesisBoardTool(1, dir)
	evidenceTool := NewEvidenceRecordTool(1, dir)
	reportTool := NewReportGateTool(1, dir)

	for _, args := range []json.RawMessage{
		json.RawMessage(`{
			"operation": "add",
			"hypothesis": {
				"id": "h-elim",
				"vulnerability_class": "xss",
				"endpoint": "/search",
				"method": "GET",
				"payload_family": "reflected",
				"why_likely": "search input",
				"expected_signal": "payload reflected",
				"confidence": 20,
				"status": "eliminated"
			}
		}`),
		json.RawMessage(`{
			"operation": "add",
			"hypothesis": {
				"id": "h-next",
				"vulnerability_class": "idor",
				"endpoint": "/api/user/1",
				"method": "GET",
				"payload_family": "object-id",
				"why_likely": "predictable ids",
				"expected_signal": "cross-user data",
				"confidence": 55,
				"status": "testing",
				"next_action": "verify cross-account object access with alternate identifiers"
			}
		}`),
	} {
		if _, err := attackSurfaceTool.Handle(context.Background(), HypothesisBoardToolName, args); err != nil {
			t.Fatalf("failed to seed hypothesis: %v", err)
		}
	}

	blockedEvidence := json.RawMessage(`{
		"operation": "record",
		"evidence": {
			"id": "e-blocked",
			"target": "https://example.test",
			"endpoint": "/admin",
			"method": "GET",
			"request_summary": "nuclei template path missing",
			"tool_used": "nuclei",
			"confidence_contribution": 0,
			"notes": "blocked by environment limitation: missing templates"
		}
	}`)
	if _, err := evidenceTool.Handle(context.Background(), EvidenceRecordToolName, blockedEvidence); err != nil {
		t.Fatalf("failed to seed blocked evidence: %v", err)
	}

	report, err := reportTool.Handle(context.Background(), ReportGateToolName, json.RawMessage(`{
		"mode": "partial_report",
		"output_format": "markdown"
	}`))
	if err != nil {
		t.Fatalf("report_gate failed: %v", err)
	}

	if !strings.Contains(report, "TESTED NO EVIDENCE:\n- xss | GET /search | confidence=20") {
		t.Fatalf("expected tested-no-evidence section, got %s", report)
	}
	if !strings.Contains(report, "BLOCKED / SKIPPED:\n- nuclei | blocked by environment limitation: missing templates") {
		t.Fatalf("expected blocked/skipped section, got %s", report)
	}
	if !strings.Contains(report, "NEXT ATTACK PATHS:\n- idor | GET /api/user/1 | confidence=55") {
		t.Fatalf("expected next attack path summary, got %s", report)
	}
}

func TestReportGateMarksOpenHypothesesAsPartial(t *testing.T) {
	dir := t.TempDir()
	hypothesisTool := NewHypothesisBoardTool(1, dir)
	reportTool := NewReportGateTool(1, dir)

	if _, err := hypothesisTool.Handle(context.Background(), HypothesisBoardToolName, json.RawMessage(`{
		"operation": "add",
		"hypothesis": {
			"id": "h-open",
			"vulnerability_class": "idor",
			"endpoint": "/api/users/1",
			"method": "GET",
			"payload_family": "object-id",
			"why_likely": "predictable identifiers",
			"expected_signal": "cross-user data",
			"confidence": 60,
			"status": "testing"
		}
	}`)); err != nil {
		t.Fatalf("failed to seed hypothesis: %v", err)
	}

	report, err := reportTool.Handle(context.Background(), ReportGateToolName, json.RawMessage(`{
		"mode": "partial_report",
		"output_format": "markdown"
	}`))
	if err != nil {
		t.Fatalf("report_gate failed: %v", err)
	}

	if !strings.Contains(report, "SCAN STATUS: partial") {
		t.Fatalf("expected partial scan status for unresolved hypothesis, got %s", report)
	}
}
