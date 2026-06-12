package tools

import "testing"

func TestOrchestrateScansWordPress(t *testing.T) {
	result := OrchestrateScans(ScanOrchestratorAction{
		Phase:                "vuln_detection",
		DetectedTechnologies: []string{"WordPress"},
		IdentifiedVulnClasses: []string{
			"SQL Injection",
			"XSS",
		},
	})
	if len(result.ScannersToRun) == 0 {
		t.Fatal("expected scanners to be scheduled")
	}
}
