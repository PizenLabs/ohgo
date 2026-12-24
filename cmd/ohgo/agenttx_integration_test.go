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
		Enabled: &enabled,
		Binary:  txBinary,
		Backend: "copy",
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
