package tools

import (
	"context"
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
