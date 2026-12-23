package tools

import (
	"context"
	"encoding/json"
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

// An oversize claim or count must reach the parser, not die at the schema:
// the generic anyOf dispatch error gave the model nothing to act on, so its
// blind retry missed again and burned both argument attempts (sessions 3075,
// 3077, and 3079). The schema advertises maxItems for the model; the
// ArgumentValidator seam keeps the parser's count- and size-aware error on the
// loop path.
func TestPrepareAnswerOversizeClaimReachesTheParser(t *testing.T) {
	tool := NewPrepareAnswerTool()
	long := strings.Repeat("The pattern builder forwards the options and builds the cache key for every query. ", 8)
	args := map[string]any{"claims": []any{"Short claim.", long}}
	err := agent.ValidateArgs(tool, args)
	if err == nil {
		t.Fatal("an oversize claim passed validation")
	}
	for _, want := range []string{"claims[1]", "bytes (limit 600)", "split"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("oversize claim error %q does not name %q", err.Error(), want)
		}
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, args)
	if !result.IsError || result.Text != err.Error()+"; nothing recorded." {
		t.Fatalf("Execute error = %q, want the same parser rejection", result.Text)
	}

	// A count overflow must also reach the parser's count-aware message.
	tooMany := make([]any, 13)
	for i := range tooMany {
		tooMany[i] = "Claim."
	}
	err = agent.ValidateArgs(tool, map[string]any{"claims": tooMany})
	if err == nil {
		t.Fatal("an over-limit claim list passed validation")
	}
	for _, want := range []string{"at most 12", "13 were sent", "merge or drop"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("count overflow error %q does not name %q", err.Error(), want)
		}
	}
}

// The schema must tell the model the claim and limitation bounds before the
// first call, including machine-readable collection bounds.
func TestPrepareAnswerSchemaAdvertisesBounds(t *testing.T) {
	tool := NewPrepareAnswerTool()
	raw := string(tool.Parameters().RawJSON())
	for _, want := range []string{
		"At most 12 claims", "under 600 characters",
		"At most 6 limitations",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("schema description missing %q:\n%s", want, raw)
		}
	}
	var schema map[string]any
	if err := json.Unmarshal(tool.Parameters().RawJSON(), &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, tc := range []struct {
		field string
		limit float64
	}{
		{"claims", 12},
		{"limitations", 6},
	} {
		property, _ := properties[tc.field].(map[string]any)
		branches, _ := property["anyOf"].([]any)
		if len(branches) == 0 {
			t.Fatalf("%s schema has no anyOf branches", tc.field)
		}
		arrayBranch, _ := branches[0].(map[string]any)
		if got, _ := arrayBranch["maxItems"].(float64); got != tc.limit {
			t.Fatalf("%s maxItems = %v, want %v", tc.field, arrayBranch["maxItems"], tc.limit)
		}
	}
}
