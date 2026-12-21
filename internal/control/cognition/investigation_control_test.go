package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// "ok, proceed to investigate potential dangerous bugs" must shape as a
// repository defect investigation: code navigation and execution remain
// available, the repository survey and probe are required, and the defect
// verdict vocabulary applies.
func TestDangerousBugInvestigationKeepsRequiredToolSurface(t *testing.T) {
	intent := contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "ok, proceed to investigate potential dangerous bugs",
	}
	shape := BuildShape(intent, ShapeParams{
		Authority: "fuzz", Intent: "investigate", Facts: RepositoryFacts{Go: true},
	})
	if !shape.Investigation || !shape.RepositoryScope || !shape.NeedsCodeNavigation || !shape.NeedsExecution {
		t.Fatalf("shape = %+v, want repository-scoped code/execution investigation", shape)
	}
	if shape.StructuralDepth == StructuralNone {
		t.Fatalf("structural depth = %s, want a code-navigation depth", shape.StructuralDepth)
	}
	if mode := contract.ConclusionModeFor(shape.Kind, shape.Objective); mode != contract.ConclusionDefect {
		t.Fatalf("conclusion mode = %q, want defect", mode)
	}
	needs := map[string]bool{}
	for _, need := range shape.RequiredKnowledge {
		needs[need.Key] = true
	}
	for _, want := range []string{
		"repository_overview", "repository_survey", "execution_result", "investigation_conclusion",
	} {
		if !needs[want] {
			t.Fatalf("required knowledge = %v, missing %q", needs, want)
		}
	}

	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "grep", tier: agent.TierRead},
		testTool{name: "structure", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionStructure}},
		testTool{name: "bash", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute, agent.ActionMutate}},
		testTool{name: "conclude", tier: agent.TierRead},
	}
	set := Candidates(shape, NewEvidenceState(), ExecutionState{}, tools, RepositoryFacts{Go: true},
		Sufficiency{State: Insufficient, Stage: StageExplore})
	for _, want := range []string{"read", "grep", "structure", "bash", "conclude"} {
		if toolNamed(set.Tools, want) == nil {
			t.Fatalf("offered tools = %v, missing %q for the investigation stage", toolNames(set.Tools), want)
		}
	}
}

// A read-only investigation terminal verdict must not tell the user that no
// repository change was observed: that is BUILD progress vocabulary. It names
// the missing verdict and the evidence that was actually observed.
func TestReadOnlyInvestigationTerminalSummaryNamesTheVerdictGap(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "Investigate the order flow and conclude SAFE, BUG, or UNRESOLVED.",
	}, ShapeParams{Authority: "fuzz", Intent: "investigate", Facts: RepositoryFacts{Go: true}})
	suff := &Sufficiency{
		State:   Insufficient,
		Stage:   StageExplore,
		Kind:    BlockProgressStalled,
		Missing: []string{"investigation_conclusion"},
	}
	conclusion := terminalRunConclusion(shape, suff, ExecutionState{
		Executed:      true,
		Verifications: []VerificationRecord{{}},
	})
	summary := strings.ToLower(conclusion.Summary)
	if strings.Contains(summary, "no repository change") || strings.Contains(summary, "repository change was") {
		t.Fatalf("read-only summary used BUILD mutation wording: %q", conclusion.Summary)
	}
	if !strings.Contains(summary, "required verdict") {
		t.Fatalf("summary = %q, want the missing investigation verdict", conclusion.Summary)
	}

	buildShape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "fix the parser bug",
	}, ShapeParams{Authority: "build", Intent: "execute", Facts: RepositoryFacts{Go: true}})
	buildSummary := terminalRunConclusion(buildShape, &Sufficiency{
		State: Blocked, Stage: StageBlocked, Kind: BlockProgressStalled,
	}, ExecutionState{}).Summary
	if !strings.Contains(buildSummary, "No repository change was observed") {
		t.Fatalf("build summary = %q, want the existing mutation wording", buildSummary)
	}
}

// A repository-scoped dangerous-bug investigation cannot close its survey
// requirement from one file read plus a structure inventory. One file is a
// broad overview, not a defect survey; a second distinct source surface is the
// minimum frontier before concluding.
func TestDefectInvestigationRequiresTwoDistinctSourceSurfaces(t *testing.T) {
	intent := contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "Investigate src/proxy.go for dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.",
		Targets: []contract.Target{{
			Kind:  contract.TargetPath,
			Value: "src/proxy.go",
		}},
	}
	shape := BuildShape(intent, ShapeParams{
		Authority: "fuzz", Intent: "investigate", Facts: RepositoryFacts{Go: true},
	})
	if !shape.Investigation || !shape.RepositoryScope {
		t.Fatalf("shape = %+v, want repository-scoped investigation", shape)
	}
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-1", "src/proxy.go", "package fzf\n\nfunc runProxy() {}\n"),
	})
	if state.Satisfied("repository_survey", ExecutionState{}) {
		t.Fatalf("one source file satisfied the defect-investigation survey: %+v", state.Items)
	}
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-2", "src/proxy_test.go", "package fzf\n\nfunc TestProxy() {}\n"),
	})
	if !state.Satisfied("repository_survey", ExecutionState{}) {
		t.Fatalf("two distinct source files did not satisfy the survey: %+v", state.Items)
	}
}
