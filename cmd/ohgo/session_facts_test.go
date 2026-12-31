package main

import (
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

func TestPersistTurnRecordsSeparateFactEvents(t *testing.T) {
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	sess, err := store.Create(t.TempDir(), "anthropic/claude-sonnet-4-5")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	turn := agent.Turn{
		Assistant: ai.AssistantMessage{
			Content: []ai.ContentBlock{
				ai.ToolCall{ID: "c1", Name: "verify", Arguments: map[string]any{"command": "go test ./..."}},
				ai.ToolCall{ID: "c2", Name: "edit", Arguments: map[string]any{"path": "a.go"}},
			},
			StopReason: ai.StopToolUse,
			Model:      model,
		},
		Results: []agent.ToolOutcome{
			{CallID: "c1", ToolName: "verify", Result: agent.Result{Text: "ok", Verifies: true, Executes: true, Finished: true}},
			{CallID: "c2", ToolName: "edit", Result: agent.Result{
				Text: "wrote a.go", Mutates: true, AffectedPaths: []string{"a.go"},
				TransactionID: "tx-1", TransactionOutcome: agent.TransactionApplied,
			}},
		},
	}
	persistTurn(store, sess, turn)
	facts, err := store.Facts(sess.ID)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	counts := map[session.FactKind]int{}
	for _, fact := range facts {
		counts[fact.Kind]++
	}
	if counts[session.FactToolCall] != 2 || counts[session.FactProbe] != 1 || counts[session.FactDiff] != 1 {
		t.Fatalf("facts = %+v, want 2 tool.call, 1 probe.result, 1 diff.observed", counts)
	}
	if counts[session.FactMessageAppended] == 0 {
		t.Fatalf("persisted transcript emitted no message.appended facts: %+v", counts)
	}
	if _, report, err := store.Reconcile(sess.ID); err != nil || report.Repaired {
		t.Fatalf("reconcile after persist = %+v, err %v; want clean", report, err)
	}
}

func TestResumeSessionFromStoreRecordsResumeBoundary(t *testing.T) {
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	sess, err := store.Create(t.TempDir(), "anthropic/claude-sonnet-4-5")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	resumed, notice, err := resumeSessionFromStore(store, sess.ID, "test")
	if err != nil {
		t.Fatalf("resumeSessionFromStore: %v", err)
	}
	if resumed.ID != sess.ID || notice != "" {
		t.Fatalf("resumed = %+v notice %q, want the intact session", resumed, notice)
	}
	facts, err := store.Facts(sess.ID)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if len(facts) != 2 || facts[1].Kind != session.FactSessionResumed {
		t.Fatalf("facts after resume = %+v, want creation then session.resumed", facts)
	}
	if resumed.FactSeq != 2 || resumed.FactHash != facts[1].Hash {
		t.Fatalf("resumed head = (%d,%s), want the session.resumed fact", resumed.FactSeq, resumed.FactHash)
	}
}
