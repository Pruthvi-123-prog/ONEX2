package tools

import "testing"

func TestCompactSubtaskListSchemaRequiresSubtasksAndMessage(t *testing.T) {
	schema := compactSubtaskListSchema()

	required, ok := schema["required"].([]string)
	if !ok {
		t.Fatalf("required field has unexpected type: %T", schema["required"])
	}

	if len(required) != 2 || required[0] != "subtasks" || required[1] != "message" {
		t.Fatalf("unexpected required fields: %#v", required)
	}
}

func TestCompactSubtaskPatchSchemaRequiresOperationsAndMessage(t *testing.T) {
	schema := compactSubtaskPatchSchema()

	required, ok := schema["required"].([]string)
	if !ok {
		t.Fatalf("required field has unexpected type: %T", schema["required"])
	}

	if len(required) != 2 || required[0] != "operations" || required[1] != "message" {
		t.Fatalf("unexpected required fields: %#v", required)
	}
}
