package tools

// HTTPExtractAction defines the HTTP extraction request
type HTTPExtractAction struct {
	URL             string            `json:"url" description:"Target URL to fetch and analyze"`
	Method          string            `json:"method,omitempty" description:"HTTP method (GET, POST, etc), defaults to GET"`
	Headers         map[string]string `json:"headers,omitempty" description:"Custom HTTP headers to send"`
	Body            string            `json:"body,omitempty" description:"Request body for POST/PUT requests"`
	Patterns        []string          `json:"patterns" description:"Regex patterns to match in response"`
	MaxBodyBytes    int               `json:"max_body_bytes,omitempty" description:"Maximum response body size in bytes"`
	FollowRedirects bool              `json:"follow_redirects,omitempty" description:"Follow HTTP redirects, defaults to true"`
	TimeoutSeconds  int               `json:"timeout_seconds,omitempty" description:"Request timeout in seconds, defaults to 30"`
}

// HTTPExtractResult contains the extracted data from HTTP response
type HTTPExtractResult struct {
	URL          string            `json:"url"`
	FinalURL     string            `json:"final_url"`
	Status       int               `json:"status"`
	Headers      map[string]string `json:"headers"`
	BodyLength   int               `json:"body_length"`
	Title        string            `json:"title,omitempty"`
	Technologies []string          `json:"technologies,omitempty"`
	Forms        []ExtractedForm   `json:"forms,omitempty"`
	Links        []string          `json:"links,omitempty"`
	Scripts      []string          `json:"scripts,omitempty"`
	Cookies      []string          `json:"cookies,omitempty"`
	Matches      []PatternMatch    `json:"matches,omitempty"`
	Error        string            `json:"error,omitempty"`
}

// ExtractedForm represents an HTML form
type ExtractedForm struct {
	Name   string      `json:"name,omitempty"`
	Action string      `json:"action"`
	Method string      `json:"method"`
	Inputs []FormInput `json:"inputs,omitempty"`
}

// FormInput represents a form input field
type FormInput struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Value       string `json:"value,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// PatternMatch represents a successful regex pattern match
type PatternMatch struct {
	Pattern string   `json:"pattern"`
	Matches []string `json:"matches"`
}

// AttackSurfaceMapAction defines the attack surface mapping request
type AttackSurfaceMapAction struct {
	TargetURL      string `json:"target_url" description:"Base URL of the target"`
	CrawlResults   string `json:"crawl_results,omitempty" description:"JSON results from crawl phase"`
	ExtractResults string `json:"extract_results,omitempty" description:"JSON results from extraction phase"`
}

// AttackSurfaceMap represents the complete attack surface of a target
type AttackSurfaceMap struct {
	Target             string          `json:"target"`
	Host               string          `json:"host"`
	Technologies       []string        `json:"technologies"`
	CMS                string          `json:"cms,omitempty"`
	Framework          string          `json:"framework,omitempty"`
	ServerHints        []string        `json:"server_hints,omitempty"`
	Forms              []ExtractedForm `json:"forms,omitempty"`
	Inputs             []string        `json:"inputs,omitempty"`
	HiddenFields       []string        `json:"hidden_fields,omitempty"`
	Cookies            []string        `json:"cookies,omitempty"`
	AuthFlows          []string        `json:"auth_flows,omitempty"`
	ResetFlows         []string        `json:"reset_flows,omitempty"`
	UploadSurfaces     []string        `json:"upload_surfaces,omitempty"`
	SearchSurfaces     []string        `json:"search_surfaces,omitempty"`
	APIRoutes          []string        `json:"api_routes,omitempty"`
	ObjectIDs          []string        `json:"object_ids,omitempty"`
	AdminPaths         []string        `json:"admin_paths,omitempty"`
	VulnerableParams   []string        `json:"vulnerable_params,omitempty"`
	ThirdPartyServices []string        `json:"third_party_services,omitempty"`
	PriorityHypotheses []string        `json:"priority_hypotheses,omitempty"`
}

// HypothesisBoardAction defines hypothesis board operations
type HypothesisBoardAction struct {
	Operation    string      `json:"operation" description:"add, update, eliminate, promote, confirm, list"`
	Hypothesis   *Hypothesis `json:"hypothesis,omitempty" description:"Hypothesis object for add/update operations"`
	HypothesisID string      `json:"hypothesis_id,omitempty" description:"ID of hypothesis to modify/eliminate/confirm"`
}

// Hypothesis represents a vulnerability hypothesis
type Hypothesis struct {
	ID                 string   `json:"id"`
	VulnerabilityClass string   `json:"vulnerability_class"`
	Endpoint           string   `json:"endpoint"`
	Method             string   `json:"method"`
	Parameter          string   `json:"parameter,omitempty"`
	PayloadFamily      string   `json:"payload_family"`
	WhyLikely          string   `json:"why_likely"`
	ExpectedSignal     string   `json:"expected_signal"`
	ActiveTestPlan     string   `json:"active_test_plan,omitempty"`
	Confidence         int      `json:"confidence"` // 0-100
	Status             string   `json:"status"`     // hypothesis, testing, confirmed, eliminated, probable
	EvidenceIDs        []string `json:"evidence_ids,omitempty"`
	NextAction         string   `json:"next_action,omitempty"`
}

// DASTProbeAction defines a DAST probe request
type DASTProbeAction struct {
	ProbeType        string `json:"probe_type" description:"Type of probe: xss, sqli, ssti, rce, path_traversal, idor, etc"`
	TargetURL        string `json:"target_url"`
	Parameter        string `json:"parameter,omitempty"`
	PayloadVariant   string `json:"payload_variant,omitempty"`
	Method           string `json:"method,omitempty"`
	ExpectedBehavior string `json:"expected_behavior,omitempty"`
	HypothesisID     string `json:"hypothesis_id,omitempty"`
}

// DASTProbeResult contains the result of a DAST probe
type DASTProbeResult struct {
	ProbeType      string `json:"probe_type"`
	TargetURL      string `json:"target_url"`
	Parameter      string `json:"parameter,omitempty"`
	Status         string `json:"status"` // success, failed, error, inconclusive
	Evidence       string `json:"evidence,omitempty"`
	ResponseCode   int    `json:"response_code,omitempty"`
	ResponseLength int    `json:"response_length,omitempty"`
	Confidence     int    `json:"confidence"` // 0-100
	Error          string `json:"error,omitempty"`
}

// EvidenceRecordAction defines evidence recording
type EvidenceRecordAction struct {
	Operation          string    `json:"operation" description:"record, query, list, update"`
	Evidence           *Evidence `json:"evidence,omitempty"`
	EndpointFilter     string    `json:"endpoint_filter,omitempty"`
	ClassFilter        string    `json:"class_filter,omitempty"`
	HypothesisIDFilter string    `json:"hypothesis_id_filter,omitempty"`
}

// Evidence represents recorded evidence
type Evidence struct {
	ID                     string            `json:"id"`
	Timestamp              string            `json:"timestamp"`
	Target                 string            `json:"target"`
	HypothesisID           string            `json:"hypothesis_id,omitempty"`
	Endpoint               string            `json:"endpoint"`
	Method                 string            `json:"method"`
	RequestSummary         string            `json:"request_summary"`
	Payload                string            `json:"payload,omitempty"`
	ResponseStatus         int               `json:"response_status,omitempty"`
	ResponseLength         int               `json:"response_length,omitempty"`
	ResponseHeaders        map[string]string `json:"response_headers,omitempty"`
	ExtractedProof         string            `json:"extracted_proof,omitempty"`
	ScreenshotPath         string            `json:"screenshot_path,omitempty"`
	ToolUsed               string            `json:"tool_used"`
	ConfidenceContribution int               `json:"confidence_contribution"`
	Notes                  string            `json:"notes,omitempty"`
}

// FindingSubmitAction defines a finding submission
type FindingSubmitAction struct {
	Title        string   `json:"title"`
	Severity     string   `json:"severity"` // critical, high, medium, low, info
	Class        string   `json:"class"`
	Endpoint     string   `json:"endpoint"`
	Method       string   `json:"method"`
	Parameter    string   `json:"parameter,omitempty"`
	Payload      string   `json:"payload,omitempty"`
	EvidenceIDs  []string `json:"evidence_ids"`
	Confidence   int      `json:"confidence"` // 0-100
	Type         string   `json:"type"`       // confirmed, probable, informational, not_reproducible
	Impact       string   `json:"impact"`
	Reproduction string   `json:"reproduction"`
	Remediation  string   `json:"remediation"`
	References   []string `json:"references,omitempty"`
}

// Finding represents a submitted finding
type Finding struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Severity         string   `json:"severity"`
	Class            string   `json:"class"`
	Endpoint         string   `json:"endpoint"`
	Method           string   `json:"method"`
	Parameter        string   `json:"parameter,omitempty"`
	Payload          string   `json:"payload,omitempty"`
	EvidenceIDs      []string `json:"evidence_ids"`
	Confidence       int      `json:"confidence"`
	Type             string   `json:"type"`
	Impact           string   `json:"impact"`
	Reproduction     string   `json:"reproduction"`
	Remediation      string   `json:"remediation"`
	References       []string `json:"references,omitempty"`
	ValidationStatus string   `json:"validation_status,omitempty"`
	ValidationNote   string   `json:"validation_note,omitempty"`
	SubmittedAt      string   `json:"submitted_at"`
}

// ReportGateAction defines a report generation request
type ReportGateAction struct {
	Mode            string `json:"mode" description:"full_report, quick_terminal_report, confirmed_only, all_findings, partial_report, blocked_by_environment"`
	IncludeEvidence bool   `json:"include_evidence,omitempty"`
	IncludeCommands bool   `json:"include_commands,omitempty"`
	OutputFormat    string `json:"output_format,omitempty" description:"markdown, terminal, html, json"`
}

// PentestReport represents the final penetration test report
type PentestReport struct {
	Target                   string            `json:"target"`
	Scope                    string            `json:"scope"`
	Mode                     string            `json:"mode"`
	Technologies             []string          `json:"technologies,omitempty"`
	AttackSurface            *AttackSurfaceMap `json:"attack_surface,omitempty"`
	HypothesesTested         []Hypothesis      `json:"hypotheses_tested,omitempty"`
	ConfirmedVulnerabilities []Finding         `json:"confirmed_vulnerabilities"`
	ProbableVulnerabilities  []Finding         `json:"probable_vulnerabilities"`
	InformationalFindings    []Finding         `json:"informational_findings"`
	NotVulnerableChecks      []string          `json:"not_vulnerable_checks,omitempty"`
	FailedChecks             []string          `json:"failed_checks,omitempty"`
	TestedNoEvidence         []string          `json:"tested_no_evidence,omitempty"`
	BlockedSkipped           []string          `json:"blocked_skipped,omitempty"`
	CommandsExecuted         []string          `json:"commands_executed,omitempty"`
	Evidence                 []Evidence        `json:"evidence,omitempty"`
	NextManualChecks         []string          `json:"next_manual_checks,omitempty"`
	GeneratedAt              string            `json:"generated_at"`
	ScanStatus               string            `json:"scan_status"` // completed, partial, blocked, error
}
