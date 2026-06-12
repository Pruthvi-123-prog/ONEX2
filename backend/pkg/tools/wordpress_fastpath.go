package tools

import (
	"fmt"
	"regexp"
	"strings"
)

// WordPressFastPathAction defines WordPress detection and fast-path testing
type WordPressFastPathAction struct {
	TargetURL         string   `json:"target_url" description:"WordPress target URL"`
	HomePage          string   `json:"home_page,omitempty" description:"HTML content of homepage (from http_extract)"`
	Operation         string   `json:"operation,omitempty" description:"detect, probe, exploit_plugins, exploit_themes"`
	SkipVersion       bool     `json:"skip_version,omitempty" description:"Skip version detection if true"`
	PluginVulnCVEs    []string `json:"plugin_vuln_cves,omitempty" description:"Known CVEs to test in detected plugins"`
	ThemeVulnCVEs     []string `json:"theme_vuln_cves,omitempty" description:"Known CVEs to test in detected themes"`
	IncludeUploadTest bool     `json:"include_upload_test,omitempty" description:"Test for upload vulnerabilities"`
	IncludeDebugLog   bool     `json:"include_debug_log,omitempty" description:"Check for accessible debug.log"`
}

// WordPressDetectionResult contains WordPress detection results
type WordPressDetectionResult struct {
	IsWordPress         bool                     `json:"is_wordpress"`
	CoreVersion         string                   `json:"core_version,omitempty"`
	Plugins             []WordPressPlugin        `json:"plugins,omitempty"`
	Themes              []WordPressTheme         `json:"themes,omitempty"`
	HasRESTAPI          bool                     `json:"has_rest_api"`
	HasXMLRPC           bool                     `json:"has_xmlrpc"`
	CanEnumerateAuthors bool                     `json:"can_enumerate_authors"`
	AdminPanelURL       string                   `json:"admin_panel_url,omitempty"`
	LoginPageURL        string                   `json:"login_page_url,omitempty"`
	ProbeResults        []WordPressProbeResult   `json:"probe_results,omitempty"`
	Vulnerabilities     []WordPressVulnerability `json:"vulnerabilities,omitempty"`
}

// WordPressPlugin represents a detected WordPress plugin
type WordPressPlugin struct {
	Name                 string   `json:"name"`
	Path                 string   `json:"path"`
	Version              string   `json:"version,omitempty"`
	KnownVulnerabilities []string `json:"known_vulnerabilities,omitempty"`
}

// WordPressTheme represents a detected WordPress theme
type WordPressTheme struct {
	Name                 string   `json:"name"`
	Path                 string   `json:"path"`
	Version              string   `json:"version,omitempty"`
	KnownVulnerabilities []string `json:"known_vulnerabilities,omitempty"`
}

// WordPressProbeResult represents a single WordPress probe outcome
type WordPressProbeResult struct {
	Endpoint string `json:"endpoint"`
	Method   string `json:"method"`
	Status   int    `json:"status"`
	Found    bool   `json:"found"`
	Evidence string `json:"evidence,omitempty"`
	Risk     string `json:"risk"` // info, medium, high
}

// WordPressVulnerability represents a discovered WordPress vulnerability
type WordPressVulnerability struct {
	Title       string `json:"title"`
	Type        string `json:"type"`     // plugin_cve, theme_cve, core_exposure, xmlrpc, rest_users, author_enum, debug_log
	Severity    string `json:"severity"` // info, medium, high, critical
	Endpoint    string `json:"endpoint,omitempty"`
	Evidence    string `json:"evidence"`
	Remediation string `json:"remediation,omitempty"`
	CVE         string `json:"cve,omitempty"`
}

// DetectWordPress detects WordPress and returns plugin/theme information
func DetectWordPress(homepage string) *WordPressDetectionResult {
	result := &WordPressDetectionResult{
		IsWordPress: false,
		Plugins:     []WordPressPlugin{},
		Themes:      []WordPressTheme{},
	}

	// Check for WordPress markers
	wpMarkers := []string{
		`wp-content`,
		`wp-includes`,
		`wp-admin`,
		`wp-json`,
		`wp-login.php`,
		`<meta\s+name=["\']generator["\']\s+content=["\']WordPress`,
		`Wordpress theme`,
		`wp_version`,
	}

	for _, marker := range wpMarkers {
		if matched, _ := regexp.MatchString(marker, homepage); matched {
			result.IsWordPress = true
			break
		}
	}

	if !result.IsWordPress {
		return result
	}

	// Extract theme names and versions
	themeRegex := regexp.MustCompile(`wp-content/themes/([a-zA-Z0-9_-]+)`)
	themeMatches := themeRegex.FindAllStringSubmatch(homepage, -1)
	for _, match := range themeMatches {
		if len(match) > 1 {
			result.Themes = append(result.Themes, WordPressTheme{
				Name: match[1],
				Path: fmt.Sprintf("wp-content/themes/%s", match[1]),
			})
		}
	}

	// Extract plugin names and paths
	pluginRegex := regexp.MustCompile(`wp-content/plugins/([a-zA-Z0-9_-]+)`)
	pluginMatches := pluginRegex.FindAllStringSubmatch(homepage, -1)
	for _, match := range pluginMatches {
		if len(match) > 1 {
			result.Plugins = append(result.Plugins, WordPressPlugin{
				Name: match[1],
				Path: fmt.Sprintf("wp-content/plugins/%s", match[1]),
			})
		}
	}

	// Check for REST API
	if strings.Contains(homepage, "wp-json") || regexp.MustCompile(`/wp-json`).MatchString(homepage) {
		result.HasRESTAPI = true
	}

	// Check for XML-RPC
	if strings.Contains(homepage, "xmlrpc.php") {
		result.HasXMLRPC = true
	}

	return result
}

// GenerateWordPressProbes generates a set of probes for WordPress security testing
func GenerateWordPressProbes(targetURL string, detectResult *WordPressDetectionResult) []DASTProbeAction {
	var probes []DASTProbeAction

	// REST API users enumeration
	if detectResult.HasRESTAPI {
		probes = append(probes, DASTProbeAction{
			ProbeType:        "wordpress_rest",
			TargetURL:        fmt.Sprintf("%s/wp-json/wp/v2/users/", targetURL),
			Method:           "GET",
			ExpectedBehavior: "Should not list users without authentication",
		})
	}

	// XML-RPC ping
	if detectResult.HasXMLRPC {
		probes = append(probes, DASTProbeAction{
			ProbeType:        "wordpress_xmlrpc",
			TargetURL:        fmt.Sprintf("%s/xmlrpc.php", targetURL),
			Method:           "POST",
			ExpectedBehavior: "XML-RPC endpoint should require authentication",
		})
	}

	// Author enumeration
	probes = append(probes, DASTProbeAction{
		ProbeType:        "wordpress_author_enum",
		TargetURL:        fmt.Sprintf("%s/?author=1", targetURL),
		Method:           "GET",
		ExpectedBehavior: "Redirects to first author page (enumerable)",
	})

	// Admin panel access check
	probes = append(probes, DASTProbeAction{
		ProbeType:        "wordpress_admin_access",
		TargetURL:        fmt.Sprintf("%s/wp-admin/", targetURL),
		Method:           "GET",
		ExpectedBehavior: "Should redirect to login or deny access",
	})

	// Debug log exposure
	probes = append(probes, DASTProbeAction{
		ProbeType:        "wordpress_debug_log",
		TargetURL:        fmt.Sprintf("%s/wp-content/debug.log", targetURL),
		Method:           "GET",
		ExpectedBehavior: "Debug log should not be publicly accessible",
	})

	// Readme.html exposure
	probes = append(probes, DASTProbeAction{
		ProbeType:        "wordpress_readme",
		TargetURL:        fmt.Sprintf("%s/readme.html", targetURL),
		Method:           "GET",
		ExpectedBehavior: "Readme should be removed or restricted",
	})

	// License file exposure
	probes = append(probes, DASTProbeAction{
		ProbeType:        "wordpress_license",
		TargetURL:        fmt.Sprintf("%s/license.txt", targetURL),
		Method:           "GET",
		ExpectedBehavior: "License file should not leak version info",
	})

	return probes
}

// ClassifyWordPressFindings classifies WordPress vulnerability findings
func ClassifyWordPressFindings(targetURL string, probeResults []WordPressProbeResult, detectResult *WordPressDetectionResult) []WordPressVulnerability {
	var findings []WordPressVulnerability

	for _, probe := range probeResults {
		if probe.Found && probe.Risk != "info" {
			finding := WordPressVulnerability{
				Endpoint: probe.Endpoint,
				Evidence: probe.Evidence,
			}

			switch probe.Endpoint {
			case targetURL + "/wp-json/wp/v2/users/":
				finding.Title = "WordPress REST API User Enumeration"
				finding.Type = "rest_users"
				finding.Severity = "medium"
				finding.Remediation = "Restrict REST API access or disable user enumeration"

			case targetURL + "/xmlrpc.php":
				finding.Title = "WordPress XML-RPC Exposed"
				finding.Type = "xmlrpc"
				finding.Severity = "medium"
				finding.Remediation = "Disable XML-RPC or restrict access"

			case targetURL + "/?author=1":
				finding.Title = "WordPress Author Enumeration"
				finding.Type = "author_enum"
				finding.Severity = "low"
				finding.Remediation = "Configure permalink structure or disable author enumeration"

			case targetURL + "/wp-content/debug.log":
				finding.Title = "WordPress Debug Log Exposure"
				finding.Type = "debug_log"
				finding.Severity = "high"
				finding.Remediation = "Disable debug mode in wp-config.php or restrict access"

			case targetURL + "/readme.html":
				finding.Title = "WordPress Readme File Exposed"
				finding.Type = "core_exposure"
				finding.Severity = "low"
				finding.Remediation = "Remove readme.html or restrict access"

			case targetURL + "/license.txt":
				finding.Title = "WordPress License File Exposed"
				finding.Type = "core_exposure"
				finding.Severity = "info"
				finding.Remediation = "Remove license.txt or restrict access"
			}

			findings = append(findings, finding)
		}
	}

	return findings
}
