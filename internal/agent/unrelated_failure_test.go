package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestUnrelatedFullSuiteFailureDoesNotEraseScopedProof(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mutation := mutationOutcome(root, "database/db.go")
	pass := verificationOutcomeWithCheck(contract.CheckTest, VerificationScope{Path: "database", Recursive: true})
	failed := ToolOutcome{ToolName: "check", Result: Result{
		Text:    "checks: FAIL\nFAIL\texample.com/app/ui [setup failed]\nFAIL\texample.com/app/test 0.01s",
		IsError: true, FailureClass: ToolFailureVerification,
		Details: map[string]any{"checks": []map[string]any{{"output": "FAIL\texample.com/app/ui [setup failed]"}}},
	}}
	turns := []Turn{{Results: []ToolOutcome{mutation, pass, failed}}}
	evidence := scanCompletionEvidence(turns, true, false)
	if !unrelatedCheckFailure(root, turns, nil, MutationProvenance{}, evidence) {
		t.Fatal("unrelated full-suite failure was not classified as unrelated")
	}
	failed.Result.Text = "checks: FAIL\nFAIL\texample.com/app/database 0.01s"
	failed.Result.Details = map[string]any{"checks": []map[string]any{{"output": "FAIL\texample.com/app/database 0.01s"}}}
	turns = []Turn{{Results: []ToolOutcome{mutation, pass, failed}}}
	evidence = scanCompletionEvidence(turns, true, false)
	if unrelatedCheckFailure(root, turns, nil, MutationProvenance{}, evidence) {
		t.Fatal("failure in changed package was misclassified as unrelated")
	}
}
