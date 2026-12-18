package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// TestCompactionProjectionIsDeterministicAndStructured defends the state-first
// contract: the same runtime state produces the same bytes, with authority,
// objective, completion, and evidence classes explicit.
func TestCompactionProjectionIsDeterministicAndStructured(t *testing.T) {
	shape := TaskShape{
		Objective:   "fix the failing store test",
		Kind:        contract.ObjectiveMutation,
		Authority:   Authority{Workspace: "build", MutationAllowed: true, ExecutionAllowed: true},
		Constraints: []string{"do not change the public API"},
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyScope, Scope: "./internal/store", Check: contract.CheckTest,
		}},
	}
	evidence := NewEvidenceState()
	evidence.Items = []EvidenceItem{
		{ID: "verification:test", Status: StatusKnown, Seq: 2, Summary: "go test ./internal/store passed",
			Source: Source{Check: "test", Scope: "./internal/store"}},
		{ID: "mutation:store.go", Status: StatusKnown, Seq: 1, Summary: "store.go changed",
			Provenance: ProvenanceObservation, Source: Source{Path: "internal/store/store.go"}},
	}
	first := CompactionProjection(shape, evidence, "NEEDS_REVIEW", "run the store test", nil)
	second := CompactionProjection(shape, evidence, "NEEDS_REVIEW", "run the store test", nil)
	if first.Digest != "" || second.Digest != "" {
		t.Fatal("projection filled a digest before validation")
	}
	if strings.Join(first.Blocks, "\n") != strings.Join(second.Blocks, "\n") {
		t.Fatal("projection is not deterministic")
	}
	for _, want := range []string{"build", "fix the failing store test", "NEEDS_REVIEW", "do not change the public API"} {
		joined := first.Authority + "\n" + first.Objective + "\n" + first.Completion + "\n" + strings.Join(first.Blocks, "\n")
		if !strings.Contains(joined, want) {
			t.Fatalf("projection lost %q:\n%s", want, joined)
		}
	}
	if first.Counts.Verifications != 1 || first.Counts.Changes != 1 {
		t.Fatalf("counts = %+v, want one verification and one change", first.Counts)
	}
}

// TestValidateCompactionProjectionRejectsAuthoritativeDrift defends the trust
// boundary: a candidate may add evidence detail but cannot change authority,
// objective, or completion state.
func TestValidateCompactionProjectionRejectsAuthoritativeDrift(t *testing.T) {
	baseline := CompactionProjection(TaskShape{
		Objective: "explain the allocator",
		Kind:      contract.ObjectiveInformational,
		Authority: Authority{Workspace: "ask", ReadOnly: true},
	}, NewEvidenceState(), "IN_PROGRESS", "", nil)
	if err := ValidateCompactionProjection(baseline, baseline); err != nil {
		t.Fatalf("baseline rejected itself: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(agent.ContextProjection) agent.ContextProjection
	}{
		{"authority", func(p agent.ContextProjection) agent.ContextProjection { p.Authority = "BUILD"; return p }},
		{"objective", func(p agent.ContextProjection) agent.ContextProjection {
			p.Objective = "change the allocator"
			return p
		}},
		{"completion", func(p agent.ContextProjection) agent.ContextProjection { p.Completion = "PROVEN"; return p }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := tc.mutate(baseline)
			if err := ValidateCompactionProjection(candidate, baseline); err == nil {
				t.Fatalf("candidate with changed %s was accepted", tc.name)
			}
		})
	}
}

// A task checkpoint supplies orientation blocks, but accepted runtime
// observations must still be compacted into the reconstructed context instead
// of being replayed as raw tool payloads.
func TestCompactionProjectionIncludesAcceptedEvidenceWithTaskBlocks(t *testing.T) {
	shape := TaskShape{
		Objective: "redesign the site",
		Kind:      contract.ObjectiveMutation,
		Authority: Authority{Workspace: "build", MutationAllowed: true, ExecutionAllowed: true},
	}
	evidence := NewEvidenceState()
	evidence.Items = []EvidenceItem{
		{
			ID: "file:index.html", Status: StatusKnown, Seq: 1,
			Summary: "index.html: 189 lines — <!doctype html>",
			Source:  Source{Tool: "read", Path: "index.html", StartLine: 1, EndLine: 189},
		},
		{
			ID: "mutation:index.html", Status: StatusKnown, Seq: 2,
			Summary: "changed index.html (8354 bytes)",
			Source:  Source{Tool: "write", Path: "index.html"},
		},
	}
	blocks := []string{"Status: RUNNING", "Next action: verify the page"}
	first := CompactionProjection(shape, evidence, "IN_PROGRESS", "", blocks)
	second := CompactionProjection(shape, evidence, "IN_PROGRESS", "", blocks)
	if strings.Join(first.Blocks, "\n") != strings.Join(second.Blocks, "\n") {
		t.Fatal("evidence projection is not deterministic")
	}
	joined := strings.Join(first.Blocks, "\n")
	for _, want := range []string{
		"Status: RUNNING",
		"file:index.html [KNOWN/observation] index.html: 189 lines",
		"mutation:index.html [KNOWN/observation] changed index.html (8354 bytes)",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("projection lost %q:\n%s", want, joined)
		}
	}
	if len(blocks) != 2 {
		t.Fatalf("caller blocks mutated: %#v", blocks)
	}
}

// A failing diagnosis and a passing verification are proof. They must survive
// trim pressure from ordinary file reads and appear before those reads in the
// compaction projection with their command and exit status intact.
func TestCompactionRetainsProofBeforeOrdinaryEvidence(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "check",
		Result: agent.Result{
			Text:    "--- FAIL: TestZero (0.00s)\nFAIL\tgithub.com/gotify/server/v3/database 0.01s",
			IsError: true, FailureClass: agent.ToolFailureVerification,
			Details: map[string]any{"command": "go test ./database/...", "exitCode": 1},
			Diagnosis: &agent.VerificationEvidence{Class: agent.VerificationTest,
				Target: agent.TargetIdentity{Kind: "command", Primary: "go test ./database/..."}},
		},
	})
	for i := 0; i < 40; i++ {
		state.ObserveOutcome(agent.ToolOutcome{
			ToolName: "read", Args: map[string]any{"path": "pkg/file" + string(rune('a'+i%26)) + ".go"},
			Result: agent.Result{Text: strings.Repeat("x", 3000), Details: map[string]any{"path": "pkg/file.go"}},
		})
	}
	var diagnosis EvidenceItem
	found := false
	for _, item := range state.Items {
		if strings.HasPrefix(item.ID, "diagnosis:") {
			diagnosis, found = item, true
		}
	}
	if !found {
		t.Fatal("diagnosis proof was evicted by file reads")
	}
	if !strings.Contains(diagnosis.Summary, "go test ./database/...") || !strings.Contains(diagnosis.Summary, "exit 1") {
		t.Fatalf("diagnosis summary lost command/exit: %q", diagnosis.Summary)
	}
	shape := TaskShape{Objective: "fix database", Kind: contract.ObjectiveMutation,
		Authority: Authority{Workspace: "build", MutationAllowed: true, ExecutionAllowed: true}}
	projection := CompactionProjection(shape, state, "IN_PROGRESS", "", nil)
	joined := strings.Join(projection.Blocks, "\n")
	if !strings.Contains(joined, "diagnosis ") {
		t.Fatalf("compaction projection dropped proof:\n%s", joined)
	}
	if strings.Index(joined, "diagnosis ") > strings.Index(joined, "file:pkg/") {
		t.Fatalf("proof was projected after ordinary file evidence:\n%s", joined)
	}
}
