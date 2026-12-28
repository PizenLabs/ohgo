package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func agentTxTestBinary(t *testing.T) string {
	t.Helper()
	if path := strings.TrimSpace(os.Getenv("AGENT_TX_BIN")); path != "" {
		return path
	}
	path, err := exec.LookPath("tx")
	if err != nil {
		t.Skip("tx binary not found in PATH; set AGENT_TX_BIN")
	}
	return path
}

func agentTxSettings(txBinary string) *config.AgentTxSettings {
	enabled := true
	return &config.AgentTxSettings{
		Enabled:   &enabled,
		Binary:    txBinary,
		Backend:   "copy",
		AutoApply: true,
	}
}

func agentTxBashTool(t *testing.T, root, txBinary string) *tools.BashTool {
	t.Helper()
	opts := testOptions(t, root, 1)
	opts.settings.AgentTx = agentTxSettings(txBinary)
	for _, tool := range buildTools(opts, ai.NewRegistry()) {
		if bash, ok := tool.(*tools.BashTool); ok {
			if bash.AgentTx == nil || !bash.AgentTx.Enabled {
				t.Fatal("buildTools did not attach the enabled agent-tx config")
			}
			return bash
		}
	}
	t.Fatal("buildTools did not construct a bash tool")
	return nil
}

func readAgentTxReceipt(t *testing.T, root, txID string, seq int) agenttx.Receipt {
	t.Helper()
	path := filepath.Join(root, ".agent-tx", txID, "receipts", fmt.Sprintf("%03d.json", seq))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read receipt %s: %v", path, err)
	}
	var receipt agenttx.Receipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatalf("decode receipt %s: %v", path, err)
	}
	if receipt.SchemaVersion != agenttx.ReceiptSchemaVersion {
		t.Fatalf("receipt schema_version = %d, want %d", receipt.SchemaVersion, agenttx.ReceiptSchemaVersion)
	}
	return receipt
}

// The bash tool must actually execute through `tx run --json`, commit BUILD
// changes from the receipt, and discard read-only writes.
func TestBashToolUsesAgentTxReceiptAndReadOnlyEphemeral(t *testing.T) {
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	bash := agentTxBashTool(t, root, txBinary)

	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'from tx\\n' > created.txt && cat created.txt",
	})
	if result.IsError {
		t.Fatalf("bash through agent-tx failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "from tx") {
		t.Fatalf("bash result did not carry the tx log output: %s", result.Text)
	}
	data, err := os.ReadFile(filepath.Join(root, "created.txt"))
	if err != nil || string(data) != "from tx\n" {
		t.Fatalf("committed file = %q, err %v; want from tx", data, err)
	}
	if !result.Mutates || !result.MutationAttempt {
		t.Fatalf("committed shell mutation was not reported as mutation evidence: %+v", result)
	}
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("result details missing: %#v", result.Details)
	}
	txInfo, ok := details["agent_tx"].(map[string]any)
	if !ok {
		t.Fatalf("result details missing agent_tx receipt metadata: %#v", details)
	}
	txID, _ := txInfo["tx_id"].(string)
	if txID == "" {
		t.Fatalf("agent_tx tx_id missing: %#v", txInfo)
	}
	receipt := readAgentTxReceipt(t, root, txID, 1)
	if receipt.ExitCode != 0 || receipt.Decision != "allow" || receipt.TimedOut {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	if len(receipt.ChangedFiles) != 1 || receipt.ChangedFiles[0].Path != "created.txt" || receipt.ChangedFiles[0].Op != "add" {
		t.Fatalf("receipt changed_files = %+v, want created.txt add", receipt.ChangedFiles)
	}

	// Read-only authority must run ephemerally: the shadow write is discarded.
	readOnly := bash.Execute(agent.Context{Ctx: context.Background(), ReadOnly: true}, map[string]any{
		"command": "printf 'must not land\\n' > ro.txt; cat created.txt",
	})
	if readOnly.IsError {
		t.Fatalf("read-only bash through agent-tx failed: %s", readOnly.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "ro.txt")); err == nil {
		t.Fatal("read-only agent-tx execution mutated the host workspace")
	}
	if readOnly.Mutates {
		t.Fatal("ephemeral read-only execution was reported as a host mutation")
	}

	started := time.Now()
	timedOut := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "sleep 30",
		"timeout": 1000,
	})
	if timedOut.FailureClass != agent.ToolFailureTimeout {
		t.Fatalf("timeout failure class = %q, want %q: %s", timedOut.FailureClass, agent.ToolFailureTimeout, timedOut.Text)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Fatalf("timeout took %v, want the tx exit-4 path promptly", elapsed)
	}
}

// Background jobs must not bypass the agent-tx boundary: starting one runs
// `tx run --json` and the wait tool reports the receipt-backed result.
func TestBashBackgroundUsesAgentTx(t *testing.T) {
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	bash := agentTxBashTool(t, root, txBinary)

	spawned := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command":    "printf 'bg\\n' > bg.txt; echo started",
		"background": true,
	})
	if spawned.IsError {
		t.Fatalf("background spawn failed: %s", spawned.Text)
	}
	wait := tools.NewWaitTool(bash.Jobs())
	finished := wait.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"jobId":   "job-1",
		"timeout": 15000,
	})
	if finished.IsError {
		t.Fatalf("wait failed: %s", finished.Text)
	}
	if !strings.Contains(finished.Text, "started") {
		t.Fatalf("wait did not return the tx-backed output: %s", finished.Text)
	}
	data, err := os.ReadFile(filepath.Join(root, "bg.txt"))
	if err != nil || string(data) != "bg\n" {
		t.Fatalf("background tx commit = %q, err %v; want bg", data, err)
	}
	matches, err := filepath.Glob(filepath.Join(root, ".agent-tx", "tx-*", "receipts", "001.json"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("background execution recorded no agent-tx receipt: %v", err)
	}
}

// A scripted model turn must reach the real tool, run `tx run --json`, commit
// the shadow change, and replay the receipt-backed output on the next request.
func TestRunLoopUsesAgentTxEndToEnd(t *testing.T) {
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var requestBodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requestBodies = append(requestBodies, string(body))
		w.Header().Set("Content-Type", "text/event-stream")
		if len(requestBodies) == 1 {
			_, _ = fmt.Fprint(w, anthropicTurnSSE("bash", `{"command":"printf 'after\\n' > hello.txt && cat hello.txt"}`))
			return
		}
		_, _ = fmt.Fprint(w, anthropicFinalTurn)
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)

	opts := testOptions(t, root, 1)
	opts.settings.AgentTx = agentTxSettings(txBinary)
	opts.effort = "medium"
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "update hello.txt"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) < 2 {
		t.Fatalf("turns = %d, want at least 2", len(turns))
	}

	data, err := os.ReadFile(filepath.Join(root, "hello.txt"))
	if err != nil || string(data) != "after\n" {
		t.Fatalf("hello.txt = %q, err %v; want after", data, err)
	}
	if len(requestBodies) < 2 {
		t.Fatalf("requests = %d, want at least 2", len(requestBodies))
	}
	if !strings.Contains(requestBodies[1], "after") {
		t.Fatalf("second request did not carry the tx-backed tool output: %s", requestBodies[1])
	}

	matches, err := filepath.Glob(filepath.Join(root, ".agent-tx", "tx-*", "receipts", "001.json"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("no agent-tx receipt recorded: matches=%v err=%v", matches, err)
	}
	var receipt agenttx.Receipt
	if err := json.Unmarshal(mustReadFile(t, matches[0]), &receipt); err != nil {
		t.Fatalf("decode receipt: %v", err)
	}
	if receipt.SchemaVersion != 1 || receipt.ExitCode != 0 || len(receipt.ChangedFiles) != 1 {
		t.Fatalf("unexpected end-to-end receipt: %+v", receipt)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

// The installed CLI path must load `agentTx` from settings, run the real
// headless loop, execute bash through `tx run --json`, and replay the captured
// output on the next provider request.
func TestOHGOCLIRunUsesAgentTxThroughSettings(t *testing.T) {
	txBinary := agentTxTestBinary(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OHGO_HISTORY_FILE", "")
	t.Setenv("OHGO_AGENT_TX", "")
	t.Setenv("OHGO_TX_BIN", "")
	t.Setenv("OHGO_TX_POLICY", "")
	t.Setenv("OHGO_TX_BACKEND", "")

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/cliagenttx\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var requestBodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requestBodies = append(requestBodies, string(body))
		w.Header().Set("Content-Type", "text/event-stream")
		switch len(requestBodies) {
		case 1:
			_, _ = io.WriteString(w, openAIToolCallStream("call-0", "read", `{"path":"main.go"}`))
		case 2:
			_, _ = io.WriteString(w, openAIToolCallStream("call-1", "bash", `{"command":"printf 'cli hello\\n' > note.txt","timeout":30000}`))
		case 3:
			_, _ = io.WriteString(w, openAIToolCallStream("call-2", "bash", `{"command":"go test ./...","timeout":60000}`))
		default:
			_, _ = io.WriteString(w, openAITextStream("Created note.txt and verified with go test ./...."))
		}
	}))
	defer server.Close()

	settings := config.Default()
	settings.Model = "local/mock"
	settings.Endpoints = map[string]config.Endpoint{
		"local": {
			BaseURL:       server.URL,
			Models:        []string{"mock"},
			ContextWindow: 32768,
			MaxTokens:     4096,
		},
	}
	settings.AgentTx = agentTxSettings(txBinary)
	if err := config.Save(settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if _, err := initProject(root, settings); err != nil {
		t.Fatalf("initProject: %v", err)
	}

	cmd := rootCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"run", "--dir", root, "--yes", "--no-tui", "--plain",
		"Create note.txt in the workspace and verify it with go test ./..."})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("ohgo run failed: %v\n%s", err, out.String())
	}
	data, err := os.ReadFile(filepath.Join(root, "note.txt"))
	if err != nil || string(data) != "cli hello\n" {
		t.Fatalf("note.txt = %q, err %v; want cli hello", data, err)
	}
	if len(requestBodies) < 4 {
		t.Fatalf("requests = %d, want at least 4; output=%s", len(requestBodies), out.String())
	}
	matches, err := filepath.Glob(filepath.Join(root, ".agent-tx", "tx-*", "receipts", "001.json"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("CLI run recorded no agent-tx receipt: matches=%v err=%v output=%s", matches, err, out.String())
	}
	receipt := readAgentTxReceipt(t, root, filepath.Base(filepath.Dir(filepath.Dir(matches[0]))), 1)
	if receipt.ExitCode != 0 || len(receipt.ChangedFiles) != 1 || receipt.ChangedFiles[0].Path != "note.txt" {
		t.Fatalf("unexpected CLI receipt: %+v", receipt)
	}
}

func clearAgentTxEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"OHGO_AGENT_TX", "OHGO_AGENT_TX_MODE", "OHGO_TX_AUTO_APPLY",
		"OHGO_TX_BIN", "OHGO_TX_POLICY", "OHGO_TX_BACKEND",
	} {
		t.Setenv(key, "")
	}
}

func bashToolFrom(t *testing.T, opts options) *tools.BashTool {
	t.Helper()
	for _, tool := range buildTools(opts, ai.NewRegistry()) {
		if bash, ok := tool.(*tools.BashTool); ok {
			return bash
		}
	}
	t.Fatal("buildTools did not construct a bash tool")
	return nil
}

// Default autoApply is false: a successful BUILD shell edit must stay in an
// active transaction, and a failure must surface the discarded changed paths
// instead of silently losing them.
func TestAgentTxDefaultHoldsChangesActiveAndSurfacesFailedContext(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy",
	}
	bash := bashToolFrom(t, opts)

	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'held\\n' > held.txt",
	})
	if result.IsError {
		t.Fatalf("bash failed: %s", result.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "held.txt")); err == nil {
		t.Fatal("autoApply=false still mutated the host workspace")
	}
	if result.Mutates {
		t.Fatal("active transaction was reported as a host mutation")
	}
	details, _ := result.Details.(map[string]any)
	txInfo, _ := details["agent_tx"].(map[string]any)
	if txInfo["status"] != "active" {
		t.Fatalf("status = %v, want active; text=%s", txInfo["status"], result.Text)
	}
	txID, _ := txInfo["tx_id"].(string)
	if txID == "" || !strings.Contains(result.Text, "not applied to host") ||
		!strings.Contains(result.Text, "tx commit "+txID) {
		t.Fatalf("active transaction was not surfaced for gating: %s", result.Text)
	}
	paths, _ := txInfo["changed_paths"].([]string)
	if len(paths) != 1 || !strings.Contains(paths[0], "held.txt") {
		t.Fatalf("changed_paths = %#v, want held.txt", txInfo["changed_paths"])
	}

	// Manual gate: the human/operator applies the transaction explicitly.
	commit := exec.Command(txBinary, "commit", txID)
	commit.Dir = root
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("manual tx commit failed: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(root, "held.txt"))
	if err != nil || string(data) != "held\n" {
		t.Fatalf("manually applied file = %q, err %v", data, err)
	}

	// A failing command that wrote in the shadow aborts and discards, but the
	// tool result and receipt keep the changed paths visible for repair.
	failed := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'partial\\n' > stray.txt; exit 7",
	})
	if !failed.IsError {
		t.Fatalf("failing command reported success: %s", failed.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "stray.txt")); err == nil {
		t.Fatal("failed transaction leaked a host change")
	}
	if !strings.Contains(failed.Text, "stray.txt") || !strings.Contains(failed.Text, "aborted after failure") {
		t.Fatalf("failed transaction context was not surfaced: %s", failed.Text)
	}
	failedDetails, _ := failed.Details.(map[string]any)
	failedTx, _ := failedDetails["agent_tx"].(map[string]any)
	if failedTx["status"] != "aborted" {
		t.Fatalf("failed status = %v, want aborted", failedTx["status"])
	}
	failedID, _ := failedTx["tx_id"].(string)
	receipt := readAgentTxReceipt(t, root, failedID, 1)
	if receipt.ExitCode != 7 {
		t.Fatalf("receipt exit_code = %d, want 7", receipt.ExitCode)
	}
	found := false
	for _, change := range receipt.ChangedFiles {
		if change.Path == "stray.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("failed receipt lost changed path: %+v", receipt.ChangedFiles)
	}
}

// An active transaction is not a host mutation, but its staged result must
// satisfy the target comparison and completion once the same transaction
// command verified it. Otherwise a correct gated BUILD ends in NEEDS_REVIEW.
func TestAgentTxActiveTransactionSatisfiesVerifiedStagedTarget(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/e2e\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "existing.go"), []byte("package fzf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy",
	}
	bash := bashToolFrom(t, opts)

	target := contract.Target{Kind: contract.TargetPath, Value: "src/staged.go"}
	intent := contract.IntentContract{
		Objective: "Add src/staged.go and verify it with go test ./src/...",
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{target},
		ExpectedChanges: []contract.ExpectedChange{{
			Target: target, Operation: contract.ChangeCreate,
		}},
		MutationScope: contract.MutationScope{
			Kind: contract.MutationScopePaths, Files: []string{"src/staged.go"},
		},
	}
	snapshot := agent.CaptureTargets(root, intent, nil)
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'package fzf\\n' > src/staged.go && go test ./src/...",
	})
	if result.IsError {
		t.Fatalf("active transaction command failed: %s", result.Text)
	}
	if result.Mutates {
		t.Fatal("active transaction was reported as a host mutation")
	}
	if len(result.StagedChanges) != 1 || result.StagedChanges[0].Path != "src/staged.go" {
		t.Fatalf("staged changes = %+v, want src/staged.go", result.StagedChanges)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "staged.go")); err == nil {
		t.Fatal("active transaction leaked the staged file to the host")
	}

	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: result}}},
		{Assistant: ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{
				Text: "Staged src/staged.go in the active agent-tx transaction and verified it with go test ./src/....",
			}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: intent,
		Snapshot: snapshot,
		Root:     root,
	})
	if !verdict.Complete() {
		t.Fatalf("verified active transaction did not complete: %s", verdict.Reason)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "staged.go")); err == nil {
		t.Fatal("completion applied the staged file to the host")
	}
	// A second independent tool session must not silently start a second
	// shadow beside a pending transaction on disk; resolve the first candidate
	// before exercising the separate unverified session below.
	if abort := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "tx abort " + result.TransactionID,
	}); abort.IsError {
		t.Fatalf("abort pending transaction before independent session: %s", abort.Text)
	}

	// A staged change with no in-transaction check must stay reviewable: a
	// later host check cannot prove bytes that exist only in the shadow.
	unverifiedOpts := testOptions(t, root, 1)
	unverifiedOpts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy",
	}
	unverifiedBash := bashToolFrom(t, unverifiedOpts)
	unverified := unverifiedBash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'package fzf\\n' > src/unverified.go",
	})
	if unverified.IsError {
		t.Fatalf("unverified staged command failed: %s", unverified.Text)
	}
	unverifiedTarget := contract.Target{Kind: contract.TargetPath, Value: "src/unverified.go"}
	unverifiedIntent := contract.IntentContract{
		Objective: "Add src/unverified.go",
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{unverifiedTarget},
		ExpectedChanges: []contract.ExpectedChange{{
			Target: unverifiedTarget, Operation: contract.ChangeCreate,
		}},
		MutationScope: contract.MutationScope{
			Kind: contract.MutationScopePaths, Files: []string{"src/unverified.go"},
		},
	}
	unverifiedSnapshot := agent.CaptureTargets(root, unverifiedIntent, nil)
	unverifiedVerdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{{ToolName: "bash", Result: unverified}}},
			{Assistant: ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Staged src/unverified.go."}},
				StopReason: ai.StopEndTurn,
			}},
		},
		Contract: unverifiedIntent,
		Snapshot: unverifiedSnapshot,
		Root:     root,
	})
	if unverifiedVerdict.Complete() {
		t.Fatal("unverified active transaction completed without an in-transaction check")
	}
	if !strings.Contains(unverifiedVerdict.Reason, "not verified inside the transaction") {
		t.Fatalf("unverified transaction reason = %q", unverifiedVerdict.Reason)
	}
}

// Exit 3 from tx must preserve the host bytes, keep the transaction active,
// and report the exact conflicting path to the model.
func TestAgentTxConflictPreservesHostAndReportsPaths(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "conflict.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy",
	}
	bash := bashToolFrom(t, opts)

	go func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			matches, _ := filepath.Glob(filepath.Join(root, ".agent-tx", "tx-*", "shadow", "conflict.txt"))
			if len(matches) > 0 {
				_ = os.WriteFile(filepath.Join(root, "conflict.txt"), []byte("host\n"), 0o644)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'shadow\\n' > conflict.txt && sleep 1",
	})
	if !result.IsError {
		t.Fatalf("conflict was reported as success: %s", result.Text)
	}
	if !strings.Contains(result.Text, "conflict.txt") || !strings.Contains(result.Text, "remains active") {
		t.Fatalf("conflict paths/state were not surfaced: %s", result.Text)
	}
	host, err := os.ReadFile(filepath.Join(root, "conflict.txt"))
	if err != nil || string(host) != "host\n" {
		t.Fatalf("host conflict bytes changed: %q err=%v", host, err)
	}
	if result.Mutates {
		t.Fatal("conflict was reported as a host mutation")
	}
	details, _ := result.Details.(map[string]any)
	txInfo, _ := details["agent_tx"].(map[string]any)
	if txInfo["status"] != "conflict" {
		t.Fatalf("status = %v, want conflict", txInfo["status"])
	}
	conflicts, _ := txInfo["conflicts"].([]string)
	if len(conflicts) != 1 || conflicts[0] != "conflict.txt" {
		t.Fatalf("conflicts = %#v, want [conflict.txt]", txInfo["conflicts"])
	}
	txID, _ := txInfo["tx_id"].(string)
	status := exec.Command(txBinary, "status", txID, "--json")
	status.Dir = root
	out, err := status.Output()
	if err != nil || !strings.Contains(string(out), `"active"`) {
		t.Fatalf("conflict transaction was not left active: %s err=%v", out, err)
	}
}

func TestAgentTxBlocksTier2WithoutToken(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy",
	}
	bash := bashToolFrom(t, opts)
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "git push origin main",
	})
	if !result.IsError || !result.Refused {
		t.Fatalf("tier2 was not refused: %+v", result)
	}
	if !strings.Contains(result.Text, "blocked by agent-tx policy") {
		t.Fatalf("unexpected block text: %s", result.Text)
	}
	details, _ := result.Details.(map[string]any)
	txInfo, _ := details["agent_tx"].(map[string]any)
	if txInfo["decision"] != "blocked" || txInfo["risk_tier"] != "tier2" {
		t.Fatalf("blocked metadata = %#v", txInfo)
	}
	if files, _ := filepath.Glob(filepath.Join(root, ".agent-tx", "tx-*", "receipts", "001.json")); len(files) == 0 {
		t.Fatal("blocked attempt recorded no receipt")
	}
}

func TestAgentTxScrubsSecretsFromOutputAndArtifacts(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	const awsSecret = "aws-secret-value-e2e"
	const ghToken = "ghp_token_value_e2e"
	t.Setenv("AWS_SECRET_ACCESS_KEY", awsSecret)
	t.Setenv("GITHUB_TOKEN", ghToken)
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy",
	}
	bash := bashToolFrom(t, opts)
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": `printf '%s|%s\n' "${AWS_SECRET_ACCESS_KEY:-unset}" "${GITHUB_TOKEN:-unset}"`,
	})
	if result.IsError {
		t.Fatalf("env probe failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "unset|unset") {
		t.Fatalf("secret reached the child environment: %s", result.Text)
	}
	if strings.Contains(result.Text, awsSecret) || strings.Contains(result.Text, ghToken) {
		t.Fatalf("secret reached the tool output: %s", result.Text)
	}
	err := filepath.WalkDir(filepath.Join(root, ".agent-tx"), func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(data), awsSecret) || strings.Contains(string(data), ghToken) {
			t.Errorf("secret leaked into %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk .agent-tx: %v", err)
	}
}

// Standalone ohgo: auto mode with no tx binary must silently fall back to the
// native shell and leave no agent-tx state.
func TestAgentTxAutoFallsBackWhenBinaryMissing(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	missing := filepath.Join(root, "no-such-tx")
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: missing, Mode: "auto",
	}
	bash := bashToolFrom(t, opts)
	if bash.AgentTx != nil && bash.AgentTx.Enabled {
		t.Fatal("auto mode kept agent-tx enabled without a resolvable tx binary")
	}
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'native\\n' > native.txt",
	})
	if result.IsError {
		t.Fatalf("native fallback failed: %s", result.Text)
	}
	data, err := os.ReadFile(filepath.Join(root, "native.txt"))
	if err != nil || string(data) != "native\n" {
		t.Fatalf("native file = %q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agent-tx")); err == nil {
		t.Fatal("auto fallback created .agent-tx state")
	}

	// Directly attached tool config must also fall back rather than failing.
	direct := tools.NewBashTool(root)
	direct.AgentTx = &agenttx.Config{Enabled: true, Binary: missing, Mode: "auto"}
	directResult := direct.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'direct\\n' > direct.txt",
	})
	if directResult.IsError {
		t.Fatalf("direct auto fallback failed: %s", directResult.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "direct.txt")); err != nil {
		t.Fatalf("direct fallback did not run the native shell: %v", err)
	}
}

func TestAgentTxStrictModeFailsClosedWhenBinaryMissing(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	missing := filepath.Join(root, "no-such-tx")
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: missing, Mode: "strict",
	}
	bash := bashToolFrom(t, opts)
	if bash.AgentTx == nil || !bash.AgentTx.Enabled || !bash.AgentTx.Strict() {
		t.Fatal("strict mode did not stay fail-closed")
	}
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'must not run\\n' > blocked.txt",
	})
	if !result.IsError || !result.Refused {
		t.Fatalf("strict mode did not refuse: %+v", result)
	}
	if !strings.Contains(result.Text, "strict mode") || !strings.Contains(result.Text, "tx is unavailable") {
		t.Fatalf("unexpected strict refusal: %s", result.Text)
	}
	if result.Executes {
		t.Fatal("strict refusal claimed to have executed a process")
	}
	if _, err := os.Stat(filepath.Join(root, "blocked.txt")); err == nil {
		t.Fatal("strict refusal ran the command natively")
	}
}

func TestAgentTxDisabledByEnvZeroUsesNativeShell(t *testing.T) {
	clearAgentTxEnv(t)
	t.Setenv("OHGO_AGENT_TX", "0")
	root := t.TempDir()
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: "tx", Mode: "strict",
	}
	bash := bashToolFrom(t, opts)
	if bash.AgentTx != nil && bash.AgentTx.Enabled {
		t.Fatal("OHGO_AGENT_TX=0 did not disable agent-tx")
	}
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'envzero\\n' > envzero.txt",
	})
	if result.IsError {
		t.Fatalf("native run failed: %s", result.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "envzero.txt")); err != nil {
		t.Fatalf("native run did not write the file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agent-tx")); err == nil {
		t.Fatal("disabled agent-tx created .agent-tx state")
	}
}

func TestAgentTxDoctorReportSeparatesWiringHealth(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	enabled := true
	missing := filepath.Join(root, "no-such-tx")
	fake := filepath.Join(root, "tx")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	disabled := agentTxDoctorReport(root, config.Default())
	if disabled.Status != doctorStatusOptional || disabled.Name != "agent-tx" {
		t.Fatalf("disabled report = %+v", disabled)
	}
	autoMissing := agentTxDoctorReport(root, config.Settings{
		AgentTx: &config.AgentTxSettings{Enabled: &enabled, Binary: missing, Mode: "auto"},
	})
	if autoMissing.Status != doctorStatusFallback || !strings.Contains(autoMissing.Detail, "native shell") {
		t.Fatalf("auto missing report = %+v", autoMissing)
	}
	if err := doctorFailure([]doctorReport{autoMissing}); err != nil {
		t.Fatalf("auto missing must not fail doctor: %v", err)
	}
	strictMissing := agentTxDoctorReport(root, config.Settings{
		AgentTx: &config.AgentTxSettings{Enabled: &enabled, Binary: missing, Mode: "strict"},
	})
	if strictMissing.Status != doctorStatusError {
		t.Fatalf("strict missing report = %+v, want ERROR", strictMissing)
	}
	present := agentTxDoctorReport(root, config.Settings{
		AgentTx: &config.AgentTxSettings{Enabled: &enabled, Binary: fake, Mode: "auto"},
	})
	if present.Status != doctorStatusOK || !strings.Contains(present.Detail, "enabled via") {
		t.Fatalf("present report = %+v", present)
	}
}

// The real loop must run end-to-end on a machine without tx on PATH.
func TestRunLoopFallsBackToNativeShellWithoutTx(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	// A PATH with only sh: tx does not resolve, but the native shell runs.
	bin := t.TempDir()
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		t.Skipf("cannot link sh: %v", err)
	}
	t.Setenv("PATH", bin)

	var requestBodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requestBodies = append(requestBodies, string(body))
		w.Header().Set("Content-Type", "text/event-stream")
		if len(requestBodies) == 1 {
			_, _ = fmt.Fprint(w, anthropicTurnSSE("bash", `{"command":"printf 'native-e2e\\n' > note.txt && cat note.txt"}`))
			return
		}
		_, _ = fmt.Fprint(w, anthropicFinalTurn)
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: "tx", Mode: "auto", Backend: "copy",
	}
	opts.effort = "medium"
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "create note.txt"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "note.txt"))
	if err != nil || string(data) != "native-e2e\n" {
		t.Fatalf("note.txt = %q err=%v", data, err)
	}
	if len(requestBodies) < 2 || !strings.Contains(requestBodies[1], "native-e2e") {
		t.Fatalf("second request did not carry native output: %d", len(requestBodies))
	}
	if _, err := os.Stat(filepath.Join(root, ".agent-tx")); err == nil {
		t.Fatal("no-tx fallback created .agent-tx state")
	}
}

// OHGO_AGENT_TX=0 must force the native shell even when settings opt in.
func TestRunLoopNativeShellWhenAgentTxEnvZero(t *testing.T) {
	clearAgentTxEnv(t)
	t.Setenv("OHGO_AGENT_TX", "0")
	root := t.TempDir()

	var requestBodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requestBodies = append(requestBodies, string(body))
		w.Header().Set("Content-Type", "text/event-stream")
		if len(requestBodies) == 1 {
			_, _ = fmt.Fprint(w, anthropicTurnSSE("bash", `{"command":"printf 'envzero-e2e\\n' > note.txt && cat note.txt"}`))
			return
		}
		_, _ = fmt.Fprint(w, anthropicFinalTurn)
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := testOptions(t, root, 1)
	enabled := true
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: "tx", Mode: "strict", Backend: "copy",
	}
	opts.effort = "medium"
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "create note.txt"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "note.txt"))
	if err != nil || string(data) != "envzero-e2e\n" {
		t.Fatalf("note.txt = %q err=%v", data, err)
	}
	if len(requestBodies) < 2 || !strings.Contains(requestBodies[1], "envzero-e2e") {
		t.Fatalf("second request did not carry native output: %d", len(requestBodies))
	}
	if _, err := os.Stat(filepath.Join(root, ".agent-tx")); err == nil {
		t.Fatal("OHGO_AGENT_TX=0 created .agent-tx state")
	}
}
