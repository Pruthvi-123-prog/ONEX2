package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFindingSubmitDowngradesConfirmedWithoutProof(t *testing.T) {
	dir := t.TempDir()
	evidenceTool := NewEvidenceRecordTool(1, dir)
	findingTool := NewFindingSubmitTool(1, dir)

	recordArgs := json.RawMessage(`{
		"operation": "record",
		"evidence": {
			"id": "e-1",
			"target": "https://example.test",
			"endpoint": "/login",
			"method": "POST",
			"request_summary": "sent payload but observed no conclusive response change",
			"tool_used": "http_extract",
			"confidence_contribution": 40
		}
	}`)
	if _, err := evidenceTool.Handle(context.Background(), EvidenceRecordToolName, recordArgs); err != nil {
		t.Fatalf("failed to seed evidence: %v", err)
	}

	findingArgs := json.RawMessage(`{
		"title": "SQL Injection",
		"severity": "high",
		"class": "sqli",
		"endpoint": "/login",
		"method": "POST",
		"parameter": "username",
		"payload": "OR 1=1 --",
		"evidence_ids": ["e-1"],
		"confidence": 50,
		"type": "confirmed",
		"impact": "account takeover",
		"reproduction": "",
		"remediation": "sanitize input"
	}`)

	result, err := findingTool.Handle(context.Background(), FindingSubmitToolName, findingArgs)
	if err != nil {
		t.Fatalf("finding_submit failed: %v", err)
	}

	if !strings.Contains(result, `"type": "probable"`) {
		t.Fatalf("expected downgrade to probable, got %s", result)
	}
	if !strings.Contains(result, `"validation_status": "downgraded"`) {
		t.Fatalf("expected downgraded validation status, got %s", result)
	}
}

func TestFindingSubmitMergesDuplicateFinding(t *testing.T) {
	dir := t.TempDir()
	evidenceTool := NewEvidenceRecordTool(1, dir)
	findingTool := NewFindingSubmitTool(1, dir)

	for _, args := range []json.RawMessage{
		json.RawMessage(`{
			"operation": "record",
			"evidence": {
				"id": "e-1",
				"target": "https://example.test",
				"endpoint": "/auth",
				"method": "POST",
				"request_summary": "payload reflected with SQL error",
				"tool_used": "dast_probe",
				"response_status": 500,
				"extracted_proof": "SQL syntax error near OR 1=1",
				"confidence_contribution": 90
			}
		}`),
		json.RawMessage(`{
			"operation": "record",
			"evidence": {
				"id": "e-2",
				"target": "https://example.test",
				"endpoint": "/auth",
				"method": "POST",
				"request_summary": "second validation request",
				"tool_used": "dast_probe",
				"response_status": 500,
				"extracted_proof": "stack trace returned",
				"confidence_contribution": 85
			}
		}`),
	} {
		if _, err := evidenceTool.Handle(context.Background(), EvidenceRecordToolName, args); err != nil {
			t.Fatalf("failed to seed evidence: %v", err)
		}
	}

	for _, args := range []json.RawMessage{
		json.RawMessage(`{
			"title": "SQL Injection",
			"severity": "high",
			"class": "sqli",
			"endpoint": "/auth",
			"method": "POST",
			"parameter": "username",
			"payload": "OR 1=1 --",
			"evidence_ids": ["e-1"],
			"confidence": 90,
			"type": "confirmed",
			"impact": "database access",
			"reproduction": "curl -X POST https://example.test/auth -d 'username=OR 1=1 --'",
			"remediation": "sanitize input"
		}`),
		json.RawMessage(`{
			"title": "SQL Injection",
			"severity": "high",
			"class": "sqli",
			"endpoint": "/auth",
			"method": "POST",
			"parameter": "username",
			"payload": "OR 1=1 --",
			"evidence_ids": ["e-2"],
			"confidence": 95,
			"type": "confirmed",
			"impact": "database access",
			"reproduction": "curl -X POST https://example.test/auth -d 'username=OR 1=1 --'",
			"remediation": "sanitize input"
		}`),
	} {
		if _, err := findingTool.Handle(context.Background(), FindingSubmitToolName, args); err != nil {
			t.Fatalf("finding_submit failed: %v", err)
		}
	}

	data, err := findingTool.Handle(context.Background(), FindingSubmitToolName, json.RawMessage(`{
		"title": "SQL Injection",
		"severity": "high",
		"class": "sqli",
		"endpoint": "/auth",
		"method": "POST",
		"parameter": "username",
		"payload": "OR 1=1 --",
		"evidence_ids": ["e-2"],
		"confidence": 95,
		"type": "confirmed",
		"impact": "database access",
		"reproduction": "curl -X POST https://example.test/auth -d 'username=OR 1=1 --'",
		"remediation": "sanitize input"
	}`))
	if err != nil {
		t.Fatalf("final finding_submit failed: %v", err)
	}

	var findings []Finding
	if err := json.Unmarshal([]byte(data), &findings); err != nil {
		t.Fatalf("failed to parse findings: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("expected one merged finding, got %d (%s)", len(findings), data)
	}
	if len(findings[0].EvidenceIDs) != 2 {
		t.Fatalf("expected merged evidence ids, got %+v", findings[0].EvidenceIDs)
	}
}

func TestFindingSubmitDowngradesProbableFromBlockedEvidenceOnly(t *testing.T) {
	dir := t.TempDir()
	evidenceTool := NewEvidenceRecordTool(1, dir)
	findingTool := NewFindingSubmitTool(1, dir)

	recordArgs := json.RawMessage(`{
		"operation": "record",
		"evidence": {
			"id": "e-blocked",
			"target": "https://example.test",
			"endpoint": "/login",
			"method": "POST",
			"request_summary": "hydra syntax invalid",
			"tool_used": "terminal",
			"confidence_contribution": 10,
			"notes": "blocked by environment limitation: invalid service module"
		}
	}`)
	if _, err := evidenceTool.Handle(context.Background(), EvidenceRecordToolName, recordArgs); err != nil {
		t.Fatalf("failed to seed evidence: %v", err)
	}

	findingArgs := json.RawMessage(`{
		"title": "Weak Login",
		"severity": "medium",
		"class": "auth",
		"endpoint": "/login",
		"method": "POST",
		"parameter": "password",
		"payload": "credential stuffing",
		"evidence_ids": ["e-blocked"],
		"confidence": 60,
		"type": "probable",
		"impact": "account compromise",
		"reproduction": "",
		"remediation": "rate limit logins"
	}`)

	result, err := findingTool.Handle(context.Background(), FindingSubmitToolName, findingArgs)
	if err != nil {
		t.Fatalf("finding_submit failed: %v", err)
	}

	if !strings.Contains(result, `"type": "informational"`) {
		t.Fatalf("expected downgrade to informational for blocked-only evidence, got %s", result)
	}
}
