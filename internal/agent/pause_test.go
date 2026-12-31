package agent

import (
	"strings"
	"testing"
)

// failingAssert builds one failing browser_live assertion outcome.
func failingAssert(selector, observed string) ToolOutcome {
	return ToolOutcome{
		ToolName: "browser_live",
		Args:     map[string]any{"operation": "assert", "selector": selector},
		Result: Result{
			Text:    "ASSERT FAIL",
			IsError: true,
			Details: map[string]any{
				"operation": "assert",
				"verdict":   "FAIL",
				"url":       "http://127.0.0.1:8765/index.html",
				"selector":  selector,
				"kind":      "text_contains",
				"found":     true,
				"observed":  observed,
				"expected":  "Waiting…",
			},
		},
	}
}

// A verification pause whose failed assertions observed the same live element
// in two different states is a timing flake; a stable wrong value remains a
// contract gap.
func TestClassifyPauseSeparatesTimingFlakeFromStableGap(t *testing.T) {
	verification := &RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
	}
	moving := []Turn{{Results: []ToolOutcome{
		failingAssert("#actionText", "HOOK IT!"),
		failingAssert("#actionText", "Cast Line"),
	}}}
	if got := ClassifyPause(verification, "", moving); got != PauseCauseFlake {
		t.Fatalf("moving state cause = %q, want %q", got, PauseCauseFlake)
	}
	stable := []Turn{{Results: []ToolOutcome{
		failingAssert("#actionText", "Cast Line"),
		failingAssert("#actionText", "Cast Line"),
	}}}
	if got := ClassifyPause(verification, "", stable); got != PauseCauseContractIssue {
		t.Fatalf("stable failure cause = %q, want %q", got, PauseCauseContractIssue)
	}
}

// An environment blocker is a prerequisite gap even when it reports the
// verification reason code and the same moving observations.
func TestClassifyPauseEnvironmentBlockerIsNotAFlake(t *testing.T) {
	blocked := &RunConclusion{
		Status:  ConclusionUnresolved,
		Reason:  ConclusionVerificationNotEstablished,
		Summary: "environment blocker: missing pre-existing path package.json",
	}
	moving := []Turn{{Results: []ToolOutcome{
		failingAssert("#actionText", "HOOK IT!"),
		failingAssert("#actionText", "Cast Line"),
	}}}
	if got := ClassifyPause(blocked, "", moving); got != PauseCauseContractIssue {
		t.Fatalf("environment blocker cause = %q, want %q", got, PauseCauseContractIssue)
	}
}

// A missing runner or required capability is a capability gap: no retry with
// the same runtime can close it. A refused proposal is a control decision and
// stays a contract question.
func TestClassifyPauseCapabilityGapIsNotContractIssue(t *testing.T) {
	blocked := &RunConclusion{
		Status:  ConclusionBlockedEnvironment,
		Reason:  ConclusionEnvironmentBlocked,
		Summary: "no headless browser is available",
	}
	if got := ClassifyPause(blocked, "", nil); got != PauseCauseCapabilityGap {
		t.Fatalf("blocked environment cause = %q, want %q", got, PauseCauseCapabilityGap)
	}
	verification := &RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
	}
	envFailure := []Turn{{Results: []ToolOutcome{{
		ToolName: "browser_live",
		Result: Result{
			Text:         "no headless browser is available",
			FailureClass: ToolFailureEnvironmentUnavailable,
			IsError:      true,
		},
	}}}}
	if got := ClassifyPause(verification, "", envFailure); got != PauseCauseCapabilityGap {
		t.Fatalf("environment failure cause = %q, want %q", got, PauseCauseCapabilityGap)
	}
	refused := []Turn{{Results: []ToolOutcome{{
		ToolName: "browser_live",
		Result: Result{
			Text:              "browser_live is not offered in this stage",
			FailureClass:      ToolFailureCapabilityUnavailable,
			IsError:           true,
			CandidateRejected: true,
		},
	}}}}
	if got := ClassifyPause(verification, "", refused); got != PauseCauseContractIssue {
		t.Fatalf("refused proposal cause = %q, want %q", got, PauseCauseContractIssue)
	}
}

// The durable conclusion's reason is authoritative: an incomplete call is its
// own cause, and another reason is not relabeled by a raw reason string.
func TestClassifyPauseIncompleteCallIsItsOwnCause(t *testing.T) {
	incomplete := &RunConclusion{Status: ConclusionUnresolved, Reason: ConclusionToolCallIncomplete}
	if got := ClassifyPause(incomplete, "TOOL_CALL_INCOMPLETE", nil); got != PauseCauseIncompleteCall {
		t.Fatalf("incomplete call cause = %q, want %q", got, PauseCauseIncompleteCall)
	}
	verification := &RunConclusion{Status: ConclusionUnresolved, Reason: ConclusionVerificationNotEstablished}
	if got := ClassifyPause(verification, "argument json is incomplete", nil); got != PauseCauseContractIssue {
		t.Fatalf("authoritative conclusion cause = %q, want %q", got, PauseCauseContractIssue)
	}
}

// The label keeps the durable artifact slice complete while bounding the one
// rendered line.
func TestPauseHandoffLabelBoundsArtifacts(t *testing.T) {
	handoff := PauseHandoff{
		VerifiedArtifacts:     []string{"a.go", "b.go", "c.go", "d.go", "e.go"},
		MissingProofReason:    PauseCauseFlake,
		MinimalResumeSelector: "/task resume 47dffc8c",
	}
	label := handoff.Label()
	for _, want := range []string{"Proof gap: flake", "Verified: a.go, b.go, c.go, d.go (+1)", "Resume: /task resume 47dffc8c"} {
		if !strings.Contains(label, want) {
			t.Fatalf("label = %q, want %q", label, want)
		}
	}
	if got := (PauseHandoff{}).Label(); got != "" {
		t.Fatalf("empty handoff label = %q, want empty", got)
	}
}

// A review reason that uses the verb form ("verified") still names a
// verification pause, so an answer-review rejection after a moving-target
// failure keeps the flake cause instead of collapsing to a contract gap. A
// non-verification reason stays a contract issue even with the same turns.
func TestClassifyPauseAcceptsVerbFormVerificationReason(t *testing.T) {
	moving := []Turn{{Results: []ToolOutcome{
		failingAssert("#actionText", "HOOK IT!"),
		failingAssert("#actionText", "Cast Line"),
	}}}
	verificationReason := "the changed source implements stateful UI controls (app.js) but no live interaction assertion verified their state transition"
	if got := ClassifyPause(nil, verificationReason, moving); got != PauseCauseFlake {
		t.Fatalf("verb-form verification reason cause = %q, want %q", got, PauseCauseFlake)
	}
	unrelated := "the answer claims a file that was not read in this run"
	if got := ClassifyPause(nil, unrelated, moving); got != PauseCauseContractIssue {
		t.Fatalf("unrelated reason cause = %q, want %q", got, PauseCauseContractIssue)
	}
}

// A persisted handoff with an unknown cause is refused instead of silently
// degrading to a contract issue.
func TestRunConclusionValidateRejectsUnknownPauseCause(t *testing.T) {
	conclusion := RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
		Pause:  &PauseHandoff{MissingProofReason: "mystery"},
	}
	if err := conclusion.Validate(); err == nil {
		t.Fatal("unknown pause cause was accepted")
	}
}
