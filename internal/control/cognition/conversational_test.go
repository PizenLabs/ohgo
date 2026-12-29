package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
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

// A question about the active product's own defaults is a repository inquiry
// even though it names no path. The old routing treated "value used by X"
// as a structural references request and then as a no-tools conversation,
// producing contradictory directives on turn 1.
func TestWorkspaceProductFactRoutesToToolsWithoutStructuralFacet(t *testing.T) {
	const text = "What is the built-in fallback value used by Widget when no value has been specified?"
	intent := workspace.BuildIntentContract(text)
	if len(intent.RequiredFacets) != 0 {
		t.Fatalf("required facets = %+v, want none for a product-default question", intent.RequiredFacets)
	}
	facts := RepositoryFacts{Go: true, ProjectName: "widget"}
	shape := BuildShape(intent, ShapeParams{Authority: "ask", Facts: facts})
	if shape.Conversational() {
		t.Fatalf("shape = %s, want a read-only workspace inquiry", shape.Summary())
	}
	if !shape.RepositoryScope {
		t.Fatal("product-default question was not routed to the repository")
	}
	if shape.NeedsRelationshipNavigation {
		t.Fatal("ordinary 'used by' prose became structural relationship navigation")
	}
	projector := NewProjector(shape, NewEvidenceState(), facts)
	res := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: text}},
		Tools:    []agent.Tool{testTool{name: "read", tier: agent.TierRead}},
	})
	if res.Report.Conversational {
		t.Fatal("projection marked a workspace-fact question conversational (no tools)")
	}
	if len(res.Tools) == 0 {
		t.Fatal("turn 1 lost its read tool surface")
	}
	for _, block := range res.Runtime {
		if strings.Contains(strings.ToLower(block), "structural relationship question") {
			t.Fatalf("runtime state injected a structural hint: %q", block)
		}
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
