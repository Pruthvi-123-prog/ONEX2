package tools

import "strings"

// AuthFlowFastPathAction defines auth/ERP flow detection and testing
type AuthFlowFastPathAction struct {
	TargetURL           string `json:"target_url" description:"Target URL"`
	HomePage            string `json:"home_page,omitempty" description:"HTML content of homepage"`
	LoginPageURL        string `json:"login_page_url,omitempty" description:"Detected login page URL"`
	ResetFlowURL        string `json:"reset_flow_url,omitempty" description:"Detected reset flow URL"`
	Operation           string `json:"operation,omitempty" description:"detect, probe_reset, probe_otp, probe_idor"`
	SkipEnumeration     bool   `json:"skip_enumeration,omitempty" description:"Skip user enumeration if true"`
	MaxEnumerationTests int    `json:"max_enumeration_tests,omitempty" description:"Max number of enum attempts"`
}

// AuthFlowDetectionResult contains detected authentication flows
type AuthFlowDetectionResult struct {
	HasTraditionalLogin     bool `json:"has_traditional_login"`
	HasSOLogin              bool `json:"has_so_login"`
	HasMFAIndicators        bool `json:"has_mfa_indicators"`
	HasOTPFlow              bool `json:"has_otp_flow"`
	HasPasswordResetFlow    bool `json:"has_password_reset_flow"`
	HasStudentPortalMarkers bool `json:"has_student_portal_markers"`
	HasERPMarkers           bool `json:"has_erp_markers"`
	HasAdmissionsMarkers    bool `json:"has_admissions_markers"`

	// Detected endpoints
	LoginEndpoint string `json:"login_endpoint,omitempty"`
	ResetEndpoint string `json:"reset_endpoint,omitempty"`
	OTPEndpoint   string `json:"otp_endpoint,omitempty"`

	// Detected parameters (vulnerable ones)
	IdentifierParameters  []string `json:"identifier_parameters"` // rollno, enrollment_id, etc.
	ResetTokenParameters  []string `json:"reset_token_parameters"`
	OTPParameters         []string `json:"otp_parameters"`
	ApplicationIDPatterns []string `json:"application_id_patterns"`

	ProbeResults    []AuthFlowProbeResult   `json:"probe_results,omitempty"`
	Vulnerabilities []AuthFlowVulnerability `json:"vulnerabilities,omitempty"`
}

// AuthFlowProbeResult represents a single auth flow probe outcome
type AuthFlowProbeResult struct {
	ProbeType  string `json:"probe_type"` // reset_enum, otp_rate_limit, otp_bypass, idor_check, etc
	Endpoint   string `json:"endpoint"`
	Parameter  string `json:"parameter,omitempty"`
	TestValue  string `json:"test_value,omitempty"`
	Status     int    `json:"status"`
	Evidence   string `json:"evidence,omitempty"`
	Vulnerable bool   `json:"vulnerable"`
	Confidence int    `json:"confidence"` // 0-100
}

// AuthFlowVulnerability represents a discovered authentication flow vulnerability
type AuthFlowVulnerability struct {
	Title       string `json:"title"`
	Type        string `json:"type"` // weak_reset, reset_enum, otp_bypass, otp_rate_limit, idor, etc
	Severity    string `json:"severity"`
	Endpoint    string `json:"endpoint"`
	Parameter   string `json:"parameter,omitempty"`
	Evidence    string `json:"evidence"`
	Remediation string `json:"remediation,omitempty"`
	Confidence  int    `json:"confidence"`
}

// DetectAuthFlow detects authentication and reset flow patterns
func DetectAuthFlow(homepage string) *AuthFlowDetectionResult {
	result := &AuthFlowDetectionResult{
		IdentifierParameters: []string{},
		ResetTokenParameters: []string{},
		OTPParameters:        []string{},
	}

	// Check for traditional login forms
	if contains(homepage, `type="password"`) || contains(homepage, `name="password"`) {
		result.HasTraditionalLogin = true
	}

	// Check for SSO/OAuth indicators
	if contains(homepage, `google`) || contains(homepage, `facebook`) || contains(homepage, `oauth`) {
		result.HasSOLogin = true
	}

	// Check for MFA indicators
	if contains(homepage, `totp`) || contains(homepage, `sms`) || contains(homepage, `otp`) || contains(homepage, `2fa`) {
		result.HasMFAIndicators = true
		result.HasOTPFlow = true
	}

	// Check for password reset flow
	if contains(homepage, `forgot`) || contains(homepage, `reset`) {
		result.HasPasswordResetFlow = true
	}

	// Check for student portal markers
	studentMarkers := []string{
		`student`, `rollno`, `roll_no`, `roll number`,
		`enrollment`, `enrol`, `admit`, `course`, `semester`,
		`grade`, `transcript`, `portal`,
	}
	for _, marker := range studentMarkers {
		if contains(homepage, marker) {
			result.HasStudentPortalMarkers = true
			break
		}
	}

	// Check for ERP markers
	erpMarkers := []string{
		`ERP`, `SAP`, `Oracle`, `NetSuite`, `Dynamics`,
		`employee code`, `department`, `salary`, `payroll`,
	}
	for _, marker := range erpMarkers {
		if contains(homepage, marker) {
			result.HasERPMarkers = true
			break
		}
	}

	// Check for admissions markers
	admissionMarkers := []string{
		`admission`, `application`, `apply`, `applicant`,
		`merit list`, `counseling`, `registration`, `enrollment`,
	}
	for _, marker := range admissionMarkers {
		if contains(homepage, marker) {
			result.HasAdmissionsMarkers = true
			break
		}
	}

	// Extract identifier parameters
	identifierPatterns := []string{
		`rollno`, `roll_no`, `roll-no`, `roll`, `enrollment`,
		`employee`, `emp_id`, `emp-id`, `application`, `app_id`,
		`student_id`, `student-id`, `userid`, `user_id`,
	}
	for _, pattern := range identifierPatterns {
		if contains(homepage, pattern) {
			result.IdentifierParameters = append(result.IdentifierParameters, pattern)
		}
	}

	// Extract reset token parameters
	resetPatterns := []string{
		`token`, `code`, `reset_code`, `verify_code`, `otp`,
		`reset_token`, `verification_token`,
	}
	for _, pattern := range resetPatterns {
		if contains(homepage, pattern) {
			result.ResetTokenParameters = append(result.ResetTokenParameters, pattern)
		}
	}

	return result
}

// GenerateAuthFlowProbes generates probes for auth flow testing
func GenerateAuthFlowProbes(targetURL string, detect *AuthFlowDetectionResult) []DASTProbeAction {
	var probes []DASTProbeAction

	// Reset flow enumeration
	if detect.HasPasswordResetFlow && len(detect.IdentifierParameters) > 0 {
		probes = append(probes, DASTProbeAction{
			ProbeType:        "auth_reset_enum",
			TargetURL:        targetURL + detect.ResetEndpoint,
			Parameter:        detect.IdentifierParameters[0],
			PayloadVariant:   "test_user_1",
			ExpectedBehavior: "Reset flow should not leak user existence",
		})
	}

	// OTP rate limiting
	if detect.HasOTPFlow && len(detect.OTPParameters) > 0 {
		probes = append(probes, DASTProbeAction{
			ProbeType:        "auth_otp_rate_limit",
			TargetURL:        targetURL + detect.OTPEndpoint,
			Parameter:        detect.OTPParameters[0],
			PayloadVariant:   "rapid_attempts",
			ExpectedBehavior: "OTP should have rate limiting",
		})
	}

	// OTP bypass
	if detect.HasOTPFlow {
		probes = append(probes, DASTProbeAction{
			ProbeType:        "auth_otp_bypass",
			TargetURL:        targetURL + detect.OTPEndpoint,
			PayloadVariant:   "null_otp",
			ExpectedBehavior: "Should not accept null or empty OTP",
		})
	}

	// IDOR in student data
	if detect.HasStudentPortalMarkers && len(detect.IdentifierParameters) > 0 {
		probes = append(probes, DASTProbeAction{
			ProbeType:        "auth_idor",
			TargetURL:        targetURL,
			Parameter:        detect.IdentifierParameters[0],
			PayloadVariant:   "sequential_id",
			ExpectedBehavior: "Each user should only see their own data",
		})
	}

	return probes
}

// Helper function to check if string contains substring (case-insensitive)
func contains(s string, substr string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}
