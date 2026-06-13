package providers

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pentagi/pkg/tools"
)

const (
	scanFamilyFailurePivot     = 4
	scanFamilyFailureExhaust   = 6
	scanFinishPressureCalls    = 28
	scanFinishPressureFailures = 16
)

type scanAttemptTracker struct {
	startedAt        time.Time
	familyAttempts   map[string]int
	familyFailures   map[string]int
	failurePatterns  map[string]map[string]int
	exhausted        map[string]struct{}
	totalCalls       int
	totalFailures    int
	lastFamily       string
	lastFailureType  string
	lastAttemptIndex int
}

type scanAttemptDecision struct {
	TacticFamily           string
	FailureType            string
	AttemptNumber          int
	FamilyExhausted        bool
	Block                  bool
	RecommendedNextMethods []string
	Instruction            string
}

func newScanAttemptTracker() *scanAttemptTracker {
	return &scanAttemptTracker{
		startedAt:       time.Now(),
		familyAttempts:  map[string]int{},
		familyFailures:  map[string]int{},
		failurePatterns: map[string]map[string]int{},
		exhausted:       map[string]struct{}{},
	}
}

func (sat *scanAttemptTracker) beforeTerminal(args json.RawMessage) scanAttemptDecision {
	action := terminalActionFromArgs(args)
	family := classifyScanTactic(action.Input)
	if family == "" {
		family = "unknown"
	}

	if _, ok := sat.exhausted[family]; ok {
		return scanAttemptDecision{
			TacticFamily:           family,
			AttemptNumber:          sat.familyAttempts[family] + 1,
			FamilyExhausted:        true,
			Block:                  true,
			RecommendedNextMethods: recommendedScanMethods(action.Input, sat.lastFailureType),
			Instruction: fmt.Sprintf(
				"EXHAUST_TACTIC: %s is exhausted for this subtask. Do not execute another %s command. Pivot to the recommended alternatives or report blocked evidence.",
				family,
				family,
			),
		}
	}

	return scanAttemptDecision{TacticFamily: family}
}

func (sat *scanAttemptTracker) afterTerminal(args json.RawMessage, result string) scanAttemptDecision {
	action := terminalActionFromArgs(args)
	family := classifyScanTactic(action.Input)
	if family == "" {
		family = "unknown"
	}

	sat.totalCalls++
	sat.familyAttempts[family]++
	sat.lastFamily = family
	sat.lastAttemptIndex = sat.familyAttempts[family]

	failureType := classifyTerminalFailure(action.Input, result)
	sat.lastFailureType = failureType
	decision := scanAttemptDecision{
		TacticFamily:  family,
		FailureType:   failureType,
		AttemptNumber: sat.familyAttempts[family],
	}

	if failureType != "" {
		sat.totalFailures++
		sat.familyFailures[family]++
		if sat.failurePatterns[family] == nil {
			sat.failurePatterns[family] = map[string]int{}
		}
		sat.failurePatterns[family][failureType]++
		decision.RecommendedNextMethods = recommendedScanMethods(action.Input, failureType)
	}

	sameFailureCount := sat.failurePatterns[family][failureType]
	switch failures := sat.familyFailures[family]; {
	case failureType != "" && sameFailureCount >= scanFamilyFailureExhaust:
		sat.exhausted[family] = struct{}{}
		decision.FamilyExhausted = true
		decision.Instruction = fmt.Sprintf(
			"EXHAUST_TACTIC: %s repeated failure pattern %q %d times. Stop retrying corrections in this family and pivot to another verified method or report the blocker.",
			family,
			failureType,
			sameFailureCount,
		)
	case failures >= scanFamilyFailureExhaust*2:
		// Safety net only: a family is exhausted by DISTINCT failures (not the same
		// pattern) only when the count is very high, so that legitimately varied
		// troubleshooting (timeout, then bad flag, then missing wordlist) does not
		// prematurely kill a recon tool the way a single low threshold used to.
		sat.exhausted[family] = struct{}{}
		decision.FamilyExhausted = true
		decision.Instruction = fmt.Sprintf(
			"EXHAUST_TACTIC: %s has %d operational failures across varied errors. Stop this tactic now; pivot to alternatives or report the blocker.",
			family,
			failures,
		)
	case failureType != "" && sameFailureCount >= scanFamilyFailurePivot:
		decision.Instruction = fmt.Sprintf(
			"PIVOT: %s repeated failure pattern %q %d times. Apply at most one syntax correction, then switch tactics or retrieve engagement memory before trying again.",
			family,
			failureType,
			sameFailureCount,
		)
	case failures >= scanFamilyFailurePivot:
		decision.Instruction = fmt.Sprintf(
			"PIVOT: %s has %d operational failures. Try a different tactic family before any further %s command.",
			family,
			failures,
			family,
		)
	}

	if decision.Instruction == "" && sat.shouldApplyFinishPressure() {
		decision.RecommendedNextMethods = []string{
			"Summarize confirmed and likely evidence gathered so far.",
			"Run one final high-signal validation path only if it directly tests a discovered endpoint or technology.",
			"Produce the final report with Confirmed, Likely, Informational, Tested No Evidence, and Blocked/Skipped sections.",
		}
		decision.Instruction = "REPORT_NOW: execution budget pressure reached without enough progress. Stop broad scanning and convert evidence into a useful report."
	}

	return decision
}

func (sat *scanAttemptTracker) shouldApplyFinishPressure() bool {
	return sat.totalCalls >= scanFinishPressureCalls || sat.totalFailures >= scanFinishPressureFailures
}

func (sat *scanAttemptTracker) summary() string {
	if sat == nil {
		return "No scan attempt tracker is active."
	}

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("total_terminal_calls=%d\n", sat.totalCalls))
	builder.WriteString(fmt.Sprintf("total_operational_failures=%d\n", sat.totalFailures))
	builder.WriteString(fmt.Sprintf("elapsed=%s\n", time.Since(sat.startedAt).Round(time.Second)))
	for family, attempts := range sat.familyAttempts {
		builder.WriteString(fmt.Sprintf(
			"family=%s attempts=%d failures=%d exhausted=%t\n",
			family,
			attempts,
			sat.familyFailures[family],
			sat.isExhausted(family),
		))
	}
	if sat.lastFamily != "" {
		builder.WriteString(fmt.Sprintf(
			"last_family=%s last_failure_type=%s last_attempt_number=%d\n",
			sat.lastFamily,
			sat.lastFailureType,
			sat.lastAttemptIndex,
		))
	}
	return strings.TrimSpace(builder.String())
}

func (sat *scanAttemptTracker) isExhausted(family string) bool {
	_, ok := sat.exhausted[family]
	return ok
}

func (decision scanAttemptDecision) advisory() string {
	if decision.Instruction == "" && !decision.Block && decision.FailureType == "" {
		return ""
	}

	var builder strings.Builder
	builder.WriteString("scan_control\n")
	builder.WriteString(fmt.Sprintf("tactic_family: %s\n", decision.TacticFamily))
	if decision.FailureType != "" {
		builder.WriteString(fmt.Sprintf("failure_type: %s\n", decision.FailureType))
	}
	builder.WriteString(fmt.Sprintf("attempt_number: %d\n", decision.AttemptNumber))
	builder.WriteString(fmt.Sprintf("family_exhausted: %t\n", decision.FamilyExhausted))
	if decision.Instruction != "" {
		builder.WriteString(fmt.Sprintf("instruction: %s\n", decision.Instruction))
	}
	if len(decision.RecommendedNextMethods) > 0 {
		builder.WriteString("recommended_next_methods:\n")
		for _, method := range decision.RecommendedNextMethods {
			builder.WriteString(fmt.Sprintf("- %s\n", method))
		}
	}
	return strings.TrimSpace(builder.String())
}

func terminalActionFromArgs(args json.RawMessage) tools.TerminalAction {
	var action tools.TerminalAction
	_ = json.Unmarshal(args, &action)
	return action
}

func classifyScanTactic(command string) string {
	return tools.TerminalTacticFamily(command)
}

func classifyTerminalFailure(command, result string) string {
	return tools.ClassifyTerminalFailure(command, result)
}

func recommendedScanMethods(command, failureType string) []string {
	methods := tools.TerminalRecommendedNextMethods(command, failureType)
	if len(methods) > 0 {
		return methods
	}
	return []string{
		"Use a different tactic family instead of retrying variants of the same failure.",
		"Summarize evidence and blockers if no high-signal alternative remains.",
	}
}
