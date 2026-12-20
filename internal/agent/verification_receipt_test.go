package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// receiptTxn is a no-op edit transaction: these tests exercise the receipt,
// not checkpoint persistence.
type receiptTxn struct{}

func (receiptTxn) Commit(context.Context) error         { return nil }
func (receiptTxn) Abort()                               {}
func (receiptTxn) Mutation() (MutationProvenance, bool) { return MutationProvenance{}, false }

// receiptJournal records a source identity at a passing check and reports the
// current identity on demand.
type receiptJournal struct {
	marked  string
	current string
}

func (j *receiptJournal) BeginEdit(context.Context, EditBoundary) (EditTransaction, error) {
	return receiptTxn{}, nil
}
func (j *receiptJournal) MarkVerification(context.Context) (string, error) { return j.marked, nil }
func (j *receiptJournal) SourceIdentity(context.Context) (string, error)   { return j.current, nil }

type receiptEditTool struct{}

func (t *receiptEditTool) Name() string        { return "write" }
func (t *receiptEditTool) Description() string { return "write fixture" }
func (t *receiptEditTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *receiptEditTool) Approval() Approval            { return Approval{Tier: TierWrite} }
func (t *receiptEditTool) Exclusive(map[string]any) bool { return false }
func (t *receiptEditTool) Execute(Context, map[string]any) Result {
	return Result{Text: "written", Mutates: true, AffectedPaths: []string{"app.ts"}}
}

type receiptCheckTool struct{ ran atomic.Int64 }

func (t *receiptCheckTool) Name() string        { return "check" }
func (t *receiptCheckTool) Description() string { return "check fixture" }
func (t *receiptCheckTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *receiptCheckTool) Approval() Approval            { return Approval{Tier: TierExec} }
func (t *receiptCheckTool) Exclusive(map[string]any) bool { return false }
func (t *receiptCheckTool) Execute(Context, map[string]any) Result {
	t.ran.Add(1)
	return Result{
		Text: "checks: PASS", Executes: true, Finished: true, Verifies: true,
		Verification: &VerificationEvidence{Command: "npm run build", Check: contract.CheckBuild, Class: VerificationStatic},
	}
}

// receiptProbeTool is an arbitrary execution that names no path and does not
// verify; the positional rule treats it as a potential change.
type receiptProbeTool struct{}

func (t *receiptProbeTool) Name() string        { return "bash" }
func (t *receiptProbeTool) Description() string { return "probe fixture" }
func (t *receiptProbeTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *receiptProbeTool) Approval() Approval            { return Approval{Tier: TierExec} }
func (t *receiptProbeTool) Exclusive(map[string]any) bool { return false }
func (t *receiptProbeTool) Execute(Context, map[string]any) Result {
	return Result{Text: "probe ok", Executes: true, Finished: true}
}

func newReceiptLoop(t *testing.T, journal *receiptJournal, check *receiptCheckTool, responses ...ai.AssistantMessage) (*Loop, func() []ai.Request) {
	t.Helper()
	loop, requests := newTestLoop(t, journal,
		[]Tool{&receiptEditTool{}, check, &receiptProbeTool{}}, responses...)
	loop.SetGrounding(&contract.IntentGrounding{
		Action:         contract.GroundingMutate,
		Actions:        []contract.GroundingAction{contract.GroundingMutate, contract.GroundingExecute},
		MutationIntent: true,
	})
	loop.cfg.VerificationContinuationRequest = "Runtime verification continuation: {{reason}}"
	return loop, requests
}

func requestText(req ai.Request) string {
	return strings.Join(messageTexts(req.Messages), "\n")
}

// An arbitrary execution after a passing check must not reopen verification
// when the check's source receipt still matches the current source identity:
// re-running the check would repeat work without adding proof.
func TestCurrentVerificationReceiptSuppressesRecheck(t *testing.T) {
	journal := &receiptJournal{marked: "source-1", current: "source-1"}
	check := &receiptCheckTool{}
	loop, requests := newReceiptLoop(t, journal, check,
		toolCallMessage(ai.ToolCall{ID: "e1", Name: "write"}),
		toolCallMessage(ai.ToolCall{ID: "c1", Name: "check"}),
		toolCallMessage(ai.ToolCall{ID: "b1", Name: "bash"}),
		textMessage("updated and verified"),
	)
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change app.ts"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(requests()); got != 4 {
		t.Fatalf("model requests = %d, want 4 with no re-verification nudge", got)
	}
	for _, req := range requests() {
		if strings.Contains(requestText(req), "Runtime verification continuation:") {
			t.Fatal("a current source receipt still triggered a re-verification continuation")
		}
	}
	if check.ran.Load() != 1 {
		t.Fatalf("check calls = %d, want 1", check.ran.Load())
	}
	if turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("final answer = %v, want committed", turns[len(turns)-1].Answer)
	}
	receipt := ""
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.Verification != nil && outcome.Result.Verification.SourceHash != "" {
				receipt = outcome.Result.Verification.SourceHash
			}
		}
	}
	if receipt != "source-1" {
		t.Fatalf("verification receipt = %q, want the captured source identity", receipt)
	}
}

// A source edit after the check changes the current identity, so the receipt
// is stale and the bounded re-verification continuation still fires.
func TestStaleVerificationReceiptReopensRecheck(t *testing.T) {
	journal := &receiptJournal{marked: "source-1", current: "source-2"}
	check := &receiptCheckTool{}
	loop, requests := newReceiptLoop(t, journal, check,
		toolCallMessage(ai.ToolCall{ID: "e1", Name: "write"}),
		toolCallMessage(ai.ToolCall{ID: "c1", Name: "check"}),
		toolCallMessage(ai.ToolCall{ID: "b1", Name: "bash"}),
		textMessage("first answer"),
		toolCallMessage(ai.ToolCall{ID: "c2", Name: "check"}),
		textMessage("second answer"),
	)
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change app.ts"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	nudged := false
	for _, req := range requests() {
		if strings.Contains(requestText(req), "Runtime verification continuation:") {
			nudged = true
			break
		}
	}
	if !nudged {
		t.Fatal("a stale source receipt did not request re-verification")
	}
	if check.ran.Load() < 2 {
		t.Fatalf("check calls = %d, want the re-verification run", check.ran.Load())
	}
}

// The completion evaluator accepts a journal receipt that proves the run ended
// in the checked source state even when a positional scan sees an ambiguous
// execution after the check.
func TestCompletionAcceptsCurrentSourceReceipt(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	if err := os.WriteFile(path, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := contract.Target{Kind: contract.TargetPath, Value: "a.go"}
	intent := contract.IntentContract{
		Objective:       "update a.go",
		Kind:            contract.ObjectiveMutation,
		Targets:         []contract.Target{target},
		ExpectedChanges: []contract.ExpectedChange{{Target: target, Operation: contract.ChangeModify}},
		MutationScope:   contract.MutationScope{Kind: contract.MutationScopePaths, Files: []string{"a.go"}},
		Verification:    []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
	snapshot := CaptureTargets(root, intent, nil)
	if err := os.WriteFile(path, []byte("package a\n\nfunc X() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	turns := []Turn{
		{Results: []ToolOutcome{toolOutcome("write", Result{
			Text: "wrote a.go", Mutates: true,
			Details: map[string]any{"path": "a.go"},
		})}},
		{Results: []ToolOutcome{toolOutcome("check", Result{
			Text: "checks: PASS", Executes: true, Finished: true, Verifies: true,
			Verification: &VerificationEvidence{Check: contract.CheckVet, Class: VerificationStatic,
				Scopes: []VerificationScope{{All: true}}},
		})}},
		{Results: []ToolOutcome{toolOutcome("bash", Result{
			Text: "probe", Executes: true, Finished: true,
		})}},
		cleanStopWithText("Updated a.go and verified it."),
	}
	cases := []struct {
		name       string
		verified   string
		final      string
		wantReview string
	}{
		{name: "receipt matches", verified: "source-1", final: "source-1"},
		{name: "receipt stale", verified: "source-1", final: "source-2",
			wantReview: "not the checked state"},
		{name: "receipt missing", verified: "", final: "source-2",
			wantReview: "not the checked state"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			completion := EvaluateTaskCompletion(CompletionInput{
				Turns:    turns,
				Contract: intent,
				Root:     root,
				Snapshot: snapshot,
				Mutations: MutationProvenance{
					Captured:     true,
					Source:       "recovery.edit",
					VerifiedTree: tc.verified,
					FinalTree:    tc.final,
					Changes:      []MutationChange{{Path: "a.go", Status: "M"}},
				},
			})
			if tc.wantReview == "" {
				if !completion.Complete() {
					t.Fatalf("completion = %s (%s), want complete for the checked source receipt", completion.State, completion.Reason)
				}
				return
			}
			if completion.Complete() {
				t.Fatal("a stale or missing receipt completed after a post-check execution")
			}
			if !strings.Contains(completion.Reason, tc.wantReview) {
				t.Fatalf("reason = %q, want %q", completion.Reason, tc.wantReview)
			}
		})
	}
}
