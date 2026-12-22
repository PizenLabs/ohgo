package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/intelligence/investigate"
)

func TestMissingBuildPreconditionRecognizesEmbedPattern(t *testing.T) {
	output := "# github.com/gotify/server/v3\nui/serve.go:15:12: pattern build/*: no matching files found\nFAIL\n"
	if got := missingBuildPrecondition(output); !strings.Contains(got, "pattern build/*") {
		t.Fatalf("precondition = %q, want the missing embed pattern", got)
	}
	if got := missingBuildPrecondition("pkg/a_test.go:10: expected 2, got 3"); got != "" {
		t.Fatalf("ordinary test failure was misclassified as a precondition: %q", got)
	}
}

func TestCheckToolLabelsMissingBuildArtifactsAsSkippedPrecondition(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go":      "package pkg\n\nfunc A() {}\n",
		"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { A() }\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		return checkExecution{
			exitCode: 1,
			output:   "ui/serve.go:15:12: pattern build/*: no matching files found\nFAIL\texample.com/app [setup failed]\n",
		}
	}
	result := tool.Execute(testContext(), map[string]any{"mode": "run", "checks": []any{"test"}, "path": "."})
	details := checkDetails(t, result)
	if details["status"] != "SKIPPED_PRECONDITION" {
		t.Fatalf("status = %v, want SKIPPED_PRECONDITION (%s)", details["status"], result.Text)
	}
	if result.Verifies || result.Diagnosis != nil {
		t.Fatalf("skipped precondition produced verification/diagnosis evidence: verifies=%v diagnosis=%+v",
			result.Verifies, result.Diagnosis)
	}
	if !strings.Contains(result.Text, "skipped_precondition") {
		t.Fatalf("result text did not label the skip:\n%s", result.Text)
	}
}

func TestBashLabelsMissingBuildArtifactsAsSkippedPrecondition(t *testing.T) {
	root := t.TempDir()
	tool := NewBashTool(root)
	result := tool.Execute(testContext(), map[string]any{
		"command": `printf 'ui/serve.go:15:12: pattern build/*: no matching files found\n'; exit 1`,
	})
	if result.Diagnosis != nil {
		t.Fatalf("precondition failure became a diagnosis: %+v", result.Diagnosis)
	}
	if result.FailureClass == "tool_verification_failed" {
		t.Fatalf("precondition failure kept the verification failure class: %+v", result)
	}
	details, _ := result.Details.(map[string]any)
	if got, _ := details["skipped_precondition"].(string); !strings.Contains(got, "pattern build/*") {
		t.Fatalf("details = %+v, want skipped_precondition", result.Details)
	}
	if !strings.Contains(result.Text, "skipped_precondition") {
		t.Fatalf("result text did not label the precondition:\n%s", result.Text)
	}
}

func TestCheckToolVerificationSignatureIsCanonical(t *testing.T) {
	root := structureFixture(t, map[string]string{"pkg/a.go": "package pkg\n\nfunc A() {}\n"})
	tool := NewCheckTool(NewStructuralSource(root))
	first, ok := tool.VerificationSignature(map[string]any{"mode": "run", "checks": []any{"test"}, "path": "."})
	if !ok || first == "" {
		t.Fatalf("signature = %q ok=%v, want a run-mode signature", first, ok)
	}
	second, ok := tool.VerificationSignature(map[string]any{"mode": "run", "checks": []any{"test"}, "path": "."})
	if !ok || second != first {
		t.Fatalf("identical plan signature = %q, want %q", second, first)
	}
	other, ok := tool.VerificationSignature(map[string]any{"mode": "run", "checks": []any{"static"}, "path": "."})
	if !ok || other == first {
		t.Fatalf("different check kind signature = %q, want distinct from %q", other, first)
	}
	if _, ok := tool.VerificationSignature(map[string]any{"mode": "discover"}); ok {
		t.Fatal("discovery produced a verification signature")
	}
}

func TestRecallMissDoesNotLeakArchiveEviction(t *testing.T) {
	tool := NewRecallTool(agent.NewRecallStore())
	result := tool.Execute(testContext(), map[string]any{"id": "E99"})
	if !result.ObservedAbsence {
		t.Fatal("a missing archive entry was not marked as an observed absence")
	}
	if strings.Contains(strings.ToLower(result.Text), "evict") {
		t.Fatalf("recall exposed internal archive vocabulary: %q", result.Text)
	}
}

func TestInvestigateRejectsUnknownIntentBeforeRunning(t *testing.T) {
	tool := NewInvestigateTool("", nil, investigate.Budget{})
	result := tool.Execute(testContext(), map[string]any{"question": "where is auth?", "intent": "nonsense"})
	if !result.IsError || !strings.Contains(result.Text, "unsupported intent") {
		t.Fatalf("result = %+v, want an invalid-selector refusal", result)
	}
}
