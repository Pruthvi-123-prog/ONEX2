package tools

import "testing"

func TestParseRuntimeInventoryOutput(t *testing.T) {
	inventory := RuntimeInventory{
		ToolPaths: map[string]string{},
		Tools:     map[string]string{},
	}

	parseRuntimeInventoryOutput("TOOL|curl|available|/usr/bin/curl\nTOOL|httpx|missing|\nNUCLEI|/root/nuclei-templates", &inventory)

	if inventory.Tools["curl"] != "available" {
		t.Fatalf("expected curl to be available, got %q", inventory.Tools["curl"])
	}
	if inventory.ToolPaths["curl"] != "/usr/bin/curl" {
		t.Fatalf("expected curl path to be recorded, got %q", inventory.ToolPaths["curl"])
	}
	if inventory.Tools["httpx"] != "missing" {
		t.Fatalf("expected httpx to be missing, got %q", inventory.Tools["httpx"])
	}
	if inventory.NucleiTemplates != "/root/nuclei-templates" {
		t.Fatalf("expected nuclei templates path to be parsed, got %q", inventory.NucleiTemplates)
	}
	if len(inventory.Missing) != 1 || inventory.Missing[0] != "httpx" {
		t.Fatalf("expected missing tools to include httpx, got %#v", inventory.Missing)
	}
}
