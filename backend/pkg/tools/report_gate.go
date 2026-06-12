package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

type reportGateTool struct {
	store *onexStateStore
}

func NewReportGateTool(flowID int64, dataDir string) Tool {
	return &reportGateTool{store: newONEXStateStore(flowID, dataDir)}
}

func (t *reportGateTool) IsAvailable() bool {
	return t.store != nil
}

func (t *reportGateTool) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != ReportGateToolName {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	var action ReportGateAction
	if err := decodeLooseJSONObject(args, &action); err != nil {
		return "", fmt.Errorf("failed to unmarshal report gate action: %w", err)
	}

	var surface AttackSurfaceMap
	var hypotheses []Hypothesis
	var evidence []Evidence
	var findings []Finding

	_ = t.store.load("attack_surface.json", &surface)
	_ = t.store.load("hypotheses.json", &hypotheses)
	_ = t.store.load("evidence.json", &evidence)
	_ = t.store.load("findings.json", &findings)

	confirmed, probable, informational := classifyFindings(findings, evidence)
	testedNoEvidence, blockedSkipped, nextManualChecks := summarizeHypothesisCoverage(hypotheses, evidence)

	report := PentestReport{
		Target:                   surface.Target,
		Scope:                    "authorized test scope",
		Mode:                     defaultValue(action.Mode, "full_report"),
		Technologies:             surface.Technologies,
		AttackSurface:            &surface,
		HypothesesTested:         hypotheses,
		ConfirmedVulnerabilities: confirmed,
		ProbableVulnerabilities:  probable,
		InformationalFindings:    informational,
		TestedNoEvidence:         testedNoEvidence,
		BlockedSkipped:           blockedSkipped,
		Evidence:                 evidence,
		NextManualChecks:         nextManualChecks,
		GeneratedAt:              time.Now().UTC().Format(time.RFC3339),
		ScanStatus:               inferScanStatus(action.Mode, confirmed, probable, blockedSkipped, hypotheses, evidence, &surface),
	}

	if strings.EqualFold(action.OutputFormat, "json") {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return "", err
		}
		return string(data), nil
	}

	var builder strings.Builder
	builder.WriteString("ONEX MYTHOS WEB PENTEST REPORT\n\n")
	builder.WriteString(fmt.Sprintf("TARGET: %s\n", report.Target))
	builder.WriteString(fmt.Sprintf("MODE: %s\n", report.Mode))
	builder.WriteString(fmt.Sprintf("SCAN STATUS: %s\n", report.ScanStatus))
	builder.WriteString(fmt.Sprintf("TECH FINGERPRINT: %s\n", strings.Join(report.Technologies, ", ")))
	if report.AttackSurface != nil {
		builder.WriteString(fmt.Sprintf("ATTACK SURFACE: forms=%d apis=%d admin_paths=%d hypotheses=%d\n",
			len(report.AttackSurface.Forms),
			len(report.AttackSurface.APIRoutes),
			len(report.AttackSurface.AdminPaths),
			len(report.HypothesesTested),
		))
	}
	builder.WriteString("\nCONFIRMED VULNERABILITIES:\n")
	writeFindingSection(&builder, report.ConfirmedVulnerabilities, true)
	builder.WriteString("\nLIKELY VULNERABILITIES:\n")
	writeFindingSection(&builder, report.ProbableVulnerabilities, false)
	builder.WriteString("\nINFORMATIONAL FINDINGS:\n")
	writeFindingSection(&builder, report.InformationalFindings, false)
	builder.WriteString("\nTESTED NO EVIDENCE:\n")
	writeStringSection(&builder, report.TestedNoEvidence)
	builder.WriteString("\nBLOCKED / SKIPPED:\n")
	writeStringSection(&builder, report.BlockedSkipped)
	builder.WriteString("\nNEXT ATTACK PATHS:\n")
	writeStringSection(&builder, report.NextManualChecks)

	_ = ctx
	return builder.String(), nil
}

func inferScanStatus(mode string, confirmed, probable []Finding, blocked []string, hypotheses []Hypothesis, evidence []Evidence, surface *AttackSurfaceMap) string {
	if mode == "blocked_by_environment" {
		return "blocked"
	}
	if len(blocked) > 0 && len(confirmed) == 0 && len(probable) == 0 {
		return "partial"
	}
	if hasOpenHypotheses(hypotheses) {
		return "partial"
	}
	if !hasGroundedReportProgress(evidence, surface) {
		return "partial"
	}
	return "completed"
}

func hasOpenHypotheses(hypotheses []Hypothesis) bool {
	for _, hypothesis := range hypotheses {
		switch strings.ToLower(strings.TrimSpace(hypothesis.Status)) {
		case "hypothesis", "testing", "probable":
			return true
		}
	}
	return false
}

func hasGroundedReportProgress(evidence []Evidence, surface *AttackSurfaceMap) bool {
	for _, item := range evidence {
		if evidenceRepresentsValidatedRun(item) {
			return true
		}
	}
	if surface == nil {
		return false
	}
	return len(surface.Technologies) > 0 ||
		len(surface.Forms) > 0 ||
		len(surface.AuthFlows) > 0 ||
		len(surface.APIRoutes) > 0 ||
		len(surface.AdminPaths) > 0
}

func classifyFindings(findings []Finding, evidence []Evidence) ([]Finding, []Finding, []Finding) {
	confirmed := make([]Finding, 0, len(findings))
	probable := make([]Finding, 0, len(findings))
	informational := make([]Finding, 0, len(findings))

	for _, finding := range findings {
		normalized := validateFindingSubmission(FindingSubmitAction{
			Title:        finding.Title,
			Severity:     finding.Severity,
			Class:        finding.Class,
			Endpoint:     finding.Endpoint,
			Method:       finding.Method,
			Parameter:    finding.Parameter,
			Payload:      finding.Payload,
			EvidenceIDs:  finding.EvidenceIDs,
			Confidence:   finding.Confidence,
			Type:         finding.Type,
			Impact:       finding.Impact,
			Reproduction: finding.Reproduction,
			Remediation:  finding.Remediation,
			References:   finding.References,
		}, evidence)
		normalized.ID = finding.ID
		normalized.SubmittedAt = finding.SubmittedAt

		switch normalized.Type {
		case "confirmed":
			confirmed = append(confirmed, normalized)
		case "probable":
			probable = append(probable, normalized)
		default:
			informational = append(informational, normalized)
		}
	}

	return confirmed, probable, informational
}

func summarizeHypothesisCoverage(hypotheses []Hypothesis, evidence []Evidence) ([]string, []string, []string) {
	testedNoEvidence := make([]string, 0, len(hypotheses))
	blocked := make([]string, 0, len(hypotheses))
	nextManualChecks := make([]string, 0, len(hypotheses))

	for _, hypothesis := range hypotheses {
		entry := fmt.Sprintf("%s | %s %s | confidence=%d", hypothesis.VulnerabilityClass, hypothesis.Method, hypothesis.Endpoint, hypothesis.Confidence)
		switch strings.ToLower(strings.TrimSpace(hypothesis.Status)) {
		case "eliminated":
			testedNoEvidence = append(testedNoEvidence, entry)
		case "probable", "hypothesis", "testing":
			nextManualChecks = append(nextManualChecks, entry)
		}
		if strings.TrimSpace(hypothesis.NextAction) != "" {
			nextManualChecks = append(nextManualChecks, hypothesis.NextAction)
		}
	}

	for _, item := range evidence {
		notes := strings.ToLower(strings.TrimSpace(item.Notes))
		if strings.Contains(notes, "blocked") || strings.Contains(notes, "tool unavailable") || strings.Contains(notes, "environment limitation") {
			blocked = append(blocked, fmt.Sprintf("%s | %s", item.ToolUsed, strings.TrimSpace(item.Notes)))
		}
	}

	return uniqueStrings(testedNoEvidence), uniqueStrings(blocked), sortAndUnique(nextManualChecks)
}

func writeFindingSection(builder *strings.Builder, findings []Finding, includeValidation bool) {
	if len(findings) == 0 {
		builder.WriteString("- none\n")
		return
	}
	for _, finding := range findings {
		line := fmt.Sprintf("- [%s] %s | %s %s", finding.Severity, finding.Title, finding.Method, finding.Endpoint)
		if finding.Parameter != "" {
			line += fmt.Sprintf(" | parameter=%s", finding.Parameter)
		}
		line += fmt.Sprintf(" | confidence=%d", finding.Confidence)
		if includeValidation && len(finding.EvidenceIDs) > 0 {
			line += fmt.Sprintf(" | evidence=%s", strings.Join(finding.EvidenceIDs, ","))
		}
		if includeValidation && finding.Reproduction != "" {
			line += fmt.Sprintf(" | repro=%s", finding.Reproduction)
		}
		if finding.ValidationNote != "" {
			line += fmt.Sprintf(" | note=%s", finding.ValidationNote)
		}
		builder.WriteString(line + "\n")
	}
}

func writeStringSection(builder *strings.Builder, values []string) {
	if len(values) == 0 {
		builder.WriteString("- none\n")
		return
	}
	for _, value := range values {
		builder.WriteString("- " + value + "\n")
	}
}

func sortAndUnique(values []string) []string {
	values = uniqueStrings(values)
	sort.Strings(values)
	return values
}
