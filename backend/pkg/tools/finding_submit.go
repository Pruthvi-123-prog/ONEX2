package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type findingSubmitTool struct {
	store *onexStateStore
}

func NewFindingSubmitTool(flowID int64, dataDir string) Tool {
	return &findingSubmitTool{store: newONEXStateStore(flowID, dataDir)}
}

func (t *findingSubmitTool) IsAvailable() bool {
	return t.store != nil
}

func (t *findingSubmitTool) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != FindingSubmitToolName {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	var action FindingSubmitAction
	if err := decodeLooseJSONObject(args, &action); err != nil {
		return "", fmt.Errorf("failed to unmarshal finding action: %w", err)
	}

	var findings []Finding
	if err := t.store.load("findings.json", &findings); err != nil {
		return "", err
	}

	var evidenceList []Evidence
	if err := t.store.load("evidence.json", &evidenceList); err != nil {
		return "", err
	}

	finding := validateFindingSubmission(action, evidenceList)
	finding.SubmittedAt = time.Now().UTC().Format(time.RFC3339)

	signature := findingSignature(finding)
	merged := false
	for index := range findings {
		if findingSignature(findings[index]) != signature {
			continue
		}
		finding.ID = findings[index].ID
		finding.SubmittedAt = findings[index].SubmittedAt
		findings[index] = mergeFinding(findings[index], finding)
		merged = true
		break
	}
	if !merged {
		finding.ID = fmt.Sprintf("finding-%d", len(findings)+1)
		findings = append(findings, finding)
	}

	if err := t.store.save("findings.json", findings); err != nil {
		return "", err
	}

	data, err := json.MarshalIndent(findings, "", "  ")
	if err != nil {
		return "", err
	}

	_ = ctx
	return string(data), nil
}
