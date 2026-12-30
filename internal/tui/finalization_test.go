package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A terminal surface with no tools can end when the model emits only hidden
// reasoning. The user must still get a structured runtime finalization block
// (completed / blocked / next), not only a hard-stop footer.
func TestToolLessTerminalTurnPublishesRuntimeFinalization(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Tools: []agent.Tool{&idleTool{}},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ThinkingContent{Thinking: "no tool is available; I should keep planning"}},
			}), nil
		},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			conclusion := agent.RunConclusion{
				Status:  agent.ConclusionUnresolved,
				Reason:  agent.ConclusionBaselineNotEstablished,
				Summary: "Completed: inspected the page. Blocked: missing baseline:motion. Next: verify without a service block.",
			}
			return agent.ProjectionResult{
				Tools: nil,
				Report: agent.ProjectionReport{
					Stage:      "blocked",
					Terminal:   true,
					StopReason: "no meaningful task progress: missing baseline:motion",
					Conclusion: &conclusion,
				},
			}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	program := NewProgram(loop, "test", 0)
	program.SetTaskHooks(TaskHooks{LastProjection: func() (agent.ProjectionReport, bool) {
		return agent.ProjectionReport{
			Terminal:   true,
			Conclusion: &agent.RunConclusion{Status: agent.ConclusionUnresolved, Reason: agent.ConclusionBaselineNotEstablished, Summary: "Completed: inspected the page. Blocked: missing baseline:motion. Next: verify without a service block."},
		}, true
	}})
	program.runTurn("change the main color to red and add smooth motion effects")
	drainProgram(program)

	var text strings.Builder
	for _, entry := range program.state.Entries {
		if entry.Kind == EntryAssistant {
			text.WriteString(entry.AssistantText)
			text.WriteString("\n")
		}
	}
	got := text.String()
	for _, want := range []string{"UNRESOLVED", "Completed:", "Blocked:", "Next:", "missing baseline"} {
		if !strings.Contains(got, want) {
			t.Fatalf("finalization is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "let me continue") {
		t.Fatalf("internal planning leaked as the final answer:\n%s", got)
	}
}

// Recovery guidance must name an action the authority offers. A repetition
// stall in read-only FUZZ told the model to "take the offered edit action"
// although the surface withheld every edit, so the model had no valid next
// action to take.
func TestRepetitionStallGuidanceMatchesAuthority(t *testing.T) {
	reason := "the model repeated status text without taking the offered action"
	for _, authority := range []string{"ASK", "FUZZ"} {
		conclusion := runtimeFinalizationConclusion(reason, nil, agent.Proof{}, "", authority)
		if conclusion.Reason != agent.ConclusionRepetitionStalled {
			t.Fatalf("%s reason = %q, want %q", authority, conclusion.Reason, agent.ConclusionRepetitionStalled)
		}
		if strings.Contains(conclusion.Summary, "edit") {
			t.Fatalf("%s next step offers an edit the authority never had:\n%s", authority, conclusion.Summary)
		}
		for _, want := range []string{"read with offset=1", "glob", "grep"} {
			if !strings.Contains(conclusion.Summary, want) {
				t.Fatalf("%s conclusion is missing %q:\n%s", authority, want, conclusion.Summary)
			}
		}
	}
	build := runtimeFinalizationConclusion(reason, nil, agent.Proof{}, "", "BUILD")
	if !strings.Contains(build.Summary, "Take the offered edit or verify action") {
		t.Fatalf("BUILD conclusion lost its mutation recovery:\n%s", build.Summary)
	}
}

// The fallback used when the loop produced no projection conclusion still
// states the observed progress, the blocker, and a concrete next step.
func TestRuntimeFinalizationConclusionIsStructured(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "read", Result: agent.Result{Text: "styles.css"},
	}}}}
	conclusion := runtimeFinalizationConclusion(
		"no meaningful task progress: missing baseline:motion", turns, agent.Proof{}, "task-123456789", "BUILD")
	if err := conclusion.Validate(); err != nil {
		t.Fatalf("conclusion does not validate: %v", err)
	}
	if conclusion.Reason != agent.ConclusionBaselineNotEstablished {
		t.Fatalf("reason = %q, want the baseline code", conclusion.Reason)
	}
	for _, want := range []string{"Completed:", "Blocked:", "Next:", "verify without a service block"} {
		if !strings.Contains(conclusion.Summary, want) {
			t.Fatalf("summary is missing %q:\n%s", want, conclusion.Summary)
		}
	}
}

// An incomplete streamed tool call is a recoverable protocol failure, not a
// closed tool surface. The conclusion must name that reason and keep the task
// resumable through an ordinary continuation.
func TestIncompleteToolCallConclusionIsNotClosedSurface(t *testing.T) {
	conclusion := runtimeFinalizationConclusion(
		`TOOL_CALL_INCOMPLETE: ai: tool call "write": its argument JSON is incomplete (the response hit the model's output limit)`,
		nil, agent.Proof{}, "task-1", "BUILD")
	if conclusion.Reason != agent.ConclusionToolCallIncomplete {
		t.Fatalf("reason = %q, want %q", conclusion.Reason, agent.ConclusionToolCallIncomplete)
	}
	if conclusion.Resolution() != agent.ResolutionPartialWithGaps {
		t.Fatalf("resolution = %q, want PARTIAL_WITH_GAPS", conclusion.Resolution())
	}
	if strings.Contains(conclusion.Summary, "surface closed") {
		t.Fatalf("incomplete tool call was reported as a closed surface: %s", conclusion.Summary)
	}
	for _, want := range []string{"incomplete", "skeleton", "/task resume", "This turn"} {
		if !strings.Contains(conclusion.Summary, want) {
			t.Fatalf("summary missing %q: %s", want, conclusion.Summary)
		}
	}
	if deadlockedBoundary(TaskResume{
		Status: "NEEDS_REVIEW", Conclusion: &agent.RunConclusion{
			Status: conclusion.Status, Reason: conclusion.Reason,
		},
	}) {
		t.Fatal("incomplete tool call was classified as a deadlocked closed surface")
	}
}

// A tool_surface_closed review records which gate or invariant locked the
// surface and the last structural generation the run observed, and the debug
// line carries the task identity alongside them. A model rejection without a
// closed surface is a different reason code, not tool_surface_closed.
func TestSurfaceClosureConclusionRecordsGateAndGeneration(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "structure",
		Result:   agent.Result{Details: map[string]any{"generation": uint64(2)}},
	}}}}
	blocked := "the action surface was closed by gate.answer_plan_accepted: the answer plan was accepted; the next output must be the final answer; the model proposed rejected calls instead of the final answer"
	conclusion := runtimeFinalizationConclusionWithClosure(
		blocked, turns, agent.Proof{}, "98bce09a8f561b907da3c2d5", "BUILD",
		agent.SurfaceClosure{
			By:     "gate.answer_plan_accepted",
			Reason: "the answer plan was accepted; the next output must be the final answer",
		})
	if conclusion.Reason != agent.ConclusionToolSurfaceClosed {
		t.Fatalf("reason = %q, want %q", conclusion.Reason, agent.ConclusionToolSurfaceClosed)
	}
	if conclusion.SurfaceClosedBy != "gate.answer_plan_accepted" {
		t.Fatalf("surface closed by = %q, want the accepted-plan gate", conclusion.SurfaceClosedBy)
	}
	if !strings.Contains(conclusion.SurfaceClosureReason, "answer plan was accepted") {
		t.Fatalf("closure reason = %q, want the gate explanation", conclusion.SurfaceClosureReason)
	}
	if conclusion.Generation != 2 {
		t.Fatalf("generation = %d, want the last observed structural generation 2", conclusion.Generation)
	}
	if conclusion.Status != agent.ConclusionUnresolved {
		t.Fatalf("status = %q, want UNRESOLVED", conclusion.Status)
	}
	// The user-facing summary names the state and next step, never the raw
	// gate vocabulary. The raw reason stays on the diagnostic fields/trace.
	if !strings.Contains(conclusion.Summary, "Blocked: the answer plan was accepted, but no final response was produced.") {
		t.Fatalf("summary = %q, want the operator-facing blocked sentence", conclusion.Summary)
	}
	if strings.Contains(conclusion.Summary, "gate.answer_plan_accepted") ||
		strings.Contains(conclusion.Summary, "projection.") {
		t.Fatalf("summary leaked internal closure vocabulary:\n%s", conclusion.Summary)
	}
	line := surfaceClosureTraceEvent("98bce09a8f561b907da3c2d5", 3438, conclusion, blocked)
	for _, want := range []string{
		"task_id=98bce09a8f561b907da3c2d5",
		"generation=2",
		"cause=gate.answer_plan_accepted",
		"closure_reason=",
		"blocked=",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("trace line missing %q: %s", want, line)
		}
	}

	rejected := runtimeFinalizationConclusion(
		"the runtime rejected every proposed invocation and the model did not submit a corrected action",
		nil, agent.Proof{}, "", "BUILD")
	if rejected.Reason != agent.ConclusionInvocationRejected {
		t.Fatalf("rejected invocation reason = %q, want %q", rejected.Reason, agent.ConclusionInvocationRejected)
	}
}
