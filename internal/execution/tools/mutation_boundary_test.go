package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

func writeFakeTxScript(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "tx")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A direct file write under an enabled non-auto-apply boundary starts the
// same transaction candidate workspace instead of writing the host, and the
// session pointer is then shared with a later bash mutation.
func TestWriteLazyBeginsTransactionAndBashSharesIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake tx harness uses a POSIX shell script")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "tx-args.log")
	script := writeFakeTxScript(t, t.TempDir(),
		"if [ \"$1\" = \"--version\" ]; then exit 0; fi\n"+
			"printf '%s\\n' \"$*\" >> \""+logPath+"\"\n"+
			"case \"$1\" in\n"+
			"  begin) mkdir -p \"$PWD/.agent-tx/tx-lazy/shadow\"; printf '{\"tx_id\":\"tx-lazy\",\"status\":\"active\"}\\n' ;;\n"+
			"  status) printf '{\"tx_id\":\"tx-lazy\",\"status\":\"active\",\"changed_files\":2}\\n' ;;\n"+
			"  exec) printf '{\"schema_version\":1,\"tx_id\":\"tx-lazy\",\"seq\":2,\"backend\":\"copy\",\"command\":[\"sh\",\"-c\",\"true\"],\"cwd_rel\":\".\",\"risk_tier\":\"tier0\",\"decision\":\"allow\",\"exit_code\":0,\"timed_out\":false,\"duration_ms\":1,\"changed_files\":[{\"path\":\"README.md\",\"op\":\"modify\"}],\"stdout_path\":\"\",\"stderr_path\":\"\",\"truncated\":false}\\n' ;;\n"+
			"  *) exit 1 ;;\n"+
			"esac\n")

	session := agenttx.NewSession(root)
	cfg := &agenttx.Config{Enabled: true, Binary: script, Backend: "copy", Mode: "auto"}
	session.SetBoundaryConfig(cfg)

	write := NewWriteTool(root)
	write.Transactions = session
	result := write.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"path": "README.md", "content": "from direct edit\n",
	})
	if result.IsError {
		t.Fatalf("direct write failed: %s", result.Text)
	}
	if result.TransactionID != "tx-lazy" || result.TransactionOutcome != agent.TransactionActive {
		t.Fatalf("write transaction = %q/%q, want tx-lazy active", result.TransactionID, result.TransactionOutcome)
	}
	if len(result.StagedChanges) != 1 || result.StagedChanges[0].Path != "README.md" {
		t.Fatalf("staged changes = %+v, want README.md", result.StagedChanges)
	}
	hostData, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(hostData) != "host\n" {
		t.Fatalf("host README changed under shadow boundary: %q", hostData)
	}
	shadowData, err := os.ReadFile(filepath.Join(root, ".agent-tx", "tx-lazy", "shadow", "README.md"))
	if err != nil {
		t.Fatalf("shadow README missing: %v", err)
	}
	if string(shadowData) != "from direct edit\n" {
		t.Fatalf("shadow README = %q", shadowData)
	}

	bash := NewBashTool(root)
	bash.Transactions = session
	bash.SetAgentTxConfig(cfg)
	run := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'from bash\\n' >> README.md",
	})
	if run.IsError {
		t.Fatalf("bash mutation in shared tx failed: %s", run.Text)
	}
	if run.TransactionID != "tx-lazy" || run.TransactionOutcome != agent.TransactionActive {
		t.Fatalf("bash transaction = %q/%q, want shared tx-lazy active", run.TransactionID, run.TransactionOutcome)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logged), "run --json") {
		t.Fatalf("bash started a second transaction instead of sharing the active shadow:\n%s", logged)
	}
	if !strings.Contains(string(logged), "exec tx-lazy") {
		t.Fatalf("bash did not execute in active transaction tx-lazy:\n%s", logged)
	}
	hostData, _ = os.ReadFile(filepath.Join(root, "README.md"))
	if string(hostData) != "host\n" {
		t.Fatalf("bash changed host under shadow boundary: %q", hostData)
	}
}

// A pending transaction not owned by the session active pointer refuses every
// host mutation path with explicit commit/abort guidance. The control verbs
// themselves remain exempt so the user or model can resolve the shadow.
func TestForeignPendingTransactionRefusesMutatingTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake tx harness uses a POSIX shell script")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	session := agenttx.NewSession(root)
	session.SetPendingProbe(func(context.Context) ([]agenttx.PendingTransaction, error) {
		return []agenttx.PendingTransaction{{
			TxID: "tx-foreign", ChangedFiles: 2, TypeChanges: 1,
			ShadowRoot: filepath.Join(root, ".agent-tx", "tx-foreign", "shadow"),
		}}, nil
	})

	write := NewWriteTool(root)
	write.Transactions = session
	if result := write.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"path": "README.md", "content": "changed\n",
	}); !result.IsError || !result.Refused {
		t.Fatalf("write was not refused for foreign pending tx: %+v", result)
	} else {
		storePath := filepath.Join(root, ".agent-tx")
		for _, want := range []string{
			"tx-foreign",
			"state=pending",
			"staged_files=2",
			storePath,
			"tx list --json",
			"tx commit tx-foreign",
			"tx abort tx-foreign",
			"explicit approval",
		} {
			if !strings.Contains(result.Text, want) {
				t.Fatalf("write refusal missing %q: %s", want, result.Text)
			}
		}
	}

	edit := NewEditTool(root)
	edit.Transactions = session
	if result := edit.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"path": "README.md", "old_string": "host", "new_string": "changed",
	}); !result.IsError || !result.Refused {
		t.Fatalf("edit was not refused for foreign pending tx: %+v", result)
	}

	del := NewDeleteTool(root)
	del.Transactions = session
	if result := del.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"path": "README.md",
	}); !result.IsError || !result.Refused {
		t.Fatalf("delete was not refused for foreign pending tx: %+v", result)
	}

	bash := NewBashTool(root)
	bash.Transactions = session
	if result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'changed\\n' > README.md",
	}); !result.IsError || !result.Refused {
		t.Fatalf("native bash mutation was not refused for foreign pending tx: %+v", result)
	}

	data, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "host\n" {
		t.Fatalf("host file mutated despite foreign pending transaction: %q", data)
	}
	if result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "cat README.md",
	}); result.IsError {
		t.Fatalf("read-only bash inspection was refused for foreign pending tx: %+v", result)
	}

	// The control verb is exempt from the foreign-mutation refusal and resolves
	// the pending transaction through the real control path.
	txDir := t.TempDir()
	script := writeFakeTxScript(t, txDir,
		"if [ \"$1\" = \"--version\" ]; then exit 0; fi\n"+
			"if [ \"$1\" = \"abort\" ]; then printf '{\"status\":\"aborted\"}\\n'; exit 0; fi\n"+
			"if [ \"$1\" = \"status\" ]; then printf '{\"tx_id\":\"tx-foreign\",\"status\":\"aborted\",\"changed_files\":0}\\n'; exit 0; fi\n"+
			"exit 1\n")
	t.Setenv("PATH", txDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := &agenttx.Config{Enabled: true, Binary: script, Backend: "copy", Mode: "auto"}
	bash.SetAgentTxConfig(cfg)
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "tx abort tx-foreign",
	})
	if result.IsError || result.Refused {
		t.Fatalf("tx abort control verb was refused for foreign pending tx: %+v", result)
	}
	if result.TransactionOutcome != agent.TransactionDiscarded {
		t.Fatalf("tx abort outcome = %q, want discarded: %s", result.TransactionOutcome, result.Text)
	}
}
