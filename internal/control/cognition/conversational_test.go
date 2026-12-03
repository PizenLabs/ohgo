package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A greeting is not repository work. The projection must withhold every
// capability and the evidence briefing so the request carries a minimal prompt
// and the user's message, not tool schemas the model has to decide against.
func TestConversationalShapeOffersNoToolsAndNoBriefing(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational, Objective: "hello"}
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if !shape.Conversational() {
		t.Fatalf("shape for a greeting = %s, want conversational", shape.Summary())
	}
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "write", tier: agent.TierWrite, ops: []contract.ChangeOp{contract.ChangeCreate}},
	}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	res := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: "hello"}},
		Tools:    tools,
	})
	if len(res.Tools) != 0 {
		t.Fatalf("offered tools = %d, want none", len(res.Tools))
	}
	if len(res.Runtime) != 0 || res.Report.StateBlockBytes != 0 {
		t.Fatalf("runtime briefing = %d blocks / %d bytes, want none", len(res.Runtime), res.Report.StateBlockBytes)
	}
	if !res.Report.Conversational {
		t.Fatal("report did not mark the turn conversational")
	}
	if res.Report.AnswerEligible {
		t.Fatal("a conversation has no evidence boundary; it was reported answer-eligible")
	}
}

// A question about the repository keeps its surface: the predicate must not
// turn every informational turn into a conversation.
func TestRepositoryQuestionIsNotConversational(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational, Objective: "explain the architecture of this project"}
	shape := BuildShape(intent, ShapeParams{Authority: "ask"})
	if shape.Conversational() {
		t.Fatalf("repository question = %s, want a work surface", shape.Summary())
	}
	tools := []agent.Tool{testTool{name: "read", tier: agent.TierRead}}
	set := Candidates(shape, NewEvidenceState(), ExecutionState{}, tools, RepositoryFacts{Go: true},
		EvaluateSufficiency(shape, NewEvidenceState(), ExecutionState{}, false))
	if len(set.Tools) == 0 {
		t.Fatal("repository question lost its read surface")
	}
}
