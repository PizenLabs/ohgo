package tools

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A successful check is evidence only for the packages it named. Misreporting
// the scope would let "go test ./ast" stand in for a broken "tools" change.
func TestTaskSpecificScriptCheckIsRecognizedWithoutClaimingCodeCoverage(t *testing.T) {
	for _, command := range []string{
		"scripts/release.sh check v1.0.8",
		"./scripts/release.sh check v1.0.8",
		"bash scripts/release.sh check v1.0.8",
	} {
		evidence := VerificationFor(command)
		if evidence == nil || !evidence.TaskSpecific || evidence.EffectiveCheck() != "any" {
			t.Fatalf("VerificationFor(%q) = %+v, want a task-specific receipt", command, evidence)
		}
	}
	for _, command := range []string{
		"scripts/release.sh bump 1.0.8",
		"bash scripts/release.sh bump 1.0.8",
		"bash scripts/release.sh check v1.0.8 | tail -n 2",
		"/tmp/release.sh check",
		"bash scripts/release.sh check v1.0.8; bash scripts/release.sh bump 1.0.8",
		"bash scripts/release.sh check v1.0.8; bash scripts/release.sh notes 1.0.8 | tail -n 2",
	} {
		if evidence := VerificationFor(command); evidence != nil {
			t.Fatalf("VerificationFor(%q) = %+v, want no verification for a non-check or masked script", command, evidence)
		}
	}
	for _, command := range []string{
		"bash scripts/release.sh check v1.0.8; bash scripts/release.sh notes 1.0.8",
		"sed -n '13,31p' Cargo.toml; sed -n '1,18p' CHANGELOG.md; bash scripts/release.sh check; bash scripts/release.sh notes 1.0.8",
	} {
		evidence := VerificationFor(command)
		if evidence == nil || !evidence.TaskSpecific {
			t.Fatalf("VerificationFor(%q) = %+v, want the release check receipt followed by notes", command, evidence)
		}
	}
}

func TestVerificationEvidenceRecordsCommandScope(t *testing.T) {
	cases := []struct {
		command   string
		required  string
		wantCover bool
	}{
		{"go test ./tools", "tools", true},
		{"go test ./tools/...", "tools/sub", true},
		{"go test ./tools", "tools/sub", false},
		{"go test ./...", "anything", true},
		{"go test .", ".", true},
		{"go test .", "tools", false},
		{"go vet ./ast", "tools", false},
		{"go build ./tools", "tools", true},
	}
	for _, tc := range cases {
		evidence := VerificationFor(tc.command)
		if evidence == nil {
			t.Errorf("VerificationFor(%q) = nil, want evidence", tc.command)
			continue
		}
		if got := evidence.Covers(tc.required); got != tc.wantCover {
			t.Errorf("VerificationFor(%q).Covers(%q) = %v, want %v (scopes %+v)",
				tc.command, tc.required, got, tc.wantCover, evidence.Scopes)
		}
	}
	if VerificationFor("go test ./tools || true") != nil {
		t.Fatal("a check masked by || true was accepted as verification")
	}
}

// A pipeline or a later command replaces the check's exit status, so a
// successful overall run does not prove the check passed. This is the exact
// shape a model falls into when it pipes output into `tail` and then runs a
// cleanup command: the run may be healthy, but the runtime has no verification
// evidence and must report review rather than completion.
func TestVerificationRejectsACommandWhoseExitStatusIsMasked(t *testing.T) {
	masked := []string{
		"go test ./... 2>&1 | tail -n 5",
		"go vet ./... && go test ./... 2>&1 | tail -n 5",
		"go vet ./... && go test ./... | tail\npsql -c 'DELETE FROM orders' | head",
	}
	for _, command := range masked {
		if VerificationFor(command) != nil {
			t.Errorf("VerificationFor(%q) accepted a masked check", command)
		}
	}
	if VerificationFor("go test ./...") == nil {
		t.Fatal("an unmasked check was not accepted")
	}
}

// A shell command may change directory before checking. Package arguments are
// relative to the directory the check actually ran in; a check outside the
// workspace is not evidence for it, and an inside directory must be rebased.
func TestVerificationEvidenceRebasesDirectoryChanges(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name     string
		command  string
		required string
		wantOK   bool
	}{
		{"inside-recursive", "cd tools && go test ./...", "tools", true},
		{"inside-recursive-child", "cd tools && go test ./...", "tools/sub", true},
		{"inside-exact", "cd tools && go test .", "tools", true},
		{"inside-parent", "cd tools && go test ../ast", "ast", true},
		{"outside-absolute", "cd /tmp && go test ./tools", "tools", false},
		{"outside-parent", "cd .. && go test ./tools", "tools", false},
		{"outside-then-relative", "cd /tmp && cd tools && go test ./...", "tools", false},
		{"unknown-expansion", "cd $HOME && go test ./tools", "tools", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evidence := VerificationForIn(root, tc.command)
			if evidence == nil {
				if tc.wantOK {
					t.Fatalf("VerificationForIn(%q) = nil", tc.command)
				}
				return
			}
			if got := evidence.Covers(tc.required); got != tc.wantOK {
				t.Fatalf("Covers(%q) = %v, want %v (scopes %+v)",
					tc.required, got, tc.wantOK, evidence.Scopes)
			}
		})
	}

	// Without a root the command is still a check, but there is no way to
	// rebase its directory. It must not claim coverage of the workspace; that
	// would be the false-completion shape.
	for _, command := range []string{
		"cd /tmp && go test ./tools",
		"cd tools && go test ./...",
	} {
		evidence := VerificationFor(command)
		if evidence == nil {
			t.Fatalf("VerificationFor(%q) = nil, want a recognised check", command)
		}
		if evidence.Covers("tools") {
			t.Fatalf("VerificationFor(%q) claimed workspace coverage without a root", command)
		}
	}
}

// The kind of check is evidence too: a passing build is not a passing test.
func TestVerificationEvidenceRecordsCheckKind(t *testing.T) {
	cases := map[string]string{
		"go test ./tools":   "test",
		"go build ./tools":  "build",
		"go vet ./tools":    "vet",
		"pytest -q":         "test",
		"tsc --noEmit":      "build",
		"staticcheck ./...": "vet",
	}
	for command, want := range cases {
		evidence := VerificationFor(command)
		if evidence == nil {
			t.Errorf("VerificationFor(%q) = nil, want evidence", command)
			continue
		}
		if got := string(evidence.EffectiveCheck()); got != want {
			t.Errorf("VerificationFor(%q).Check = %q, want %q", command, got, want)
		}
	}
	if got := VerificationFor("go test ./...").EffectiveClass(); got != agent.VerificationTest {
		t.Errorf("go test class = %s, want TEST", got)
	}
	if got := VerificationFor("go build ./...").EffectiveClass(); got != agent.VerificationStatic {
		t.Errorf("go build class = %s, want STATIC", got)
	}
}

// A BUILD command may combine the write and the check. The failed check and
// its recovered rerun are the same target even when the write prefix differs;
// otherwise a green repair is rejected as a different object.
func TestCompoundVerificationTargetsTheCheckSegment(t *testing.T) {
	root := t.TempDir()
	failed := VerificationForIn(root,
		"mkdir -p src && printf 'package main\\n' > src/e2e.go && go test ./src/...")
	recovered := VerificationForIn(root,
		"printf 'package fzf\\n' > src/e2e.go && go test ./src/...")
	if failed == nil || recovered == nil {
		t.Fatalf("compound check evidence missing: failed=%+v recovered=%+v", failed, recovered)
	}
	if failed.Target.Key() != recovered.Target.Key() {
		t.Fatalf("failure target = %q, recovery target = %q; want the same check",
			failed.Target.Label(), recovered.Target.Label())
	}
	if got := failed.Target.Primary; got != "go test ./src/..." {
		t.Fatalf("compound target primary = %q, want go test ./src/...", got)
	}
	if other := VerificationForIn(root, "go test ./..."); other == nil ||
		other.Target.Key() == failed.Target.Key() {
		t.Fatalf("a different check scope shared the failure target: %+v", other)
	}
	if inside := VerificationForIn(root, "cd sub && go test ./..."); inside == nil ||
		inside.Target.Key() == recovered.Target.Key() {
		t.Fatalf("a check in another directory shared the recovery target: %+v", inside)
	}
}

// A recognised non-Go check is still evidence, but it carries no Go package
// scope. The evaluator must not treat that as coverage of a Go target.
func TestVerificationEvidenceDoesNotInventScope(t *testing.T) {
	evidence := VerificationFor("pytest -q")
	if evidence == nil {
		t.Fatal("pytest was not recognised")
	}
	if len(evidence.Scopes) != 0 {
		t.Fatalf("scopes = %+v, want none", evidence.Scopes)
	}
	if evidence.Covers("tools") {
		t.Fatal("an unscoped check claimed to cover tools")
	}
}
