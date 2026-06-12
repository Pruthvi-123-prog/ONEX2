package tools

// ScanOrchestratorAction defines scanner orchestration decisions
type ScanOrchestratorAction struct {
	Phase                 string   `json:"phase" description:"tech_fingerprint, surface_expansion, vuln_detection, amplification"`
	DetectedTechnologies  []string `json:"detected_technologies,omitempty" description:"List of detected tech stacks"`
	TargetURL             string   `json:"target_url" description:"Target URL"`
	HPMLexports           []string `json:"html_exports,omitempty" description:"Exported HTML/links from crawl"`
	CurrentHypotheses     []string `json:"current_hypotheses,omitempty" description:"Active vulnerability hypotheses"`
	IdentifiedVulnClasses []string `json:"identified_vuln_classes,omitempty" description:"Vuln classes with signal"`
}

// ScanOrchestratorDecision defines what scanners to run and when
type ScanOrchestratorDecision struct {
	Phase            string            `json:"phase"`
	ScannersToRun    []ScannerDecision `json:"scanners_to_run"`
	Reasoning        string            `json:"reasoning"`
	ExpectedOutcome  string            `json:"expected_outcome"`
	TimelineEstimate string            `json:"timeline_estimate"`
}

// ScannerDecision defines a specific scanner to run
type ScannerDecision struct {
	Scanner             string   `json:"scanner"` // nuclei, wpscan, sqlmap, nikto, nmap, httpx, katana, dalfox, ffuf, gobuster, searchsploit
	Purpose             string   `json:"purpose"` // Why run this scanner
	Arguments           []string `json:"arguments,omitempty"`
	TargetScope         string   `json:"target_scope,omitempty"` // Full target, specific endpoints, specific params
	Condition           string   `json:"condition,omitempty"`    // When this scanner should run
	Priority            int      `json:"priority"`               // 1-10, higher = run first
	IntegrateInto       string   `json:"integrate_into"`         // hypothesis_board, evidence_record, finding_submit
	ConfidenceThreshold int      `json:"confidence_threshold"`   // Min confidence for accepting results
}

// OrchestrateScans determines which scanners to run based on current state
func OrchestrateScans(action ScanOrchestratorAction) *ScanOrchestratorDecision {
	decision := &ScanOrchestratorDecision{
		Phase:           action.Phase,
		ScannersToRun:   []ScannerDecision{},
		Reasoning:       "",
		ExpectedOutcome: "",
	}

	switch action.Phase {
	case "tech_fingerprint":
		decision = orchestrateTechFingerprinting(action)
	case "surface_expansion":
		decision = orchestrateSurfaceExpansion(action)
	case "vuln_detection":
		decision = orchestrateVulnDetection(action)
	case "amplification":
		decision = orchestrateAmplification(action)
	}

	return decision
}

// orchestrateTechFingerprinting determines early-phase scanner runs
func orchestrateTechFingerprinting(action ScanOrchestratorAction) *ScanOrchestratorDecision {
	decision := &ScanOrchestratorDecision{
		Phase:            "tech_fingerprint",
		Reasoning:        "Identify technologies and expand attack surface before deep probing",
		TimelineEstimate: "5-10 minutes",
	}

	// HTTPx for quick tech detection and alive checks
	decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
		Scanner:             "httpx",
		Purpose:             "Detect live services and technologies",
		Priority:            1,
		Arguments:           []string{"-tech-detect", "-title", "-status-code"},
		IntegrateInto:       "hypothesis_board",
		ConfidenceThreshold: 50,
	})

	// Nikto for web server fingerprinting
	decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
		Scanner:             "nikto",
		Purpose:             "Identify web server and basic misconfigurations",
		Priority:            2,
		IntegrateInto:       "evidence_record",
		ConfidenceThreshold: 60,
	})

	return decision
}

// orchestrateSurfaceExpansion determines scanners for route/endpoint discovery
func orchestrateSurfaceExpansion(action ScanOrchestratorAction) *ScanOrchestratorDecision {
	decision := &ScanOrchestratorDecision{
		Phase:            "surface_expansion",
		Reasoning:        "Discover all accessible routes, endpoints, and parameters",
		TimelineEstimate: "10-20 minutes",
	}

	// Katana for crawling
	decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
		Scanner:             "katana",
		Purpose:             "Crawl target and discover routes, forms, and parameters",
		Priority:            1,
		Arguments:           []string{"-depth", "3", "-headless"},
		IntegrateInto:       "attack_surface_map",
		ConfidenceThreshold: 80,
	})

	// FFuf/Gobuster for path brute-forcing (only if crawl finds patterns)
	decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
		Scanner:             "ffuf",
		Purpose:             "Brute-force hidden directories and endpoints",
		Priority:            2,
		Condition:           "After initial crawl identifies directory patterns",
		IntegrateInto:       "attack_surface_map",
		ConfidenceThreshold: 70,
	})

	return decision
}

// orchestrateVulnDetection determines hypothesis-driven scanner runs
func orchestrateVulnDetection(action ScanOrchestratorAction) *ScanOrchestratorDecision {
	decision := &ScanOrchestratorDecision{
		Phase:            "vuln_detection",
		Reasoning:        "Actively test ranked vulnerability hypotheses",
		TimelineEstimate: "15-40 minutes depending on tech stack",
	}

	// WordPress-specific scanners
	if contains2(action.DetectedTechnologies, "WordPress") {
		decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
			Scanner:             "wpscan",
			Purpose:             "Enumerate WordPress plugins, themes, and known vulnerabilities",
			Priority:            1,
			Arguments:           []string{"--plugins-detection", "aggressive", "--themes-detection", "aggressive"},
			IntegrateInto:       "hypothesis_board",
			ConfidenceThreshold: 75,
		})
	}

	// SQLi detection (if SQLi hypothesis exists)
	if contains2(action.IdentifiedVulnClasses, "SQL Injection") {
		decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
			Scanner:             "sqlmap",
			Purpose:             "Validate SQL injection signals discovered in active testing",
			Priority:            2,
			Condition:           "Only after manual SQLi signal detected",
			IntegrateInto:       "finding_submit",
			ConfidenceThreshold: 85,
		})
	}

	// XSS detection (dalfox)
	if contains2(action.IdentifiedVulnClasses, "XSS") || contains2(action.IdentifiedVulnClasses, "Reflection") {
		decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
			Scanner:             "dalfox",
			Purpose:             "Detect reflected and DOM-based XSS vulnerabilities",
			Priority:            2,
			IntegrateInto:       "finding_submit",
			ConfidenceThreshold: 80,
		})
	}

	// General nuclei templates for known CVEs
	decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
		Scanner:             "nuclei",
		Purpose:             "Validate known CVEs and security misconfigurations",
		Priority:            3,
		Arguments:           []string{"-tags", "cve,exposure,misconfig"},
		IntegrateInto:       "hypothesis_board",
		ConfidenceThreshold: 70,
	})

	return decision
}

// orchestrateAmplification determines final scanner runs for validation
func orchestrateAmplification(action ScanOrchestratorAction) *ScanOrchestratorDecision {
	decision := &ScanOrchestratorDecision{
		Phase:            "amplification",
		Reasoning:        "Amplify existing findings with scanners to maximize validation",
		TimelineEstimate: "10-20 minutes",
	}

	// Comprehensive nuclei scan with all templates
	decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
		Scanner:             "nuclei",
		Purpose:             "Run comprehensive security checks with latest templates",
		Priority:            1,
		Arguments:           []string{"-severity", "high,critical,medium"},
		IntegrateInto:       "finding_submit",
		ConfidenceThreshold: 75,
	})

	// Nmap for service enumeration (if network services detected)
	if contains2(action.DetectedTechnologies, "Apache") || contains2(action.DetectedTechnologies, "Nginx") {
		decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
			Scanner:             "nmap",
			Purpose:             "Service versioning and fingerprinting for known CVEs",
			Priority:            2,
			Arguments:           []string{"-sV", "--script", "vuln"},
			IntegrateInto:       "evidence_record",
			ConfidenceThreshold: 70,
		})
	}

	// Searchsploit for version-based vulnerability lookup
	decision.ScannersToRun = append(decision.ScannersToRun, ScannerDecision{
		Scanner:             "searchsploit",
		Purpose:             "Find known exploits for identified software versions",
		Priority:            2,
		Condition:           "After version detection is complete",
		IntegrateInto:       "finding_submit",
		ConfidenceThreshold: 60,
	})

	return decision
}

// Helper function
func contains2(arr []string, item string) bool {
	for _, v := range arr {
		if v == item {
			return true
		}
	}
	return false
}
