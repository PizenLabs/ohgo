package agent_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	exectools "github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The answer boundary requires a pre-prose plan. A refused plan reopens the
// evidence surface; the next accepted plan unlocks the answer, which is then
// committed. No answer prose is generated before the plan passes.
func TestAnswerPlanGateRunsBeforeProse(t *testing.T) {
	script := []ai.AssistantMessage{
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:   "plan-1",
				Name: agent.AnswerPlanToolName,
				Arguments: map[string]any{
					"claims": []any{"The project is a Go coding agent."},
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:        "read-1",
				Name:      "read",
				Arguments: map[string]any{"path": "README.md"},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:   "plan-2",
				Name: agent.AnswerPlanToolName,
				Arguments: map[string]any{
					"claims": []any{"The project is a Go coding agent."},
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}},
			StopReason: ai.StopEndTurn,
		},
	}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			if index == 1 {
				for _, tool := range req.Tools {
					if tool.Name == agent.AnswerPlanToolName {
						t.Fatalf("refused plan reopened with the plan tool still offered")
					}
				}
				if req.ToolChoice.Type != "any" {
					t.Fatalf("evidence request tool choice = %q, want any", req.ToolChoice.Type)
				}
			}
			if index == 3 {
				found := false
				for _, msg := range req.Messages {
					if state, ok := msg.(ai.RuntimeStateMessage); ok &&
						strings.Contains(state.Text, "Accepted plan ledger:") &&
						strings.Contains(state.Text, "The project is a Go coding agent.") {
						found = true
					}
				}
				if !found {
					t.Fatalf("answer request did not carry the accepted claim ledger: %+v", req.Messages)
				}
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			evidenceReadTool{},
			exectools.NewPrepareAnswerTool(),
		},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			// The evidence frontier is already closed, so every request starts
			// at the answer boundary. The plan gate is the only reason a tool
			// is offered on the first and third requests.
			return agent.ProjectionResult{Report: agent.ProjectionReport{
				AnswerEligible: true,
				Stage:          "answer",
			}}
		},
		Authorize:                 allowRead{},
		MaxTurns:                  8,
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Read the missing evidence.",
		AnswerPlanLedgerRequest:   "Accepted plan ledger:\n{{claims}}",
		CompletionReviewRequest:   "Runtime completion review: {{reason}}.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	// The audit is a test seam: the first plan has no source observation, the
	// second follows the README read. The real claim audit is covered by the
	// plan unit tests and the existing answer-review suite.
	loop.SetAnswerPlanReview(func(turns []agent.Turn, plan agent.AnswerPlan) []contract.GroundingIssue {
		if len(plan.Claims) != 1 {
			t.Fatalf("plan claims = %+v, want one", plan.Claims)
		}
		for _, turn := range turns {
			for _, outcome := range turn.Results {
				if outcome.ToolName == "read" && !outcome.Result.IsError {
					return nil
				}
			}
		}
		return []contract.GroundingIssue{{
			Code:        "unsupported_implementation_claim",
			Detail:      "the project status has no source observation",
			Claim:       plan.Claims[0],
			Category:    "implementation",
			Requirement: "source content for the named component",
			Action:      "read the component or narrow the status claim",
		}}
	})
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is this project?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if requests.Load() != 4 {
		t.Fatalf("provider requests = %d, want plan, read, plan, answer (4)", requests.Load())
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want 4", len(turns))
	}
	if !turns[0].Results[0].Result.IsError {
		t.Fatalf("first plan was accepted without evidence: %+v", turns[0].Results[0].Result)
	}
	if !strings.Contains(turns[0].Results[0].Result.Text, "answer plan refused") {
		t.Fatalf("first plan refusal = %q", turns[0].Results[0].Result.Text)
	}
	if turns[1].Results[0].ToolName != "read" || turns[1].Results[0].Result.IsError {
		t.Fatalf("evidence turn = %+v, want a successful read", turns[1].Results[0])
	}
	if turns[2].Results[0].Result.IsError {
		t.Fatalf("second plan was refused after the read: %+v", turns[2].Results[0].Result)
	}
	if turns[3].Answer != agent.AnswerCommitted {
		t.Fatalf("final disposition = %s, want committed", turns[3].Answer)
	}
	if got := turns[3].Assistant.Text(); got != "The project is a Go coding agent." {
		t.Fatalf("final answer = %q", got)
	}
}

// A refused plan leaves an evidence debt. The next request offers evidence
// tools only; prose without an observation is withheld as narration and the
// debt survives, so the model cannot re-plan the same claims or publish prose
// before reading the subjects the refusal named. The debt is paid by a
// successful read-capable observation, not by a tool name on a list: the claim
// audit, not the predicate, decides whether the observation supports the claim.
func TestRefusedAnswerPlanKeepsEvidenceSurfaceUntilObservation(t *testing.T) {
	script := []ai.AssistantMessage{
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:   "plan-1",
				Name: agent.AnswerPlanToolName,
				Arguments: map[string]any{
					"claims": []any{"The project is a Go coding agent."},
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}},
			StopReason: ai.StopEndTurn,
		},
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:        "ls-1",
				Name:      "ls",
				Arguments: map[string]any{"path": "."},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:   "plan-2",
				Name: agent.AnswerPlanToolName,
				Arguments: map[string]any{
					"claims": []any{"The project is a Go coding agent."},
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}},
			StopReason: ai.StopEndTurn,
		},
	}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			offered := false
			for _, tool := range req.Tools {
				offered = offered || tool.Name == agent.AnswerPlanToolName
			}
			if index == 1 || index == 2 {
				if offered {
					t.Fatalf("request %d offered the plan tool while evidence was owed", index+1)
				}
				if req.ToolChoice.Type != "any" {
					t.Fatalf("request %d tool choice = %q, want any while evidence was owed", index+1, req.ToolChoice.Type)
				}
			}
			if index == 3 && !offered {
				t.Fatalf("plan tool did not return after the evidence observation")
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			evidenceReadTool{},
			evidenceListTool{},
			exectools.NewPrepareAnswerTool(),
		},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Report: agent.ProjectionReport{
				AnswerEligible: true,
				Stage:          "answer",
			}}
		},
		Authorize:                 allowRead{},
		MaxTurns:                  8,
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Read the missing evidence.",
		CompletionReviewRequest:   "Runtime completion review: {{reason}}.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func(turns []agent.Turn, plan agent.AnswerPlan) []contract.GroundingIssue {
		for _, turn := range turns {
			for _, outcome := range turn.Results {
				if outcome.ToolName == "ls" && !outcome.Result.IsError {
					return nil
				}
			}
		}
		return []contract.GroundingIssue{{
			Code:        "unsupported_implementation_claim",
			Detail:      "the project status has no source observation",
			Claim:       plan.Claims[0],
			Category:    "implementation",
			Requirement: "source content for the named component",
			Action:      "read the component or narrow the status claim",
		}}
	})
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is this project?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if requests.Load() != 5 {
		t.Fatalf("provider requests = %d, want plan, prose, ls, plan, answer (5)", requests.Load())
	}
	if len(turns) != 5 {
		t.Fatalf("turns = %d, want 5", len(turns))
	}
	if turns[1].Answer != agent.AnswerNarration {
		t.Fatalf("pre-evidence prose disposition = %s, want narration", turns[1].Answer)
	}
	if turns[1].AnswerText() != "" {
		t.Fatalf("pre-evidence prose entered the answer projection: %q", turns[1].AnswerText())
	}
	if turns[2].Results[0].ToolName != "ls" || turns[2].Results[0].Result.IsError {
		t.Fatalf("listing observation = %+v, want a successful ls", turns[2].Results[0])
	}
	if turns[3].Results[0].Result.IsError {
		t.Fatalf("plan after evidence was refused: %+v", turns[3].Results[0].Result)
	}
	if turns[4].Answer != agent.AnswerCommitted {
		t.Fatalf("final disposition = %s, want committed", turns[4].Answer)
	}
}

// A model that writes prose without the required plan does not publish it. The
// turn is withheld as narration and the next request asks for the plan again;
// no candidate text reaches the host before the plan passes.
func TestAnswerPlanGateWithholdsProseBeforePlan(t *testing.T) {
	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}}},
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:   "plan-1",
				Name: agent.AnswerPlanToolName,
				Arguments: map[string]any{
					"claims": []any{"The project is a Go coding agent."},
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}}},
	}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			evidenceReadTool{},
			exectools.NewPrepareAnswerTool(),
		},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Report: agent.ProjectionReport{AnswerEligible: true}}
		},
		Authorize:               allowRead{},
		MaxTurns:                8,
		AnswerPlanRequest:       "Call prepare_answer before writing the answer.",
		CompletionReviewRequest: "Runtime completion review: {{reason}}.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is this project?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 3 {
		t.Fatalf("turns = %d, want withheld prose, plan, answer", len(turns))
	}
	if turns[0].Answer != agent.AnswerNarration {
		t.Fatalf("pre-plan prose disposition = %s, want narration", turns[0].Answer)
	}
	if turns[0].AnswerText() != "" {
		t.Fatalf("pre-plan prose entered the answer projection: %q", turns[0].AnswerText())
	}
	if turns[2].Answer != agent.AnswerCommitted {
		t.Fatalf("final disposition = %s, want committed", turns[2].Answer)
	}
}

// A plan accepted as a documented claim cannot be strengthened in the final
// prose. The accepted ledger is the composition contract; the correction must
// name the accepted wording rather than silently publishing the stronger
// sentence.
func TestAcceptedPlanConstrainsFinalAnswerWording(t *testing.T) {
	accepted := "According to the README, storage is a local SQLite database."
	stronger := "Everything is stored in a local SQLite database."
	script := []ai.AssistantMessage{
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:   "plan-1",
				Name: agent.AnswerPlanToolName,
				Arguments: map[string]any{
					"claims": []any{accepted},
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: stronger}},
			StopReason: ai.StopEndTurn,
		},
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: accepted}},
			StopReason: ai.StopEndTurn,
		},
	}
	var requests atomic.Int64
	var correction string
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			if index == 2 {
				for _, msg := range req.Messages {
					if state, ok := msg.(ai.RuntimeStateMessage); ok &&
						strings.Contains(state.Text, "accepted plan's wording") {
						correction = state.Text
					}
				}
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{exectools.NewPrepareAnswerTool()},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Report: agent.ProjectionReport{AnswerEligible: true, Stage: "answer"}}
		},
		Authorize:                  allowRead{},
		MaxTurns:                   8,
		AnswerPlanRequest:          "Plan first.",
		AnswerPlanEvidenceRequest:  "Read the missing evidence.",
		AnswerPlanLedgerRequest:    "Accepted plan ledger:\n{{claims}}",
		CompletionReviewRequest:    "Completion review: {{reason}}",
		RepairRequest:              "Repair:\n{{repairs}}\n\n{{reason}}",
		ConformanceRevisionRequest: "Revise with the accepted wording:\n{{repairs}}\n\n{{reason}}",
		CorrectionAnswerRequest:    "Write the final answer from the accepted plan.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is storage?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if correction == "" {
		t.Fatal("the correction request did not carry the strengthened-claim repair")
	}
	if !strings.Contains(correction, "According to the README") {
		t.Fatalf("the correction did not carry the accepted ledger wording:\n%s", correction)
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("final answer = %+v, want committed from the accepted wording", turns)
	}
	if got := turns[len(turns)-1].Assistant.Text(); got != accepted {
		t.Fatalf("final answer = %q, want %q", got, accepted)
	}
}

// A conversational answer has no evidence boundary to declare. The pre-prose
// plan audit is a boundary gate, not an informational-turn tax: withholding
// the greeting's prose for a plan spent a provider request before the model
// could answer. The turn is published directly when the projection has not
// reported the answer boundary.
func TestAnswerPlanGatePublishesProseOutsideAnswerBoundary(t *testing.T) {
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			requests.Add(1)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Hello."}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		// The plan tool is offered, so the gate is skipped by the missing
		// boundary, not by a missing capability.
		Tools: []agent.Tool{exectools.NewPrepareAnswerTool()},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Report: agent.ProjectionReport{Stage: "answer"}}
		},
		Authorize:         allowRead{},
		MaxTurns:          4,
		AnswerPlanRequest: "Call prepare_answer before writing the answer.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "hi"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("provider requests = %d, want the answer published from the first turn", got)
	}
	if len(turns) != 1 || turns[0].Answer != agent.AnswerCommitted {
		t.Fatalf("turns = %+v, want one committed answer", turns)
	}
	if got := turns[0].Assistant.Text(); got != "Hello." {
		t.Fatalf("answer = %q, want Hello.", got)
	}
}

// shellObserveTool is a shell capability whose read command observed a file.
// It declares execution, not observation, so the evidence-debt predicate must
// follow the capability's operations rather than a hardcoded wire-name list.
type shellObserveTool struct{ evidenceReadTool }

func (shellObserveTool) Name() string        { return "bash" }
func (shellObserveTool) Description() string { return "run a shell command" }
func (shellObserveTool) ActionClasses() []agent.ActionClass {
	return []agent.ActionClass{agent.ActionExecute}
}

func (shellObserveTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{
		"type":"object",
		"properties":{"command":{"type":"string"}},
		"required":["command"]
	}`))
}

// A refused plan is paid by any successful read-capable observation, not only
// by the wire names a predicate enumerates. A shell read observes the
// repository; withholding the plan after it would leave a shell-only model
// unable to re-audit the claim it just supported.
func TestRefusedAnswerPlanDebtPaidByShellObservation(t *testing.T) {
	plan := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{
			ID: id, Name: agent.AnswerPlanToolName,
			Arguments: map[string]any{"claims": []any{"The project is a Go coding agent."}},
		}}, StopReason: ai.StopToolUse}
	}
	script := []ai.AssistantMessage{
		plan("plan-1"),
		{Content: []ai.ContentBlock{ai.ToolCall{
			ID:        "shell-1",
			Name:      "bash",
			Arguments: map[string]any{"command": "cat README.md"},
		}}, StopReason: ai.StopToolUse},
		plan("plan-2"),
		{Content: []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}},
			StopReason: ai.StopEndTurn},
	}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			offered := false
			for _, tool := range req.Tools {
				offered = offered || tool.Name == agent.AnswerPlanToolName
			}
			switch index {
			case 1:
				if offered {
					t.Fatalf("evidence request offered the plan tool")
				}
				if req.ToolChoice.Type != "any" {
					t.Fatalf("evidence request tool choice = %q, want any", req.ToolChoice.Type)
				}
			case 2:
				if !offered {
					t.Fatalf("plan tool did not return after the shell observation")
				}
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{shellObserveTool{}, exectools.NewPrepareAnswerTool()},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Report: agent.ProjectionReport{
				AnswerEligible: true,
				Stage:          "answer",
			}}
		},
		Authorize:                 allowRead{},
		MaxTurns:                  8,
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Read the missing evidence.",
		AnswerPlanLedgerRequest:   "Accepted plan ledger:\n{{claims}}",
		CompletionReviewRequest:   "Runtime completion review: {{reason}}.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func(turns []agent.Turn, plan agent.AnswerPlan) []contract.GroundingIssue {
		for _, turn := range turns {
			for _, outcome := range turn.Results {
				if outcome.ToolName == "bash" && !outcome.Result.IsError {
					return nil
				}
			}
		}
		return []contract.GroundingIssue{{
			Code:        "unsupported_implementation_claim",
			Detail:      "the project status has no source observation",
			Claim:       plan.Claims[0],
			Requirement: "source content for the named component",
			Action:      "read the component or narrow the status claim",
		}}
	})
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is this project?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if requests.Load() != 4 {
		t.Fatalf("provider requests = %d, want plan, bash, plan, answer (4)", requests.Load())
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want 4", len(turns))
	}
	if turns[2].Results[0].Result.IsError {
		t.Fatalf("plan after the shell observation was refused: %+v", turns[2].Results[0].Result)
	}
	if turns[3].Answer != agent.AnswerCommitted {
		t.Fatalf("final disposition = %s, want committed", turns[3].Answer)
	}
}

// A host without a projector still enforces the plan gate. Before the gate was
// shared, a refused plan left prepare_answer offered, so the model could
// resubmit the identical unsupported plan on every turn until the run stalled
// with no observation recorded.
func TestRefusedAnswerPlanWithheldWithoutProjector(t *testing.T) {
	plan := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{
			ID: id, Name: agent.AnswerPlanToolName,
			Arguments: map[string]any{"claims": []any{"The project is a Go coding agent."}},
		}}, StopReason: ai.StopToolUse}
	}
	answer := ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}},
		StopReason: ai.StopEndTurn,
	}
	// The withheld plan is retried until the bounded recovery asks for prose;
	// every one of those requests must still withhold the plan tool.
	script := []ai.AssistantMessage{plan("plan-1"), plan("plan-2"), answer, answer, answer}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			for _, tool := range req.Tools {
				if index > 0 && tool.Name == agent.AnswerPlanToolName {
					t.Fatalf("request %d offered the plan tool while evidence was owed", index+1)
				}
			}
			if index == 1 && req.ToolChoice.Type != "any" {
				t.Fatalf("evidence request tool choice = %q, want any", req.ToolChoice.Type)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:                     []agent.Tool{evidenceReadTool{}, exectools.NewPrepareAnswerTool()},
		Authorize:                 allowRead{},
		MaxTurns:                  8,
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Read the missing evidence.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func(turns []agent.Turn, plan agent.AnswerPlan) []contract.GroundingIssue {
		return []contract.GroundingIssue{{
			Code:        "unsupported_implementation_claim",
			Detail:      "the project status has no source observation",
			Claim:       plan.Claims[0],
			Requirement: "source content for the named component",
			Action:      "read the component or narrow the status claim",
		}}
	})
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is this project?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) < 2 {
		t.Fatalf("turns = %d, want the repeated plan recorded", len(turns))
	}
	second := turns[1].Results[0].Result
	if strings.Contains(second.Text, "answer plan refused") {
		t.Fatalf("the refused plan executed again instead of being withheld: %q", second.Text)
	}
	if !strings.Contains(second.Text, "not offered") ||
		!strings.Contains(second.Text, "previous answer plan was refused") {
		t.Fatalf("withheld plan refusal does not name the debt: %q", second.Text)
	}
}

// A provider can serialize the claims array as a JSON string. The parser is
// the one wire-shape authority and must decode that form rather than turn a
// formatting difference into a stalled preflight.
func TestAnswerPlanAcceptsJSONEncodedClaimArray(t *testing.T) {
	plan, err := agent.ParseAnswerPlan(map[string]any{
		"claims":      `["The project has a binary.","The project stores a graph."]`,
		"limitations": `["Runtime behavior was not observed."]`,
	})
	if err != nil {
		t.Fatalf("ParseAnswerPlan: %v", err)
	}
	if len(plan.Claims) != 2 || plan.Claims[1] != "The project stores a graph." {
		t.Fatalf("claims = %v, want the decoded entries", plan.Claims)
	}
	if len(plan.Limitations) != 1 {
		t.Fatalf("limitations = %v, want the decoded entry", plan.Limitations)
	}
}

// Real encoded-array output can split into multiple arrays or omit the closing
// bracket after a complete final string. Both remain parseable claim lists;
// a string cut inside a claim must still fail.
func TestAnswerPlanRecoversSplitOrUnclosedEncodedArrays(t *testing.T) {
	split := `["A."]` + "\n" + `["B.","C."]`
	plan, err := agent.ParseAnswerPlan(map[string]any{"claims": split})
	if err != nil {
		t.Fatalf("split array: %v", err)
	}
	if len(plan.Claims) != 3 || plan.Claims[2] != "C." {
		t.Fatalf("split claims = %v, want A., B., C.", plan.Claims)
	}
	unclosed := `["A.","B."`
	plan, err = agent.ParseAnswerPlan(map[string]any{"claims": unclosed})
	if err != nil {
		t.Fatalf("unclosed complete array: %v", err)
	}
	if len(plan.Claims) != 2 || plan.Claims[1] != "B." {
		t.Fatalf("unclosed claims = %v, want A., B.", plan.Claims)
	}
	if _, err := agent.ParseAnswerPlan(map[string]any{"claims": `["A.","half`}); err == nil {
		t.Fatal("a claim cut mid-string was accepted")
	}
}

// A plain string is one claim, not a malformed array. A bracketed string that
// is not valid JSON is refused: silently treating it as one huge claim would
// hide the model's encoding error.
func TestAnswerPlanStringClaimsAreOneEntryUnlessEncoded(t *testing.T) {
	plan, err := agent.ParseAnswerPlan(map[string]any{"claims": "The project has a binary."})
	if err != nil || len(plan.Claims) != 1 {
		t.Fatalf("plain string plan = %+v, %v", plan, err)
	}
	if _, err := agent.ParseAnswerPlan(map[string]any{"claims": `["unterminated`}); err == nil {
		t.Fatal("a malformed JSON array string was accepted")
	}
}

// An oversize claim is the recurring preflight failure. The bound is owned by
// the parser, and its refusal must name the entry and its size: a generic
// "entry is too long" made the model's blind retry miss again and burned both
// argument attempts (sessions 3075 and 3077).
func TestAnswerPlanOversizeClaimErrorIsActionable(t *testing.T) {
	long := strings.Repeat("The pattern builder forwards the options and builds the cache key for every query. ", 8)
	_, err := agent.ParseAnswerPlan(map[string]any{"claims": []any{"Short claim.", long}})
	if err == nil {
		t.Fatal("an oversize claim was accepted")
	}
	for _, want := range []string{"claims[1]", "bytes (limit 600)", "split"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("oversize claim error %q does not name %q", err, want)
		}
	}

	// A count overflow names how many entries arrived, so the retry can merge.
	tooMany := make([]any, 13)
	for i := range tooMany {
		tooMany[i] = "Claim."
	}
	_, err = agent.ParseAnswerPlan(map[string]any{"claims": tooMany})
	if err == nil || !strings.Contains(err.Error(), "13 were sent") {
		t.Fatalf("count overflow error = %v", err)
	}
}

// A schema-invalid plan call is a control-wire failure, not an evidence
// refusal. After a bounded number of malformed calls the preflight must close
// so the claim-audited answer can proceed instead of pausing on no progress.
func TestMalformedAnswerPlanArgumentsDoNotStallTheAnswer(t *testing.T) {
	planCall := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{
			ID: id, Name: agent.AnswerPlanToolName,
			Arguments: map[string]any{"claims": 42},
		}}, StopReason: ai.StopToolUse}
	}
	answer := ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "The project is a Go coding agent."}},
		StopReason: ai.StopEndTurn,
	}
	script := []ai.AssistantMessage{planCall("bad-1"), planCall("bad-2"), answer}
	var requests atomic.Int64
	stream := func(_ context.Context, _ ai.Request) (*ai.Stream, error) {
		index := int(requests.Add(1)) - 1
		if index >= len(script) {
			t.Fatalf("provider request %d exceeded the script", index+1)
		}
		return ai.NewCompletedStream(script[index]), nil
	}
	loop, err := agent.New(agent.Config{
		Model:             ai.Model{ID: "m", Provider: "p"},
		Stream:            stream,
		Tools:             []agent.Tool{exectools.NewPrepareAnswerTool()},
		Grounding:         &contract.IntentGrounding{},
		MaxTurns:          6,
		AnswerPlanRequest: "Call prepare_answer before writing the answer.",
		AnswerReview:      func([]agent.Turn, string) string { return "" },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue {
		return nil
	})
	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is this project?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 3 {
		t.Fatalf("turns = %d, want two rejected calls and the answer", len(turns))
	}
	if turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("answer = %s, want committed after the bounded preflight", turns[len(turns)-1].Answer)
	}
	if count := int(requests.Load()); count != 3 {
		t.Fatalf("requests = %d, want two invalid plans and one answer", count)
	}
}

// Session 3084's plan claimed symbol declarations from listings alone ("defines
// X at lines 343-361") and was accepted; the final prose then presented the
// same paths as observed behavior and was withheld. The plan preflight runs the
// same citation audit the prose gets, so a plan whose claims name unopened
// paths as their evidence is refused while the action surface can still buy the
// reads.
func TestAnswerPlanRefusesUnopenedPathContentClaims(t *testing.T) {
	symbols := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "symbols",
		Args:     map[string]any{"path": "src/pattern.go"},
		Result:   agent.Result{Text: "path: src/pattern.go\nsymbol: Match\nstart_line: 343\nend_line: 361\n"},
	}}}}
	// The claim audit runs under the grounding the request contract installs;
	// a nil grounding short-circuits the assessment.
	intent := contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Grounding: &contract.IntentGrounding{},
	}
	plan := agent.AnswerPlan{
		Claims: []string{
			"src/pattern.go defines Pattern.Match at lines 343-361.",
			"The symbols capability returned exact line ranges for Pattern.Match in src/pattern.go.",
		},
	}
	issues := agent.ReviewAnswerPlan(intent, symbols, plan, agent.EvidenceProvenance{})
	if len(issues) == 0 {
		t.Fatal("a plan whose content claim rests on an unopened path was accepted")
	}
	found := false
	for _, issue := range issues {
		if issue.Code == "unsupported_source_citation" {
			found = true
		}
	}
	if !found {
		t.Fatalf("refusal = %+v, want the unsupported_source_citation claim", issues)
	}

	// The same plan passes once the run opened the cited file.
	opened := []agent.Turn{{Results: append(symbols[0].Results, agent.ToolOutcome{
		ToolName: "read",
		Args:     map[string]any{"path": "src/pattern.go"},
		Result:   agent.Result{Text: "343\tfunc (p *Pattern) Match"},
	})}}
	if issues := agent.ReviewAnswerPlan(intent, opened, plan, agent.EvidenceProvenance{}); len(issues) > 0 {
		t.Fatalf("an opened file did not satisfy the plan: %+v", issues)
	}
}
