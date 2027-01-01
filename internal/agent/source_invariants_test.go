package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func sourceInvariantContract() contract.IntentContract {
	return contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "update the static site",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
		MutationScope:       contract.MutationScope{Kind: contract.MutationScopeWorkspace},
	}
}

func changedSourceTurn(paths ...string) Turn {
	details := map[string]any{}
	if len(paths) > 0 {
		details["path"] = paths[0]
	}
	return Turn{Results: []ToolOutcome{toolOutcome("edit", Result{
		Text:          "edited",
		Mutates:       true,
		AffectedPaths: paths,
		Details:       details,
	})}}
}

func writeSourceFile(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A redaction marker ("$$SECRETn$$") belongs in a model-visible tool result,
// never in source the model writes back to the workspace. Completion must
// refuse to certify a file whose diff introduced the placeholder, and must
// accept it once a later edit removes the marker.
func TestCompletionRejectsRedactionMarkerInChangedSource(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "index.html", "<script>const key = '$$SECRET1$$';</script>\n")
	mutation := changedSourceTurn("index.html")
	mutation.Results[0].Result.Details = map[string]any{
		"path": "index.html",
		"diff": "@@ -0,0 +1,1 @@\n+<script>const key = '$$SECRET1$$';</script>\n",
	}
	turns := []Turn{
		mutation,
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Updated index.html."),
	}
	input := CompletionInput{Turns: turns, Contract: sourceInvariantContract(), Root: root}
	missing := EvaluateTaskCompletion(input)
	if missing.Complete() {
		t.Fatalf("completion = %s, want review for a persisted redaction marker", missing.State)
	}
	for _, want := range []string{"placeholder marker", "$$SECRETn$$", "index.html"} {
		if !strings.Contains(missing.Reason, want) {
			t.Fatalf("reason = %q, want %q", missing.Reason, want)
		}
	}

	writeSourceFile(t, root, "index.html", "<script>const key = 'an-theme';</script>\n")
	if clean := EvaluateTaskCompletion(input); !clean.Complete() {
		t.Fatalf("the clean source did not complete: %s (%s)", clean.State, clean.Reason)
	}
}

// A pre-existing marker that the edit left untouched is not a placeholder this
// run persisted. Editing a file that documents the marker (for example a
// changelog quoting it) must still complete.
func TestCompletionAllowsUnrelatedEditBesideExistingRedactionMarker(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "CHANGELOG.md",
		"## [Unreleased]\n- quotes the `$$SECRET1$$` marker as documentation\n")
	mutation := changedSourceTurn("CHANGELOG.md")
	mutation.Results[0].Result.Details = map[string]any{
		"path": "CHANGELOG.md",
		"diff": "@@ -1,2 +1,3 @@\n ## [Unreleased]\n+## [v0.1.13] - 2027-01-01\n - quotes the `$$SECRET1$$` marker as documentation\n",
	}
	writeSourceFile(t, root, "CHANGELOG.md",
		"## [Unreleased]\n## [v0.1.13] - 2027-01-01\n- quotes the `$$SECRET1$$` marker as documentation\n")
	turns := []Turn{
		mutation,
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Updated the release changelog."),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: sourceInvariantContract(),
		Root:     root,
		Mutations: MutationProvenance{
			Captured: true, Source: "recovery.edit", Turn: 1,
			Changes: []MutationChange{{Path: "CHANGELOG.md", Status: "M"}},
		},
	})
	if !verdict.Complete() {
		t.Fatalf("an edit beside a pre-existing marker was blocked: %s (%s)", verdict.State, verdict.Reason)
	}
}

// A script-driven edit reports only the changed path, not a per-file diff. A
// modified file whose pre-existing content documents the marker must not be
// charged for persisting it.
func TestCompletionAllowsOpaqueEditOfFileWithPreexistingMarker(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "CHANGELOG.md",
		"## [Unreleased]\n- quotes the `$$SECRET1$$` marker as documentation\n")
	writeSourceFile(t, root, "CHANGELOG.md",
		"## [Unreleased]\n## [v0.1.13] - 2027-01-01\n- quotes the `$$SECRET1$$` marker as documentation\n")
	turns := []Turn{
		changedSourceTurn("CHANGELOG.md"),
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Updated the release changelog."),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: sourceInvariantContract(),
		Root:     root,
		Mutations: MutationProvenance{
			Captured: true, Source: "recovery.edit", Turn: 1,
			Changes: []MutationChange{{Path: "CHANGELOG.md", Status: "M"}},
		},
	})
	if !verdict.Complete() {
		t.Fatalf("a script edit beside a pre-existing marker was blocked: %s (%s)", verdict.State, verdict.Reason)
	}
}

// A journal-observed multi-file diff attributes each section's added lines to
// its own path, so a marker added to a later file in the same batch is caught
// even though the outcome names the first path.
func TestCompletionRejectsMarkerAddedToLaterFileInMultiFileDiff(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "a.txt", "a\na2\n")
	writeSourceFile(t, root, "b.txt", "b\nTOKEN=$$SECRET1$$\n")
	mutation := Turn{Results: []ToolOutcome{toolOutcome("bash", Result{
		Text:          "applied",
		Mutates:       true,
		AffectedPaths: []string{"a.txt", "b.txt"},
		Details: map[string]any{
			"path": "a.txt",
			"diff": "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,1 +1,2 @@\n a\n+a2\n" +
				"diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n@@ -1,1 +1,2 @@\n b\n+TOKEN=$$SECRET1$$\n",
		},
	})}}
	turns := []Turn{
		mutation,
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Updated both files."),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: sourceInvariantContract(),
		Root:     root,
	})
	if verdict.Complete() {
		t.Fatal("a marker added to a later file of a multi-file diff completed")
	}
	if !strings.Contains(verdict.Reason, "b.txt") || !strings.Contains(verdict.Reason, "placeholder marker") {
		t.Fatalf("reason = %q, want the placeholder-marker review naming b.txt", verdict.Reason)
	}
}

// A run that creates a file containing the marker is still refused even when
// no per-file diff is available to attribute the line.
func TestCompletionRejectsRedactionMarkerInNewFile(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "config.env", "TOKEN=$$SECRET1$$\n")
	turns := []Turn{
		changedSourceTurn("config.env"),
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Added config.env."),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: sourceInvariantContract(),
		Root:     root,
		Mutations: MutationProvenance{
			Captured: true, Source: "recovery.edit", Turn: 0,
			Changes: []MutationChange{{Path: "config.env", Status: "A"}},
		},
	})
	if verdict.Complete() {
		t.Fatal("a newly created file containing a persisted marker completed")
	}
	if !strings.Contains(verdict.Reason, "placeholder marker") {
		t.Fatalf("reason = %q, want the placeholder-marker review", verdict.Reason)
	}
}

// Stateful controls defined in changed web source need a live interaction
// assertion. A geometry or content check proves the page rendered, not that a
// click or toggle performed its state transition.
func TestCompletionRequiresInteractionForStatefulUISource(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "index.html", `<button id="theme-toggle">Theme</button>`)
	writeSourceFile(t, root, "script.js",
		`document.getElementById('theme-toggle').addEventListener('click', () => { document.body.classList.toggle('light'); });`)

	mutation := changedSourceTurn("index.html", "script.js")
	mutation.Results[0].Result.Details = map[string]any{
		"path": "script.js",
		"diff": "@@ -0,0 +1,1 @@\n+" +
			`document.getElementById('theme-toggle').addEventListener('click', () => { document.body.classList.toggle('light'); });` + "\n",
	}
	baseTurns := []Turn{
		mutation,
		classedVerification(VerificationBehavioral, contract.CheckAny),
	}
	withoutInteraction := append(append([]Turn(nil), baseTurns...), answerTurn("Added the theme toggle."))
	input := CompletionInput{Turns: withoutInteraction, Contract: sourceInvariantContract(), Root: root}
	missing := EvaluateTaskCompletion(input)
	if missing.Complete() {
		t.Fatalf("completion = %s, want review without an interaction assertion", missing.State)
	}
	for _, want := range []string{"stateful UI controls", "script.js", "interaction assertion"} {
		if !strings.Contains(missing.Reason, want) {
			t.Fatalf("reason = %q, want %q", missing.Reason, want)
		}
	}

	withInteraction := append(append([]Turn(nil), baseTurns...),
		proofTurn("interaction"), answerTurn("Added the theme toggle."))
	if complete := EvaluateTaskCompletion(CompletionInput{
		Turns: withInteraction, Contract: sourceInvariantContract(), Root: root,
	}); !complete.Complete() {
		t.Fatalf("an interaction assertion did not complete: %s (%s)", complete.State, complete.Reason)
	}
}

// A script with observer-only behavior (scroll reveal, pointer spotlight) is
// appearance, not a stateful control. It must not demand an interaction proof.
func TestCompletionDoesNotRequireInteractionForObserverOnlyScript(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "index.html", `<div class="reveal">About</div>`)
	writeSourceFile(t, root, "script.js",
		`new IntersectionObserver(entries => entries.forEach(e => e.isIntersecting && e.target.classList.add('in')));`)
	mutation := changedSourceTurn("index.html", "script.js")
	mutation.Results[0].Result.Details = map[string]any{
		"path": "script.js",
		"diff": "@@ -0,0 +1,1 @@\n+" +
			`new IntersectionObserver(entries => entries.forEach(e => e.isIntersecting && e.target.classList.add('in')));` + "\n",
	}
	turns := []Turn{
		mutation,
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Updated the page layout."),
	}
	if verdict := EvaluateTaskCompletion(CompletionInput{
		Turns: turns, Contract: sourceInvariantContract(), Root: root,
	}); !verdict.Complete() {
		t.Fatalf("observer-only source demanded an interaction proof: %s (%s)", verdict.State, verdict.Reason)
	}
}

// Editing an unrelated line in an existing script that already wires event
// handlers did not introduce a stateful control. The invariant must not
// demand a click test for an unrelated change.
func TestCompletionDoesNotRequireInteractionForUnrelatedEditToExistingScript(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "script.js",
		`const STORAGE_KEY = 'nimbus-notes-v2';`+"\n"+
			`document.getElementById('note-form').addEventListener('submit', handleSubmit);`+"\n")
	mutation := changedSourceTurn("script.js")
	mutation.Results[0].Result.Details = map[string]any{
		"path": "script.js",
		"diff": "@@ -1,1 +1,1 @@\n-const STORAGE_KEY = 'nimbus-notes-v1';\n+const STORAGE_KEY = 'nimbus-notes-v2';\n",
	}
	turns := []Turn{
		mutation,
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Updated the storage key."),
	}
	if verdict := EvaluateTaskCompletion(CompletionInput{
		Turns: turns, Contract: sourceInvariantContract(), Root: root,
	}); !verdict.Complete() {
		t.Fatalf("an unrelated edit to a script with existing handlers demanded an interaction proof: %s (%s)",
			verdict.State, verdict.Reason)
	}
}

// The marker scanner is chunked; a marker split across the read boundary must
// still be detected.
func TestRedactionMarkerScannerHandlesChunkBoundary(t *testing.T) {
	root := t.TempDir()
	body := strings.Repeat("a", sourceInvariantChunk-4) + "$$SECRET1$$" + strings.Repeat("z", 128)
	writeSourceFile(t, root, "big.txt", body)
	provenance := MutationProvenance{
		Captured: true,
		Changes:  []MutationChange{{Path: "big.txt", Status: "A"}},
	}
	if issue := redactionPlaceholderIssue(root, []string{"big.txt"}, nil, provenance); issue == "" {
		t.Fatal("a marker spanning the read-chunk boundary was not detected")
	}
}
