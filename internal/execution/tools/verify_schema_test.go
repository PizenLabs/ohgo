package tools

import (
	"strings"
	"testing"
)

// The model sees the tool schema before it writes a verification plan. The
// viewports property must state that it only selects sizes and needs a paired
// assertion, so a viewports-only plan is not discovered by trial and error.
func TestVerifySchemaStatesViewportsRequirement(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	schema := string(tool.Parameters().RawJSON())
	for _, want := range []string{
		"Viewports only choose sizes",
		"pair them with geometry, motion, measure, or appearance",
		"viewports alone is rejected",
	} {
		if !strings.Contains(schema, want) {
			t.Fatalf("verify schema does not state %q: %s", want, schema)
		}
	}
}
