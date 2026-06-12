package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type evidenceRecordTool struct {
	store *onexStateStore
}

func NewEvidenceRecordTool(flowID int64, dataDir string) Tool {
	return &evidenceRecordTool{store: newONEXStateStore(flowID, dataDir)}
}

func (t *evidenceRecordTool) IsAvailable() bool {
	return t.store != nil
}

func (t *evidenceRecordTool) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != EvidenceRecordToolName {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	var action EvidenceRecordAction
	if err := decodeLooseJSONObject(args, &action); err != nil {
		return "", fmt.Errorf("failed to unmarshal evidence action: %w", err)
	}

	var evidenceList []Evidence
	if err := t.store.load("evidence.json", &evidenceList); err != nil {
		return "", err
	}

	switch action.Operation {
	case "record", "":
		if action.Evidence == nil {
			return "", fmt.Errorf("evidence is required for record")
		}
		if action.Evidence.Timestamp == "" {
			action.Evidence.Timestamp = time.Now().UTC().Format(time.RFC3339)
		}
		evidenceList = append(evidenceList, *action.Evidence)
	case "list":
	case "query":
		evidenceList = filterEvidence(evidenceList, action)
	case "update":
		if action.Evidence == nil || action.Evidence.ID == "" {
			return "", fmt.Errorf("evidence with id is required for update")
		}
		updated := false
		for index := range evidenceList {
			if evidenceList[index].ID == action.Evidence.ID {
				evidenceList[index] = *action.Evidence
				updated = true
				break
			}
		}
		if !updated {
			return "", fmt.Errorf("evidence not found")
		}
	default:
		return "", fmt.Errorf("unsupported operation: %s", action.Operation)
	}

	if action.Operation != "query" {
		if err := t.store.save("evidence.json", evidenceList); err != nil {
			return "", err
		}
	}

	data, err := json.MarshalIndent(evidenceList, "", "  ")
	if err != nil {
		return "", err
	}

	_ = ctx
	return string(data), nil
}

func filterEvidence(evidenceList []Evidence, action EvidenceRecordAction) []Evidence {
	filtered := make([]Evidence, 0, len(evidenceList))
	for _, item := range evidenceList {
		if action.EndpointFilter != "" && !strings.Contains(item.Endpoint, action.EndpointFilter) {
			continue
		}
		if action.ClassFilter != "" && !strings.Contains(strings.ToLower(item.Notes), strings.ToLower(action.ClassFilter)) {
			continue
		}
		if action.HypothesisIDFilter != "" && item.HypothesisID != action.HypothesisIDFilter {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}
