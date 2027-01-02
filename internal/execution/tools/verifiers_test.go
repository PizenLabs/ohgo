package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// writeRepoVerifiers writes a project-local verifier definition.
func writeRepoVerifiers(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, RepoVerifiersDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, RepoVerifiersFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A repository with no ecosystem manifest can still declare its own verifier;
// discovery reports it and run executes the argv as standardized check
// evidence.
func TestCheckRunsRepositoryVerifierAdapters(t *testing.T) {
	root := t.TempDir()
	writeRepoVerifiers(t, root, `{
  "verifiers": [
    {"name": "ui-smoke", "kind": "test", "command": ["sh", "-c", "echo smoke-ok"]}
  ]
}`)
	tool := NewCheckTool(NewStructuralSource(root))
	discover := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if discover.IsError {
		t.Fatalf("discover: %s", discover.Text)
	}
	for _, want := range []string{"sh -c echo smoke-ok", "verifiers"} {
		if !strings.Contains(discover.Text, want) {
			t.Fatalf("discovery = %s\nmissing %q", discover.Text, want)
		}
	}
	discovered := checkDetails(t, discover)
	commands, _ := discovered["commands"].([]map[string]any)
	if len(commands) != 1 || commands[0]["name"] != "verifier:ui-smoke" {
		t.Fatalf("discovered commands = %#v, want the named verifier", discovered["commands"])
	}
	run := tool.Execute(testContext(), map[string]any{"mode": "run"})
	if run.IsError || !run.Verifies {
		t.Fatalf("run = %+v\n%s", run, run.Text)
	}
	if run.Verification == nil || run.Verification.Command == "" {
		t.Fatalf("verification evidence = %+v, want the executed verifier command", run.Verification)
	}
	details := checkDetails(t, run)
	if details["status"] != "PASS" {
		t.Fatalf("status = %v, want PASS", details["status"])
	}
}

// A failing repository verifier is a code/check error: the run fails as a
// verification failure and the exit status is reported.
func TestCheckRepositoryVerifierFailureIsVerificationError(t *testing.T) {
	root := t.TempDir()
	writeRepoVerifiers(t, root, `{
  "verifiers": [
    {"name": "ui-smoke", "kind": "test", "command": ["sh", "-c", "echo broken; exit 3"]}
  ]
}`)
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "run"})
	if !result.IsError {
		t.Fatalf("failing verifier was reported as success: %s", result.Text)
	}
	if result.FailureClass != agent.ToolFailureVerification {
		t.Fatalf("FailureClass = %q, want %q (result text: %s)", result.FailureClass, agent.ToolFailureVerification, result.Text)
	}
	if result.Diagnosis == nil {
		t.Fatalf("failing verifier produced no diagnosis evidence: %+v", result)
	}
}

// A malformed adapter definition is reported as a discovery note and does not
// turn into an executed command.
func TestCheckInvalidRepositoryVerifiersAreReportedNotExecuted(t *testing.T) {
	root := t.TempDir()
	writeRepoVerifiers(t, root, `{"verifiers": [{"name": "bad", "kind": "deploy", "command": ["sh", "-c", "exit 0"]}]}`)
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	if !strings.Contains(result.Text, "repository verifiers were ignored") {
		t.Fatalf("discovery = %s, want the invalid-verifier note", result.Text)
	}
}

// Editing the verifier definition changes the check replay signature so a
// previous pass is not reused for a changed suite.
func TestCheckVerifierDefinitionChangesReplaySignature(t *testing.T) {
	root := t.TempDir()
	writeRepoVerifiers(t, root, `{"verifiers": [{"name": "smoke", "kind": "test", "command": ["sh", "-c", "exit 0"]}]}`)
	tool := NewCheckTool(NewStructuralSource(root))
	first, ok := tool.VerificationSignature(map[string]any{"mode": "run"})
	if !ok {
		t.Fatal("run plan has no replay signature")
	}
	writeRepoVerifiers(t, root, `{"verifiers": [{"name": "smoke", "kind": "test", "command": ["sh", "-c", "exit 1"]}]}`)
	second, ok := tool.VerificationSignature(map[string]any{"mode": "run"})
	if !ok {
		t.Fatal("changed run plan has no replay signature")
	}
	if first == second {
		t.Fatalf("signature did not change with the verifier definition: %q", first)
	}
}
