package controller

import "testing"

func TestIsRecoverableBlockedSubtaskResult(t *testing.T) {
	t.Run("environment blocker is recoverable", func(t *testing.T) {
		result := "The pentester tool was blocked by the environment and could not perform the requested action. No vulnerabilities were identified."
		if !isRecoverableBlockedSubtaskResult(result) {
			t.Fatalf("expected recoverable blocked result")
		}
	})

	t.Run("inconclusive evidence is recoverable", func(t *testing.T) {
		result := "The target has an inconclusive SQL injection vulnerability. The recommended next methods are to use curl/httpx URL-safe HTTP fingerprinting first."
		if !isRecoverableBlockedSubtaskResult(result) {
			t.Fatalf("expected inconclusive result to be recoverable")
		}
	})

	t.Run("real execution failure is not recoverable", func(t *testing.T) {
		result := "failed to get pentester result: context deadline exceeded"
		if isRecoverableBlockedSubtaskResult(result) {
			t.Fatalf("did not expect raw execution failure to be treated as recoverable")
		}
	})
}
