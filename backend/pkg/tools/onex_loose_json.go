package tools

import (
	"encoding/json"
	"strconv"
	"strings"
)

func decodeLooseJSONObject[T any](raw json.RawMessage, target *T) error {
	if err := json.Unmarshal(raw, target); err == nil {
		return nil
	}

	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}

	normalized := normalizeLooseValue(obj)
	buf, err := json.Marshal(normalized)
	if err != nil {
		return err
	}

	return json.Unmarshal(buf, target)
}

func normalizeLooseValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, inner := range v {
			out[key] = normalizeLooseValue(inner)
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for _, inner := range v {
			out = append(out, normalizeLooseValue(inner))
		}
		return out
	case string:
		return normalizeLooseString(v)
	default:
		return value
	}
}

func normalizeLooseString(raw string) any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}

	switch strings.ToLower(trimmed) {
	case "none", "null", "nil":
		return nil
	case "true":
		return true
	case "false":
		return false
	}

	if i, err := strconv.Atoi(trimmed); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(trimmed, 64); err == nil && strings.Contains(trimmed, ".") {
		return f
	}

	if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
		var nested any
		if err := json.Unmarshal([]byte(trimmed), &nested); err == nil {
			return normalizeLooseValue(nested)
		}
	}

	return raw
}
