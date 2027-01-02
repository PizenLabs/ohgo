package agent

import (
	"strings"
	"testing"
)

// The evidence ledger must keep a code/check error, a missing proof, and an
// infrastructure bottleneck distinguishable without parsing prose.
func TestClassifyGapsSeparatesCodeErrorMissingProofAndEnvironmentBlocked(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		{
			ToolName: "check",
			Result: Result{
				Text:         "checks: FAIL (1 checks · go)\n- test go test ./...: FAIL (exit 1)",
				IsError:      true,
				FailureClass: ToolFailureVerification,
				Details:      map[string]any{"command": "go test ./..."},
			},
		},
		{
			ToolName: "verify",
			Result: Result{
				Text:    "service refused: port already accepting connections",
				IsError: true,
				Refused: true,
				Details: map[string]any{"environmentBlocked": true, "blocker": "port_occupied", "port": 8765},
			},
		},
	}}}
	conclusion := &RunConclusion{
		Status:  ConclusionUnresolved,
		Reason:  ConclusionVerificationNotEstablished,
		Summary: "verification was not established",
	}
	summary := ClassifyGaps(turns, conclusion)
	if summary.CodeErrors != 1 {
		t.Fatalf("CodeErrors = %d, want 1 (%+v)", summary.CodeErrors, summary)
	}
	if summary.EnvironmentBlocked != 1 {
		t.Fatalf("EnvironmentBlocked = %d, want 1 (%+v)", summary.EnvironmentBlocked, summary)
	}
	if summary.MissingProofs != 1 {
		t.Fatalf("MissingProofs = %d, want 1 for the unestablished verification (%+v)", summary.MissingProofs, summary)
	}
	label := summary.Label()
	for _, want := range []string{"code/check error", "missing proof", "environment bottleneck"} {
		if !strings.Contains(label, want) {
			t.Fatalf("label = %q, want %q", label, want)
		}
	}
}

// A structured infrastructure block classifies the pause as
// environment_blocked, not contract_issue, and validates as a durable cause.
func TestClassifyPauseEnvironmentBlockedIsDistinct(t *testing.T) {
	conclusion := &RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
	}
	blocked := []Turn{{Results: []ToolOutcome{{
		ToolName: "verify",
		Result: Result{
			Text:    "service refused: readiness endpoint was already accepting connections",
			IsError: true,
			Refused: true,
			Details: map[string]any{"environmentBlocked": true, "blocker": "port_occupied"},
		},
	}}}}
	if got := ClassifyPause(conclusion, "", blocked); got != PauseCauseEnvironmentBlocked {
		t.Fatalf("cause = %q, want %q", got, PauseCauseEnvironmentBlocked)
	}
	handoff := PauseHandoff{MissingProofReason: PauseCauseEnvironmentBlocked}
	if err := (RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
		Pause:  &handoff,
	}).Validate(); err != nil {
		t.Fatalf("environment_blocked pause cause was rejected: %v", err)
	}
}

// A later failed check supersedes an earlier environment block as the pause
// cause, so a resolved port collision does not keep mislabeling the run.
func TestClassifyPauseLaterFailedCheckSupersedesEnvironmentBlock(t *testing.T) {
	conclusion := &RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
	}
	turns := []Turn{{Results: []ToolOutcome{
		{
			ToolName: "verify",
			Result: Result{
				Text:    "service refused: port occupied",
				IsError: true,
				Refused: true,
				Details: map[string]any{"environmentBlocked": true, "blocker": "port_occupied"},
			},
		},
		{
			ToolName: "verify",
			Result: Result{
				Text:         "check failed: status 500 is not 2xx",
				IsError:      true,
				FailureClass: ToolFailureVerification,
			},
		},
	}}}
	if got := ClassifyPause(conclusion, "", turns); got == PauseCauseEnvironmentBlocked {
		t.Fatalf("cause = %q, want a later check failure to supersede the environment block", got)
	}
}

// The minimal checkpoint summary records changed files, executed verification
// commands, and the classified gaps without copying payloads.
func TestSummarizeTurnsCollectsMinimalCheckpointFacts(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		{
			ToolName: "edit",
			Args:     map[string]any{"path": "game.js"},
			Result: Result{
				Mutates:       true,
				AffectedPaths: []string{"game.js"},
			},
		},
		{
			ToolName: "verify",
			Result: Result{
				Verifies: true,
				Verification: &VerificationEvidence{
					Command: "node scripts/smoke.mjs",
				},
				IsError:      true,
				FailureClass: ToolFailureVerification,
			},
		},
	}}}
	conclusion := &RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
	}
	facts := SummarizeTurns(turns, conclusion)
	if len(facts.ModifiedFiles) != 1 || facts.ModifiedFiles[0] != "game.js" {
		t.Fatalf("ModifiedFiles = %+v, want [game.js]", facts.ModifiedFiles)
	}
	if len(facts.VerificationCommands) != 1 || facts.VerificationCommands[0] != "node scripts/smoke.mjs" {
		t.Fatalf("VerificationCommands = %+v, want the executed command", facts.VerificationCommands)
	}
	if facts.Gaps.CodeErrors != 1 || facts.Gaps.MissingProofs != 1 {
		t.Fatalf("gaps = %+v, want one code error and one missing proof", facts.Gaps)
	}
}

// Attaching gaps to the durable conclusion populates it once and keeps the
// handoff's open-gap list bounded.
func TestAttachGapsPopulatesConclusionAndHandoffLabel(t *testing.T) {
	conclusion := &RunConclusion{
		Status: ConclusionUnresolved,
		Reason: ConclusionVerificationNotEstablished,
	}
	turns := []Turn{{Results: []ToolOutcome{{
		ToolName: "verify",
		Result: Result{
			Text:         "check failed",
			IsError:      true,
			FailureClass: ToolFailureVerification,
		},
	}}}}
	gaps := AttachGaps(conclusion, turns)
	if conclusion.Gaps == nil || conclusion.Gaps.CodeErrors != gaps.CodeErrors {
		t.Fatalf("conclusion gaps = %+v, want %+v", conclusion.Gaps, gaps)
	}
	handoff := PauseHandoff{MissingProofReason: PauseCauseContractIssue, OpenGaps: gaps.Entries}
	if label := handoff.Label(); !strings.Contains(label, "Gaps: 1 code/check error") {
		t.Fatalf("handoff label = %q, want the classified gap counts", label)
	}
}
