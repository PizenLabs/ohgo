package cognition

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A small local model that reads "INSUFFICIENT" first tends to narrate the
// gap. The runtime state block must lead with the concrete observation that
// ends it, named from the bounded probe, without weakening the gate: the file
// still has to be read to create evidence.
func TestRuntimeStateLeadsWithConcreteReadTargets(t *testing.T) {
	shape := TaskShape{
		Kind:      contract.ObjectiveInformational,
		Objective: "investigate this project and analyze what this project is about?",
		RepositoryFacts: RepositoryFacts{
			JavaScript:  true,
			SourceFiles: []string{"index.html", "script.js", "styles.css", "src/app.ts"},
		},
	}
	suff := Sufficiency{State: Insufficient, Stage: StageExplore, Missing: []string{"repository_survey"}}
	candidates := CandidateSet{Tools: []agent.Tool{testTool{name: "read", tier: agent.TierRead}}}

	state := renderState(shape, NewEvidenceState(), ExecutionState{}, suff, candidates, 0, 0, false)
	if !strings.Contains(state, "UNVERIFIED: no source content observed yet") {
		t.Fatalf("state does not lead with the unverified read directive:\n%s", state)
	}
	for _, want := range []string{"index.html", "script.js", "styles.css"} {
		if !strings.Contains(state, want) {
			t.Errorf("state does not name %q:\n%s", want, state)
		}
	}
	if strings.Contains(state, "src/app.ts") {
		t.Errorf("state exceeded the three-target bound:\n%s", state)
	}
	if at, contract := strings.Index(state, "UNVERIFIED:"), strings.Index(state, "Task shape:"); at < 0 || (contract >= 0 && at > contract) {
		t.Errorf("directive does not precede the status vocabulary:\n%s", state)
	}
}

// Once the probe's file is actually read, the directive must not keep telling
// the model to read it: a stale instruction is noise and invites a duplicate
// call the failure ledger then refuses.
func TestRuntimeStateDropsReadTargetsAlreadyObserved(t *testing.T) {
	shape := TaskShape{
		Kind:      contract.ObjectiveInformational,
		Objective: "investigate this project",
		RepositoryFacts: RepositoryFacts{
			JavaScript:  true,
			SourceFiles: []string{"index.html", "script.js", "styles.css"},
		},
	}
	suff := Sufficiency{State: Insufficient, Stage: StageExplore, Missing: []string{"repository_survey"}}
	candidates := CandidateSet{Tools: []agent.Tool{testTool{name: "read", tier: agent.TierRead}}}
	state := NewEvidenceState()
	state.Items = append(state.Items, EvidenceItem{
		ID:         "file:index.html",
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceObservation,
		Value:      "<html></html>",
		Source:     Source{Tool: "read", Path: "index.html"},
	})

	rendered := renderState(shape, state, ExecutionState{}, suff, candidates, 0, 0, false)
	directive := directiveLine(rendered)
	if strings.Contains(directive, "index.html") {
		t.Errorf("directive still names an observed file: %q", directive)
	}
	if !strings.Contains(directive, "script.js") || !strings.Contains(directive, "styles.css") {
		t.Errorf("directive dropped the unread targets: %q", directive)
	}
}

// The directive is an offer: when the projected surface has no read tool, it
// must not name a read the next call cannot perform.
func TestRuntimeStateOmitsDirectiveWithoutReadSurface(t *testing.T) {
	shape := TaskShape{
		Kind:            contract.ObjectiveInformational,
		Objective:       "investigate this project",
		RepositoryFacts: RepositoryFacts{JavaScript: true, SourceFiles: []string{"index.html"}},
	}
	suff := Sufficiency{State: Insufficient, Stage: StageExplore, Missing: []string{"repository_survey"}}
	rendered := renderState(shape, NewEvidenceState(), ExecutionState{}, suff, CandidateSet{}, 0, 0, false)
	if strings.Contains(rendered, "UNVERIFIED:") {
		t.Errorf("rendered state offered a read with no read surface:\n%s", rendered)
	}
}

// directiveLine returns the runtime-state directive line, if present.
func directiveLine(state string) string {
	for _, line := range strings.Split(state, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "UNVERIFIED:") {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// The directive names only real text sources, root first: a binary or a
// truncated walk must not turn into a failed read the model has to recover
// from.
func TestProbeFactsCollectsBoundedTextSources(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		"index.html":  "<html></html>",
		"styles.css":  "body{}",
		"logo.png":    "not a png",
		"src/app.js":  "console.log('x')",
		".hidden.txt": "hidden",
	} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	facts := ProbeFacts(root)
	want := []string{"index.html", "styles.css", "src/app.js"}
	for _, name := range want {
		if !slices.Contains(facts.SourceFiles, name) {
			t.Errorf("SourceFiles = %v, want %q", facts.SourceFiles, name)
		}
	}
	if slices.Contains(facts.SourceFiles, "logo.png") {
		t.Errorf("SourceFiles = %v, must not name a binary", facts.SourceFiles)
	}
	if len(facts.SourceFiles) > maxProbeSourceFiles {
		t.Errorf("SourceFiles = %d entries, want <= %d", len(facts.SourceFiles), maxProbeSourceFiles)
	}
}
