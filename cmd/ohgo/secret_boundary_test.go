package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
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
