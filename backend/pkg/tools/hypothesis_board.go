package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

type hypothesisBoardTool struct {
	store *onexStateStore
}

func NewHypothesisBoardTool(flowID int64, dataDir string) Tool {
	return &hypothesisBoardTool{store: newONEXStateStore(flowID, dataDir)}
}

func (t *hypothesisBoardTool) IsAvailable() bool {
	return t.store != nil
}

func (t *hypothesisBoardTool) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != HypothesisBoardToolName {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	var action HypothesisBoardAction
	if err := decodeLooseJSONObject(args, &action); err != nil {
		return "", fmt.Errorf("failed to unmarshal hypothesis action: %w", err)
	}

	var hypotheses []Hypothesis
	if err := t.store.load("hypotheses.json", &hypotheses); err != nil {
		return "", err
	}

	switch action.Operation {
	case "add":
		if action.Hypothesis == nil {
			return "", fmt.Errorf("hypothesis is required for add")
		}
		if action.Hypothesis.Status == "" {
			action.Hypothesis.Status = "hypothesis"
		}
		hypotheses = append(hypotheses, *action.Hypothesis)
	case "update", "promote", "confirm", "eliminate":
		index := slices.IndexFunc(hypotheses, func(h Hypothesis) bool {
			return h.ID == action.HypothesisID || (action.Hypothesis != nil && h.ID == action.Hypothesis.ID)
		})
		if index < 0 {
			return "", fmt.Errorf("hypothesis not found")
		}
		switch action.Operation {
		case "update":
			if action.Hypothesis == nil {
				return "", fmt.Errorf("hypothesis is required for update")
			}
			hypotheses[index] = *action.Hypothesis
		case "promote":
			hypotheses[index].Confidence = min(hypotheses[index].Confidence+10, 100)
			hypotheses[index].Status = "testing"
		case "confirm":
			hypotheses[index].Status = "confirmed"
			hypotheses[index].Confidence = max(hypotheses[index].Confidence, 90)
		case "eliminate":
			hypotheses[index].Status = "eliminated"
			hypotheses[index].NextAction = "pivot_to_next_class"
		}
	case "list", "":
	default:
		return "", fmt.Errorf("unsupported operation: %s", action.Operation)
	}

	if err := t.store.save("hypotheses.json", hypotheses); err != nil {
		return "", err
	}

	data, err := json.MarshalIndent(hypotheses, "", "  ")
	if err != nil {
		return "", err
	}

	_ = ctx
	return string(data), nil
}
