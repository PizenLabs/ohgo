package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/jsonschema"
)

type verbosityTool struct{}

func (verbosityTool) Name() string { return "probe" }
func (verbosityTool) Description() string {
	return "Probe one surface and report its state. " + strings.Repeat(
		"Use this paragraph when the first sentence left something ambiguous. ", 12)
}
func (verbosityTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{"path":{"type":"string","description":"Target path."}}}`))
}
func (verbosityTool) Approval() Approval            { return Approval{Tier: TierRead} }
func (verbosityTool) Exclusive(map[string]any) bool { return false }
func (verbosityTool) Execute(Context, map[string]any) Result {
	return Result{Text: "ok"}
}

// A local model pays the full tool block in prefill and attends to all of it
// every turn. Compaction keeps the schema exact and the first sentence; it
// must not change the argument contract.
func TestCompactSpecsTrimProseAndKeepSchema(t *testing.T) {
	full := SpecsFor([]Tool{verbosityTool{}}, false)[0]
	compact := SpecsFor([]Tool{verbosityTool{}}, true)[0]

	if !strings.HasPrefix(compact.Description, "Probe one surface and report its state.") {
		t.Fatalf("compact description = %q, want the leading sentence", compact.Description)
	}
	if len(compact.Description) >= len(full.Description) {
		t.Fatalf("compact description did not shrink: %d vs %d", len(compact.Description), len(full.Description))
	}
	if len(compact.Description) > CompactDescriptionBytes {
		t.Fatalf("compact description = %d bytes, want <= %d", len(compact.Description), CompactDescriptionBytes)
	}
	if string(compact.Parameters) != string(full.Parameters) {
		t.Fatalf("compact spec changed the parameter schema:\nfull:    %s\ncompact: %s", full.Parameters, compact.Parameters)
	}
	if strings.Contains(compact.Description, "Use this paragraph") {
		t.Fatalf("compact description kept the usage essay: %q", compact.Description)
	}
	if EstimateToolTokensFor([]Tool{verbosityTool{}}, true) >= EstimateToolTokensFor([]Tool{verbosityTool{}}, false) {
		t.Fatal("compact surface did not reduce the estimated tool tokens")
	}
}

// A short description is already minimal; compaction must not mangle it.
func TestCompactSpecsKeepShortDescriptions(t *testing.T) {
	full := SpecsFor([]Tool{overheadTool{}}, false)[0]
	compact := SpecsFor([]Tool{overheadTool{}}, true)[0]
	if compact.Description != full.Description {
		t.Fatalf("short description changed: %q -> %q", full.Description, compact.Description)
	}
}
