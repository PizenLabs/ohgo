package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// TestBuildLoopLedgerRecordsRealExecution is the wiring test the empty-ledger
// evidence lacked: it proves the production constructor installs the project
// ledger on the same gate the loop authorizes through, and that a real tool
// call writes a joinable decision/result pair.
func TestBuildLoopLedgerRecordsRealExecution(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello from disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			_, _ = fmt.Fprint(w, anthropicTurnSSE("read", `{"path":"hello.txt"}`))
			return
		}
		_, _ = fmt.Fprint(w, anthropicFinalTurn)
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)

	opts := options{
		root:        root,
		model:       catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		settings:    config.Default(),
		autoApprove: true,
		adaptive:    true,
	}
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	if g, ok := loop.Authorizer().(*securityGate); !ok {
		t.Fatalf("authorizer = %T, want the runtime security gate", loop.Authorizer())
	} else if g.LedgerStore() == nil {
		t.Fatal("buildLoop did not install the project ledger on the gate")
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "read hello.txt"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	store, err := ledger.Open(filepath.Join(root, ".ohgo", ledger.FileName))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	records, err := store.Read(0)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if len(records) < 2 {
		t.Fatalf("ledger records = %d, want at least a decision and a result", len(records))
	}
	g := loop.Authorizer().(*securityGate)
	rows, err := ledgerRows(g, "", false, 20)
	if err != nil {
		t.Fatalf("ledgerRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("activity rows = %d, want one action", len(rows))
	}
	if rows[0].Tool != "read" || rows[0].Outcome != "AUTO" {
		t.Fatalf("activity row = %+v", rows[0])
	}
	if note := ledgerHealthNote(g); note != "" {
		t.Fatalf("healthy ledger reported a failure: %q", note)
	}
}
