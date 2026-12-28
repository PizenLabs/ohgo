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
		"[tx-shadow] bulk: internal/update/changelog.json +30/-0",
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

	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("result details = %#v, want a map", result.Details)
	}
	txInfo, _ := details["agent_tx"].(map[string]any)
	preview, ok := txInfo["preview"].(*agent.TxPreview)
	if !ok || preview == nil {
		t.Fatalf("agent_tx preview = %#v, want structured preview", txInfo["preview"])
	}
	if preview.TxID != "tx-fake" || len(preview.Files) != 4 {
		t.Fatalf("preview = %+v, want tx-fake with four files", preview)
	}
	byPath := map[string]agent.TxPreviewFile{}
	for _, file := range preview.Files {
		byPath[file.Path] = file
	}
	if file := byPath["cmd/ohgo/main.go"]; file.Bulk || file.Diff == "" || file.Added != 10 {
		t.Fatalf("main.go preview = %+v, want auto-expanded non-bulk diff", file)
	}
	if file := byPath["internal/update/changelog.json"]; !file.Bulk {
		t.Fatalf("changelog.json preview = %+v, want generated bulk classification", file)
	}
	if file := byPath["CHANGELOG.md"]; file.Bulk || !strings.Contains(file.Diff, "+new marker line") {
		t.Fatalf("CHANGELOG.md preview = %+v, want reviewable diff", file)
	}
}

// A staged lockfile is a bulk entry even when its token changes are small, so
// the preview can keep it compact without truncating earlier source diffs.
func TestBashShadowPreviewMarksLockfileBulk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake tx harness uses a POSIX shell script")
	}
	root := t.TempDir()
	write := func(base, cargoLock, manifest string) {
		t.Helper()
		files := map[string]string{"Cargo.lock": cargoLock, "Cargo.toml": manifest}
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
	oldLock := "version = 3\n" + strings.Repeat("[[package]]\nname = \"a\"\n", 7)
	newLock := strings.Replace(oldLock, "version = 3", "version = 4", 1) + "[[package]]\nname = \"b\"\n"
	write(root, oldLock, "[package]\nversion = \"0.1.0\"\n")
	write(filepath.Join(root, ".agent-tx", "tx-lock", "shadow"), newLock, "[package]\nversion = \"0.1.1\"\n")

	receipt := `{"schema_version":1,"tx_id":"tx-lock","seq":1,"backend":"copy","command":["sh","-c","make bump"],"cwd_rel":".","risk_tier":"tier0","decision":"allow","exit_code":0,"timed_out":false,"duration_ms":1,"changed_files":[{"path":"Cargo.lock","op":"modify"},{"path":"Cargo.toml","op":"modify"}],"stdout_path":"receipts/001.stdout.log","stderr_path":"","truncated":false}`
	txDir := t.TempDir()
	script := filepath.Join(txDir, "tx")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then exit 0; fi\n" +
		"mkdir -p \"$PWD/.agent-tx/tx-lock/receipts\"\n" +
		"printf 'staged\\n' > \"$PWD/.agent-tx/tx-lock/receipts/001.stdout.log\"\n" +
		"cat <<'JSON'\n" + receipt + "\nJSON\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	bash := NewBashTool(root)
	bash.SetAgentTxConfig(&agenttx.Config{Enabled: true, Binary: script, Backend: "copy", Mode: "auto"})
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"command": "make bump"})
	if result.IsError {
		t.Fatalf("lockfile staged mutation failed: %s", result.Text)
	}
	details, _ := result.Details.(map[string]any)
	txInfo, _ := details["agent_tx"].(map[string]any)
	preview, _ := txInfo["preview"].(*agent.TxPreview)
	if preview == nil || len(preview.Files) != 2 {
		t.Fatalf("preview = %#v, want two staged files", preview)
	}
	if preview.Files[0].Path != "Cargo.lock" || !preview.Files[0].Bulk {
		t.Fatalf("Cargo.lock = %+v, want bulk", preview.Files[0])
	}
	if preview.Files[1].Path != "Cargo.toml" || preview.Files[1].Bulk || !strings.Contains(preview.Files[1].Diff, "0.1.1") {
		t.Fatalf("Cargo.toml = %+v, want reviewable diff", preview.Files[1])
	}
}

// A host symlink materialized as a regular file in the shadow is a staged
// typechange: the staged evidence and preview both mark it so completion can
// drive a concrete review reason.
func TestBashMarksShadowSymlinkTypeChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake tx harness uses a POSIX shell script")
	}
	root := t.TempDir()
	for _, base := range []string{root, filepath.Join(root, ".agent-tx", "tx-type", "shadow")} {
		if err := os.MkdirAll(filepath.Join(base, "assets"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, "assets", "real.txt"), []byte("real"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("real.txt", filepath.Join(root, "assets", "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".agent-tx", "tx-type", "shadow", "assets", "link.txt"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	receipt := `{"schema_version":1,"tx_id":"tx-type","seq":1,"backend":"copy","command":["sh","-c","touch assets/link.txt"],"cwd_rel":".","risk_tier":"tier0","decision":"allow","exit_code":0,"timed_out":false,"duration_ms":1,"changed_files":[{"path":"assets/link.txt","op":"modify"}],"stdout_path":"receipts/001.stdout.log","stderr_path":"","truncated":false}`
	script := filepath.Join(t.TempDir(), "tx")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then exit 0; fi\n" +
		"mkdir -p \"$PWD/.agent-tx/tx-type/receipts\"\n" +
		"printf 'staged\\n' > \"$PWD/.agent-tx/tx-type/receipts/001.stdout.log\"\n" +
		"cat <<'JSON'\n" + receipt + "\nJSON\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	bash := NewBashTool(root)
	bash.SetAgentTxConfig(&agenttx.Config{Enabled: true, Binary: script, Backend: "copy", Mode: "auto"})
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"command": "touch assets/link.txt"})
	if result.IsError {
		t.Fatalf("staged typechange command failed: %s", result.Text)
	}
	if len(result.StagedChanges) != 1 || !result.StagedChanges[0].TypeChange {
		t.Fatalf("staged changes = %+v, want one typechange", result.StagedChanges)
	}
	if !strings.Contains(result.Text, "typechange") {
		t.Fatalf("result text = %q, want the typechange named in shadow summary", result.Text)
	}
	details, _ := result.Details.(map[string]any)
	txInfo, _ := details["agent_tx"].(map[string]any)
	preview, _ := txInfo["preview"].(*agent.TxPreview)
	if preview == nil || len(preview.Files) != 1 || !preview.Files[0].TypeChange {
		t.Fatalf("preview = %#v, want one typechange preview file", preview)
	}
}
