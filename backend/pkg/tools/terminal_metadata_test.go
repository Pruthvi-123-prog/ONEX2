package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBuildTerminalFailureResultIncludesScanControlMetadata(t *testing.T) {
	args, err := json.Marshal(TerminalAction{
		Input: "nuclei -u https://example.test -t /usr/share/nuclei-templates/exposure/config-exposure.yaml",
		Cwd:   "/work",
	})
	if err != nil {
		t.Fatalf("failed to marshal terminal args: %v", err)
	}

	result := buildTerminalFailureResult(
		args,
		TerminalToolName,
		"Could not find template '/usr/share/nuclei-templates/exposure/config-exposure.yaml': no such file or directory",
		errors.New("command failed"),
	)

	for _, want := range []string{
		"tactic_family: nuclei_scan",
		"failure_type: missing_template",
		"attempt_number: tracked_by_scan_attempt_tracker",
		"family_exhausted: tracked_by_scan_attempt_tracker",
		"nuclei -u <url> -as",
		"Use nuclei -tl or -tags",
	} {
		if !strings.Contains(result, want) {
			t.Fatalf("expected failure result to contain %q, got:\n%s", want, result)
		}
	}
}

func TestTerminalHelpersClassifyReconAndCredentialFailures(t *testing.T) {
	t.Parallel()

	if got := TerminalTacticFamily("hydra -l user -P rockyou.txt https://example.test/login"); got != "credential_attack" {
		t.Fatalf("expected credential_attack tactic family, got %q", got)
	}
	if got := TerminalTacticFamily("dnsx -silent -a -d example.test -l hosts.txt"); got != "dns_enum" {
		t.Fatalf("expected dns_enum tactic family, got %q", got)
	}
	if got := ClassifyTerminalFailure("hydra -l user -P rockyou.txt https://example.test/login", `[ERROR] There is no service "https"`); got != "invalid_service_module" {
		t.Fatalf("expected invalid_service_module failure type, got %q", got)
	}
	if got := ClassifyTerminalFailure("masscan -iL /work/hosts.txt", "[-] /work/hosts.txt:1:1: invalid IP address on line #1"); got != "invalid_target_format" {
		t.Fatalf("expected invalid_target_format failure type, got %q", got)
	}
}

func TestSuggestTerminalCorrectionCoversObservedFailurePatterns(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"hydra -l user -P rockyou.txt https://example.test/login|[ERROR] There is no service \"https\"":                 "http-post-form",
		"dnsx -silent -a -d example.test -l hosts.txt|[FTL] list(l) flag can not be used domain(d) or wordlist(w) flag": "dnsx cannot combine `-l` with `-d`",
		"masscan -iL /work/hosts.txt|invalid IP address on line #1":                                                     "masscan expects IP addresses",
		"naabu -host-file /work/combined_subdomains.txt|flag provided but not defined: -host-file":                      "naabu build does not support `-host-file`",
		"assetfinder -d example.test|flag provided but not defined: -d":                                                 "assetfinder takes the domain as a positional argument",
	}

	for key, want := range cases {
		parts := strings.SplitN(key, "|", 2)
		got := suggestTerminalCorrection(parts[0], strings.ToLower(parts[1]), "")
		if !strings.Contains(got, want) {
			t.Fatalf("expected correction to contain %q, got %q", want, got)
		}
	}
}
