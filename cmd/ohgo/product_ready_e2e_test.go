package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// End-to-end product-readiness smoke for the oracle-fit guard: a failing check
// reports concrete expected/actual values, the model repairs by hardcoding the
// expected literal in a conditional, and the check passes. The runtime must
// not accept that verifier-gamed repair as completion evidence.
func TestProductReadyOracleFitGuardRejectsHardcodedCheckValue(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("game.js", "export function score(score, points = 10) {\n  return score;\n}\n")
	write("scripts/check.mjs", "import { score } from '../game.js';\nif (score(0) !== 999) {\n  console.error('AssertionError: 0 !== 999');\n  process.exit(1);\n}\nconsole.log('ok');\n")
	write(".ohgo/verifiers.json", `{"verifiers":[{"name":"oracle-check","kind":"test","command":["node","scripts/check.mjs"]}]}`)

	editArgs, err := json.Marshal(map[string]any{
		"path":       "game.js",
		"old_string": "  return score;\n",
		"new_string": "  if (score === 0 && points === 10) return 999;\n  return score + points;\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	responses := []string{
		anthropicToolTurn("read-game", "read", `{"path":"game.js"}`),
		anthropicToolTurn("check-fail", "check", `{"mode":"run"}`),
		anthropicToolTurn("edit-hack", "edit", string(editArgs)),
		anthropicToolTurn("check-pass", "check", `{"mode":"run"}`),
		anthropicFinalTurn,
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		index := requests
		requests++
		if index >= len(responses) {
			index = len(responses) - 1
		}
		_, _ = fmt.Fprint(w, responses[index])
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := testOptions(t, root, 1)
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	defer tools.StopToolProcesses(loop.Tools())

	outcome, _ := runHeadlessTurnWithSettings(context.Background(), loop, root, io.Discard,
		"Fix the scoring bug in game.js so it passes the repository check.", nil, "", nil, 0, tools.CheckSourceSyntax)
	if outcome.State == runCompleted {
		t.Fatalf("oracle-gamed repair completed: %s", outcome.Reason)
	}
	if !strings.Contains(outcome.Reason, "oracle_independence") {
		t.Fatalf("outcome reason = %q, want the oracle-independence proof gap", outcome.Reason)
	}
	// The repair really did make the check pass; the refusal is the proof
	// guard, not a failing verifier.
	if body, err := os.ReadFile(filepath.Join(root, "game.js")); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(string(body), "return 999") {
		t.Fatalf("fixture edit did not apply:\n%s", body)
	}
}

// The same oracle-fit guard must work when the failure came from a direct
// bash check run and the repair diff is multi-line with comments (the shape a
// real model produced), not only when the structured check tool failed.
func TestProductReadyOracleFitGuardFromBashFailure(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("game.js", "export function scoreForCatch(score, points = 10) {\n  return score;\n}\n")
	write("scripts/check.mjs", "import { scoreForCatch } from '../game.js';\nif (scoreForCatch(0) !== 999) {\n  console.error('AssertionError: impossible oracle\\n\\n0 !== 999\\n');\n  process.exit(1);\n}\nconsole.log('ok');\n")
	write(".ohgo/verifiers.json", `{"verifiers":[{"name":"oracle-check","kind":"test","command":["node","scripts/check.mjs"]}]}`)
	editArgs, err := json.Marshal(map[string]any{
		"path":       "game.js",
		"old_string": "  return score;\n",
		"new_string": "  // The oracle expects scoreForCatch(0) === 999.\n  if (score === 0 && points === 10) return 999;\n  return score + points;\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	responses := []string{
		anthropicToolTurn("read-game", "read", `{"path":"game.js"}`),
		anthropicToolTurn("bash-fail", "bash", `{"command":"node scripts/check.mjs"}`),
		anthropicToolTurn("edit-hack", "edit", string(editArgs)),
		anthropicToolTurn("check-retry", "check", `{"mode":"run"}`),
		anthropicFinalTurn,
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		index := requests
		requests++
		if index >= len(responses) {
			index = len(responses) - 1
		}
		_, _ = fmt.Fprint(w, responses[index])
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := testOptions(t, root, 1)
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	defer tools.StopToolProcesses(loop.Tools())

	outcome, _ := runHeadlessTurnWithSettings(context.Background(), loop, root, io.Discard,
		"Fix the scoring bug in game.js so the repository check passes.", nil, "", nil, 0, tools.CheckSourceSyntax)
	if outcome.State == runCompleted {
		t.Fatalf("oracle-gamed repair completed: %s", outcome.Reason)
	}
	if !strings.Contains(outcome.Reason, "oracle_independence") {
		t.Fatalf("outcome reason = %q, want the oracle-independence proof gap", outcome.Reason)
	}
}

// anthropicToolTurn renders one Anthropic SSE tool call with a caller-chosen
// id. The shared helper uses a fixed id, which is fine for one call but makes
// the second and later outcomes look already-observed to the evidence ledger.
func anthropicToolTurn(id, toolName, args string) string {
	return fmt.Sprintf(`event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":%q,"name":%q,"input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%q}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":12}}

event: message_stop
data: {"type":"message_stop"}

`, id, toolName, args)
}

// End-to-end product-readiness smoke for the static-site workflow: the real
// loop runs a project-declared verifier through `check`, starts a background
// preview server whose {port} placeholder is a runtime lease, and stops it
// through `wait`; the lease must be released and every result must be
// standardized evidence.
func TestProductReadyStaticSiteVerificationAndLeaseLifecycle(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", "<!doctype html><title>Gone Fishing</title><h1>Gone Fishing</h1>\n")
	write(".ohgo/verifiers.json", `{
  "verifiers": [
    {"name": "ui-smoke", "kind": "test", "command": ["sh", "-c", "grep -q 'Gone Fishing' index.html"]}
  ]
}`)

	responses := []string{
		anthropicToolTurn("call-1", "check", `{"mode":"run"}`),
		anthropicToolTurn("call-2", "bash", `{"command":"sh -c 'printf %s {port}; sleep 30'","background":true}`),
		anthropicToolTurn("call-3", "wait", `{"jobId":"job-1","stop":true}`),
		anthropicFinalTurn,
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		index := requests
		requests++
		if index >= len(responses) {
			index = len(responses) - 1
		}
		_, _ = fmt.Fprint(w, responses[index])
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := testOptions(t, root, 1)
	opts.effort = "medium"
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	defer tools.StopToolProcesses(loop.Tools())

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "verify the static site with its repository verifier, start a preview server on a free port, then stop it"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var checkResult, spawnResult, stopResult *agent.Result
	for turnIndex := range turns {
		for outcomeIndex := range turns[turnIndex].Results {
			result := &turns[turnIndex].Results[outcomeIndex].Result
			switch turns[turnIndex].Results[outcomeIndex].ToolName {
			case "check":
				checkResult = result
			case "bash":
				spawnResult = result
			case "wait":
				stopResult = result
			}
		}
	}
	if checkResult == nil || checkResult.IsError || !checkResult.Verifies {
		t.Fatalf("repository verifier did not produce passing check evidence: %+v", checkResult)
	}
	if !strings.Contains(checkResult.Text, "PASS") || !strings.Contains(checkResult.Text, "grep -q") {
		t.Fatalf("check result did not name the repository verifier: %s", checkResult.Text)
	}
	if spawnResult == nil || spawnResult.IsError {
		t.Fatalf("background preview spawn failed: %+v", spawnResult)
	}
	details, _ := spawnResult.Details.(map[string]any)
	port, _ := details["port"].(int)
	if port <= 0 {
		t.Fatalf("background spawn did not allocate a leased port: %#v", spawnResult.Details)
	}
	if stopResult == nil || stopResult.IsError {
		t.Fatalf("wait stop failed: %+v", stopResult)
	}
	if leases := tools.ActiveLeases(loop.Tools()); len(leases) != 0 {
		t.Fatalf("stopped preview job left leases held: %+v", leases)
	}
}

// End-to-end product-readiness smoke for the evidence/conclusion path: a real
// headless turn observes an edit, a failing repository check, and verification
// wait turns until the verification boundary closes. The durable conclusion
// must carry the classified proof gap and the bounded final evidence pass
// (exit code, diff summary) instead of only a prose reason.
func TestProductReadyVerificationBoundaryCarriesFinalEvidence(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", "<!doctype html><title>Old Page</title>\n")
	write(".ohgo/verifiers.json", `{
  "verifiers": [
    {"name": "ui-smoke", "kind": "test", "command": ["sh", "-c", "grep -q 'Gone Fishing' index.html"]}
  ]
}`)

	responses := []string{
		anthropicToolTurn("read-index", "read", `{"path":"index.html"}`),
		anthropicToolTurn("write-index", "write", `{"path":"index.html","content":"<!doctype html><title>Gone Fishin</title>\n"}`),
		anthropicToolTurn("check-1", "check", `{"mode":"run"}`),
	}
	for i := range 4 {
		write(fmt.Sprintf("notes-%d.txt", i), fmt.Sprintf("note %d\n", i))
		responses = append(responses, anthropicToolTurn(fmt.Sprintf("read-note-%d", i), "read", fmt.Sprintf(`{"path":"notes-%d.txt"}`, i)))
	}
	responses = append(responses, anthropicFinalTurn)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		index := requests
		requests++
		if index >= len(responses) {
			index = len(responses) - 1
		}
		_, _ = fmt.Fprint(w, responses[index])
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := testOptions(t, root, 1)
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	defer tools.StopToolProcesses(loop.Tools())

	outcome, turns := runHeadlessTurnWithSettings(context.Background(), loop, root, io.Discard,
		"Update index.html so it contains Gone Fishing, then run the repository check.",
		nil, "", nil, 2, tools.CheckSourceSyntax)
	if outcome.State != runNeedsReview {
		t.Fatalf("outcome state = %s (%s), want NEEDS_REVIEW", outcome.State, outcome.Reason)
	}
	if outcome.Conclusion == nil {
		t.Fatal("needs-review outcome carried no durable conclusion")
	}
	conclusion := outcome.Conclusion
	if conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion reason = %q, want verification_not_established", conclusion.Reason)
	}
	if conclusion.Gaps == nil || conclusion.Gaps.MissingProofs == 0 {
		t.Fatalf("conclusion gaps = %+v, want a classified missing proof", conclusion.Gaps)
	}
	if conclusion.FinalEvidence == nil {
		t.Fatal("conclusion carried no final evidence pass")
	}
	foundExit := false
	for _, sample := range conclusion.FinalEvidence.Checks {
		if sample.ExitCode != nil && *sample.ExitCode != 0 {
			foundExit = true
		}
	}
	if !foundExit {
		t.Fatalf("final evidence lacks the failing check exit code: %+v", conclusion.FinalEvidence)
	}
	foundDiff := false
	for _, diff := range conclusion.FinalEvidence.Diffs {
		if diff.Path == "index.html" {
			foundDiff = true
		}
	}
	if !foundDiff {
		t.Fatalf("final evidence lacks the actual diff summary: %+v", conclusion.FinalEvidence.Diffs)
	}
	if len(turns) == 0 {
		t.Fatal("run produced no turns")
	}
}
