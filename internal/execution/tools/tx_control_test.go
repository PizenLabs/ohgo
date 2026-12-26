package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

func TestParseTxControlCommand(t *testing.T) {
	cases := []struct {
		command string
		wantOK  bool
		sub     string
		txID    string
		dryRun  bool
		force   bool
		help    bool
	}{
		{"tx commit tx-1", true, "commit", "tx-1", false, false, false},
		{"cd /workspace && tx commit tx-2 2>&1", true, "commit", "tx-2", false, false, false},
		{"agent-tx abort tx-3", true, "abort", "tx-3", false, false, false},
		{"tx commit --dry-run tx-4", true, "commit", "tx-4", true, false, false},
		{"tx commit tx-7 --force", true, "commit", "tx-7", false, true, false},
		{"agent-tx commit --help 2>&1", true, "commit", "", false, false, true},
		{"agent-tx status tx-5 --json", true, "status", "", false, false, false},
		{"echo hi && tx commit tx-6", false, "", "", false, false, false},
		{"go test ./...", false, "", "", false, false, false},
	}
	for _, tc := range cases {
		got, ok := parseTxControlCommand(tc.command)
		if ok != tc.wantOK {
			t.Errorf("parseTxControlCommand(%q) ok=%v, want %v", tc.command, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if got.Subcommand != tc.sub || got.TxID != tc.txID || got.DryRun != tc.dryRun ||
			got.Force != tc.force || got.Help != tc.help {
			t.Errorf("parseTxControlCommand(%q) = %+v, want sub=%q tx=%q dry=%v force=%v help=%v",
				tc.command, got, tc.sub, tc.txID, tc.dryRun, tc.force, tc.help)
		}
	}
}

// Forced commit is a human conflict override; the model-facing shell must
// refuse it so host drift cannot be overwritten without the operator.
func TestBashRefusesForcedTransactionCommit(t *testing.T) {
	bash := NewBashTool(t.TempDir())
	bash.SetAgentTxConfig(&agenttx.Config{Enabled: true, Binary: "tx", Backend: "copy", Mode: "auto"})
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "tx commit tx-1 --force",
	})
	if !result.IsError || !result.Refused {
		t.Fatalf("forced commit was not refused: %+v", result)
	}
	if !strings.Contains(result.Text, "--force") || !strings.Contains(result.Text, "host changes") {
		t.Fatalf("refusal text = %q, want force/host-overwrite boundary", result.Text)
	}
}

// Auto-mode fallback on runners without tx must not pass --force to a native
// shell or to another executable that happens to be named tx on PATH.
func TestBashRefusesForcedTransactionCommitWithoutTxBinary(t *testing.T) {
	cases := []struct {
		name string
		cfg  func(string) *agenttx.Config
	}{
		{"auto missing binary", func(binary string) *agenttx.Config {
			return &agenttx.Config{Enabled: true, Binary: binary, Mode: "auto"}
		}},
		{"strict missing binary", func(binary string) *agenttx.Config {
			return &agenttx.Config{Enabled: true, Binary: binary, Mode: "strict"}
		}},
		{"disabled", func(string) *agenttx.Config { return nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bash := NewBashTool(t.TempDir())
			bash.SetAgentTxConfig(tc.cfg(filepath.Join(t.TempDir(), "tx")))
			result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
				"command": "tx commit tx-1 --force",
			})
			if !result.IsError || !result.Refused || result.Executes {
				t.Fatalf("forced commit reached a shell: %+v", result)
			}
			if !strings.Contains(result.Text, "--force") || !strings.Contains(result.Text, "host changes") {
				t.Fatalf("refusal text = %q, want force/host-overwrite boundary", result.Text)
			}
		})
	}
}
