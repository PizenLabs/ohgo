package agent_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A finalizer refusal is a claim-level review, not a terminal verdict. The
// observed answer was withdrawn for bounding a limitation wrongly; one
// prose-only revision can restate it from the listing already in hand. No new
// observation is needed, so the revision carries no tool surface.
func TestFinalizerRefusalGetsAnAnswerOnlyRevision(t *testing.T) {
	intent := contract.IntentContract{
		Objective: "investigate this project and analyze what this project is about",
		Kind:      contract.ObjectiveInformational,
		Grounding: &contract.IntentGrounding{
			Objective:  "investigate this project and analyze what this project is about",
			Action:     contract.GroundingInvestigate,
			Scope:      contract.GroundingScope{Kind: contract.ScopeRepository},
			Confidence: contract.GroundingConfidenceHigh,
		},
	}
	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{
			ID: "ls-1", Name: "ls", Arguments: map[string]any{"path": "."},
		}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "There is no README file in this repository."}}, StopReason: ai.StopEndTurn},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "The repository root lists README.md."}}, StopReason: ai.StopEndTurn},
	}
	var (
		requests     atomic.Int64
		revision     ai.Request
		haveRevision bool
	)
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			if index == 2 {
				revision = req
				haveRevision = true
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:                   []agent.Tool{evidenceListTool{}},
		MaxTurns:                6,
		CompletionReviewRequest: "Completion review: {{reason}}",
		CorrectionAnswerRequest: "Write the complete final answer from the evidence already observed.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	// The finalizer reads the turn history, so give it the same audit the loop
	// would install in production.
	loop.SetAnswerFinalizer(func(turns []agent.Turn, answer, gap string) agent.FinalizedAnswer {
		return agent.FinalizeAnswer(intent, turns, answer, agent.EvidenceProvenance{}, gap)
	})

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what is this project?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("provider requests = %d, want listing, refused answer, revision (3)", got)
	}
	if !haveRevision {
		t.Fatal("no revision request was made")
	}
	if len(revision.Tools) != 0 {
		t.Fatalf("revision request offered %d tools, want none", len(revision.Tools))
	}
	state := ""
	for _, message := range revision.Messages {
		if block, ok := message.(ai.RuntimeStateMessage); ok {
			state += block.Text + "\n"
		}
	}
	for _, want := range []string{"complete final answer", "Audit reason:", "README"} {
		if !strings.Contains(state, want) {
			t.Fatalf("revision directive missing %q:\n%s", want, state)
		}
	}
	if len(turns) != 3 || turns[1].Answer != agent.AnswerSuperseded {
		t.Fatalf("refused draft disposition = %+v, want superseded", turns[1].Answer)
	}
	if turns[2].Answer != agent.AnswerCommitted {
		t.Fatalf("revised answer = %s, want committed", turns[2].Answer)
	}
}
