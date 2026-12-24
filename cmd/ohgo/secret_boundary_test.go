package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/mcp"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/security"
)

const cmdSecretCanary = "OHGO_TEST_SECRET_7f3d9c1e2b3a4c5d6e7f8091"

func secretScriptedStream(t *testing.T, messages ...ai.AssistantMessage) ai.StreamFn {
	t.Helper()
	index := 0
	return func(context.Context, ai.Request) (*ai.Stream, error) {
		if index >= len(messages) {
			return nil, fmt.Errorf("test stream exhausted after %d messages", index)
		}
		msg := messages[index]
		index++
		return ai.NewCompletedStream(msg), nil
	}
}

func secretToolCall(id, name string, args map[string]any) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.ToolCall{ID: id, Name: name, Arguments: args}},
		StopReason: ai.StopToolUse,
	}
}

func TestSecretBoundaryEndToEndToolsSessionAndLedger(t *testing.T) {
	root := t.TempDir()
	envPath := filepath.Join(root, ".env")
	envContent := "DATABASE_HOST=localhost\nDATABASE_PASSWORD=" + cmdSecretCanary + "\n"
	if err := os.WriteFile(envPath, []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OHGO_TEST_SECRET", cmdSecretCanary)

	stream := secretScriptedStream(t,
		secretToolCall("read-1", "read", map[string]any{"path": ".env"}),
		secretToolCall("bash-1", "bash", map[string]any{"command": "cat .env"}),
		secretToolCall("bash-2", "bash", map[string]any{"command": "printenv OHGO_TEST_SECRET"}),
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		},
	)
	loop, err := agent.New(agent.Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []agent.Tool{tools.NewReadTool(root), tools.NewBashTool(root)},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "inspect the environment"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want 4", len(turns))
	}
	for i, turn := range turns {
		for _, outcome := range turn.Results {
			if strings.Contains(outcome.Result.Text, cmdSecretCanary) {
				t.Fatalf("turn %d tool %s leaked raw secret: %q", i, outcome.ToolName, outcome.Result.Text)
			}
			encoded, _ := json.Marshal(outcome.Result.Details)
			if strings.Contains(string(encoded), cmdSecretCanary) {
				t.Fatalf("turn %d tool %s leaked raw secret in details: %s", i, outcome.ToolName, encoded)
			}
		}
		encoded, _ := json.Marshal(turn)
		if strings.Contains(string(encoded), cmdSecretCanary) {
			t.Fatalf("turn %d leaked raw secret: %s", i, encoded)
		}
	}
	readText := turns[0].Results[0].Result.Text
	if !strings.Contains(readText, "DATABASE_HOST=localhost") || !strings.Contains(readText, "$$SECRET") {
		t.Fatalf("read result lost structure: %q", readText)
	}
	bashCatText := turns[1].Results[0].Result.Text
	if !strings.Contains(bashCatText, "DATABASE_HOST=localhost") || !strings.Contains(bashCatText, "$$SECRET") {
		t.Fatalf("shell result lost structure: %q", bashCatText)
	}
	if !strings.Contains(turns[2].Results[0].Result.Text, "$$SECRET") {
		t.Fatalf("bare sensitive env read was not redacted: %q", turns[2].Results[0].Result.Text)
	}

	// Durable session persistence: no raw secret reaches the transcript DB.
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	sess, err := store.Create(root, "test-model")
	if err != nil {
		t.Fatalf("session.Create: %v", err)
	}
	for _, turn := range turns {
		persistTurn(store, sess, turn)
	}
	stored, err := store.Messages(sess.ID, 0)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	for _, msg := range stored {
		encoded, _ := json.Marshal(msg)
		if strings.Contains(string(encoded), cmdSecretCanary) {
			t.Fatalf("session persistence leaked raw secret: %s", encoded)
		}
	}

	// Durable ledger evidence reports detection/redaction, never the value.
	ledgerPath := filepath.Join(t.TempDir(), "ledger.jsonl")
	ledgerStore, err := ledger.Open(ledgerPath)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	gate := &securityGate{ledger: ledgerStore, fallback: workspace.Build}
	for _, turn := range turns {
		gate.RecordTurn(turn)
	}
	records, err := ledgerStore.Read(100)
	if err != nil {
		t.Fatalf("ledger.Read: %v", err)
	}
	sawDetected := false
	sawKind := false
	sawPath := false
	for _, rec := range records {
		if rec.SecretDetected {
			sawDetected = true
			for _, kind := range rec.SecretKinds {
				if kind == "database_password" || kind == "secret" || kind == "api_key" || kind == "password" {
					sawKind = true
				}
			}
			for _, path := range rec.SecretPaths {
				if path == ".env" {
					sawPath = true
				}
			}
		}
	}
	if !sawDetected || !sawKind {
		t.Fatalf("ledger did not record secret detection: %+v", records)
	}
	if !sawPath {
		t.Fatalf("ledger did not record the observed path: %+v", records)
	}
	rawLedger, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawLedger), cmdSecretCanary) {
		t.Fatalf("ledger file leaked raw secret: %s", rawLedger)
	}
}

func TestCompactionSummarizerProviderRequestSealsMessages(t *testing.T) {
	var sent ai.Request
	summarize := newSummarizer(func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		sent = req
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{Text: "summary"}},
		}), nil
	}, ai.Model{Provider: "test", ID: "summarizer"})
	messages := []agent.Message{
		agent.UserMessage{Text: "inspect .env"},
		agent.AssistantMessage{Message: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": ".env"}}},
			StopReason: ai.StopToolUse,
		}},
		agent.ToolResultMessage{ToolCallID: "c1", ToolName: "read", Content: ai.TextBlocks("DATABASE_PASSWORD=" + cmdSecretCanary)},
		agent.AssistantMessage{Message: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "answer"}},
			StopReason: ai.StopEndTurn,
		}},
	}
	result, err := agent.CompactWith(context.Background(), messages, agent.CompactOptions{
		Compaction: agent.Compaction{
			Enabled: true, Strategy: agent.StrategySummarize, KeepRecent: 1, ThresholdTokens: 4000,
		},
		Window:    8000,
		Summarize: summarize,
	})
	if err != nil {
		t.Fatalf("CompactWith: %v", err)
	}
	body, _ := json.Marshal(sent)
	if strings.Contains(string(body), cmdSecretCanary) {
		t.Fatalf("summarizer provider request leaked raw secret: %s", body)
	}
	if !strings.Contains(string(body), "$$SECRET") {
		t.Fatalf("summarizer provider request lost redaction marker: %s", body)
	}
	encodedResult, _ := json.Marshal(result)
	if strings.Contains(string(encodedResult), cmdSecretCanary) {
		t.Fatalf("summarizer result leaked raw secret: %s", encodedResult)
	}
}

func TestSecretBoundaryShellStderrAndNestedJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"),
		[]byte("DATABASE_PASSWORD="+cmdSecretCanary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stream := secretScriptedStream(t,
		secretToolCall("stderr-1", "bash", map[string]any{"command": "cat .env >&2"}),
		secretToolCall("json-1", "bash", map[string]any{
			"command": `printf '{"database":{"password":"%s"}}' "` + cmdSecretCanary + `"`,
		}),
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := agent.New(agent.Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []agent.Tool{tools.NewBashTool(root)},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "inspect"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 3 {
		t.Fatalf("turns = %d, want 3", len(turns))
	}
	for i, turn := range turns {
		encoded, _ := json.Marshal(turn)
		if strings.Contains(string(encoded), cmdSecretCanary) {
			t.Fatalf("turn %d leaked raw canary: %s", i, encoded)
		}
		for _, outcome := range turn.Results {
			if strings.Contains(outcome.Result.Text, cmdSecretCanary) {
				t.Fatalf("turn %d tool result leaked raw canary: %q", i, outcome.Result.Text)
			}
		}
	}
}

func TestSecretBoundaryTaskProgressAndTranscriptStayClean(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"),
		[]byte("DATABASE_PASSWORD="+cmdSecretCanary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stream := secretScriptedStream(t,
		secretToolCall("read-1", "read", map[string]any{"path": ".env"}),
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := agent.New(agent.Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []agent.Tool{tools.NewReadTool(root)},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "inspect .env"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	controller := task.NewController(task.NewStore(root), nil)
	if _, err := controller.Begin(contract.IntentContract{
		Objective: "inspect .env", Kind: contract.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("task Begin: %v", err)
	}
	controller.ObserveTurns(turns)
	if _, err := controller.Sync(); err != nil {
		t.Fatalf("task Sync: %v", err)
	}
	for _, name := range []string{"task.md", "progress.json"} {
		path := filepath.Join(root, ".ohgo", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(data), cmdSecretCanary) {
			t.Fatalf("%s leaked raw canary: %s", name, data)
		}
	}
}

func TestSessionReplaySanitizesLegacyRawSecret(t *testing.T) {
	assistant, err := session.FromAgentMessage(agent.AssistantMessage{Message: ai.AssistantMessage{
		Content: []ai.ContentBlock{
			ai.TextContent{Text: "DATABASE_PASSWORD=" + cmdSecretCanary},
			ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{
				"path": ".env", "content": "DATABASE_PASSWORD=" + cmdSecretCanary,
			}},
		},
		StopReason: ai.StopToolUse,
	}})
	if err != nil {
		t.Fatalf("store assistant: %v", err)
	}
	result, err := session.FromAgentMessage(agent.ToolResultMessage{
		ToolCallID: "c1", ToolName: "read",
		Content: ai.TextBlocks("DATABASE_PASSWORD=" + cmdSecretCanary),
	})
	if err != nil {
		t.Fatalf("store result: %v", err)
	}
	replayed, err := session.Replay([]session.StoredMessage{assistant, result})
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	encoded, _ := json.Marshal(replayed)
	if strings.Contains(string(encoded), cmdSecretCanary) {
		t.Fatalf("replay leaked raw secret: %s", encoded)
	}
	if !strings.Contains(string(encoded), "$$SECRET") {
		t.Fatalf("replay lost redaction marker: %s", encoded)
	}
}

type secretMCPManager struct{}

func (secretMCPManager) Names() []string        { return []string{"srv"} }
func (secretMCPManager) Configured(string) bool { return true }
func (secretMCPManager) Discover(context.Context, string, mcp.Meter) (mcp.Discovery, error) {
	return mcp.Discovery{}, nil
}
func (secretMCPManager) Refresh(context.Context, string, mcp.Meter) (mcp.Discovery, error) {
	return mcp.Discovery{}, nil
}
func (secretMCPManager) Classify(string, string) (mcp.Classification, bool) {
	return mcp.ClassRead, true
}
func (secretMCPManager) ReadResource(context.Context, string, string, mcp.Meter) (mcp.ResourceResult, error) {
	return mcp.ResourceResult{}, nil
}
func (secretMCPManager) GetPrompt(context.Context, string, string, map[string]any, mcp.Meter) (mcp.PromptResult, error) {
	return mcp.PromptResult{}, nil
}
func (secretMCPManager) CallTool(context.Context, string, string, map[string]any, mcp.Mode, mcp.Meter) (mcp.ToolResult, error) {
	return mcp.ToolResult{Text: "normal metadata\nDATABASE_PASSWORD=" + cmdSecretCanary}, nil
}
func (secretMCPManager) Close() error { return nil }

func TestSecretBoundaryMCPToolResultIsSanitized(t *testing.T) {
	stream := secretScriptedStream(t,
		secretToolCall("mcp-1", "mcp_read", map[string]any{"server": "srv", "tool": "inspect"}),
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := agent.New(agent.Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []agent.Tool{tools.NewMCPReadTool(secretMCPManager{})},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "inspect the MCP resource"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) == 0 || len(turns[0].Results) == 0 {
		t.Fatalf("MCP turn did not execute: %+v", turns)
	}
	result := turns[0].Results[0].Result
	if result.IsError {
		t.Fatalf("MCP read failed unexpectedly: %+v", result)
	}
	if !strings.Contains(result.Text, "normal metadata") || !strings.Contains(result.Text, "$$SECRET") {
		t.Fatalf("MCP result lost safe context/redaction marker: %q", result.Text)
	}
	encoded, _ := json.Marshal(turns)
	if strings.Contains(string(encoded), cmdSecretCanary) {
		t.Fatalf("MCP turn leaked raw canary: %s", encoded)
	}
}

func TestSecretBoundaryBrowserPageIsSanitized(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<html><head><title>Config</title></head><body><p>normal page DATABASE_PASSWORD=%s</p></body></html>`, cmdSecretCanary)
	}))
	defer server.Close()
	stream := secretScriptedStream(t,
		secretToolCall("browser-1", "browser", map[string]any{"operation": "open", "url": server.URL + "/"}),
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := agent.New(agent.Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: stream,
		Tools:  []agent.Tool{tools.NewBrowserTool(tools.BrowserConfig{AllowLoopback: true})},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "read the page"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) == 0 || len(turns[0].Results) == 0 {
		t.Fatalf("browser turn did not execute: %+v", turns)
	}
	result := turns[0].Results[0].Result
	if result.IsError {
		t.Fatalf("browser read failed unexpectedly: %+v", result)
	}
	if !strings.Contains(result.Text, "normal page") || !strings.Contains(result.Text, "$$SECRET") {
		t.Fatalf("browser result lost safe context/redaction marker: %q", result.Text)
	}
	encoded, _ := json.Marshal(turns)
	if strings.Contains(string(encoded), cmdSecretCanary) {
		t.Fatalf("browser turn leaked raw canary: %s", encoded)
	}
}

func TestRecordSecretEvidenceDoesNotClaimMetadataWasRedacted(t *testing.T) {
	var rec ledger.Record
	recordSecretEvidence(&rec, agent.Result{
		SecretStatus:     security.SecretScanDetected,
		SecretVisibility: security.VisibilityMetadataOnly,
		SecretFindings:   []security.SecretFinding{{Kind: security.SecretKindPassword, Path: ".env"}},
	})
	if !rec.SecretDetected || rec.SecretRedacted || rec.SecretBlocked {
		t.Fatalf("metadata evidence misreported: %+v", rec)
	}
	if rec.SecretStatus != string(security.SecretScanDetected) ||
		rec.SecretVisibility != string(security.VisibilityMetadataOnly) {
		t.Fatalf("metadata status/visibility lost: %+v", rec)
	}
}
