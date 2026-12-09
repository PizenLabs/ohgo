package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func inventoryContract() contract.IntentContract {
	return contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "check this project and analyze what this project is about",
	}
}

// A broad analysis cannot claim "only one Go file" when its own glob listed
// three. The counts are both visible to the user; completing would endorse a
// false statement.
func TestInventoryCountClaimContradictedByObservedGlob(t *testing.T) {
	turns := []Turn{
		{Results: []ToolOutcome{{
			ToolName: "glob",
			Result: Result{Text: strings.Join([]string{
				"backend/cmd/order-service/main.go",
				"backend/cmd/cart-service/main.go",
				"backend/cmd/product-service/main.go",
			}, "\n")},
		}}},
		answerTurn("The repository is largely scaffold. Only one real Go file exists."),
	}

	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if got.Complete() {
		t.Fatal("an exclusive file-count claim contradicted by the run's own glob completed")
	}
	if !strings.Contains(got.Reason, "only 1 Go file") || !strings.Contains(got.Reason, "observed 3") {
		t.Fatalf("reason = %q, want the claimed and observed counts", got.Reason)
	}
}

// A scoped count is checked against that scope, not the whole repository.
func TestInventoryCountClaimWithScopeMatchesObservation(t *testing.T) {
	turns := []Turn{
		{Results: []ToolOutcome{{
			ToolName: "glob",
			Result: Result{Text: strings.Join([]string{
				"backend/cmd/order-service/main.go",
				"backend/cmd/cart-service/main.go",
				"backend/cmd/product-service/main.go",
			}, "\n")},
		}}},
		answerTurn("Only one Go file exists in backend/cmd/order-service."),
	}

	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if !got.Complete() {
		t.Fatalf("a scoped count matching the observation = %s (%s), want COMPLETED", got.State, got.Reason)
	}
}

// The inventory check is part of broad-account truthfulness. A narrow question
// is not forced through it.
func TestInventoryCountClaimIgnoredWithoutBroadAnalysis(t *testing.T) {
	turns := []Turn{
		{Results: []ToolOutcome{{
			ToolName: "glob",
			Result: Result{Text: strings.Join([]string{
				"a/main.go", "b/main.go", "c/main.go",
			}, "\n")},
		}}},
		answerTurn("Only one Go file exists."),
	}

	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: false,
		},
	})
	if !got.Complete() {
		t.Fatalf("a narrow answer = %s (%s), want COMPLETED", got.State, got.Reason)
	}
}

// An absolute read and a relative glob of the same file must count once.
func TestInventoryNormalizesAbsoluteAndRelativePaths(t *testing.T) {
	files := observedFileInventory("/repo", []Turn{{Results: []ToolOutcome{
		{ToolName: "read", Args: map[string]any{"path": "/repo/backend/cmd/order-service/main.go"},
			Result: Result{Text: "package main"}},
		{ToolName: "glob", Result: Result{Text: "backend/cmd/order-service/main.go"}},
	}}})
	if len(files) != 1 {
		t.Fatalf("inventory = %v, want one normalized file", files)
	}
}

// A qualified name identifies that basename, not every file with the same
// extension. "Only one main.go" is contradicted by two main.go files, while
// "only one other.go" is not contradicted by unrelated Go files.
func TestInventoryBasenameClaimDoesNotBecomeAnExtensionClaim(t *testing.T) {
	glob := Turn{Results: []ToolOutcome{{
		ToolName: "glob",
		Result: Result{Text: strings.Join([]string{
			"a/main.go", "b/main.go", "c/other.go",
		}, "\n")},
	}}}
	input := CompletionInput{
		Contract:   inventoryContract(),
		Root:       "/repo",
		Provenance: EvidenceProvenance{RequireAttribution: true},
	}

	input.Turns = []Turn{glob, answerTurn("Only one main.go file exists.")}
	if got := EvaluateTaskCompletion(input); got.Complete() {
		t.Fatal("two observed main.go files did not contradict the basename claim")
	}

	input.Turns = []Turn{glob, answerTurn("Only one other.go file exists.")}
	if got := EvaluateTaskCompletion(input); !got.Complete() {
		t.Fatalf("a true basename count = %s (%s), want COMPLETED", got.State, got.Reason)
	}
}

// prunedRootListing is the real observation shape from an exploratory ls:
// a recursive walk that excluded one screenshot by .gitignore and did not ask
// for hidden entries. It proves four visible files exist; it does not prove
// the root contains exactly four files.
func prunedRootListing() Turn {
	return Turn{Results: []ToolOutcome{{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "depth": 2},
		Result: Result{
			Text: ".\n  600  favicon.svg\n22662  index.html\n15112  script.js\n41368  styles.css\n\n" +
				"[1 path was excluded by .gitignore: Screenshot 2026-12-07 at 5.34.01 PM.png (.gitignore:8: Screenshot *.png); pass \"gitignore\": false to include ignored paths.]",
			Details: map[string]any{
				"path": ".", "entries": 4, "depth": 2, "truncated": false,
				"ignored": 1, "excluded": 0, "gitignore": true,
				"ignored_paths": []string{"Screenshot 2026-12-07 at 5.34.01 PM.png"},
			},
		},
	}}}
}

// completeRootListing asks for hidden entries and excluded nothing, so it can
// establish the root inventory.
func completeRootListing() Turn {
	return Turn{Results: []ToolOutcome{{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "hidden": true},
		Result: Result{
			Text: ".\n  600  favicon.svg\n22662  index.html\n15112  script.js\n41368  styles.css",
			Details: map[string]any{
				"path": ".", "entries": 4, "depth": 0, "truncated": false,
				"ignored": 0, "excluded": 0,
				"paths": []string{"favicon.svg", "index.html", "script.js", "styles.css"},
			},
		},
	}}}
}

const unqualifiedRootCount = "The project root contains four files: favicon.svg, index.html, script.js, and styles.css."

// A pruned listing cannot establish an unqualified root count. The answer
// plan and the final prose must both refuse it so the model either lists the
// whole scope or bounds the claim to what it observed.
func TestUnqualifiedRootFileCountRequiresACompleteInventory(t *testing.T) {
	turns := []Turn{prunedRootListing(), answerTurn(unqualifiedRootCount)}

	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if got.Complete() {
		t.Fatal("an unqualified root count over a pruned listing completed")
	}
	if !strings.Contains(got.Reason, "incomplete") || !strings.Contains(got.Reason, "excluded by ignore rules") {
		t.Fatalf("reason = %q, want the incomplete listing and its exclusion", got.Reason)
	}

	issues := ReviewAnswerPlan(inventoryContract(), []Turn{prunedRootListing()},
		AnswerPlan{Claims: []string{unqualifiedRootCount}},
		EvidenceProvenance{RequireAttribution: true})
	if len(issues) == 0 {
		t.Fatal("the answer plan accepted an unqualified root count over a pruned listing")
	}
	found := false
	for _, issue := range issues {
		if issue.Code == "inventory_incomplete" {
			found = true
			if !strings.Contains(issue.Action, "qualify the count") {
				t.Fatalf("repair action = %q, want the bounded-count instruction", issue.Action)
			}
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want inventory_incomplete", issues)
	}
}

// The same count is acceptable when the observation actually establishes it,
// or when the sentence bounds itself to the visible, non-ignored subset.
func TestUnqualifiedRootFileCountAcceptsACompleteOrQualifiedClaim(t *testing.T) {
	complete := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{completeRootListing(), answerTurn(unqualifiedRootCount)},
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if !complete.Complete() {
		t.Fatalf("a complete root listing did not support the count: %s (%s)", complete.State, complete.Reason)
	}

	qualified := "The project root contains four visible, non-ignored files: favicon.svg, index.html, script.js, and styles.css."
	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{prunedRootListing(), answerTurn(qualified)},
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if !got.Complete() {
		t.Fatalf("a bounded count over a pruned listing did not complete: %s (%s)", got.State, got.Reason)
	}
	issues := ReviewAnswerPlan(inventoryContract(), []Turn{prunedRootListing()},
		AnswerPlan{Claims: []string{qualified}},
		EvidenceProvenance{RequireAttribution: true})
	for _, issue := range issues {
		if issue.Code == "inventory_incomplete" {
			t.Fatalf("a bounded count was refused: %+v", issue)
		}
	}
}

// The inventory contract belongs to a broad repository account. A narrow
// question is not forced through it.
func TestUnqualifiedRootFileCountIgnoredWithoutBroadAnalysis(t *testing.T) {
	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{prunedRootListing(), answerTurn(unqualifiedRootCount)},
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: false,
		},
	})
	if !got.Complete() {
		t.Fatalf("a narrow answer = %s (%s), want COMPLETED", got.State, got.Reason)
	}
}

// The count's grammar does not change its contract, and a qualifier in the
// enumerated examples must not bound the count itself.
func TestUnqualifiedRootCountVariantsRequireAnInventory(t *testing.T) {
	for _, claim := range []string{
		"The project root contains only four files.",
		"The project root contains a total of four files.",
		"The project root has exactly 4 files.",
		"The project root contains four files: a.txt, b.txt, c.txt, d.txt; none are source files.",
	} {
		issues := ReviewAnswerPlan(inventoryContract(), []Turn{prunedRootListing()},
			AnswerPlan{Claims: []string{claim}},
			EvidenceProvenance{RequireAttribution: true})
		found := false
		for _, issue := range issues {
			if issue.Code == "inventory_incomplete" {
				found = true
			}
		}
		if !found {
			t.Errorf("claim %q was accepted over a pruned listing: %+v", claim, issues)
		}
	}
}

// completeRootListingWithIgnored is an unpruned, hidden-inclusive listing: it
// establishes the inventory, and that inventory has more files than the
// unqualified count claims.
func completeRootListingWithIgnored() Turn {
	return Turn{Results: []ToolOutcome{{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "hidden": true, "gitignore": false},
		Result: Result{
			Text: ".\n  600  favicon.svg\n   79  .gitignore\n22662  index.html\n15112  script.js\n41368  styles.css\n  2170446  Screenshot 2026-12-07 at 5.34.01 PM.png",
			Details: map[string]any{
				"path": ".", "entries": 6, "depth": 0, "truncated": false,
				"ignored": 0, "excluded": 0, "gitignore": false,
				"paths": []string{
					".git/", ".gitignore", ".ohgo/",
					"Screenshot 2026-12-07 at 5.34.01 PM.png",
					"favicon.svg", "index.html", "script.js", "styles.css",
				},
			},
		},
	}}}
}

// A complete listing does not merely permit the count; it also contradicts a
// wrong one. Listing hidden entries cannot be used to keep an unqualified
// four-file claim when the inventory holds six files.
func TestUnqualifiedRootFileCountRejectedByACompleteList(t *testing.T) {
	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{completeRootListingWithIgnored(), answerTurn(unqualifiedRootCount)},
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if got.Complete() {
		t.Fatal("a complete listing with six files completed a four-file claim")
	}
	if !strings.Contains(got.Reason, "observed 6") {
		t.Fatalf("reason = %q, want the observed count", got.Reason)
	}
}

// A complete glob is a match set, not a directory inventory: it may include
// directories and may have been narrowed by its pattern. An unqualified root
// count needs the directory listing itself.
func TestUnqualifiedRootFileCountRequiresADirectoryListing(t *testing.T) {
	glob := Turn{Results: []ToolOutcome{{
		ToolName: "glob",
		Args:     map[string]any{"pattern": "**/*"},
		Result: Result{
			Text: "favicon.svg\nindex.html\nscript.js\nstyles.css",
			Details: map[string]any{
				"path": ".", "pattern": "**/*", "matches": 4,
				"truncated": false, "ignored": 0, "excluded": 0, "gitignore": true,
				"paths": []string{"favicon.svg", "index.html", "script.js", "styles.css"},
			},
		},
	}}}
	issues := ReviewAnswerPlan(inventoryContract(), []Turn{glob},
		AnswerPlan{Claims: []string{unqualifiedRootCount}},
		EvidenceProvenance{RequireAttribution: true})
	found := false
	for _, issue := range issues {
		if issue.Code == "inventory_incomplete" && strings.Contains(issue.Detail, "glob match set") {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want the directory-listing requirement", issues)
	}
}

// An empty complete listing is a valid observed count of zero, not an absent
// observation: a four-file claim in an empty directory is contradicted.
func TestUnqualifiedRootFileCountRejectedByAnEmptyCompleteList(t *testing.T) {
	empty := Turn{Results: []ToolOutcome{{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "hidden": true},
		Result: Result{
			Text: ".",
			Details: map[string]any{
				"path": ".", "entries": 0, "truncated": false,
				"ignored": 0, "excluded": 0, "paths": []string{},
			},
		},
	}}}
	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{empty, answerTurn(unqualifiedRootCount)},
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if got.Complete() {
		t.Fatal("a four-file claim completed in an empty root")
	}
	if !strings.Contains(got.Reason, "observed 0") {
		t.Fatalf("reason = %q, want the observed count", got.Reason)
	}
}

// The live #2613 shape: a hidden-inclusive recursive listing still excluded
// three ignored paths, so its five visible entries are not the root inventory.
func prunedHiddenRootListing() Turn {
	return Turn{Results: []ToolOutcome{{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "depth": 2, "hidden": true},
		Result: Result{
			Text: ".\\n      79  .gitignore\\n     600  favicon.svg\\n   22662  index.html\\n   15112  script.js\\n   41368  styles.css\\n\\n" +
				"[3 paths were excluded by .gitignore: .ohgo (.gitignore:2: .ohgo/), .DS_Store (.gitignore:5: .DS_Store), Screenshot 2026-12-07 at 5.34.01 PM.png (.gitignore:8: Screenshot *.png)]",
			Details: map[string]any{
				"path": ".", "entries": 5, "depth": 2, "truncated": false,
				"ignored": 3, "excluded": 0, "gitignore": true,
				"ignored_paths": []string{".ohgo", ".DS_Store", "Screenshot 2026-12-07 at 5.34.01 PM.png"},
				"paths":         []string{".gitignore", "favicon.svg", "index.html", "script.js", "styles.css"},
			},
		},
	}}}
}

const unqualifiedRootEntryCount = "The inspected workspace root contains five entries: .gitignore, favicon.svg, index.html, script.js, and styles.css."

// An entry count is the same inventory contract as a file count: the live
// model used this wording to dodge the file-count check.
func TestUnqualifiedRootEntryCountRequiresACompleteInventory(t *testing.T) {
	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{prunedHiddenRootListing(), answerTurn(unqualifiedRootEntryCount)},
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	})
	if got.Complete() {
		t.Fatal("a five-entry claim over a listing with three excluded paths completed")
	}
	if !strings.Contains(got.Reason, "incomplete") || !strings.Contains(got.Reason, "3 path(s)") {
		t.Fatalf("reason = %q, want the excluded-path gap", got.Reason)
	}
	issues := ReviewAnswerPlan(inventoryContract(), []Turn{prunedHiddenRootListing()},
		AnswerPlan{Claims: []string{unqualifiedRootEntryCount}},
		EvidenceProvenance{RequireAttribution: true})
	found := false
	for _, issue := range issues {
		if issue.Code == "inventory_incomplete" {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want inventory_incomplete", issues)
	}
}

// A complete listing counts entries separately from files: directories are
// entries, and both counts must match the claim's noun.
func TestUnqualifiedRootEntryCountChecksTheCompleteEntryTotal(t *testing.T) {
	input := CompletionInput{
		Contract: inventoryContract(),
		Root:     "/repo",
		Provenance: EvidenceProvenance{
			RequireAttribution: true,
		},
	}
	// completeRootListingWithIgnored has six files and two direct directories.
	input.Turns = []Turn{completeRootListingWithIgnored(), answerTurn("The project root contains five entries.")}
	if got := EvaluateTaskCompletion(input); got.Complete() {
		t.Fatal("a five-entry claim completed against eight observed entries")
	} else if !strings.Contains(got.Reason, "observed 8") {
		t.Fatalf("reason = %q, want the observed entry count", got.Reason)
	}
	input.Turns = []Turn{completeRootListingWithIgnored(), answerTurn("The project root contains eight entries.")}
	if got := EvaluateTaskCompletion(input); !got.Complete() {
		t.Fatalf("an eight-entry claim = %s (%s), want COMPLETED", got.State, got.Reason)
	}
}
