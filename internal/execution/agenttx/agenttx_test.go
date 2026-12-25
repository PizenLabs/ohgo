package agenttx

import "testing"

func TestRebaseWorkspaceCommand(t *testing.T) {
	root := "/workspace/project"
	shadow := "/workspace/project/.agent-tx/tx-1/shadow"
	got, prelude, changed := RebaseWorkspaceCommand(
		"cd /workspace/project && cat /workspace/project/VERSION && echo /workspace/project2",
		root, root, shadow)
	if !changed || prelude != "" {
		t.Fatalf("changed=%v prelude=%q, want changed with no prelude", changed, prelude)
	}
	want := "cd " + shadow + " && cat " + shadow + "/VERSION && echo /workspace/project2"
	if got != want {
		t.Fatalf("rebased = %q, want %q", got, want)
	}

	fresh, prelude, changed := RebaseWorkspaceCommand("cd /workspace/project && cat VERSION", root, root, "")
	if !changed || prelude == "" {
		t.Fatalf("fresh changed=%v prelude=%q, want env prelude", changed, prelude)
	}
	if wantFresh := `cd "${OHGO_TX_ROOT}" && cat VERSION`; fresh != wantFresh {
		t.Fatalf("fresh = %q, want %q", fresh, wantFresh)
	}
	if untouched, _, changed := RebaseWorkspaceCommand("cat VERSION", root, root, shadow); changed || untouched != "cat VERSION" {
		t.Fatalf("command without absolute root changed: %q changed=%v", untouched, changed)
	}
	single, prelude, changed := RebaseWorkspaceCommand("cat '/workspace/project/VERSION'", root, root, "")
	if !changed || prelude == "" || single != `cat ''"${OHGO_TX_ROOT}"'/VERSION'` {
		t.Fatalf("single-quoted fresh = %q prelude=%q changed=%v", single, prelude, changed)
	}
}

func TestSessionLifecycle(t *testing.T) {
	s := NewSession("/workspace/project")
	if _, ok := s.Active(); ok {
		t.Fatal("new session has an active transaction")
	}
	s.SetActive("tx-1", "", []FileChange{{Path: "a.go", Op: "modify"}})
	active, ok := s.Active()
	if !ok || active.TxID != "tx-1" || active.ShadowRoot != "/workspace/project/.agent-tx/tx-1/shadow" {
		t.Fatalf("active = %+v ok=%v", active, ok)
	}
	s.ObservePath("tx-1", "b.go", "add")
	s.ObserveChanges("other", []FileChange{{Path: "c.go", Op: "add"}})
	active, _ = s.Active()
	paths := active.Paths()
	if len(paths) != 2 || paths[0] != "a.go" || paths[1] != "b.go" {
		t.Fatalf("paths = %v, want a.go b.go", paths)
	}
	s.Clear()
	if _, ok := s.Active(); ok {
		t.Fatal("cleared session still reports active")
	}
}

func TestParseControlCommand(t *testing.T) {
	control, ok := ParseControlCommand("cd /workspace/project && tx commit tx-9 2>&1")
	if !ok || control.Subcommand != "commit" || control.TxID != "tx-9" {
		t.Fatalf("control = %+v ok=%v", control, ok)
	}
	if _, ok := ParseControlCommand("go test ./..."); ok {
		t.Fatal("ordinary command parsed as transaction control")
	}
	if _, ok := ParseControlCommand("echo tx commit tx-9"); ok {
		t.Fatal("non-leading control mention parsed as control")
	}
}
