package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// failedEditTurn is a workspace edit the runtime refused before execution.
// The tool name is enough for the control plane to classify the attempt, but
// the refusal text is what a real approval rejection looks like.
func failedEditTurn(id, detail string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "edit",
		Args:     map[string]any{"path": "README.md"},
		Result: agent.Result{
			Text:         detail,
			IsError:      true,
			Refused:      true,
			FailureClass: agent.ToolFailureAuthorization,
		},
	}}}
}

// failedShellRewriteTurn is the opaque interpreter shape: the command failed,
// so there is no mutation evidence, but the call was an attempt to change a
// file. Without MutationAttempt it looks like an ordinary failed probe.
func failedShellRewriteTurn(id, detail string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "bash",
		Args:     map[string]any{"command": "python3 - <<'PY'\nopen('README.md','w').write('x')\nPY"},
		Result: agent.Result{
			Text:            detail,
			IsError:         true,
			MutationAttempt: true,
			FailureClass:    agent.ToolFailureCommand,
		},
	}}}
}

// The recorded second task burned nine turns retrying a refused edit and a
// broken shell rewrite, then reported "verification turns" even though no
// check ran. The control plane must stop the failed-action loop first and name
// the actual blocker.
func TestFailedActionsStopBeforeVerificationWindow(t *testing.T) {
	shape := BuildShape(readContract("Update README.md."), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	tools := workingTools()
	turns := []agent.Turn{
		readTurn("read-1", "README.md", "1\t# Project"),
		mutationTurn("edit-1", "README.md"),
	}
	projected := projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
	if projected.Report.Stage != string(StageVerify) {
		t.Fatalf("stage after the change = %q, want verify: %+v", projected.Report.Stage, projected.Report)
	}

	turns = append(turns, failedEditTurn("edit-refused", "approval rejected (approval_rejected): the operation was not approved"))
	projected = projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
	if projected.Report.Terminal {
		t.Fatalf("the first failed edit closed the surface: %+v", projected.Report)
	}
	turns = append(turns, failedShellRewriteTurn("bash-failed", "AssertionError: anchor not found"))
	projected = projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
	if projected.Report.Terminal {
		t.Fatalf("the second failed attempt closed the surface: %+v", projected.Report)
	}
	turns = append(turns, failedEditTurn("edit-refused-2", "approval rejected (approval_rejected): the operation was not approved"))
	projected = projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})

	if !projected.Report.Terminal {
		t.Fatalf("the failed-action loop did not stop: %+v", projected.Report)
	}
	if projected.Report.Stage != string(StageBlocked) {
		t.Fatalf("stage = %q, want blocked: %+v", projected.Report.Stage, projected.Report)
	}
	if strings.Contains(projected.Report.StopReason, "verification turns") {
		t.Fatalf("stop reason misreported a failed edit as a verification wait: %q", projected.Report.StopReason)
	}
	if !strings.Contains(projected.Report.StopReason, "not applied") {
		t.Fatalf("stop reason = %q, want the failed change named", projected.Report.StopReason)
	}
	if projected.Report.VerificationTurns != 0 {
		t.Fatalf("verification turns = %d, want 0 when no check ran", projected.Report.VerificationTurns)
	}
	conclusion := projected.Report.Conclusion
	if conclusion == nil {
		t.Fatal("a terminal failed-action block has no conclusion")
	}
	if conclusion.Reason != agent.ConclusionChangeNotApplied {
		t.Fatalf("conclusion reason = %q, want %q", conclusion.Reason, agent.ConclusionChangeNotApplied)
	}
	if !strings.Contains(strings.ToLower(conclusion.Summary), "no successful verification check") {
		t.Fatalf("conclusion summary = %q, want the check absence stated", conclusion.Summary)
	}
	if len(projected.Tools) != 0 {
		t.Fatalf("the blocked projection still offered %d tool(s)", len(projected.Tools))
	}
}

// A successful edit is new work, not another failed retry. It must reset the
// consecutive failure counter so a model that corrects its anchor can
// continue; the bound must not become a lifetime edit budget.
func TestSuccessfulEditResetsTheFailedActionBound(t *testing.T) {
	shape := BuildShape(readContract("Update README.md."), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	tools := workingTools()
	turns := []agent.Turn{
		readTurn("read-1", "README.md", "1\t# Project"),
		mutationTurn("edit-1", "README.md"),
	}
	projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})

	for i := 0; i < MaxFailedActionTurns-1; i++ {
		turns = append(turns, failedEditTurn("failed-before-"+itoa(i), "old_string not found"))
		projected := projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
		if projected.Report.Terminal {
			t.Fatalf("failed edit %d closed the surface before the bound: %+v", i+1, projected.Report)
		}
	}

	turns = append(turns, mutationTurn("edit-ok", "README.md"))
	projected := projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
	if projected.Report.Terminal {
		t.Fatalf("a successful edit did not reopen the work: %+v", projected.Report)
	}

	for i := 0; i < MaxFailedActionTurns-1; i++ {
		turns = append(turns, failedEditTurn("failed-after-"+itoa(i), "approval rejected"))
		projected = projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
		if projected.Report.Terminal {
			t.Fatalf("failed edit %d after the reset closed too early: %+v", i+1, projected.Report)
		}
	}
	turns = append(turns, failedEditTurn("failed-after-final", "approval rejected"))
	projected = projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
	if !projected.Report.Terminal {
		t.Fatalf("the post-reset failed-action loop did not stop: %+v", projected.Report)
	}
}
