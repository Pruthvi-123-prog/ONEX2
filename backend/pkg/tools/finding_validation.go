package tools

import (
	"fmt"
	"slices"
	"strings"
)

const confirmedFindingConfidenceThreshold = 80

type evidenceAssessment struct {
	hasProof         bool
	hasLocalEvidence bool
	hasValidatedRun  bool
	searchOnly       bool
	blockedOnly      bool
}

func validateFindingSubmission(action FindingSubmitAction, evidenceList []Evidence) Finding {
	resolvedEvidence := resolveEvidenceByIDs(evidenceList, action.EvidenceIDs)
	assessment := assessEvidence(resolvedEvidence)
	normalizedType, validationStatus, validationNote := normalizeFindingType(action, assessment)

	return Finding{
		Title:            strings.TrimSpace(action.Title),
		Severity:         strings.TrimSpace(action.Severity),
		Class:            strings.TrimSpace(action.Class),
		Endpoint:         strings.TrimSpace(action.Endpoint),
		Method:           strings.ToUpper(strings.TrimSpace(action.Method)),
		Parameter:        strings.TrimSpace(action.Parameter),
		Payload:          strings.TrimSpace(action.Payload),
		EvidenceIDs:      uniqueStrings(action.EvidenceIDs),
		Confidence:       action.Confidence,
		Type:             normalizedType,
		Impact:           strings.TrimSpace(action.Impact),
		Reproduction:     strings.TrimSpace(action.Reproduction),
		Remediation:      strings.TrimSpace(action.Remediation),
		References:       uniqueStrings(action.References),
		ValidationStatus: validationStatus,
		ValidationNote:   validationNote,
	}
}

func mergeFinding(existing Finding, incoming Finding) Finding {
	if findingTypeRank(incoming.Type) > findingTypeRank(existing.Type) {
		existing.Type = incoming.Type
	}
	if incoming.Confidence > existing.Confidence {
		existing.Confidence = incoming.Confidence
	}
	if strings.TrimSpace(existing.ValidationStatus) == "" || incoming.ValidationStatus == "validated" {
		existing.ValidationStatus = incoming.ValidationStatus
	}
	if strings.TrimSpace(existing.ValidationNote) == "" || existing.ValidationStatus != "validated" {
		existing.ValidationNote = incoming.ValidationNote
	}
	existing.EvidenceIDs = uniqueStrings(append(existing.EvidenceIDs, incoming.EvidenceIDs...))
	existing.References = uniqueStrings(append(existing.References, incoming.References...))

	for _, field := range []*string{
		&existing.Title,
		&existing.Severity,
		&existing.Class,
		&existing.Endpoint,
		&existing.Method,
		&existing.Parameter,
		&existing.Payload,
		&existing.Impact,
		&existing.Reproduction,
		&existing.Remediation,
	} {
		if strings.TrimSpace(*field) == "" {
			switch field {
			case &existing.Title:
				*field = incoming.Title
			case &existing.Severity:
				*field = incoming.Severity
			case &existing.Class:
				*field = incoming.Class
			case &existing.Endpoint:
				*field = incoming.Endpoint
			case &existing.Method:
				*field = incoming.Method
			case &existing.Parameter:
				*field = incoming.Parameter
			case &existing.Payload:
				*field = incoming.Payload
			case &existing.Impact:
				*field = incoming.Impact
			case &existing.Reproduction:
				*field = incoming.Reproduction
			case &existing.Remediation:
				*field = incoming.Remediation
			}
		}
	}

	return existing
}

func resolveEvidenceByIDs(evidenceList []Evidence, ids []string) []Evidence {
	byID := make(map[string]Evidence, len(evidenceList))
	for _, item := range evidenceList {
		byID[item.ID] = item
	}
	resolved := make([]Evidence, 0, len(ids))
	for _, id := range ids {
		if item, ok := byID[id]; ok {
			resolved = append(resolved, item)
		}
	}
	return resolved
}

func assessEvidence(evidenceList []Evidence) evidenceAssessment {
	if len(evidenceList) == 0 {
		return evidenceAssessment{}
	}

	assessment := evidenceAssessment{searchOnly: true, blockedOnly: true}
	for _, item := range evidenceList {
		if !isSearchOnlyEvidence(item) {
			assessment.searchOnly = false
			assessment.hasLocalEvidence = true
		}
		if evidenceRepresentsValidatedRun(item) {
			assessment.hasValidatedRun = true
			assessment.blockedOnly = false
		}
		if evidenceHasProof(item) {
			assessment.hasProof = true
			assessment.hasLocalEvidence = true
			assessment.hasValidatedRun = true
			assessment.blockedOnly = false
		}
	}
	return assessment
}

func evidenceHasProof(item Evidence) bool {
	if strings.TrimSpace(item.ExtractedProof) != "" {
		return true
	}

	strongSignals := []string{
		"payload reflected",
		"sql error",
		"response difference",
		"access granted",
		"authentication bypass",
		"redirect reflected",
		"proof:",
		"confirmed",
	}
	combined := strings.ToLower(strings.Join([]string{
		item.RequestSummary,
		item.Notes,
		item.ExtractedProof,
	}, "\n"))
	for _, signal := range strongSignals {
		if strings.Contains(combined, signal) {
			return true
		}
	}

	return item.ToolUsed == DASTProbeToolName && item.ResponseStatus > 0 && item.ConfidenceContribution >= confirmedFindingConfidenceThreshold
}

func isSearchOnlyEvidence(item Evidence) bool {
	tool := strings.ToLower(strings.TrimSpace(item.ToolUsed))
	switch tool {
	case DuckDuckGoToolName, SearchToolName, "searcher":
		return true
	}
	return strings.Contains(tool, "duckduckgo") || strings.Contains(tool, "search")
}

func evidenceRepresentsValidatedRun(item Evidence) bool {
	combined := strings.ToLower(strings.Join([]string{
		item.RequestSummary,
		item.Notes,
		item.ExtractedProof,
	}, "\n"))
	if strings.Contains(combined, "blocked") || strings.Contains(combined, "tool unavailable") || strings.Contains(combined, "environment limitation") {
		return false
	}
	if item.ResponseStatus > 0 || strings.TrimSpace(item.ExtractedProof) != "" {
		return true
	}
	if strings.TrimSpace(item.RequestSummary) != "" && !isSearchOnlyEvidence(item) {
		return true
	}
	return false
}

func normalizeFindingType(action FindingSubmitAction, assessment evidenceAssessment) (string, string, string) {
	requestedType := strings.ToLower(strings.TrimSpace(action.Type))
	if requestedType == "" {
		requestedType = "probable"
	}

	if requestedType == "confirmed" &&
		action.Confidence >= confirmedFindingConfidenceThreshold &&
		len(action.EvidenceIDs) > 0 &&
		strings.TrimSpace(action.Reproduction) != "" &&
		assessment.hasProof &&
		!assessment.searchOnly {
		return "confirmed", "validated", ""
	}

	if requestedType == "confirmed" {
		return fallbackFindingType(action, assessment), "downgraded", downgradeReason(action, assessment)
	}

	if requestedType == "probable" && assessment.searchOnly {
		return "informational", "downgraded", "search-derived or version-only evidence cannot remain probable without local validation"
	}

	if requestedType == "probable" && !assessment.hasValidatedRun {
		return "informational", "downgraded", "blocked or failed tooling output cannot remain probable without a grounded successful validation path"
	}

	if requestedType == "informational" {
		return "informational", "validated", ""
	}

	if assessment.hasLocalEvidence && assessment.hasValidatedRun {
		return "probable", "validated", ""
	}

	return "informational", "downgraded", "no local validation evidence was provided"
}

func fallbackFindingType(action FindingSubmitAction, assessment evidenceAssessment) string {
	if assessment.hasLocalEvidence && !assessment.searchOnly {
		return "probable"
	}
	return "informational"
}

func downgradeReason(action FindingSubmitAction, assessment evidenceAssessment) string {
	missing := make([]string, 0, 4)
	if action.Confidence < confirmedFindingConfidenceThreshold {
		missing = append(missing, fmt.Sprintf("confidence below %d", confirmedFindingConfidenceThreshold))
	}
	if len(action.EvidenceIDs) == 0 {
		missing = append(missing, "missing evidence_ids")
	}
	if strings.TrimSpace(action.Reproduction) == "" {
		missing = append(missing, "missing reproduction steps")
	}
	if !assessment.hasProof {
		missing = append(missing, "no proof-bearing evidence")
	}
	if assessment.searchOnly {
		missing = append(missing, "search-only evidence")
	}
	if len(missing) == 0 {
		return "finding downgraded because confirmation requirements were not met"
	}
	return "finding downgraded: " + strings.Join(missing, ", ")
}

func findingSignature(f Finding) string {
	return strings.ToLower(strings.Join([]string{
		strings.TrimSpace(f.Class),
		strings.TrimSpace(f.Endpoint),
		strings.TrimSpace(f.Method),
		strings.TrimSpace(f.Parameter),
		strings.TrimSpace(f.Payload),
	}, "|"))
}

func findingTypeRank(findingType string) int {
	switch strings.ToLower(strings.TrimSpace(findingType)) {
	case "confirmed":
		return 3
	case "probable":
		return 2
	case "informational":
		return 1
	default:
		return 0
	}
}

func uniqueStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || slices.Contains(result, value) {
			continue
		}
		result = append(result, value)
	}
	return result
}
