package cognition

import (
	"strings"
	"testing"
)

func conflictSummary(t *testing.T, readme, packageJSON string) ClaimSummary {
	t.Helper()
	shape := broadShape(RepositoryFacts{Go: true, JavaScript: true})
	state := claimState(t, shape,
		readEvidenceForTest("read-readme", "README.md", readme),
		readEvidenceForTest("read-package", "package.json", packageJSON),
	)
	return state.ClaimSummary()
}

// A documentation major must agree with the manifest declaration. The observed
// ecommerce README describes React Router 6 while package.json declares 7, and
// Vite 6 while package.json declares 5.
func TestDocumentationManifestVersionConflicts(t *testing.T) {
	readme := strings.Join([]string{
		"# E-commerce",
		"- **Vite 6** with `@vitejs/plugin-react`",
		"- **react-router-dom v6** (`^6.26.0`) — see caveat below",
		"- **React 18 + TypeScript** (`react`, `react-dom`, `typescript`)",
		"- **Tailwind CSS v3** (`tailwindcss`)",
	}, "\n")
	manifest := `{
  "dependencies": {
    "@types/react-router-dom": "^5.3.3",
    "react": "^18.3.1",
    "react-dom": "^18.3.1",
    "react-router-dom": "^7.7.0"
  },
  "devDependencies": {
    "tailwindcss": "^3.4.1",
    "vite": "^5.4.2"
  }
}`
	summary := conflictSummary(t, readme, manifest)
	if len(summary.DocumentationManifestConflicts) != 2 {
		t.Fatalf("conflicts = %+v, want the router and Vite major mismatches", summary.DocumentationManifestConflicts)
	}
	byDependency := map[string]DocumentationManifestConflict{}
	for _, conflict := range summary.DocumentationManifestConflicts {
		byDependency[conflict.Dependency] = conflict
	}
	router, ok := byDependency["react-router-dom"]
	if !ok || !strings.Contains(router.Summary(), "v6") || !strings.Contains(router.Summary(), "^7.7.0") ||
		!strings.Contains(router.Summary(), "README.md:3") {
		t.Fatalf("router conflict = %+v", router)
	}
	vite, ok := byDependency["vite"]
	if !ok || !strings.Contains(vite.Summary(), "6") || !strings.Contains(vite.Summary(), "^5.4.2") {
		t.Fatalf("vite conflict = %+v", vite)
	}
	if _, falsePositive := byDependency["@types/react-router-dom"]; falsePositive {
		t.Fatalf("@types package produced a runtime-version conflict: %+v", summary.DocumentationManifestConflicts)
	}
	if _, falsePositive := byDependency["react"]; falsePositive {
		t.Fatalf("matching React 18 major produced a conflict: %+v", summary.DocumentationManifestConflicts)
	}

	frontier := strings.Split(frontierText(summary), "\n")
	if len(frontier) < 2 || !strings.HasPrefix(frontier[0], "conflict -> ") ||
		!strings.HasPrefix(frontier[1], "conflict -> ") {
		t.Fatalf("frontier = %q, want conflicts first", frontierText(summary))
	}
	rendered := RenderState(shapeWithJS(), stateWithConflict(t, readme, manifest),
		SummarizeExecution(nil), Sufficiency{State: Sufficient, Stage: StageAnswer}, CandidateSet{}, 0, 0)
	if !strings.Contains(rendered, "conflict -> README.md:2 says vite 6") ||
		!strings.Contains(rendered, "conflict -> README.md:3 says react-router-dom v6") {
		t.Fatalf("state block did not surface both conflicts:\n%s", rendered)
	}
}

// A scoped type declaration, a migration sentence, and a matching major are
// not documentation/manifest conflicts.
func TestDocumentationManifestConflictFalsePositives(t *testing.T) {
	readme := strings.Join([]string{
		"# E-commerce",
		"- `@types/react-router-dom ^5.3.3` is a type declaration.",
		"- Vite was upgraded from v6 to v7 in the last release.",
		"- **React 18 + TypeScript**.",
	}, "\n")
	manifest := `{
  "dependencies": {
    "@types/react-router-dom": "^5.3.3",
    "react": "^18.3.1"
  },
  "devDependencies": {
    "vite": "^7.7.0"
  }
}`
	summary := conflictSummary(t, readme, manifest)
	if len(summary.DocumentationManifestConflicts) != 0 {
		t.Fatalf("false conflicts = %+v", summary.DocumentationManifestConflicts)
	}
}

// go.mod is a manifest too: the module path and its version are observed
// facts, and a prose major disagreement is the same finding.
func TestGoModDocumentationVersionConflict(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape,
		readEvidenceForTest("read-readme", "README.md", "| ORM | **GORM** (`gorm.io/gorm v2.0.0`) |"),
		readEvidenceForTest("read-gomod", "backend/go.mod", "module ecommerce\n\nrequire gorm.io/gorm v1.25.5\n"),
	)
	summary := state.ClaimSummary()
	if len(summary.DocumentationManifestConflicts) != 1 {
		t.Fatalf("conflicts = %+v, want one go.mod conflict", summary.DocumentationManifestConflicts)
	}
	conflict := summary.DocumentationManifestConflicts[0]
	if conflict.Dependency != "gorm.io/gorm" || conflict.DeclaredVersion != "v1.25.5" ||
		!strings.Contains(conflict.Summary(), "v2.0.0") {
		t.Fatalf("go.mod conflict = %+v", conflict)
	}
}

func shapeWithJS() TaskShape { return broadShape(RepositoryFacts{Go: true, JavaScript: true}) }

func stateWithConflict(t *testing.T, readme, manifest string) *EvidenceState {
	t.Helper()
	shape := shapeWithJS()
	state := NewEvidenceState()
	observeReads(state, shape,
		readEvidenceForTest("read-readme", "README.md", readme),
		readEvidenceForTest("read-package", "package.json", manifest),
	)
	return state
}

// Conflicts reach the answer audit through the same provenance summary that
// carries documentation terms and path inventory.
func TestDocumentationConflictsReachProvenance(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true, JavaScript: true})
	state := NewEvidenceState()
	observeReads(state, shape,
		readEvidenceForTest("read-readme", "README.md", "- **react-router-dom v6**"),
		readEvidenceForTest("read-package", "package.json", `{"dependencies":{"react-router-dom":"^7.7.0"}}`),
	)
	provenance := state.Provenance(shape)
	if len(provenance.DocumentationConflicts) != 1 {
		t.Fatalf("provenance conflicts = %+v", provenance.DocumentationConflicts)
	}
	conflict := provenance.DocumentationConflicts[0]
	if conflict.Dependency != "react-router-dom" || conflict.DocumentedMajor != 6 ||
		conflict.DeclaredMajor != 7 || conflict.DocumentationPath != "README.md" ||
		conflict.ManifestPath != "package.json" {
		t.Fatalf("provenance conflict = %+v", conflict)
	}
}

// Evidence trimming can evict the README and manifest that produced a
// conflict. The persisted finding must survive, because the answer still has
// to reconcile it.
func TestDocumentationConflictsSurviveEvidenceTrimming(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true, JavaScript: true})
	state := NewEvidenceState()
	observeReads(state, shape,
		readEvidenceForTest("read-readme", "README.md", "- **react-router-dom v6**"),
		readEvidenceForTest("read-package", "package.json", `{"dependencies":{"react-router-dom":"^7.7.0"}}`),
	)
	if len(state.DocumentationConflicts) != 1 {
		t.Fatalf("stored conflicts = %+v", state.DocumentationConflicts)
	}
	state.Items = nil // simulate the bounded ledger evicting both inputs
	summary := state.ClaimSummary()
	if len(summary.DocumentationManifestConflicts) != 1 {
		t.Fatalf("conflict was lost with its inputs: %+v", summary.DocumentationManifestConflicts)
	}
	clone := state.Clone()
	if len(clone.DocumentationConflicts) != 1 {
		t.Fatalf("clone lost the persisted conflict: %+v", clone.DocumentationConflicts)
	}
}

// The read tool stores line-guttered display text. Conflict parsing must see
// the document's own bytes, or a real read never produces a finding while the
// synthetic raw-text fixture does.
func TestDocumentationManifestConflictsStripReadGutter(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true, JavaScript: true})
	state := NewEvidenceState()
	observeReads(state, shape,
		readEvidenceForTest("read-readme", "README.md",
			"1\t# E-commerce\n2\t- **react-router-dom v6** (`^6.26.0`)\n3\t- **Vite 6**\n"),
		readEvidenceForTest("read-package", "package.json",
			"1\t{\n2\t  \"dependencies\": {\"react-router-dom\": \"^7.7.0\"},\n3\t  \"devDependencies\": {\"vite\": \"^5.4.2\"}\n4\t}\n"),
	)
	summary := state.ClaimSummary()
	if len(summary.DocumentationManifestConflicts) != 2 {
		t.Fatalf("gutter-prefixed conflicts = %+v", summary.DocumentationManifestConflicts)
	}
}
