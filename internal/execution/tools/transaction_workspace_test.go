package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

func TestStructuralToolsObserveActiveTransactionShadow(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"main.go": "package main\n\nfunc HostOnly() {}\n",
	})
	shadow := t.TempDir()
	writeTree(t, shadow, map[string]string{
		"main.go":     "package main\n\nfunc ShadowOnly() {}\n",
		"extra.go":    "package main\n\nfunc ShadowExtra() {}\n",
		"pkg/file.go": "package pkg\n\nfunc ScopedShadow() {}\n",
	})
	session := agenttx.NewSession(root)
	session.SetActive("tx-struct", shadow, nil)
	source := NewStructuralSource(root)
	source.SetTransactions(session)

	symbols := NewSymbolsToolWithSource(source)
	ctx := agent.Context{Ctx: context.Background()}
	found := symbols.Execute(ctx, map[string]any{"symbol": "ShadowOnly"})
	if found.IsError || !strings.Contains(found.Text, "main.go") {
		t.Fatalf("symbols did not read the transaction shadow: %s", found.Text)
	}
	if host := symbols.Execute(ctx, map[string]any{"symbol": "HostOnly"}); strings.Contains(host.Text, "HostOnly()") {
		t.Fatalf("symbols returned a host-only declaration while the transaction was active: %s", host.Text)
	}
	scoped := symbols.Execute(ctx, map[string]any{"path": "pkg/file.go"})
	if scoped.IsError || !strings.Contains(scoped.Text, "pkg/file.go") {
		t.Fatalf("symbols path scope resolved against the host root: %s", scoped.Text)
	}

	structure := NewStructureTool(source)
	files := structure.Execute(ctx, map[string]any{"view": "files"})
	if files.IsError || !strings.Contains(files.Text, "extra.go") {
		t.Fatalf("structure did not inventory the transaction shadow: %s", files.Text)
	}

	retrieve := NewRetrieveTool(source, t.TempDir())
	ranked := retrieve.Execute(ctx, map[string]any{"query": "shadowextra"})
	if ranked.IsError || !strings.Contains(ranked.Text, "extra.go") {
		t.Fatalf("retrieval did not reconcile against the transaction shadow: %s", ranked.Text)
	}

	session.Clear()
	host := symbols.Execute(ctx, map[string]any{"symbol": "HostOnly"})
	if host.IsError || !strings.Contains(host.Text, "HostOnly") {
		t.Fatalf("symbols did not return to the host root after the transaction closed: %s", host.Text)
	}
	if leaked := symbols.Execute(ctx, map[string]any{"symbol": "ShadowOnly"}); strings.Contains(leaked.Text, "ShadowOnly()") {
		t.Fatalf("host symbol query leaked the retired shadow declaration: %s", leaked.Text)
	}
}

func TestCheckDiscoveryReadsActiveTransactionManifest(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"README.md": "host only\n"})
	shadow := t.TempDir()
	writeTree(t, shadow, map[string]string{
		"go.mod":     "module example.com/shadow\n\ngo 1.22\n",
		"main.go":    "package main\n\nfunc main() {}\n",
		"pkg/pkg.go": "package pkg\n\nfunc Value() int { return 1 }\n",
	})
	session := agenttx.NewSession(root)
	session.SetActive("tx-check", shadow, []agenttx.FileChange{{Path: "go.mod", Op: "add"}})
	source := NewStructuralSource(root)
	check := NewCheckTool(source)
	check.Transactions = session
	ctx := agent.Context{Ctx: context.Background()}

	plan := check.Execute(ctx, map[string]any{"mode": "discover"})
	if plan.IsError || !strings.Contains(plan.Text, "go test ./...") {
		t.Fatalf("check discovery did not see the staged Go manifest: %s", plan.Text)
	}
	scoped := check.Execute(ctx, map[string]any{"mode": "discover", "path": "pkg"})
	if scoped.IsError || !strings.Contains(scoped.Text, "go test ./pkg/...") {
		t.Fatalf("check discovery did not resolve a staged scope: %s", scoped.Text)
	}

	session.Clear()
	hostPlan := check.Execute(ctx, map[string]any{"mode": "discover"})
	if strings.Contains(hostPlan.Text, "go test") {
		t.Fatalf("host discovery retained the retired shadow manifest: %s", hostPlan.Text)
	}
}

// A model may name an absolute host-workspace path while a transaction shadow
// is active. File tools must rebase that path into the shadow instead of
// rejecting it as an escape, and the same rebasing must hold for the security
// gate's mutation preview.
func TestFileToolsRebaseAbsoluteHostPathsIntoTransactionShadow(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"index.html": "<p>host</p>\n"})
	shadow := t.TempDir()
	writeTree(t, shadow, map[string]string{"index.html": "<p>staged</p>\n"})
	session := agenttx.NewSession(root)
	session.SetActive("tx-path", shadow, nil)
	ctx := agent.Context{Ctx: context.Background()}
	hostPath := filepath.Join(root, "index.html")

	read := NewReadTool(root)
	read.Transactions = session
	got := read.Execute(ctx, map[string]any{"path": hostPath})
	if got.IsError || !strings.Contains(got.Text, "staged") || strings.Contains(got.Text, "host") {
		t.Fatalf("read absolute host path = %q, want staged shadow bytes", got.Text)
	}

	edit := NewEditTool(root)
	edit.Transactions = session
	edited := edit.Execute(ctx, map[string]any{
		"path": hostPath, "old_string": "staged", "new_string": "updated",
	})
	if edited.IsError {
		t.Fatalf("edit absolute host path failed: %s", edited.Text)
	}
	shadowData, err := os.ReadFile(filepath.Join(shadow, "index.html"))
	if err != nil || !strings.Contains(string(shadowData), "updated") {
		t.Fatalf("shadow bytes = %q, err %v; want updated staged content", shadowData, err)
	}
	hostData, err := os.ReadFile(hostPath)
	if err != nil || !strings.Contains(string(hostData), "host") {
		t.Fatalf("host bytes = %q, err %v; want the host file untouched", hostData, err)
	}

	preview, applicable, err := MutationPreviewForTool("edit", root, shadow, map[string]any{
		"path": hostPath, "old_string": "updated", "new_string": "final",
	})
	if !applicable || err != nil {
		t.Fatalf("preview applicable=%v err=%v, want a valid shadow preview", applicable, err)
	}
	if !strings.Contains(preview.Diff, "final") {
		t.Fatalf("preview diff = %q, want the shadow diff", preview.Diff)
	}
}

// Rebasing an absolute host path must not bypass containment: traversal out of
// the host root, a symlink to an outside directory, and a shadow symlink that
// points back at the host workspace all stay refused. A symlink to a file
// inside the workspace is rebased to its target inside the shadow.
func TestResolveWorkspacePathRejectsSymlinkAndTraversalEscapes(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "host")
	shadow := filepath.Join(parent, "shadow")
	outside := filepath.Join(parent, "outside")
	for _, dir := range []string{root, shadow, filepath.Join(root, "sub"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTree(t, root, map[string]string{"index.html": "<p>host</p>\n", "real.html": "<p>real</p>\n"})
	writeTree(t, shadow, map[string]string{"index.html": "<p>shadow</p>\n", "real.html": "<p>real-shadow</p>\n"})
	writeTree(t, outside, map[string]string{"secret.txt": "outside\n"})

	if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Symlink("real.html", filepath.Join(root, "alias.html")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(hostPathForTest(root), "index.html"), filepath.Join(shadow, "to-host.html")); err != nil {
		t.Fatal(err)
	}

	rejected := []string{
		filepath.Join(root, "..", "outside", "secret.txt"),
		filepath.Join(root, "escape-dir", "secret.txt"),
		filepath.Join(shadow, "to-host.html"),
	}
	for _, raw := range rejected {
		got, err := resolveWorkspacePath(root, shadow, raw)
		if err == nil {
			t.Errorf("resolveWorkspacePath(%q) = %q, want an escape rejection", raw, got)
		}
	}

	normalized := filepath.Join(root, "sub", "..", "real.html")
	got, err := resolveWorkspacePath(root, shadow, normalized)
	if err != nil {
		t.Fatalf("resolveWorkspacePath(%q) failed: %v", normalized, err)
	}
	if want := filepath.Join(shadow, "real.html"); got != want {
		t.Fatalf("resolveWorkspacePath(%q) = %q, want %q", normalized, got, want)
	}

	// Editing through an absolute host symlink updates the shadow target and
	// leaves the host file untouched.
	edit := NewEditTool(root)
	edit.Transactions = agenttx.NewSession(root)
	edit.Transactions.SetActive("tx-symlink", shadow, nil)
	result := edit.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"path": filepath.Join(root, "alias.html"), "old_string": "real-shadow", "new_string": "edited-shadow",
	})
	if result.IsError {
		t.Fatalf("edit through in-workspace symlink failed: %s", result.Text)
	}
	shadowData, err := os.ReadFile(filepath.Join(shadow, "real.html"))
	if err != nil || !strings.Contains(string(shadowData), "edited-shadow") {
		t.Fatalf("shadow real.html = %q, err %v; want the edited shadow target", shadowData, err)
	}
	hostData, err := os.ReadFile(filepath.Join(root, "real.html"))
	if err != nil || !strings.Contains(string(hostData), "real") || strings.Contains(string(hostData), "edited-shadow") {
		t.Fatalf("host real.html = %q, err %v; want the host target untouched", hostData, err)
	}
}

func hostPathForTest(root string) string {
	return root
}
