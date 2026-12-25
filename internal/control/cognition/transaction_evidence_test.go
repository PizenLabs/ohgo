package cognition

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func stagedTxOutcome(txID string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: "stage-" + txID, ToolName: "bash",
		Result: agent.Result{
			Text: "staged a.go in " + txID,
			StagedChanges: []agent.StagedChange{{
				Path: "a.go", Op: "modify", TransactionID: txID, ShadowRoot: "/tmp/shadow",
			}},
			Executes: true, Finished: true,
			TransactionID: txID, TransactionOutcome: agent.TransactionActive,
		},
	}
}

func shadowCheckOutcome(txID string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: "check-" + txID, ToolName: "check",
		Result: agent.Result{
			Text: "go test ./... passed", Executes: true, Finished: true, Verifies: true,
			Verification:  &agent.VerificationEvidence{Command: "go test ./...", TransactionID: txID},
			TransactionID: txID,
		},
	}
}

func txControlOutcome(callID, txID string, outcome agent.TransactionOutcome) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: callID, ToolName: "bash",
		Result: agent.Result{
			Text:     "transaction " + txID + " " + string(outcome),
			Executes: true, Finished: true,
			TransactionID: txID, TransactionOutcome: outcome,
		},
	}
}

func resumeEvidence(t *testing.T, state *EvidenceState) *EvidenceState {
	t.Helper()
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal evidence: %v", err)
	}
	var resumed EvidenceState
	if err := json.Unmarshal(encoded, &resumed); err != nil {
		t.Fatalf("unmarshal evidence: %v", err)
	}
	if resumed.Version != EvidenceVersion {
		t.Fatalf("resumed schema version = %d, want %d", resumed.Version, EvidenceVersion)
	}
	return &resumed
}

func hasTransactionReceipt(state *EvidenceState, txID string) bool {
	for _, item := range state.Items {
		if strings.HasPrefix(item.ID, "verification:") && item.Source.TransactionID == txID {
			return true
		}
	}
	return false
}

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

// Compaction must not resurrect an aborted transaction's staged change or its
// shadow verification receipt. The checkpoint is serialized (schema v14) and
// resumed; both the resumed execution state and the compaction projection must
// be free of the aborted candidate and its receipt.
func TestCompactionResumeDoesNotResurrectAbortedTransactionEvidence(t *testing.T) {
	shape := TaskShape{
		Objective: "modify a.go", Kind: contract.ObjectiveMutation,
		Authority: Authority{Workspace: "build", MutationAllowed: true, ExecutionAllowed: true},
	}
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{{Results: []agent.ToolOutcome{
		stagedTxOutcome("tx-1"), shadowCheckOutcome("tx-1"),
	}}})
	if _, ok := state.Find("mutation:a.go"); !ok {
		t.Fatal("staged mutation was not recorded")
	}
	if !hasTransactionReceipt(state, "tx-1") {
		t.Fatal("shadow verification receipt was not recorded")
	}
	if !ExecutionFromEvidence(state).VerifiedAfterMutation {
		t.Fatal("the pre-abort staged transaction should have been verified")
	}

	state.ObserveTurns(shape, []agent.Turn{{Results: []agent.ToolOutcome{
		txControlOutcome("abort-1", "tx-1", agent.TransactionDiscarded),
	}}})

	resumed := resumeEvidence(t, state)
	if _, ok := resumed.Find("mutation:a.go"); ok {
		t.Fatal("aborted staged mutation survived compaction resume")
	}
	if hasTransactionReceipt(resumed, "tx-1") {
		t.Fatal("aborted shadow verification receipt survived compaction resume")
	}
	if ExecutionFromEvidence(resumed).VerifiedAfterMutation {
		t.Fatal("resumed state treats an aborted transaction as verified")
	}
	projection := CompactionProjection(shape, resumed, "IN_PROGRESS", "", nil)
	joined := strings.Join(projection.Blocks, "\n")
	if strings.Contains(joined, "staged a.go") {
		t.Fatalf("projection resurrected the aborted staged change:\n%s", joined)
	}
	if strings.Contains(joined, "go test ./...") {
		t.Fatalf("projection resurrected the aborted shadow receipt:\n%s", joined)
	}
}

// A commit conflict invalidates the shadow receipt but keeps the active staged
// change. After compaction and resume the receipt must stay gone: only a new
// in-transaction verification can prove the staged bytes.
func TestCompactionResumeDropsStaleReceiptAfterConflict(t *testing.T) {
	shape := TaskShape{
		Objective: "modify a.go", Kind: contract.ObjectiveMutation,
		Authority: Authority{Workspace: "build", MutationAllowed: true, ExecutionAllowed: true},
	}
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{{Results: []agent.ToolOutcome{
		stagedTxOutcome("tx-1"), shadowCheckOutcome("tx-1"),
	}}})
	state.ObserveTurns(shape, []agent.Turn{{Results: []agent.ToolOutcome{
		txControlOutcome("conflict-1", "tx-1", agent.TransactionConflict),
	}}})

	if _, ok := state.Find("mutation:a.go"); !ok {
		t.Fatal("an active conflicted transaction must keep its staged change")
	}
	if hasTransactionReceipt(state, "tx-1") {
		t.Fatal("conflict left a stale shadow verification receipt")
	}
	resumed := resumeEvidence(t, state)
	if hasTransactionReceipt(resumed, "tx-1") {
		t.Fatal("stale receipt survived compaction resume")
	}
	if ExecutionFromEvidence(resumed).VerifiedAfterMutation {
		t.Fatal("resumed state treats a conflicted transaction as verified")
	}
}
