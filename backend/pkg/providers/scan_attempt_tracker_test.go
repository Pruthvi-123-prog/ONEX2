package providers

import (
	"encoding/json"
	"strings"
	"testing"

	"pentagi/pkg/tools"
)

func terminalArgs(t *testing.T, command string) json.RawMessage {
	t.Helper()

	args, err := json.Marshal(tools.TerminalAction{
		Input: command,
		Cwd:   "/work",
	})
	if err != nil {
		t.Fatalf("failed to marshal terminal args: %v", err)
	}
	return args
}

func TestScanAttemptTrackerExhaustsPortScanAfterRepeatedMasscanFailures(t *testing.T) {
	tracker := newScanAttemptTracker()
	failure := "terminal_command_failed\nerror_category: invalid_flag\nstdout_stderr:\nflag provided but not defined: -top-ports"

	for i := 0; i < scanFamilyFailureExhaust; i++ {
		decision := tracker.afterTerminal(terminalArgs(t, "masscan -p 80,443 https://archive.nptel.ac.in"), failure)
		if i < scanFamilyFailureExhaust-1 && decision.FamilyExhausted {
			t.Fatalf("port_scan exhausted too early on attempt %d", i+1)
		}
	}

	decision := tracker.beforeTerminal(terminalArgs(t, "masscan --ports 80,443 archive.nptel.ac.in"))
	if !decision.Block {
		t.Fatal("expected exhausted port_scan family to block another masscan attempt")
	}
	if decision.TacticFamily != "port_scan" {
		t.Fatalf("expected port_scan family, got %q", decision.TacticFamily)
	}
	advisory := decision.advisory()
	for _, want := range []string{"EXHAUST_TACTIC", "nmap -Pn --top-ports 100", "curl/httpx"} {
		if !strings.Contains(advisory, want) {
			t.Fatalf("expected advisory to contain %q, got:\n%s", want, advisory)
		}
	}
}

func TestScanAttemptTrackerPivotsNucleiMissingTemplateFailures(t *testing.T) {
	tracker := newScanAttemptTracker()
	failure := "terminal_command_failed\nerror_category: missing_template\nstdout_stderr:\nCould not find template '/usr/share/nuclei-templates/exposure/config-exposure.yaml'"

	var decision scanAttemptDecision
	for i := 0; i < scanFamilyFailurePivot; i++ {
		decision = tracker.afterTerminal(terminalArgs(t, "nuclei -u https://example.test -t /usr/share/nuclei-templates/exposure/config-exposure.yaml"), failure)
	}

	if decision.TacticFamily != "nuclei_scan" {
		t.Fatalf("expected nuclei_scan family, got %q", decision.TacticFamily)
	}
	if decision.Instruction == "" || !strings.Contains(decision.Instruction, "PIVOT") {
		t.Fatalf("expected pivot instruction, got %#v", decision)
	}
	advisory := decision.advisory()
	for _, want := range []string{"nuclei -u <url> -as", "-tags", "-tl"} {
		if !strings.Contains(advisory, want) {
			t.Fatalf("expected advisory to contain %q, got:\n%s", want, advisory)
		}
	}
}

func TestScanAttemptTrackerIntegrationSequenceBlocksRepeatedFamilies(t *testing.T) {
	tracker := newScanAttemptTracker()

	portFailure := "terminal_command_failed\nerror_category: invalid_flag\nstdout_stderr:\nflag provided but not defined"
	for i := 0; i < scanFamilyFailureExhaust; i++ {
		tracker.afterTerminal(terminalArgs(t, "masscan -p 80,443 https://archive.nptel.ac.in"), portFailure)
	}

	if decision := tracker.beforeTerminal(terminalArgs(t, "nmap -p- archive.nptel.ac.in")); !decision.Block {
		t.Fatal("expected port_scan to block after repeated family failures")
	}

	nucleiFailure := "terminal_command_failed\nerror_category: missing_template\nstdout_stderr:\nCould not find template 'critical-http-weaknesses.yaml'"
	for i := 0; i < scanFamilyFailureExhaust; i++ {
		tracker.afterTerminal(terminalArgs(t, "nuclei -u https://archive.nptel.ac.in -t critical-http-weaknesses.yaml"), nucleiFailure)
	}

	decision := tracker.beforeTerminal(terminalArgs(t, "nuclei -u https://archive.nptel.ac.in -t another-guessed.yaml"))
	if !decision.Block {
		t.Fatal("expected nuclei_scan to block after repeated missing template failures")
	}
	if !strings.Contains(decision.advisory(), "Stop guessing template filenames") {
		t.Fatalf("expected template guessing recommendation, got:\n%s", decision.advisory())
	}
}

func TestScanAttemptTrackerDistinctReconToolsDoNotCollapse(t *testing.T) {
	// Regression: previously katana + gobuster + ffuf (one failure each) collapsed
	// into a single "directory_enum" family and exhausted it after 3 total
	// failures, dead-ending legitimate reconnaissance. Per-tool families + a higher
	// identical-failure threshold must keep each tool usable.
	tracker := newScanAttemptTracker()
	failure := "terminal_command_failed\nerror_category: missing_wordlist\nstdout_stderr:\nwordlist not found"

	tracker.afterTerminal(terminalArgs(t, "katana -u http://target.invalid/ -depth 2"), failure)
	tracker.afterTerminal(terminalArgs(t, "gobuster dir -u http://target.invalid/ -w /list.txt"), failure)
	tracker.afterTerminal(terminalArgs(t, "ffuf -u http://target.invalid/FUZZ -w /list.txt"), failure)

	for _, cmd := range []string{
		"katana -u http://target.invalid/ -jc",
		"gobuster dir -u http://target.invalid/ -w /usr/share/dirb/wordlists/common.txt",
		"ffuf -u http://target.invalid/FUZZ -w /usr/share/seclists/raft-small.txt",
	} {
		if decision := tracker.beforeTerminal(terminalArgs(t, cmd)); decision.Block {
			t.Fatalf("distinct recon tool was wrongly blocked: %q (family %q)", cmd, decision.TacticFamily)
		}
	}
}

func TestScanAttemptTrackerPivotsRepeatedHydraModuleFailures(t *testing.T) {
	tracker := newScanAttemptTracker()
	failure := "terminal_command_failed\nerror_category: execution_failure\nstdout_stderr:\n[ERROR] There is no service \"https\", most likely you mean one of the many web modules, e.g. http-get or http-form-post."

	var decision scanAttemptDecision
	for i := 0; i < scanFamilyFailurePivot; i++ {
		decision = tracker.afterTerminal(terminalArgs(t, "hydra -l user -P rockyou.txt https://example.test/login"), failure)
	}

	if decision.TacticFamily != "credential_attack" {
		t.Fatalf("expected credential_attack family, got %q", decision.TacticFamily)
	}
	if !strings.Contains(decision.Instruction, "PIVOT") {
		t.Fatalf("expected pivot instruction, got %#v", decision)
	}
	advisory := decision.advisory()
	for _, want := range []string{"http-post-form", "real login form", "credential attacks"} {
		if !strings.Contains(strings.ToLower(advisory), strings.ToLower(want)) {
			t.Fatalf("expected advisory to contain %q, got:\n%s", want, advisory)
		}
	}
}

func TestScanAttemptTrackerPivotsRepeatedDNSXFlagComboFailures(t *testing.T) {
	tracker := newScanAttemptTracker()
	failure := "terminal_command_failed\nerror_category: invalid_flag\nstdout_stderr:\n[FTL] list(l) flag can not be used domain(d) or wordlist(w) flag"

	var decision scanAttemptDecision
	for i := 0; i < scanFamilyFailurePivot; i++ {
		decision = tracker.afterTerminal(terminalArgs(t, "dnsx -silent -a -d example.test -l subdomains.txt"), failure)
	}

	if decision.TacticFamily != "dns_enum" {
		t.Fatalf("expected dns_enum family, got %q", decision.TacticFamily)
	}
	if !strings.Contains(decision.Instruction, "PIVOT") {
		t.Fatalf("expected pivot instruction, got %#v", decision)
	}
	if !strings.Contains(decision.advisory(), "subfinder -d <domain> -silent") {
		t.Fatalf("expected dns_enum recommendation, got:\n%s", decision.advisory())
	}
}

func TestScanAttemptTrackerExhaustsRepeatedNaabuInvalidFlagFailures(t *testing.T) {
	tracker := newScanAttemptTracker()
	failure := "terminal_command_failed\nerror_category: invalid_flag\nstdout_stderr:\nflag provided but not defined: -host-file"

	for i := 0; i < scanFamilyFailureExhaust; i++ {
		tracker.afterTerminal(terminalArgs(t, "naabu -host-file /work/combined_subdomains.txt -ports 1-65535"), failure)
	}

	decision := tracker.beforeTerminal(terminalArgs(t, "naabu -host-file /work/combined_subdomains.txt -ports 1-65535"))
	if !decision.Block {
		t.Fatal("expected exhausted port_scan family to block repeated naabu misuse")
	}
	if !strings.Contains(strings.ToLower(decision.advisory()), "naabu") {
		t.Fatalf("expected advisory to mention naabu correction path, got:\n%s", decision.advisory())
	}
}

func TestTaskNumberLimitForURLOnlyPentest(t *testing.T) {
	input := normalizeAuthorizedPentestInput("https://archive.nptel.ac.in")
	if got := taskNumberLimitForInput(input); got != 6 {
		t.Fatalf("expected URL-only pentest limit 6, got %d", got)
	}
	if got := taskNumberLimitForInput("Build a custom report from uploaded files"); got != TasksNumberLimit {
		t.Fatalf("expected generic task limit %d, got %d", TasksNumberLimit, got)
	}
}

func TestShouldUseSequentialSubtaskExecution(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{
			name:  "url only target",
			input: "https://archive.nptel.ac.in",
			want:  true,
		},
		{
			name:  "explicit pentest phrasing",
			input: "Perform a penetration test against https://archive.nptel.ac.in",
			want:  true,
		},
		{
			name:  "generic task",
			input: "Build a custom report from uploaded files",
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShouldUseSequentialSubtaskExecution(tt.input); got != tt.want {
				t.Fatalf("ShouldUseSequentialSubtaskExecution(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}
