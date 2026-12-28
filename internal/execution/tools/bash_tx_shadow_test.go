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

// A script-driven shell mutation that only stages changes must report a
// concise [tx-shadow] diffstat, separating small marker edits from a bulk
// changelog.json insertion instead of hiding every staged path behind Mutates
// false.
func TestBashReportsShadowDiffStatForScriptMutation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake tx harness uses a POSIX shell script")
	}
	root := t.TempDir()
	writeHost := func(base, version, changelog, notes, code string) {
		t.Helper()
		files := map[string]string{
			"VERSION":                        version,
			"CHANGELOG.md":                   changelog,
			"internal/update/changelog.json": notes,
			"cmd/ohgo/main.go":               code,
		}
		for rel, body := range files {
			path := filepath.Join(base, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeHost(root, "0.1.11\n", "old marker line\n", "a\nb\n", "package main\n")
	shadow := filepath.Join(root, ".agent-tx", "tx-fake", "shadow")
	shadowCode := "package main\n" + strings.Repeat("var marker = true\n", 10)
	writeHost(shadow, "0.1.12\n", "new marker line\n", "a\n"+strings.Repeat("x\n", 30)+"b\n", shadowCode)

	receipt := `{"schema_version":1,"tx_id":"tx-fake","seq":1,"backend":"copy","command":["sh","-c","./scripts/update-version.sh 0.1.12 --release"],"cwd_rel":".","risk_tier":"tier0","decision":"allow","exit_code":0,"timed_out":false,"duration_ms":1,"changed_files":[{"path":"VERSION","op":"modify"},{"path":"CHANGELOG.md","op":"modify"},{"path":"internal/update/changelog.json","op":"modify"},{"path":"cmd/ohgo/main.go","op":"modify"}],"stdout_path":"receipts/001.stdout.log","stderr_path":"","truncated":false}`
	txDir := t.TempDir()
	script := filepath.Join(txDir, "tx")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then exit 0; fi\n" +
		"mkdir -p \"$PWD/.agent-tx/tx-fake/receipts\"\n" +
		"printf 'staged\\n' > \"$PWD/.agent-tx/tx-fake/receipts/001.stdout.log\"\n" +
		"cat <<'JSON'\n" + receipt + "\nJSON\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	bash := NewBashTool(root)
	bash.SetAgentTxConfig(&agenttx.Config{
		Enabled: true, Binary: script, Backend: "copy", Mode: "auto",
	})
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "./scripts/update-version.sh 0.1.12 --release",
	})
	if result.IsError {
		t.Fatalf("scripted staged mutation failed: %s", result.Text)
	}
	if result.Mutates {
		t.Fatal("active shadow mutation was reported as a host mutation")
	}
	if result.TransactionOutcome != agent.TransactionActive || result.TransactionID != "tx-fake" {
		t.Fatalf("transaction = %q %q, want active tx-fake", result.TransactionOutcome, result.TransactionID)
	}
	if len(result.StagedChanges) != 4 {
		t.Fatalf("staged changes = %+v, want four files", result.StagedChanges)
	}
	for _, want := range []string{
		"[tx-shadow] 4 file(s) staged: +42/-2",
		"[tx-shadow] markers: CHANGELOG.md +1/-1, VERSION +1/-1",
		"[tx-shadow] bulk: cmd/ohgo/main.go +10/-0, internal/update/changelog.json +30/-0",
		"[tx-shadow] diff CHANGELOG.md:",
		"[tx-shadow]   @@ -1 +1 @@",
		"[tx-shadow]   -old marker line",
		"[tx-shadow]   +new marker line",
		"[tx-shadow] diff VERSION:",
		"[tx-shadow]   -0.1.11",
		"[tx-shadow]   +0.1.12",
		"[tx-shadow] diff cmd/ohgo/main.go:",
		"[tx-shadow]   +var marker = true",
	} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("result text missing %q:\n%s", want, result.Text)
		}
	}
	if strings.Contains(result.Text, "[tx-shadow] diff internal/update/changelog.json:") {
		t.Fatalf("bulk changelog insertion emitted a diff hunk:\n%s", result.Text)
	}
	if strings.Contains(result.Text, "[tx-shadow]   +"+strings.Repeat("x", 4)) {
		t.Fatalf("bulk insertion leaked into hunk rows:\n%s", result.Text)
	}
}
