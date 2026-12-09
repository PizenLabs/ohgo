package tools

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// The schema and the parser must agree on the encoded-array compatibility
// shape; otherwise the model sees "must be of type array" and can only repeat
// the same call.
func TestPrepareAnswerAcceptsJSONEncodedClaimArray(t *testing.T) {
	tool := NewPrepareAnswerTool()
	args := map[string]any{
		"claims":      `["The project has a binary.","The project stores a graph."]`,
		"limitations": `["Runtime behavior was not observed."]`,
	}
	if err := agent.ValidateArgs(tool, args); err != nil {
		t.Fatalf("schema rejected the encoded array: %v", err)
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, args)
	if result.IsError {
		t.Fatalf("Execute: %s", result.Text)
	}
	details, ok := result.Details.(agent.AnswerPlanResult)
	if !ok {
		t.Fatalf("details = %T, want AnswerPlanResult", result.Details)
	}
	if len(details.Plan.Claims) != 2 || len(details.Plan.Limitations) != 1 {
		t.Fatalf("plan = %+v, want the decoded claims and limitation", details.Plan)
	}
}
