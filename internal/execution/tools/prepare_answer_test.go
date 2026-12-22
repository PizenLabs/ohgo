package tools

import (
	"context"
	"strings"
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

// An oversize claim must reach the parser, not die at the schema: the generic
// anyOf dispatch error ("must match at least one of the schemas") gave the
// model nothing to act on, so its blind retry missed again and burned both
// argument attempts (sessions 3075 and 3077). The parser owns the bound and
// names the entry and its size.
func TestPrepareAnswerOversizeClaimReachesTheParser(t *testing.T) {
	tool := NewPrepareAnswerTool()
	long := strings.Repeat("The pattern builder forwards the options and builds the cache key for every query. ", 8)
	args := map[string]any{"claims": []any{"Short claim.", long}}
	if err := agent.ValidateArgs(tool, args); err != nil {
		t.Fatalf("schema pre-empted the parser's actionable error: %v", err)
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, args)
	if !result.IsError {
		t.Fatal("an oversize claim was accepted")
	}
	for _, want := range []string{"claims[1]", "bytes (limit 600)", "split"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("oversize claim error %q does not name %q", result.Text, want)
		}
	}

	// A count overflow must also reach the parser: the schema's maxItems
	// produced the same unactionable dispatch error in session 3079.
	tooMany := make([]any, 13)
	for i := range tooMany {
		tooMany[i] = "Claim."
	}
	if err := agent.ValidateArgs(tool, map[string]any{"claims": tooMany}); err != nil {
		t.Fatalf("schema pre-empted the parser's count error: %v", err)
	}
	result = tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"claims": tooMany})
	if !result.IsError || !strings.Contains(result.Text, "13 were sent") {
		t.Fatalf("count overflow error = %q", result.Text)
	}
}
