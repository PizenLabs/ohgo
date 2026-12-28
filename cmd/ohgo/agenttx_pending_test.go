package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/tui"
)

func pendingProbeScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tx")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then exit 0; fi\n" +
		"if [ \"$1\" = \"status\" ]; then\n" +
		"  printf '{\"tx_id\":\"%s\",\"status\":\"active\",\"changed_files\":1}\\n' \"$2\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// The host guard distinguishes an owned active transaction from foreign
// pending shadows and reports additional ids without hiding them. Dismissing
// or detaching a foreign id never clears a different owned active pointer.
func TestAgentTxGuardSurfacesForeignAndMultiplePending(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	for _, id := range []string{"tx-20261228-08", "tx-20261228-09"} {
		if err := os.MkdirAll(filepath.Join(root, ".agent-tx", id, "shadow"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	opts := testOptions(t, root, 1)
	opts.settings.AgentTx = &config.AgentTxSettings{Binary: pendingProbeScript(t), Backend: "copy", Mode: "auto"}
	toolSet := buildTools(opts, ai.NewRegistry())
	session := toolSetTransactionSession(toolSet)
	if session == nil {
		t.Fatal("buildTools did not share a transaction session")
	}
	guard := newAgentTxGuardState()

	session.SetActive("tx-20261228-08", "", nil)
	owned, ok := guard.pending(root, opts.settings, toolSet)
	if !ok {
		t.Fatal("owned pending transaction not discovered")
	}
	if owned.TxID != "tx-20261228-08" || owned.Foreign {
		t.Fatalf("owned pending = %+v, want tx-08 non-foreign", owned)
	}
	if len(owned.OtherTxIDs) != 1 || owned.OtherTxIDs[0] != "tx-20261228-09" {
		t.Fatalf("other pending ids = %v, want [tx-20261228-09]", owned.OtherTxIDs)
	}

	session.Clear()
	foreign, ok := guard.pending(root, opts.settings, toolSet)
	if !ok {
		t.Fatal("foreign pending transaction not discovered")
	}
	if foreign.TxID != "tx-20261228-09" || !foreign.Foreign {
		t.Fatalf("foreign pending = %+v, want newest tx-09 marked foreign", foreign)
	}
	if len(foreign.OtherTxIDs) != 1 || foreign.OtherTxIDs[0] != "tx-20261228-08" {
		t.Fatalf("foreign other ids = %v, want [tx-20261228-08]", foreign.OtherTxIDs)
	}

	session.SetActive("tx-20261228-08", "", nil)
	guard.dismiss("tx-20261228-09")
	if _, err := guard.resolve(root, &opts.settings, toolSet, "tx-20261228-10", tui.AgentTxGuardDetach); err != nil {
		t.Fatalf("detach foreign tx: %v", err)
	}
	if active, ok := session.Active(); !ok || active.TxID != "tx-20261228-08" {
		t.Fatalf("detaching unrelated foreign tx changed active pointer: %+v ok=%v", active, ok)
	}
	guard.reset()
	if guard.isDismissed("tx-20261228-09") {
		t.Fatal("session reset kept a dismissed transaction")
	}
}

func TestPendingTxGuidanceLinesOwnedMultipleAndForeign(t *testing.T) {
	root := t.TempDir()
	session := agenttx.NewSession(root)
	session.SetActive("tx-own", "", nil)
	items := []agenttx.PendingTransaction{
		{TxID: "tx-own", ChangedFiles: 2, TypeChanges: 1},
		{TxID: "tx-more", ChangedFiles: 1},
	}
	lines := pendingTxGuidanceLines(session, items)
	if len(lines) != 3 {
		t.Fatalf("lines = %v, want badge plus two action lines", lines)
	}
	if lines[0] != "tx pending (2 files, 1 typechanges) · +1 more" {
		t.Fatalf("owned badge = %q", lines[0])
	}
	for _, want := range []string{
		"tx commit tx-own (apply) / tx abort tx-own (discard)",
		"tx commit tx-more (apply) / tx abort tx-more (discard)",
	} {
		if !strings.Contains(strings.Join(lines, "\n"), want) {
			t.Fatalf("guidance missing %q:\n%s", want, strings.Join(lines, "\n"))
		}
	}

	session.Clear()
	foreign := pendingTxGuidanceLines(session, []agenttx.PendingTransaction{{
		TxID: "tx-foreign", ChangedFiles: 2, TypeChanges: 0,
	}})
	if len(foreign) == 0 || foreign[0] != "tx pending (2 files, 0 typechanges) · foreign" {
		t.Fatalf("foreign badge = %v", foreign)
	}
}

// Headless terminal output carries the same canonical pending badge and exact
// commit/abort actions as the TUI footer for any outcome.
func TestHeadlessOutputIncludesPendingTxGuidance(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	session := agenttx.NewSession(root)
	session.SetPendingProbe(func(context.Context) ([]agenttx.PendingTransaction, error) {
		return []agenttx.PendingTransaction{{
			TxID: "tx-pending", ChangedFiles: 2, TypeChanges: 1,
			ShadowRoot: filepath.Join(root, ".agent-tx", "tx-pending", "shadow"),
		}}, nil
	})
	bash := tools.NewBashTool(root)
	bash.Transactions = session
	opts := options{root: root, settings: config.Default(), autoApprove: true}
	opts.setAuthority(workspace.Build)
	loop, err := agent.New(agent.Config{
		Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:    scriptedCompletionStream(stopMessage()),
		Tools:     []agent.Tool{bash},
		Authorize: opts.newSecurityGate(nil),
		MaxTurns:  4,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	var out bytes.Buffer
	outcome, _ := runHeadlessTurnWithTask(context.Background(), loop, root, &out,
		"What changed in the project?", nil, "build", nil)
	text := out.String()
	if !strings.Contains(text, outcome.line()) {
		t.Fatalf("output missing terminal verdict %q:\n%s", outcome.line(), text)
	}
	for _, want := range []string{
		"tx pending (2 files, 1 typechanges) · foreign",
		"tx commit tx-pending (apply) / tx abort tx-pending (discard)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("headless output missing %q:\n%s", want, text)
		}
	}
}

// Headless startup detaches a recovered live task checkpoint into resumable
// history, so a new objective cannot inherit old review/evidence state while
// explicit resume and ListResumable still see the task.
func TestHeadlessStartupDetachesRecoveredTask(t *testing.T) {
	root := t.TempDir()
	seed := task.NewController(task.NewStore(root), nil)
	begun, err := seed.Begin(contract.IntentContract{
		Objective: "Update the Cargo version metadata.",
		Kind:      contract.ObjectiveMutation,
	}, nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := seed.NeedsReview("verification did not run"); err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	host := newHeadlessTaskHost(root, nil, func() workspace.Workspace { return workspace.Build })
	if host == nil {
		t.Fatal("newHeadlessTaskHost returned nil")
	}
	snap, err := task.NewStore(root).Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Found {
		t.Fatalf("startup inherited live checkpoint %+v, want detached history", snap.Task)
	}
	resumable, err := host.controller.ListResumable()
	if err != nil {
		t.Fatalf("ListResumable: %v", err)
	}
	if len(resumable) != 1 || resumable[0].ID != begun.ID {
		t.Fatalf("resumable = %+v, want recovered task %s preserved", resumable, begun.ID)
	}
	if !host.begin(contract.IntentContract{
		Objective: "Update the Cargo version metadata.",
		Kind:      contract.ObjectiveMutation,
	}, nil) {
		t.Fatal("fresh headless objective could not begin")
	}
	current, ok := host.controller.Current()
	if !ok || current.ID == begun.ID {
		t.Fatalf("new objective attached old task %s instead of starting fresh: %+v", begun.ID, current)
	}
}
