package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The scheduler takes model capability as an input: a smaller per-call
// envelope earns extra bounded verification and probe steps, a standard or
// unknown model gets the built-in defaults, and model identity never matters.
func TestScheduleForModelUsesCapabilityNotIdentity(t *testing.T) {
	defaults := DefaultProjectorOptions()

	small := ScheduleForModel(ai.Model{ID: "hy4-flash", Provider: "p", MaxOutputTokens: 4096})
	if got, want := small.VerificationTurns, defaults.VerificationTurns+smallEnvelopeVerificationSlack; got != want {
		t.Fatalf("small-model verification turns = %d, want %d", got, want)
	}
	if got, want := small.QuarantineProbes, defaults.QuarantineProbes+smallEnvelopeProbeSlack; got != want {
		t.Fatalf("small-model quarantine probes = %d, want %d", got, want)
	}
	if small.VerificationTurns < defaults.VerificationTurns || small.QuarantineProbes < defaults.QuarantineProbes {
		t.Fatalf("model schedule lowered the verification bar: %+v", small)
	}

	twin := ScheduleForModel(ai.Model{ID: "completely-different-id", Provider: "other", MaxOutputTokens: 4096})
	if twin != small {
		t.Fatalf("identical capability produced a different schedule: %+v vs %+v", twin, small)
	}
	standard := ScheduleForModel(ai.Model{ID: "hy4-flash", Provider: "p", MaxOutputTokens: 64000})
	if standard != defaults {
		t.Fatalf("standard-model schedule = %+v, want the defaults %+v", standard, defaults)
	}
	unknown := ScheduleForModel(ai.Model{ID: "x", Provider: "p"})
	if unknown != defaults {
		t.Fatalf("unknown-capability schedule = %+v, want the defaults %+v", unknown, defaults)
	}
}

// An accepted fragment is transaction progress, not a failed mutation attempt
// and not repository evidence: the planner must keep the surface open for the
// remaining fragments while the workspace is still unchanged.
func TestFragmentAckIsTransactionProgressNotAFailedAction(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build", Facts: RepositoryFacts{Go: true}})
	evidence := NewEvidenceState()
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    workingTools(),
		})
	}
	request(nil) // seed the progress baseline
	turns := []agent.Turn{mutationTurn("edit-1", "README.md")}
	if projected := request(turns); projected.Report.Terminal {
		t.Fatalf("the edit closed the task before verification: %s", projected.Report.StopReason)
	}

	ack := agent.ToolOutcome{
		CallID:   "frag-1",
		ToolName: "write",
		Args:     map[string]any{"path": "README.md", "content": "part one"},
		Result: agent.Result{
			Text: "fragment staged",
			EnvelopeFragment: &agent.EnvelopeFragment{
				Key: "frag-tx", Tool: "write", Field: "content",
				Index: 1, Next: 2, StagedBytes: 8,
			},
		},
	}
	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{ack}})
	projected := request(turns)
	if projected.Report.Terminal {
		t.Fatalf("a staged fragment closed the surface: %+v", projected.Report)
	}
	if projector.progress.failedActionTurns != 0 {
		t.Fatalf("staged fragment counted as a failed action: %d", projector.progress.failedActionTurns)
	}
	if projected.Report.NoProgressTurns != 0 || projected.Report.Progress == "stalled" {
		t.Fatalf("staged fragment was not progress: %+v", projected.Report)
	}
	if evidence.ObserveOutcome(ack) {
		t.Fatal("a staged fragment was recorded as repository evidence")
	}
}
