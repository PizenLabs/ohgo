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
