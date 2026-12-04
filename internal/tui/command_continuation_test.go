package tui

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A needs-review investigation must not own the next raw command. The previous
// turn's stage/evidence is not a lock on the new turn: a new execution
// objective starts its own task, so its own shape decides the offered tools.
func TestShellCommandStartsANewTaskAfterNeedsReviewInvestigation(t *testing.T) {
	current := TaskResume{
		ID:          "task-investigation",
		Objective:   "Investigate this project and analyze what this project is about?",
		Status:      "NEEDS_REVIEW",
		Role:        "fuzz",
		HasContract: true,
		Contract:    buildIntent("Investigate this project and analyze what this project is about?"),
	}
	const command = `python3 -m http.server 8765 & open -a "Google Chrome" http://127.0.0.1:8765/`
	next := workspace.BuildIntentContract(command)
	decision, owned := taskTurnDecision(current, command, "build", next)
	if owned {
		t.Fatalf("command was attached to the investigation task by %q", decision)
	}
	if next.Kind != contract.ObjectiveExecution || !next.DirectCommand {
		t.Fatalf("command contract = %+v, want a direct execution", next)
	}
}
