package agent_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// verificationStallTool is a minimal scripted capability used by the
// verification-stall recovery test.
type verificationStallTool struct {
	name    string
	tier    agent.Tier
	classes []agent.ActionClass
	run     func() agent.Result
}

func (t *verificationStallTool) Name() string        { return t.name }
func (t *verificationStallTool) Description() string { return t.name }
func (t *verificationStallTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *verificationStallTool) Approval() agent.Approval           { return agent.Approval{Tier: t.tier} }
func (t *verificationStallTool) Exclusive(map[string]any) bool      { return false }
func (t *verificationStallTool) ActionClasses() []agent.ActionClass { return t.classes }
func (t *verificationStallTool) MutationOperations() []contract.ChangeOp {
	return []contract.ChangeOp{contract.ChangeModify}
}
func (t *verificationStallTool) Execute(agent.Context, map[string]any) agent.Result {
	return t.run()
}

func TestVerificationStallCorrectionReopensTheCheckSurfaceInLoop(t *testing.T) {
	checkRan := 0
	var mu sync.Mutex
	tools := []agent.Tool{
		&verificationStallTool{
			name: "read", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionObserve},
			run: func() agent.Result {
				return agent.Result{Text: "README.md contents", Details: map[string]any{"path": "README.md", "totalLines": 4}}
			},
		},
		&verificationStallTool{
			name: "edit", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate},
			run: func() agent.Result {
				return agent.Result{Text: "edited README.md", Mutates: true, AffectedPaths: []string{"README.md"}}
			},
		},
		&verificationStallTool{
			name: "check", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute},
			run: func() agent.Result {
				mu.Lock()
				checkRan++
				mu.Unlock()
				return agent.Result{
					Text:     "checks: PASS (go test ./...)",
					Executes: true, Finished: true, Verifies: true,
					Verification: &agent.VerificationEvidence{
						Command: "go test ./...", Check: contract.CheckTest, Class: agent.VerificationBehavioral,
					},
				}
			},
		},
	}

	intent := workspace.BuildIntentContract("Update README.md to say hello and run go test ./...")
	facts := cognition.RepositoryFacts{Go: true}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{Authority: "build", Facts: facts})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)

	const (
		phaseRead = iota
		phaseEdit
		phaseWait
		phaseDone
		phaseCheck
		phaseFinal
	)
	phase := phaseRead
	requests := 0
	stream := func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		requests++
		offered := map[string]bool{}
		for _, spec := range req.Tools {
			offered[spec.Name] = true
		}
		call := func(id, name string) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.ToolCall{ID: id, Name: name, Arguments: map[string]any{"path": "README.md"}}},
				StopReason: ai.StopToolUse,
			}), nil
		}
		answer := func(text string) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
		switch phase {
		case phaseRead:
			phase = phaseEdit
			return call("read-1", "read")
		case phaseEdit:
			phase = phaseWait
			return call("edit-1", "edit")
		case phaseWait:
			if offered["check"] {
				return call(fmt.Sprintf("read-wait-%d", requests), "read")
			}
			// The terminal verification wait withdrew every tool and asked for
			// a report. Answering it must earn a bounded re-verification
			// continuation, which reopens the check surface.
			phase = phaseDone
			return answer("The verification is still missing.")
		case phaseDone:
			if !offered["check"] {
				return nil, errors.New("verification continuation was requested without reopening the check tool")
			}
			phase = phaseCheck
			return call("check-1", "check")
		case phaseCheck:
			phase = phaseFinal
			return answer("Updated README.md and verified with go test ./...")
		default:
			return answer("Done.")
		}
	}

	loop, err := agent.New(agent.Config{
		Model:                           ai.Model{ID: "m", Provider: "p"},
		Stream:                          stream,
		Tools:                           tools,
		Grounding:                       intent.Grounding,
		Project:                         projector.Project,
		Authorize:                       verificationStallAllow{},
		MaxTurns:                        40,
		AnswerRequest:                   "Answer from observed evidence.",
		VerificationContinuationRequest: "Runtime verification continuation: {{reason}}",
		TestCheckContinuationRequest:    "Runtime test verification continuation: {{reason}}",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "Update README.md to say hello and run go test ./..."}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	ran := checkRan
	mu.Unlock()
	if ran != 1 {
		t.Fatalf("check ran %d times, want 1 after the reopened correction", ran)
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("final turn = %+v, want a committed answer after the re-check", turns[len(turns)-1])
	}
	if requests < 4 {
		t.Fatalf("requests = %d, want a real verification wait, continuation, check, and answer", requests)
	}
}

type verificationStallAllow struct{}

func (verificationStallAllow) Evaluate(ai.ToolCall, agent.Tool) security.Decision {
	return security.Decision{Outcome: security.OutcomeAuto, Rule: "test_allow"}
}
func (verificationStallAllow) Approve(ai.ToolCall, security.Decision) (security.Grant, bool) {
	return security.Grant{}, true
}
