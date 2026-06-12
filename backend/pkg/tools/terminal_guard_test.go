package tools

import (
	"strings"
	"testing"
)

func TestDetectONEXTerminalGuard(t *testing.T) {
	decision := detectONEXTerminalGuard(`curl https://example.test | grep wp-content`)
	if !decision.useNativeHTTPExtract {
		t.Fatal("expected raw shell HTTP extraction to be redirected")
	}

	decision = detectONEXTerminalGuard(`nmap -sV example.test`)
	if decision.useNativeHTTPExtract {
		t.Fatal("did not expect normal scanner command to be blocked")
	}

	decision = detectONEXTerminalGuard(`apt-get update && apt-get install -y dnsutils`)
	if !decision.blockCommand {
		t.Fatal("expected runtime package install to be blocked")
	}

	decision = detectONEXTerminalGuard(`pip install requests`)
	if !decision.blockCommand {
		t.Fatal("expected pip install to be blocked")
	}

	decision = detectONEXTerminalGuard(`go install github.com/projectdiscovery/httpx/cmd/httpx@latest`)
	if !decision.blockCommand {
		t.Fatal("expected go install to be blocked")
	}
}

func TestTerminalCredentialAttackGuardRequiresAuthSurfaceAndSupportedModule(t *testing.T) {
	dir := t.TempDir()
	term := &terminal{
		flowID:     1,
		stateStore: newONEXStateStore(1, dir),
	}

	blocked := term.detectCredentialAttackGuard(`hydra -l user -P rockyou.txt https://example.test/login`)
	if !strings.Contains(blocked, "credential_prereq_missing") {
		t.Fatalf("expected credential guard blocker, got %q", blocked)
	}

	surface := AttackSurfaceMap{
		Target:    "https://example.test/login",
		Host:      "example.test",
		AuthFlows: []string{"/login"},
		Forms: []ExtractedForm{{
			Action: "/login",
			Method: "POST",
		}},
	}
	if err := term.stateStore.save("attack_surface.json", surface); err != nil {
		t.Fatalf("failed to seed attack surface: %v", err)
	}

	blocked = term.detectCredentialAttackGuard(`hydra -l user -P rockyou.txt https://example.test/login`)
	if !strings.Contains(blocked, "matching web-auth module") {
		t.Fatalf("expected invalid-module blocker after auth surface exists, got %q", blocked)
	}

	allowed := term.detectCredentialAttackGuard(`hydra -l user -P rockyou.txt https-post-form "/login:user=^USER^&pass=^PASS^:F=invalid" example.test`)
	if allowed != "" {
		t.Fatalf("expected credential attack to be allowed once auth surface and module are valid, got %q", allowed)
	}
}
