package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A projection that reports a required capability the runtime cannot perform
// must stop the run before the provider is called.
//
// The failure this defends against is specific and expensive: the model is
// asked to act, proposes an action the task surface withholds, then writes prose
// explaining the limit. The turn is spent, and nothing was executed. The loop
// owning the request shape means the request is never sent at all.
func TestMissingCapabilityStopsBeforeTheModelTurn(t *testing.T) {
	stream, requests := scriptedStream(
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "should never be asked"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []Tool{newScriptedTool("read", "result")},
		Project: func(ProjectionRequest) ProjectionResult {
			report := ProjectionReport{
				MissingCapabilities: []string{"mutate"},
				StopReason:          "the runtime cannot perform a capability this objective requires: repository mutation (write or edit)",
			}
			return ProjectionResult{Tools: []Tool{}, Report: report}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "convert this project to Next.js"}})
	if !errors.Is(err, ErrCapabilityUnavailable) {
		t.Fatalf("err = %v, want %v", err, ErrCapabilityUnavailable)
	}
	if len(turns) != 0 {
		t.Fatalf("turns = %d, want 0: no model turn may run without the capability", len(turns))
	}
	if got := len(requests()); got != 0 {
		t.Fatalf("provider requests = %d, want 0", got)
	}

	verdict, reason, _ := ClassifyRun(err, CompletionInput{}, false)
	if verdict != RunBlocked {
		t.Fatalf("verdict = %v, want RunBlocked", verdict)
	}
	if reason == "" {
		t.Fatal("blocked run carried no reason")
	}
}

// The same projection must not block a run when nothing is missing: an empty
// MissingCapabilities list is the ready verdict, not an implicit failure.
func TestReadyProjectionStillReachesTheModel(t *testing.T) {
	stream, requests := scriptedStream(
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "answer"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []Tool{newScriptedTool("read", "result")},
		Project: func(ProjectionRequest) ProjectionResult {
			return ProjectionResult{Report: ProjectionReport{
				RequiredCapabilities: []string{"read"},
				AvailableOperations:  []string{"read"},
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "what is this?"}}); err != nil {
		t.Fatal(err)
	}
	if got := len(requests()); got != 1 {
		t.Fatalf("provider requests = %d, want 1", got)
	}
}

// A proposal for a capability the task surface withholds is classified as a
// capability rejection, not an execution failure, so completion does not count
// it as a failed call.
func TestWithheldToolRejectionNamesStageReasonAndAvailableActions(t *testing.T) {
	visible := newScriptedTool("read", "visible result")
	hidden := newScriptedTool("write", "should not run")
	stream, _ := scriptedStream(
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "call-1", Name: "write", Arguments: map[string]any{"value": "x"}}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []Tool{visible, hidden},
		Project: func(ProjectionRequest) ProjectionResult {
			return ProjectionResult{
				Tools: []Tool{visible},
				Report: ProjectionReport{
					Stage: "act",
					Excluded: []CandidateExclusion{
						{Tool: "write", Reason: "the task shape does not permit repository mutation"},
					},
				},
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read only"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) == 0 || len(turns[0].Results) != 1 {
		t.Fatalf("turns = %#v", turns)
	}
	result := turns[0].Results[0].Result
	for _, want := range []string{
		`Tool "write" is not offered`,
		"stage: act",
		"Runtime reason: the task shape does not permit repository mutation",
		"Available actions: read",
		"no state changed",
	} {
		if !strings.Contains(result.Text, want) {
			t.Errorf("rejection text %q does not contain %q", result.Text, want)
		}
	}
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %T, want a map", result.Details)
	}
	if got := details["state_changed"]; got != false {
		t.Errorf("state_changed = %v, want false", got)
	}
	if got, ok := details["available_tools"].([]string); !ok || len(got) != 1 || got[0] != "read" {
		t.Errorf("available_tools = %#v, want [read]", details["available_tools"])
	}
}

// A proposal for a capability the task surface withholds is classified as a
// capability rejection, not an execution failure, so completion does not count
// it as a failed call.
func TestWithheldToolProposalIsACapabilityRejection(t *testing.T) {
	visible := newScriptedTool("read", "visible result")
	hidden := newScriptedTool("write", "should not run")
	stream, _ := scriptedStream(
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "call-1", Name: "write", Arguments: map[string]any{"value": "x"}}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []Tool{visible, hidden},
		Project: func(ProjectionRequest) ProjectionResult {
			return ProjectionResult{Tools: []Tool{visible}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read only"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) == 0 || len(turns[0].Results) != 1 {
		t.Fatalf("turns = %#v", turns)
	}
	result := turns[0].Results[0].Result
	if result.FailureClass != ToolFailureCapabilityUnavailable {
		t.Fatalf("failure class = %q, want %q", result.FailureClass, ToolFailureCapabilityUnavailable)
	}
	if !result.CandidateRejected {
		t.Fatal("a withheld proposal must be a candidate rejection")
	}
}

// A disallowed probe must name the concrete recovery, not leave the model to
// retry bash or conclude that no action exists when verify is still offered.
func TestWithheldProbeNamesVerifyWithoutService(t *testing.T) {
	text := withheldSurfaceRefusal("bash", actionSurface{
		stage:    "verify",
		withheld: map[string]string{"bash": "the current stage only offers verification"},
	}, []string{"read", "verify"})
	for _, want := range []string{
		`Tool "bash" is not offered`,
		"Available actions: read, verify",
		"call verify without a service block",
		"do not use bash to probe",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("refusal is missing %q:\n%s", want, text)
		}
	}
}

// A closed surface must ask for the final visible report, not merely "answer";
// a thought-only response is not a report.
func TestClosedSurfaceRefusalRequestsVisibleFinalReport(t *testing.T) {
	text := closedSurfaceRefusal("bash", actionSurface{stage: "blocked"})
	for _, want := range []string{
		"No tool is available",
		"final visible report",
		"what completed",
		"next concrete step",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("closed refusal is missing %q:\n%s", want, text)
		}
	}
}
