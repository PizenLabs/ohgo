package prompt

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/project"
)

// TestProjectCardContextRendersOrientationAndLimits pins the injected
// representation: each field carries its provenance, absent fields are omitted,
// and the block states that it is orientation rather than proof so the control
// plane's evidence requirement is not weakened by the card.
func TestProjectCardContextRendersOrientationAndLimits(t *testing.T) {
	card := project.Card{
		Version:     project.CardVersion,
		Name:        "ohgo",
		Purpose:     "Constrained cognitive runtime for software engineering.",
		Languages:   []string{"Go"},
		Signals:     []string{"go.mod", "Makefile"},
		EntryPoints: []string{"cmd/ohgo/main.go"},
		Areas:       []string{"cmd", "docs", "internal"},
		Build:       []string{"Makefile targets: build, test"},
		Provenance: map[string]string{
			"name":        "metadata:.ohgo/project.yml",
			"purpose":     "observed:README.md",
			"languages":   "observed",
			"signals":     "observed",
			"entryPoints": "observed",
			"areas":       "observed",
			"build":       "observed:Makefile",
		},
	}

	got := ProjectCardContext(card)
	for _, want := range []string{
		"# Project Card — session-start orientation, not proof",
		"- Name: ohgo (metadata: .ohgo/project.yml)",
		"- Purpose: Constrained cognitive runtime for software engineering. (observed: README.md)",
		"- Languages: Go (observed)",
		"- Signals: go.mod, Makefile (observed)",
		"- Entry points: cmd/ohgo/main.go (observed)",
		"- Areas: cmd, docs, internal (observed)",
		"- Build: Makefile targets: build, test (observed: Makefile)",
		"verify in source or a check before claiming behavior",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("ProjectCardContext missing %q:\n%s", want, got)
		}
	}
}

// TestProjectCardContextOmitsAbsentFields keeps an incomplete Card from
// rendering empty labels the model has to interpret.
func TestProjectCardContextOmitsAbsentFields(t *testing.T) {
	card := project.Card{
		Name:       "minimal",
		Provenance: map[string]string{"name": "inferred:directory name"},
	}
	got := ProjectCardContext(card)
	if strings.Contains(got, "- Purpose:") {
		t.Errorf("absent purpose rendered:\n%s", got)
	}
	if strings.Contains(got, "- Languages:") {
		t.Errorf("absent languages rendered:\n%s", got)
	}
	if !strings.Contains(got, "- Name: minimal (inferred: directory name)") {
		t.Errorf("present name missing:\n%s", got)
	}
}

// TestProjectCardContextEmptyCardProducesNoBlock keeps an unavailable Card
// from adding a header with no orientation content.
func TestProjectCardContextEmptyCardProducesNoBlock(t *testing.T) {
	if got := ProjectCardContext(project.Card{}); got != "" {
		t.Fatalf("empty card rendered %q, want no block", got)
	}
}

// TestProjectCardContextSurfacesRootRestriction keeps an unreadable root from
// looking like a complete empty project.
func TestProjectCardContextSurfacesRootRestriction(t *testing.T) {
	card := project.Card{RootError: "open /w: operation not permitted"}
	got := ProjectCardContext(card)
	if !strings.Contains(got, "- Root not enumerable: open /w: operation not permitted") {
		t.Fatalf("root restriction missing:\n%s", got)
	}
}
