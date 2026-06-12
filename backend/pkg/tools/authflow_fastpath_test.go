package tools

import "testing"

func TestDetectAuthFlow(t *testing.T) {
	result := DetectAuthFlow(`<form><input name="rollno"><input type="password" name="password"></form><a href="/forgot-password">Forgot password</a><div>OTP verification</div>`)
	if !result.HasTraditionalLogin || !result.HasPasswordResetFlow || !result.HasOTPFlow {
		t.Fatalf("expected login/reset/otp detection, got %+v", result)
	}
	if len(result.IdentifierParameters) == 0 {
		t.Fatalf("expected identifier parameters, got %+v", result)
	}
}
