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
// refuse to certify a file that still contains the placeholder.
func TestCompletionRejectsRedactionMarkerInChangedSource(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "index.html", "<script>const key = '$$SECRET1$$';</script>\n")
	turns := []Turn{
		changedSourceTurn("index.html"),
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
	if issue := redactionPlaceholderIssue(root, []string{"big.txt"}); issue == "" {
		t.Fatal("a marker spanning the read-chunk boundary was not detected")
	}
}
