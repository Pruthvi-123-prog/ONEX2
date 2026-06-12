package templates_test

import (
	"strings"
	"testing"

	"pentagi/pkg/templates"
)

func TestBrowserFirstPlanningHintsArePresent(t *testing.T) {
	t.Parallel()

	prompts, err := templates.GetDefaultPrompts()
	if err != nil {
		t.Fatalf("GetDefaultPrompts() error = %v", err)
	}

	if !strings.Contains(prompts.AgentsPrompts.Generator.System.Template, "browser-driven evidence") {
		t.Fatalf("generator system prompt should mention browser-driven evidence for URL-only targets")
	}
	if !strings.Contains(prompts.AgentsPrompts.Generator.Human.Template, "assume the live browser is already opened on the target") {
		t.Fatalf("subtasks generator prompt should assume the live browser is opened on the target")
	}
	if !strings.Contains(prompts.AgentsPrompts.Refiner.System.Template, "live browser evidence available") {
		t.Fatalf("refiner prompt should prefer live browser evidence when available")
	}
}
