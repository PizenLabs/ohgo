package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func TestDiscardedTransactionRetiresStagedMutationEvidence(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveTurns(TaskShape{}, []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "stage-1", ToolName: "bash",
		Result: agent.Result{
			Text: "staged a.go in tx-1",
			StagedChanges: []agent.StagedChange{{
				Path: "a.go", Op: "modify", TransactionID: "tx-1", ShadowRoot: "/tmp/shadow",
			}},
			TransactionID: "tx-1", TransactionOutcome: agent.TransactionActive,
		},
	}}}})
	if item, ok := state.Find("mutation:a.go"); !ok || item.Status != StatusKnown {
		t.Fatalf("staged mutation evidence missing after stage: ok=%v item=%+v", ok, item)
	}

	state.ObserveTurns(TaskShape{}, []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "abort-1", ToolName: "bash",
		Result: agent.Result{
			Text:     "transaction tx-1 aborted; shadow changes discarded: a.go",
			Executes: true, Finished: true,
			TransactionID: "tx-1", TransactionOutcome: agent.TransactionDiscarded,
		},
	}}}})
	if item, ok := state.Find("mutation:a.go"); ok {
		t.Fatalf("aborted transaction left mutation evidence: %+v", item)
	}
	if _, ok := state.LastMutationSeq["a.go"]; ok {
		t.Fatal("aborted transaction left a LastMutationSeq entry")
	}
}

func TestAppliedTransactionReplacesStagedEvidenceWithHostMutation(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveTurns(TaskShape{}, []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "stage-1", ToolName: "bash",
		Result: agent.Result{
			Text: "staged a.go in tx-1",
			StagedChanges: []agent.StagedChange{{
				Path: "a.go", Op: "modify", TransactionID: "tx-1", ShadowRoot: "/tmp/shadow",
			}},
			TransactionID: "tx-1", TransactionOutcome: agent.TransactionActive,
		},
	}}}})
	state.ObserveTurns(TaskShape{}, []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "commit-1", ToolName: "bash",
		Result: agent.Result{
			Text:    "transaction tx-1 applied to host: a.go",
			Mutates: true, AffectedPaths: []string{"a.go"},
			Executes: true, Finished: true,
			TransactionID: "tx-1", TransactionOutcome: agent.TransactionApplied,
			Details: map[string]any{"command": "tx commit tx-1"},
		},
	}}}})
	item, ok := state.Find("mutation:a.go")
	if !ok || item.Status != StatusKnown {
		t.Fatalf("commit did not record a host mutation: ok=%v item=%+v", ok, item)
	}
	if item.Source.TransactionID != "" {
		t.Fatalf("host mutation kept transaction identity: %+v", item.Source)
	}
}
