package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// The check capability reports the same successful verification a command
// does, so the durable ledger must fold it as verification evidence. If it
// falls through to the generic tool branch, the change can never satisfy the
// contract's verification requirement even though the suite passed.
func TestCheckToolPassIsVerificationEvidence(t *testing.T) {
	shape := bareFileShape()
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-1", "internal/update/changelog.json", "{}"),
		mutationTurn("edit-1", "internal/update/changelog.json"),
		{Results: []agent.ToolOutcome{{
			CallID: "check-1", ToolName: "check",
			Args: map[string]any{"mode": "run"},
			Result: agent.Result{
				Text:     "checks: PASS (1 checks · go)\n- test go test ./...: PASS 2.9s",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "go test ./...",
					Check:   contract.CheckTest,
					Class:   agent.VerificationTest,
				},
				Details: map[string]any{"status": "PASS", "mode": "run"},
			},
		}}},
	})
	execution := ExecutionFromEvidence(state)
	if len(execution.Verifications) == 0 || !execution.VerifiedAfterMutation {
		t.Fatalf("check PASS was not recorded as verification after the change: %+v", execution)
	}
	if missingRequirement(state, execution, "verification") {
		t.Fatalf("the verification requirement stayed missing after check PASS: %+v", execution)
	}
}
