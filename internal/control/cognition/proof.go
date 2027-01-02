package cognition

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// BuildProofPlan derives the diff-scoped proof ledger for one projection.
//
// The change class comes from the request plus the actual changed paths; the
// obligations are tailored to that class. Read-after-edit is scoped to the
// actual diff only: a post-mutation read of a changed path or a passing check
// after the change satisfies it, and unchanged files are never part of the
// scope. Every value is derived from observed evidence and tool results, never
// from model prose.
func BuildProofPlan(shape TaskShape, evidence *EvidenceState, execution ExecutionState, turns []agent.Turn) contract.ProofPlan {
	classes := contract.ChangeClasses(shape.Objective, execution.MutatedPaths, shape.Verification)
	plan := contract.ProofPlan{Classes: classes}
	final := agent.SummarizeFinalEvidence(turns)
	primary := classes[0]
	changed := append([]string(nil), execution.MutatedPaths...)

	for _, kind := range contract.ProofObligations(classes, len(shape.Verification) > 0) {
		status := contract.ProofStatus{Kind: kind, Class: primary}
		switch kind {
		case contract.ProofReadAfterEdit:
			status.Scope = changed
			switch {
			case !execution.Mutated:
				status.Satisfied = true
				status.Detail = "no change observed yet"
			case execution.VerifiedAfterMutation:
				status.Satisfied = true
				status.Detail = "a passing check followed the actual diff"
			default:
				unread := unreadChangedPaths(evidence, changed)
				if len(unread) == 0 && len(changed) > 0 {
					status.Satisfied = true
					status.Detail = "the actual diff was read after the last edit"
				} else if len(unread) == 0 {
					status.Satisfied = true
					status.Detail = "the change is not attributable to a path; the check still owns verification"
				} else {
					status.Detail = "the actual diff path(s) were not observed after the last edit: " + strings.Join(unread, ", ")
				}
			}
		case contract.ProofCheckAfterChange:
			switch {
			case !execution.Mutated && shape.Kind != contract.ObjectiveExecution:
				status.Satisfied = true
				status.Detail = "no change observed yet"
			case shape.Kind == contract.ObjectiveExecution && execution.LastExecution >= 0:
				status.Satisfied = execution.VerifiedAfterExecution
				if !status.Satisfied {
					status.Detail = "no successful check followed the requested execution"
				}
			default:
				status.Satisfied = execution.VerifiedAfterMutation
				if !status.Satisfied {
					status.Detail = "no successful check followed the actual diff"
				}
			}
		case contract.ProofOracleIndependence:
			if len(final.OracleFits) > 0 {
				fit := final.OracleFits[0]
				status.Scope = appendUnique(status.Scope, fit.Path)
				status.Detail = "the repair diff appears to hardcode the failing check's oracle value (input " +
					fit.Actual + ", expected " + fit.Expected + ") at " + fit.Path + ": " + fit.Line
			} else {
				status.Satisfied = true
				status.Detail = "the repair diff does not hardcode the failing check's oracle values"
			}
		case contract.ProofConsoleClean:
			status.Class = contract.ChangeUIBrowser
			if len(final.ConsoleErrors) > 0 {
				status.Detail = "structured console errors were observed: " + final.ConsoleErrors[0]
			} else {
				status.Satisfied = true
				status.Detail = "no structured console errors were captured"
			}
		case contract.ProofHTTPStatus:
			status.Class = contract.ChangeAPIContract
			status.Satisfied = true
			status.Detail = "no non-2xx HTTP observation was captured"
			for _, check := range final.Checks {
				if check.HTTPStatus == 0 {
					continue
				}
				status.Scope = appendUnique(status.Scope, check.Target)
				status.Satisfied = check.HTTPStatus >= 200 && check.HTTPStatus < 300
				status.Detail = check.Target + " returned HTTP " + itoa(check.HTTPStatus)
			}
		case contract.ProofExitStatus:
			status.Class = contract.ChangeCLIRaceBench
			status.Satisfied = true
			status.Detail = "no non-zero exit code was captured"
			for _, check := range final.Checks {
				if check.ExitCode == nil {
					continue
				}
				status.Satisfied = *check.ExitCode == 0
				status.Detail = check.Target + " exited with code " + itoa(*check.ExitCode)
			}
		case contract.ProofPerformanceBaseline:
			// No current capability measures timing or resource baselines. The
			// obligation is reported as a limitation, never fabricated.
			status.Limitation = true
			status.Detail = "no runtime capability produces a timing or resource baseline; report the limitation instead of fabricating one"
		default:
			status.Satisfied = true
		}
		plan.Obligations = append(plan.Obligations, status)
	}
	return plan
}

// unreadChangedPaths returns the actual diff paths that have neither a
// post-mutation read nor a complete-read credit after the mutation.
func unreadChangedPaths(evidence *EvidenceState, paths []string) []string {
	if evidence == nil {
		return append([]string(nil), paths...)
	}
	var unread []string
	for _, raw := range paths {
		path := cleanPath(raw)
		if path == "" {
			continue
		}
		mutationSeq := evidence.LastMutationSeq[path]
		if mutationSeq <= 0 {
			continue
		}
		if item, ok := evidence.Find("file:" + path); ok &&
			item.Seq > mutationSeq && item.Status != StatusConflicting &&
			item.Status != StatusRequired && item.Status != StatusUnknown &&
			strings.TrimSpace(item.Value) != "" {
			continue
		}
		if evidence.CompleteReadSeq[path] > mutationSeq {
			continue
		}
		unread = append(unread, path)
	}
	return unread
}

// blockingProofMissing returns the obligations that must hold the task at the
// verification stage: a captured console error or non-2xx HTTP observation is
// a concrete missing proof of the change class, and a diff with no
// verification contract and no post-edit read still owes its diff-scoped
// read-after-edit proof. A performance baseline is a reported limitation, not
// a missing proof.
func blockingProofMissing(plan contract.ProofPlan, shape TaskShape) []contract.ProofStatus {
	var missing []contract.ProofStatus
	for _, obligation := range plan.Obligations {
		if obligation.Satisfied || obligation.Limitation {
			continue
		}
		switch obligation.Kind {
		case contract.ProofConsoleClean, contract.ProofHTTPStatus, contract.ProofOracleIndependence:
			missing = append(missing, obligation)
		case contract.ProofReadAfterEdit:
			if len(shape.Verification) == 0 {
				missing = append(missing, obligation)
			}
		}
	}
	return missing
}

// applyProofPlan downgrades a would-be sufficient verdict when a class-specific
// proof is missing. It never widens authority and never overrides a terminal
// block that owns its own reason.
func applyProofPlan(shape TaskShape, suff Sufficiency, plan contract.ProofPlan) Sufficiency {
	missing := blockingProofMissing(plan, shape)
	if len(missing) == 0 || suff.Kind != BlockNone {
		return suff
	}
	if suff.State == Sufficient || suff.Stage == StageComplete || suff.Stage == StageAnswer {
		suff.State = Insufficient
		suff.Stage = StageVerify
		suff.Conclusion = nil
	}
	for _, gap := range missing {
		key := "proof:" + string(gap.Kind)
		if !containsString(suff.Missing, key) {
			suff.Missing = append(suff.Missing, key)
		}
		if gap.Detail != "" {
			suff.Reasons = append(suff.Reasons, gap.Detail)
		}
		suff.Next = append(suff.Next, proofNextEvidence(gap.Kind))
	}
	return suff
}

// proofNextEvidence names the concrete observation that closes one proof
// obligation.
func proofNextEvidence(kind contract.ProofKind) string {
	switch kind {
	case contract.ProofConsoleClean:
		return "fix the structured console error and re-run the browser/verify observation"
	case contract.ProofHTTPStatus:
		return "fix the non-2xx response and re-run the HTTP verification"
	case contract.ProofOracleIndependence:
		return "replace the hardcoded oracle literal with the general behavior (or report the impossible check), then re-run the check"
	case contract.ProofReadAfterEdit:
		return "read the changed path after the edit or run the authoritative check on the actual diff"
	case contract.ProofExitStatus:
		return "fix the non-zero exit and re-run the command"
	case contract.ProofPerformanceBaseline:
		return "report that no capability measures the timing baseline; do not fabricate a measurement"
	default:
		return "establish the missing proof before reporting the change"
	}
}
