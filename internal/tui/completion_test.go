package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func stopTurn() agent.Turn { return agent.Turn{Assistant: ai.AssistantMessage{}} }

// A withheld answer must not reach the task's completion transition. The task
// boundary is a host: if the publication gate refused the prose, the durable
// task records review, not an answered objective.
func TestTurnTaskOutcomeDoesNotCompleteAWithheldAnswer(t *testing.T) {
	turn := agent.Turn{
		Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "It is a Go project."}},
			StopReason: ai.StopEndTurn,
		},
		Answer:       agent.AnswerRejected,
		AnswerReview: "the evidence review did not support the answer",
	}
	action, reason, _ := turnTaskOutcome(nil, []agent.Turn{turn},
		workspace.BuildIntentContract("Explain this project."), nil, nil)
	if action != taskActionReview {
		t.Fatalf("action = %v, want review (reason %q)", action, reason)
	}
	if !strings.Contains(reason, "not published") {
		t.Fatalf("reason = %q, want the publication boundary", reason)
	}
}

func TestTurnTaskOutcomeHonorsEvidenceReview(t *testing.T) {
	turns := []agent.Turn{{Assistant: ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "It is a Go project."}},
		StopReason: ai.StopEndTurn,
	}}}
	action, reason, _ := turnTaskOutcomeWithReview(nil, turns, workspace.BuildIntentContract("Explain this project."), nil, nil,
		"runtime evidence was not sufficient for the objective (INSUFFICIENT) at stage explore",
		false,
		agent.EvidenceProvenance{})
	if action != taskActionReview {
		t.Fatalf("action = %v, want review (reason %q)", action, reason)
	}
	if reason == "" {
		t.Fatal("review has no reason")
	}
}

// A failed tool call followed by a clean stop is reviewable, never complete.
func TestTurnTaskOutcomeRejectsFailedToolCall(t *testing.T) {
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "no match found", IsError: true},
		}}},
		stopTurn(),
	}
	action, reason, _ := turnTaskOutcome(nil, turns, workspace.BuildIntentContract("Update note.txt."), nil, nil)
	if action != taskActionReview {
		t.Fatalf("action = %v, want review (reason %q)", action, reason)
	}
	if reason == "" {
		t.Fatal("review has no evidence reason")
	}
}

// A mutation request that produced no observed change is not complete, even
// when the model says it is done and the todo list is empty.
func TestTurnTaskOutcomeRejectsUnobservedMutation(t *testing.T) {
	action, reason, _ := turnTaskOutcome(nil, []agent.Turn{stopTurn()}, workspace.BuildIntentContract("Update note.txt."), nil, nil)
	if action != taskActionReview {
		t.Fatalf("action = %v, want review (reason %q)", action, reason)
	}
}

// A release transaction that staged the changelog in its shadow, verified it
// with a transaction-bound check, and produced no conflict completes even
// though the request named the bare file "changelog.json". The evidence
// boundary must bridge the bare target to the unique staged repository path.
func TestStagedReleaseTransactionWithBareTargetCompletes(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join("internal", "update", "changelog.json")
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(rel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, rel), []byte("{\n  \"schema\": 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shadow := t.TempDir()
	if err := os.MkdirAll(filepath.Join(shadow, filepath.Dir(rel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shadow, rel), []byte("{\n  \"schema\": 1,\n  \"v0.1.12\": true\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	prompt := "update new version to v0.1.12 and update changelog.json"
	intent := workspace.BuildIntentContract(prompt)
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("intent = %+v, want mutation", intent)
	}
	facts := cognition.RepositoryFacts{Go: true}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{Authority: "build", Facts: facts})
	evidence := cognition.NewEvidenceState()
	projector := cognition.NewProjector(shape, evidence, facts)

	staged := agent.ToolOutcome{
		CallID: "staged-1", ToolName: "bash",
		Args: map[string]any{"command": "./scripts/update-version.sh 0.1.12 --release"},
		Result: agent.Result{
			Text: "staged", Executes: true, Finished: true,
			TransactionID: "tx-release", TransactionOutcome: agent.TransactionActive,
			StagedChanges: []agent.StagedChange{{
				Path: "internal/update/changelog.json", Op: "modify",
				TransactionID: "tx-release", ShadowRoot: shadow,
			}},
		},
	}
	checked := agent.ToolOutcome{
		CallID: "check-1", ToolName: "check", Args: map[string]any{"mode": "run"},
		Result: agent.Result{
			Text: "checks: PASS", Executes: true, Finished: true, Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command: "go test ./...", Check: contract.CheckTest,
				TransactionID: "tx-release",
			},
			TransactionID: "tx-release",
		},
	}
	observed := []agent.Turn{
		{Results: []agent.ToolOutcome{staged}},
		{Results: []agent.ToolOutcome{checked}},
	}
	projected := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: prompt}},
		Turns:    observed,
	})
	if review := projected.Report.EvidenceReview(); review != "" {
		t.Fatalf("verified release transaction stalled on the evidence boundary: %s", review)
	}
	answer := agent.Turn{Assistant: ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "Updated VERSION, CHANGELOG.md, and internal/update/changelog.json for v0.1.12."}},
		StopReason: ai.StopEndTurn,
	}}
	turns := append(append([]agent.Turn(nil), observed...), answer)
	snapshot := agent.CaptureTargets(root, intent, nil)
	action, reason, _ := turnTaskOutcomeForAuthority(nil, turns, intent, snapshot, nil,
		projected.Report.EvidenceReview(), false, agent.EvidenceProvenance{},
		agent.MutationProvenance{}, "build", projectionLimit{})
	if action != taskActionComplete {
		t.Fatalf("action = %v (%s), want complete", action, reason)
	}
}

// A verified change completes only when the contract's evidence is satisfied.
// This case is bounded by the behavioural oracle, not by a target path.
func TestTurnTaskOutcomeAcceptsVerifiedMutation(t *testing.T) {
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "write",
			Result:   agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{"path": "tools/grep.go"}},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "bash",
			Result: agent.Result{
				Text:     "ok",
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Check:  contract.CheckTest,
					Scopes: []agent.VerificationScope{{All: true}},
				},
			},
		}}},
		stopTurn(),
	}
	action, reason, _ := turnTaskOutcome(nil, turns, workspace.BuildIntentContract("Fix the failing tests."), nil, nil)
	if action != taskActionComplete {
		t.Fatalf("action = %v, want complete (reason %q)", action, reason)
	}
}

// A vague mutation prompt with a passing check and in-scope change completes;
// the missing acceptance criteria travel as a non-blocking advisory only.
func TestTurnTaskOutcomeCompletesAmbiguousMutationWithAdvisory(t *testing.T) {
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "write",
			Result:   agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{"path": "tools/grep.go"}},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "bash",
			Result:   agent.Result{Text: "ok", Verifies: true},
		}}},
		stopTurn(),
	}
	intent := workspace.BuildIntentContract("Update the code to be more robust.")
	out := classifyTaskOutcome(nil, turns, intent, nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionComplete {
		t.Fatalf("action = %v (%s), want complete", out.Action, out.Reason)
	}
	if !strings.Contains(out.Advisory, "verifiable target") {
		t.Fatalf("advisory = %q, want the spec advisory retained without review", out.Advisory)
	}
	if strings.Contains(out.Reason, "verifiable target") {
		t.Fatalf("completion reason = %q, want no vague-review reason", out.Reason)
	}
}

// A symlink typechange staged in a shadow transaction drives needs_review with
// the exact pathway and transaction remediation, even when checks passed.
func TestTurnTaskOutcomeReportsStagedTypeChangeRisk(t *testing.T) {
	const path = "crates/gry-core/assets/nomic/foo.json"
	const txID = "tx-20261228-05"
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "bash",
			Result: agent.Result{
				Text: "staged", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "./scripts/release.sh check", TransactionID: txID,
				},
				StagedChanges: []agent.StagedChange{{
					Path: path, Op: "modify", TransactionID: txID, TypeChange: true,
				}},
				TransactionID: txID, TransactionOutcome: agent.TransactionActive,
			},
		}}},
		stopTurn(),
	}
	intent := workspace.BuildIntentContract("Update the code to be more robust.")
	out := classifyTaskOutcome(nil, turns, intent, nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionReview {
		t.Fatalf("action = %v (%s), want review", out.Action, out.Reason)
	}
	for _, want := range []string{path, "typechange", txID, "discard", "restore"} {
		if !strings.Contains(out.Reason, want) {
			t.Fatalf("review reason = %q, want %q", out.Reason, want)
		}
	}
}

// A failed required check remains a hard review reason and names the exact
// check command rather than a generic tool failure.
func TestTurnTaskOutcomeNamesFailedCheck(t *testing.T) {
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "write",
			Result:   agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{"path": "note.txt"}},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "bash",
			Result: agent.Result{
				Text:         "FAIL\tgo test ./...",
				IsError:      true,
				FailureClass: agent.ToolFailureVerification,
				Executes:     true,
				Finished:     true,
				Diagnosis:    &agent.VerificationEvidence{Command: "go test ./...", Check: contract.CheckTest},
				Details:      map[string]any{"command": "go test ./..."},
			},
		}}},
		stopTurn(),
	}
	out := classifyTaskOutcome(nil, turns, workspace.BuildIntentContract("Update note.txt."), nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionReview {
		t.Fatalf("action = %v (%s), want review", out.Action, out.Reason)
	}
	if !strings.Contains(out.Reason, "go test ./...") {
		t.Fatalf("review reason = %q, want the failed check named", out.Reason)
	}
}

// A skipped required check (precondition/unavailable) cites the check name in
// the review reason instead of only the generic verification gap.
func TestTurnTaskOutcomeNamesSkippedRequiredCheck(t *testing.T) {
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "write",
			Result:   agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{"path": "note.txt"}},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "check",
			Result: agent.Result{
				Text: "checks: SKIPPED_PRECONDITION",
				Details: map[string]any{
					"status": "SKIPPED_PRECONDITION", "mode": "run",
					"checks": []map[string]any{{
						"command": "go build ./...", "status": "SKIPPED_PRECONDITION",
						"precondition": "generated artifact absent",
					}},
				},
			},
		}}},
		stopTurn(),
	}
	out := classifyTaskOutcome(nil, turns, workspace.BuildIntentContract("Update note.txt."), nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionReview {
		t.Fatalf("action = %v (%s), want review", out.Action, out.Reason)
	}
	if !strings.Contains(out.Reason, "go build ./...") {
		t.Fatalf("review reason = %q, want the skipped check named", out.Reason)
	}
}

// Cancellation is a recoverable pause, never completion and never failure.
func TestTurnTaskOutcomePausesOnCancellation(t *testing.T) {
	action, reason, _ := turnTaskOutcome(context.Canceled, []agent.Turn{stopTurn()}, workspace.BuildIntentContract("Explain this."), nil, nil)
	if action != taskActionPause || reason != "interrupted" {
		t.Fatalf("action/reason = %v/%q, want pause/interrupted", action, reason)
	}
}

// A turn-cap stop is recoverable, not a failure of the work.
func TestTurnTaskOutcomePausesOnTurnLimit(t *testing.T) {
	action, reason, _ := turnTaskOutcome(agent.ErrTurnLimit, []agent.Turn{stopTurn()}, workspace.BuildIntentContract("Explain this."), nil, nil)
	if action != taskActionPause || reason != "turn limit reached" {
		t.Fatalf("action/reason = %v/%q, want pause/turn limit reached", action, reason)
	}
}

// A real execution error is a failure, not a review.
func TestTurnTaskOutcomeFailsOnExecutionError(t *testing.T) {
	action, reason, _ := turnTaskOutcome(errors.New("provider unavailable"), nil, workspace.BuildIntentContract("Explain this."), nil, nil)
	if action != taskActionFail || reason != "provider unavailable" {
		t.Fatalf("action/reason = %v/%q, want fail/provider unavailable", action, reason)
	}
}

// The Next.js migration trace: the technology target is semantic, the mutation
// is attributed by the run journal, and the build that followed the change
// proves the objective at the durable task boundary.
func TestTurnTaskOutcomeProvesTechnologyMigration(t *testing.T) {
	intent := workspace.BuildIntentContract("ok, convert this project to Next.js help me")
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{
			{ToolName: "write", Result: agent.Result{
				Text: "wrote", Mutates: true,
				Details: map[string]any{"path": "package.json"},
			}},
			{ToolName: "write", Result: agent.Result{
				Text: "wrote", Mutates: true,
				Details: map[string]any{"path": "app/page.tsx"},
			}},
		}},
		{Results: []agent.ToolOutcome{{
			ToolName: "bash",
			Result: agent.Result{
				Text: "$ npx create-next-app .", Mutates: true,
				Executes: true, Finished: true,
				Details: map[string]any{"command": "npx create-next-app ."},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "bash",
			Result: agent.Result{
				Text: "$ npm run build", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Check:  contract.CheckBuild,
					Scopes: []agent.VerificationScope{{All: true}},
				},
				Details: map[string]any{"command": "npm run build"},
			},
		}}},
		stopTurn(),
	}
	mutations := agent.MutationProvenance{
		Captured: true,
		Source:   "recovery.edit",
		Turn:     1,
		Changes: []agent.MutationChange{
			{Path: "package.json", Status: "M"},
			{Path: "app/page.tsx", Status: "A"},
			{Path: "next.config.ts", Status: "A"},
		},
	}
	action, reason, _ := turnTaskOutcomeForAuthority(nil, turns, intent, nil, nil, "", false,
		agent.EvidenceProvenance{}, mutations, "build", projectionLimit{})
	if action != taskActionComplete {
		t.Fatalf("action = %v (%s), want complete", action, reason)
	}
}
