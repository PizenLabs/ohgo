package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func sessionTools(t *testing.T, root, txBinary string) ([]agent.Tool, *tools.BashTool, *tools.CheckTool, *tools.ReadTool) {
	t.Helper()
	enabled := true
	opts := testOptions(t, root, 1)
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy", AutoApply: false,
	}
	toolSet := buildTools(opts, ai.NewRegistry())
	var (
		bash  *tools.BashTool
		check *tools.CheckTool
		read  *tools.ReadTool
	)
	for _, tool := range toolSet {
		switch typed := tool.(type) {
		case *tools.BashTool:
			bash = typed
		case *tools.CheckTool:
			check = typed
		case *tools.ReadTool:
			read = typed
		}
	}
	if bash == nil || check == nil || read == nil {
		t.Fatal("buildTools did not construct the workspace tools")
	}
	if bash.Transactions == nil || check.Transactions != bash.Transactions || read.Transactions != bash.Transactions {
		t.Fatal("workspace tools did not share one transaction session")
	}
	return toolSet, bash, check, read
}

// An active transaction is one candidate workspace: later commands, reads,
// and checks observe the staged bytes, and an explicit commit applies them.
func TestAgentTxActiveSessionVerifiesAndCommits(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/e2e\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "staged_test.go"), []byte(
		"package e2e\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestStagedFile(t *testing.T) {\n\tif _, err := os.ReadFile(\"staged.txt\"); err != nil {\n\t\tt.Fatal(err)\n\t}\n}\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	_, bash, check, read := sessionTools(t, root, txBinary)
	ctx := agent.Context{Ctx: context.Background()}

	staged := bash.Execute(ctx, map[string]any{"command": "cd " + root + " && printf 'staged\\n' > staged.txt"})
	if staged.IsError {
		t.Fatalf("staging command failed: %s", staged.Text)
	}
	if staged.TransactionOutcome != agent.TransactionActive || staged.TransactionID == "" {
		t.Fatalf("staged result transaction = %q %q, want active with id: %s",
			staged.TransactionOutcome, staged.TransactionID, staged.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "staged.txt")); err == nil {
		t.Fatal("active transaction leaked staged bytes to the host")
	}

	// A later shell command runs in the same shadow and sees the staged bytes.
	seen := bash.Execute(ctx, map[string]any{"command": "cd " + root + " && cat staged.txt"})
	if seen.IsError || !strings.Contains(seen.Text, "staged") {
		t.Fatalf("later command did not observe the active shadow: %s", seen.Text)
	}

	// The read tool also observes the candidate workspace, not stale host bytes.
	readResult := read.Execute(ctx, map[string]any{"path": "staged.txt"})
	if readResult.IsError || !strings.Contains(readResult.Text, "staged") {
		t.Fatalf("read tool observed stale host bytes: %s", readResult.Text)
	}

	// A check runs against the shadow bytes and binds its evidence to the tx.
	checked := check.Execute(ctx, map[string]any{"mode": "run"})
	if checked.IsError || !checked.Verifies {
		t.Fatalf("check against staged transaction failed: %s", checked.Text)
	}
	if checked.Verification == nil || checked.Verification.TransactionID != staged.TransactionID {
		t.Fatalf("check evidence transaction = %+v, want %q", checked.Verification, staged.TransactionID)
	}

	// An unverified staged change plus a host check alone must not complete.
	unverifiedTurns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: staged}}},
		{Results: []agent.ToolOutcome{{ToolName: "check", Result: agent.Result{
			Text: "host check", Verifies: true, Executes: true, Finished: true,
			Verification: &agent.VerificationEvidence{Command: "go test ./..."},
		}}}},
		{Assistant: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn}},
	}
	if verdict := agent.EvaluateCompletion(unverifiedTurns, true); verdict.Complete() {
		t.Fatalf("a host check completed an unverified staged transaction: %+v", verdict)
	}

	// Explicit commit through the shell runs on the host workspace and applies.
	commit := bash.Execute(ctx, map[string]any{"command": "tx commit " + staged.TransactionID})
	if commit.IsError || commit.TransactionOutcome != agent.TransactionApplied || !commit.Mutates {
		t.Fatalf("tx commit did not apply the transaction: outcome=%q mutates=%v err=%v text=%s",
			commit.TransactionOutcome, commit.Mutates, commit.IsError, commit.Text)
	}
	data, err := os.ReadFile(filepath.Join(root, "staged.txt"))
	if err != nil || string(data) != "staged\n" {
		t.Fatalf("host file after commit = %q, err %v", data, err)
	}

	// After commit the host check observes the applied bytes and completion holds.
	hostCheck := check.Execute(ctx, map[string]any{"mode": "run"})
	if hostCheck.IsError || !hostCheck.Verifies {
		t.Fatalf("host check after commit failed: %s", hostCheck.Text)
	}
	if hostCheck.Verification == nil || hostCheck.Verification.TransactionID != "" {
		t.Fatalf("host check carried transaction identity: %+v", hostCheck.Verification)
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: staged}}},
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: commit}}},
		{Results: []agent.ToolOutcome{{ToolName: "check", Result: hostCheck}}},
		{Assistant: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn}},
	}
	if verdict := agent.EvaluateCompletion(turns, true); !verdict.Complete() {
		t.Fatalf("complete staged->commit->host-check run did not complete: %s", verdict.Reason)
	}
}

// An abort discards the staged candidate and leaves no mutation evidence.
func TestAgentTxActiveSessionAbortDiscards(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	_, bash, _, _ := sessionTools(t, root, txBinary)
	ctx := agent.Context{Ctx: context.Background()}

	staged := bash.Execute(ctx, map[string]any{"command": "cd " + root + " && printf 'nope\\n' > aborted.txt"})
	if staged.IsError || staged.TransactionID == "" {
		t.Fatalf("staging command failed: %s", staged.Text)
	}
	abort := bash.Execute(ctx, map[string]any{"command": "tx abort " + staged.TransactionID})
	if abort.IsError || abort.TransactionOutcome != agent.TransactionDiscarded {
		t.Fatalf("tx abort failed: outcome=%q err=%v text=%s", abort.TransactionOutcome, abort.IsError, abort.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "aborted.txt")); err == nil {
		t.Fatal("aborted transaction leaked staged bytes to the host")
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: staged}}},
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: abort}}},
		{Assistant: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn}},
	}
	verdict := agent.EvaluateCompletion(turns, true)
	if verdict.Complete() || !strings.Contains(verdict.Reason, "no change was observed") {
		t.Fatalf("aborted transaction verdict = %+v, want no observed change", verdict)
	}
}

// A background job inside an active transaction continues the same shadow and
// its wait result carries the staged change evidence.
func TestAgentTxBackgroundJobContinuesActiveTransaction(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	_, bash, _, _ := sessionTools(t, root, txBinary)
	ctx := agent.Context{Ctx: context.Background()}

	staged := bash.Execute(ctx, map[string]any{"command": "printf 'one\\n' > one.txt"})
	if staged.IsError || staged.TransactionID == "" {
		t.Fatalf("staging command failed: %s", staged.Text)
	}
	spawn := bash.Execute(ctx, map[string]any{"command": "printf 'bg\\n' > bg.txt", "background": true})
	if spawn.IsError {
		t.Fatalf("background spawn failed: %s", spawn.Text)
	}
	details, _ := spawn.Details.(map[string]any)
	jobID, _ := details["job"].(string)
	if jobID == "" {
		t.Fatalf("background spawn returned no job id: %#v", spawn.Details)
	}
	wait := tools.NewWaitTool(bash.Jobs())
	waited := wait.Execute(ctx, map[string]any{"jobId": jobID, "timeout": 5000})
	if waited.IsError {
		t.Fatalf("background job failed: %s", waited.Text)
	}
	if waited.TransactionOutcome != agent.TransactionActive || waited.TransactionID != staged.TransactionID {
		t.Fatalf("wait transaction = %q %q, want active %q: %s",
			waited.TransactionOutcome, waited.TransactionID, staged.TransactionID, waited.Text)
	}
	found := false
	for _, change := range waited.StagedChanges {
		if change.Path == "bg.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("wait result omitted staged bg.txt: %+v", waited.StagedChanges)
	}
	if _, err := os.Stat(filepath.Join(root, "bg.txt")); err == nil {
		t.Fatal("background job leaked staged bytes to the host")
	}
	seen := bash.Execute(ctx, map[string]any{"command": "cat bg.txt"})
	if seen.IsError || !strings.Contains(seen.Text, "bg") {
		t.Fatalf("foreground command did not see background staged bytes: %s", seen.Text)
	}
	commit := bash.Execute(ctx, map[string]any{"command": "tx commit " + staged.TransactionID})
	if commit.IsError || commit.TransactionOutcome != agent.TransactionApplied {
		t.Fatalf("commit after background job failed: %s", commit.Text)
	}
	for _, name := range []string{"one.txt", "bg.txt"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("commit did not apply %s: %v", name, err)
		}
	}
}

// Host drift while a transaction is open must invalidate the shadow receipt.
// The conflict keeps the transaction active, a later successful command clears
// the pending failure, and the stale receipt must still block completion with
// an explicit STALE reason instead of reaching COMPLETED/PROVEN.
func TestAgentTxHostDriftMarksReceiptStaleAndBlocksCompletion(t *testing.T) {
	clearAgentTxEnv(t)
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/e2e\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "value.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "value_test.go"), []byte(
		"package e2e\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {}\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	_, bash, check, _ := sessionTools(t, root, txBinary)
	ctx := agent.Context{Ctx: context.Background()}

	staged := bash.Execute(ctx, map[string]any{"command": "printf 'shadow\\n' > value.txt"})
	if staged.IsError || staged.TransactionOutcome != agent.TransactionActive || staged.TransactionID == "" {
		t.Fatalf("staging command failed: %+v %s", staged, staged.Text)
	}
	checked := check.Execute(ctx, map[string]any{"mode": "run"})
	if checked.IsError || !checked.Verifies || checked.Verification == nil ||
		checked.Verification.TransactionID != staged.TransactionID {
		t.Fatalf("shadow check failed: %+v %s", checked, checked.Text)
	}

	// Concurrent host drift: an external writer changes the same path while
	// the transaction shadow is open and before commit.
	if err := os.WriteFile(filepath.Join(root, "value.txt"), []byte("host\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	commit := bash.Execute(ctx, map[string]any{"command": "tx commit " + staged.TransactionID})
	if !commit.IsError || commit.TransactionOutcome != agent.TransactionConflict {
		t.Fatalf("host drift did not conflict: outcome=%q err=%v text=%s",
			commit.TransactionOutcome, commit.IsError, commit.Text)
	}
	host, err := os.ReadFile(filepath.Join(root, "value.txt"))
	if err != nil || string(host) != "host\n" {
		t.Fatalf("host bytes after conflict = %q, err %v", host, err)
	}

	// A later successful command clears the generic pending-failure gate; the
	// stale transaction receipt must remain the reason completion is withheld.
	after := bash.Execute(ctx, map[string]any{"command": "cat value.txt"})
	if after.IsError {
		t.Fatalf("post-conflict read failed: %s", after.Text)
	}

	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: staged}}},
		{Results: []agent.ToolOutcome{{ToolName: "check", Result: checked}}},
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: commit}}},
		{Results: []agent.ToolOutcome{{ToolName: "bash", Result: after}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict := agent.EvaluateCompletion(turns, true)
	if verdict.Complete() {
		t.Fatalf("stale transaction receipt completed after host drift: %+v", verdict)
	}
	if !strings.Contains(verdict.Reason, "STALE") {
		t.Fatalf("completion reason = %q, want the stale receipt class", verdict.Reason)
	}
	mutated, verified := agent.CompletionEvidence(turns, true)
	if !mutated || verified {
		t.Fatalf("CompletionEvidence = mutated:%v verified:%v, want mutated but unverified after conflict", mutated, verified)
	}
}
