package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func txTurn(outcomes ...ToolOutcome) Turn {
	return Turn{Results: outcomes}
}

func txAnswerTurn(text string) Turn {
	return Turn{Assistant: ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}}
}

func stagedOutcome(txID string, verified bool, paths ...string) ToolOutcome {
	changes := make([]StagedChange, 0, len(paths))
	for _, path := range paths {
		changes = append(changes, StagedChange{Path: path, Op: "modify", TransactionID: txID, ShadowRoot: "/shadow/" + txID})
	}
	verification := (*VerificationEvidence)(nil)
	if verified {
		verification = &VerificationEvidence{Command: "go test ./...", TransactionID: txID}
	}
	return ToolOutcome{
		CallID: "staged-" + txID, ToolName: "bash",
		Result: Result{
			Text:     "staged in " + txID,
			Executes: true, Finished: true, Verifies: verified,
			Verification:  verification,
			StagedChanges: changes,
			TransactionID: txID, TransactionOutcome: TransactionActive,
		},
	}
}

func checkOutcome(txID string) ToolOutcome {
	return ToolOutcome{
		CallID: "check-" + txID, ToolName: "check",
		Result: Result{
			Text: "checks: PASS", Executes: true, Finished: true, Verifies: true,
			Verification:  &VerificationEvidence{Command: "go test ./...", TransactionID: txID},
			TransactionID: txID,
		},
	}
}

func commitOutcome(txID string, paths ...string) ToolOutcome {
	return ToolOutcome{
		CallID: "commit-" + txID, ToolName: "bash",
		Result: Result{
			Text: "applied", Executes: true, Finished: true, Mutates: true,
			AffectedPaths: paths, TransactionID: txID, TransactionOutcome: TransactionApplied,
		},
	}
}

func abortOutcome(txID string) ToolOutcome {
	return ToolOutcome{
		CallID: "abort-" + txID, ToolName: "bash",
		Result: Result{
			Text: "aborted", Executes: true, Finished: true,
			TransactionID: txID, TransactionOutcome: TransactionDiscarded,
		},
	}
}

func hostCheckOutcome() ToolOutcome {
	return ToolOutcome{
		CallID: "check-host", ToolName: "check",
		Result: Result{
			Text: "checks: PASS", Executes: true, Finished: true, Verifies: true,
			Verification: &VerificationEvidence{Command: "go test ./..."},
		},
	}
}

func TestStagedTransactionRequiresItsOwnShadowVerification(t *testing.T) {
	turns := []Turn{
		txTurn(stagedOutcome("tx-1", false, "a.go")),
		txTurn(hostCheckOutcome()),
		txAnswerTurn("done"),
	}
	verdict := EvaluateCompletion(turns, true)
	if verdict.Complete() {
		t.Fatal("a host check completed a staged transaction without observing its shadow")
	}
	if !strings.Contains(verdict.Reason, "not verified inside the transaction") {
		t.Fatalf("reason = %q, want transaction verification boundary", verdict.Reason)
	}

	verified := append(append([]Turn(nil), turns[:1]...), txTurn(checkOutcome("tx-1")), txAnswerTurn("done"))
	if got := EvaluateCompletion(verified, true); !got.Complete() {
		t.Fatalf("a check bound to the staged transaction did not complete: %s", got.Reason)
	}
}

func TestStagedTransactionVerificationIsInvalidatedByLaterStagedChange(t *testing.T) {
	turns := []Turn{
		txTurn(stagedOutcome("tx-1", false, "a.go")),
		txTurn(checkOutcome("tx-1")),
		txTurn(stagedOutcome("tx-1", false, "a.go", "b.go")),
		txAnswerTurn("done"),
	}
	verdict := EvaluateCompletion(turns, true)
	if verdict.Complete() {
		t.Fatal("a later staged change reused an earlier transaction check")
	}
	if !strings.Contains(verdict.Reason, "not verified inside the transaction") {
		t.Fatalf("reason = %q, want transaction verification boundary", verdict.Reason)
	}
}

func TestCommittedTransactionRequiresHostVerificationAfterCommit(t *testing.T) {
	unchecked := []Turn{
		txTurn(stagedOutcome("tx-1", true, "a.go")),
		txTurn(commitOutcome("tx-1", "a.go")),
		txAnswerTurn("done"),
	}
	verdict := EvaluateCompletion(unchecked, true)
	if verdict.Complete() {
		t.Fatal("commit completed without a host check after applying the change")
	}
	if !strings.Contains(verdict.Reason, "not followed by a successful verification") {
		t.Fatalf("reason = %q, want post-change verification boundary", verdict.Reason)
	}

	checked := append(append([]Turn(nil), unchecked[:2]...), txTurn(hostCheckOutcome()), txAnswerTurn("done"))
	if got := EvaluateCompletion(checked, true); !got.Complete() {
		t.Fatalf("commit plus host check did not complete: %s", got.Reason)
	}
}

func TestDiscardedTransactionDoesNotSatisfyMutationObjective(t *testing.T) {
	turns := []Turn{
		txTurn(stagedOutcome("tx-1", false, "a.go")),
		txTurn(abortOutcome("tx-1")),
		txAnswerTurn("done"),
	}
	verdict := EvaluateCompletion(turns, true)
	if verdict.Complete() {
		t.Fatal("an aborted transaction satisfied a mutation objective")
	}
	if !strings.Contains(verdict.Reason, "no change was observed") {
		t.Fatalf("reason = %q, want no observed change", verdict.Reason)
	}
}

func TestStagedChangesFromTurnsRetiresCommittedAndDiscardedTransactions(t *testing.T) {
	turns := []Turn{
		txTurn(stagedOutcome("tx-1", false, "a.go")),
		txTurn(stagedOutcome("tx-2", false, "b.go")),
		txTurn(commitOutcome("tx-1", "a.go")),
	}
	remaining := StagedChangesFromTurns(turns)
	if len(remaining) != 1 || remaining[0].Path != "b.go" || remaining[0].TransactionID != "tx-2" {
		t.Fatalf("remaining staged = %+v, want only tx-2/b.go", remaining)
	}
	turns = append(turns, txTurn(abortOutcome("tx-2")))
	if remaining := StagedChangesFromTurns(turns); len(remaining) != 0 {
		t.Fatalf("aborted transaction staging survived: %+v", remaining)
	}
}

func conflictOutcome(txID string) ToolOutcome {
	return ToolOutcome{
		CallID: "conflict-" + txID, ToolName: "bash",
		Result: Result{
			Text: "commit conflict: host changed", IsError: true,
			Executes: true, Finished: true,
			TransactionID: txID, TransactionOutcome: TransactionConflict,
			FailureClass: ToolFailureRuntime,
		},
	}
}

// Concurrent host drift while a transaction is open invalidates the shadow
// verification receipt. A later arbitrary host check must not clear the
// failure and let the stale receipt reach completion.
func TestConflictMarksVerificationReceiptStaleAndBlocksCompletion(t *testing.T) {
	turns := []Turn{
		txTurn(stagedOutcome("tx-1", false, "a.go")),
		txTurn(checkOutcome("tx-1")),
		txTurn(conflictOutcome("tx-1")),
		txTurn(hostCheckOutcome()),
		txAnswerTurn("done"),
	}
	verdict := EvaluateCompletion(turns, true)
	if verdict.Complete() {
		t.Fatal("a stale transaction receipt reached completion after a commit conflict")
	}
	if !strings.Contains(verdict.Reason, "STALE") {
		t.Fatalf("reason = %q, want the receipt named STALE", verdict.Reason)
	}
	mutated, verified := CompletionEvidence(turns, true)
	if !mutated || verified {
		t.Fatalf("CompletionEvidence = mutated:%v verified:%v, want mutated but unverified after conflict", mutated, verified)
	}
}

// A fresh in-transaction check after the conflict replaces the stale receipt;
// the task is recoverable rather than permanently poisoned.
func TestReVerificationAfterConflictClearsStaleReceipt(t *testing.T) {
	turns := []Turn{
		txTurn(stagedOutcome("tx-1", false, "a.go")),
		txTurn(checkOutcome("tx-1")),
		txTurn(conflictOutcome("tx-1")),
		txTurn(stagedOutcome("tx-1", true, "a.go")),
		txAnswerTurn("done"),
	}
	verdict := EvaluateCompletion(turns, true)
	if !verdict.Complete() {
		t.Fatalf("a re-verified transaction after conflict did not recover: %s", verdict.Reason)
	}
}

// A staged symlink materialization is a hard post-execution risk even when the
// transaction's shadow check passed. The reason names the exact paths, the
// typechange, the transaction id, and the remediation.
func TestStagedTypeChangeDrivesConcreteReviewReason(t *testing.T) {
	const txID = "tx-20261228-05"
	const path = "crates/gry-core/assets/nomic/foo.json"
	staged := StagedChange{
		Path: path, Op: "modify", TransactionID: txID, ShadowRoot: "/shadow/" + txID,
		TypeChange: true,
	}
	turns := []Turn{
		txTurn(ToolOutcome{
			CallID: "staged-typechange", ToolName: "bash",
			Result: Result{
				Text: "staged and checked", Executes: true, Finished: true, Verifies: true,
				Verification: &VerificationEvidence{
					Command: "./scripts/release.sh check", Check: "test", TransactionID: txID,
				},
				StagedChanges: []StagedChange{staged},
				TransactionID: txID, TransactionOutcome: TransactionActive,
			},
		}),
		txAnswerTurn("Done."),
	}
	intent := contract.IntentContract{
		Objective: "Update the code to be more robust.",
		Kind:      contract.ObjectiveMutation,
		Ambiguous: true,
		Issues:    []string{SpecAdvisoryMissingAcceptance},
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns: turns, Contract: intent,
	})
	if verdict.Complete() {
		t.Fatal("a staged symlink typechange was reported complete")
	}
	for _, want := range []string{path, "typechange", txID, "discard", "restore", "tx abort " + txID} {
		if !strings.Contains(verdict.Reason, want) {
			t.Fatalf("reason = %q, want %q", verdict.Reason, want)
		}
	}
	if verdict.Advisory != "" {
		t.Fatalf("advisory = %q, want cleared while a hard review reason is active", verdict.Advisory)
	}
}

// A staged change outside the requested allowlist drifts scope in the shadow
// and names the path plus the transaction remediation instead of a vague spec
// reason.
func TestStagedScopeDriftNamesPathAndTransaction(t *testing.T) {
	const txID = "tx-20261228-06"
	turns := []Turn{
		txTurn(ToolOutcome{
			CallID: "staged-drift", ToolName: "bash",
			Result: Result{
				Text: "staged and checked", Executes: true, Finished: true, Verifies: true,
				Verification: &VerificationEvidence{
					Command: "go test ./...", Check: "test", TransactionID: txID,
				},
				StagedChanges: []StagedChange{{
					Path: "stray.txt", Op: "add", TransactionID: txID,
				}},
				TransactionID: txID, TransactionOutcome: TransactionActive,
			},
		}),
		txAnswerTurn("Done."),
	}
	intent := contract.IntentContract{
		Objective: "Update allowed.go",
		Kind:      contract.ObjectiveMutation,
		MutationScope: contract.MutationScope{
			Kind: contract.MutationScopePaths, Files: []string{"allowed.go"},
		},
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: turns, Contract: intent})
	if verdict.Complete() {
		t.Fatal("an out-of-scope staged path was reported complete")
	}
	for _, want := range []string{"stray.txt", "outside the requested scope", txID, "discard or restore"} {
		if !strings.Contains(verdict.Reason, want) {
			t.Fatalf("reason = %q, want %q", verdict.Reason, want)
		}
	}
}
