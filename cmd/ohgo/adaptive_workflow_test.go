package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/control/autonomy"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/security"
)

// TestAdaptiveWorkflowCases exercises the real gate, frontier, ledger, and
// policy surfaces together. It covers the deterministic cases this layer owns;
// publication, stale-async rejection, and completion proof remain covered by the
// agent and task suites.
func TestAdaptiveWorkflowCases(t *testing.T) {
	t.Run("case 1 and 5: safe task runs without friction and is recorded", func(t *testing.T) {
		g, root, store := gateWithAutonomy(t, autonomy.Adaptive)
		for _, call := range []struct {
			name string
			run  func() security.Decision
		}{
			{"read", func() security.Decision { return g.Evaluate(secReadCall("a.go"), tools.NewReadTool(root)) }},
			{"check", func() security.Decision { return g.Evaluate(secBashCall("go test ./..."), tools.NewBashTool(root)) }},
			{"write", func() security.Decision { return g.Evaluate(secWriteCall("a.go"), tools.NewWriteTool(root)) }},
		} {
			if d := call.run(); d.Outcome != security.OutcomeAuto {
				t.Fatalf("%s outcome = %s, want AUTO", call.name, d.Outcome)
			}
		}
		records, err := store.Read(0)
		if err != nil {
			t.Fatalf("read ledger: %v", err)
		}
		if len(records) != 3 {
			t.Fatalf("ledger rows = %d, want one per decision", len(records))
		}
		for _, r := range records {
			if r.Stage != ledger.StageDecision || r.PolicyVersion != autonomy.PolicyVersion {
				t.Fatalf("record = %+v", r)
			}
		}
	})

	t.Run("case 3: only the human-opened trade-off stops adaptive", func(t *testing.T) {
		const layout = "Create a CLI that converts CSV to JSON."
		const tradeoff = "Implement config loading. Extend the existing loader vs introduce a new loader path."
		contract := workspace.ContractFor(workspace.Build)

		held := &harness{root: t.TempDir(), workspace: "build"}
		opts := options{root: t.TempDir(), settings: config.Default(), adaptive: true}
		opts.setAuthority(workspace.Build)
		held.security = opts.newSecurityGate(nil)

		if _, ok := turnTransition(held, contract, layout); ok {
			t.Fatal("adaptive asked about a bounded layout decision")
		}
		if _, ok := turnTransition(held, contract, tradeoff); !ok {
			t.Fatal("adaptive skipped a trade-off the request named")
		}
	})

	t.Run("case 4 and 6: authority and destruction still stop", func(t *testing.T) {
		g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
		if d := g.Evaluate(secWriteCall("../escape.go"), tools.NewWriteTool(root)); d.Outcome != security.OutcomeDeny {
			t.Fatalf("outside write = %s, want DENY", d.Outcome)
		}
		if d := g.Evaluate(secBashCall("rm -rf internal"), tools.NewBashTool(root)); d.Outcome != security.OutcomeApprove {
			t.Fatalf("destructive = %s, want APPROVE", d.Outcome)
		}
	})

	t.Run("case 11: repeated safe history suggests, never grants", func(t *testing.T) {
		// Manual mode is where repeated safe approvals are visible as friction.
		// The candidate is advisory, and a sensitive action is still prompted.
		g, root, _ := gateWithAutonomy(t, autonomy.Manual)
		for i := 0; i < autonomy.MinCandidateApprovals; i++ {
			if d := g.Evaluate(secBashCall("go test ./..."), tools.NewBashTool(root)); d.Outcome != security.OutcomeApprove {
				t.Fatalf("manual check = %s, want APPROVE", d.Outcome)
			}
		}
		candidates, err := policyCandidates(g)
		if err != nil {
			t.Fatalf("candidates: %v", err)
		}
		if len(candidates) != 1 || candidates[0].Class != string(autonomy.Verify) {
			t.Fatalf("candidates = %+v", candidates)
		}
		if d := g.Evaluate(secBashCall("go test ./..."), tools.NewBashTool(root)); d.Outcome != security.OutcomeApprove {
			t.Fatal("candidate history changed eligibility at runtime")
		}

		adaptive, adaptiveRoot, _ := gateWithAutonomy(t, autonomy.Adaptive)
		if d := adaptive.Evaluate(secBashCall("curl https://example.com"), tools.NewBashTool(adaptiveRoot)); d.Outcome != security.OutcomeApprove {
			t.Fatal("a candidate upgraded a sensitive action")
		}
	})

	t.Run("case 10: learning reflection is non-blocking and evidence-based", func(t *testing.T) {
		root := t.TempDir()
		opts := options{root: root, settings: config.Default()}
		opts.setAuthority(workspace.Build)
		g := opts.newSecurityGate(nil)
		store, err := ledger.Open(filepath.Join(root, ".ohgo", ledger.FileName))
		if err != nil {
			t.Fatalf("open ledger: %v", err)
		}
		g.SetLedger(store)
		g.SetTaskSource(func() string { return "task-1" })
		for _, r := range []ledger.Record{
			{Stage: ledger.StageDecision, ActionID: "a1", TaskID: "task-1", Tool: "bash", ActionClass: "verify", Risk: "MEDIUM", PolicyOutcome: "AUTO"},
			{Stage: ledger.StageDecision, ActionID: "a2", TaskID: "task-1", Tool: "bash", ActionClass: "destructive", Risk: "HIGH", PolicyOutcome: "DENY"},
		} {
			if err := store.Append(r); err != nil {
				t.Fatalf("append: %v", err)
			}
		}
		msg, ok := learningCheckpoint(g)
		if !ok || !strings.Contains(msg, "non-blocking") {
			t.Fatalf("checkpoint = %q, %v", msg, ok)
		}
	})
}
