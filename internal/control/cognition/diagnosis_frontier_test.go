package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func diagnosisShape() TaskShape {
	return BuildShape(contract.IntentContract{
		Objective:           "Fix the gap in the carousel so it loops continuously.",
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		DiagnosisRequired:   true,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveCoverage,
		}},
	}, ShapeParams{Authority: "build"})
}

// Before a stated defect is reproduced, the frontier is exploration and the
// write surface is withheld. A failing browser observation opens the change.
func TestDiagnosisPrecedesMutationSurface(t *testing.T) {
	shape := diagnosisShape()
	// This test isolates the diagnosis boundary from the repository-overview
	// requirement; a real carousel task still needs the overview first.
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil
	tools := []agent.Tool{
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
	}
	before := EvaluateSufficiency(shape, NewEvidenceState(), ExecutionState{}, false)
	if before.Stage != StageExplore {
		t.Fatalf("stage = %s, want explore: %+v", before.Stage, before)
	}
	set := Candidates(shape, NewEvidenceState(), ExecutionState{}, tools, RepositoryFacts{}, before)
	if containsTool(set.Tools, "write") {
		t.Fatalf("write was offered before a diagnosis: %+v", set)
	}
	if !containsTool(set.Tools, "verify") {
		t.Fatalf("verify was withheld before a diagnosis: %+v", set)
	}

	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "verify",
		Result: agent.Result{
			Text:         "verification: FAIL; 657px gap",
			IsError:      true,
			Executes:     true,
			Finished:     true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Command: "verify",
				Class:   agent.VerificationCoverage,
				Target:  agent.TargetIdentity{Kind: "browser", Primary: ".track"},
			},
		},
	}}}}
	execution := SummarizeExecution(turns)
	if !execution.Diagnosed {
		t.Fatalf("execution did not record the diagnosis: %+v", execution)
	}
	after := EvaluateSufficiency(shape, NewEvidenceState(), execution, false)
	if after.Stage != StageAct {
		t.Fatalf("stage after diagnosis = %s, want act: %+v", after.Stage, after)
	}
	set = Candidates(shape, NewEvidenceState(), execution, tools, RepositoryFacts{}, after)
	if !containsTool(set.Tools, "write") {
		t.Fatalf("write was not offered after a diagnosis: %+v", set)
	}
}

// A reference-bound observation scopes the arbitration frontier to the
// components matched against the user's artifact. Without this, a passing
// referenced target stayed behind every other enumerated animation, and the
// sweep manufactured unrelated failures that blocked a settled request.
func TestReferenceBindingScopesCandidateArbitration(t *testing.T) {
	reference := "Screenshot 2026-11-28 at 5.06.31 PM.png"
	shape := diagnosisShape()
	shape.Objective = `Fix the gap in the carousel so it loops continuously. @"` + reference + `"`
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil

	state := ExecutionState{
		Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
			{ID: "target-ticker", Selector: ".ticker__track"},
		},
		FirstMutation: -1,
		Verifications: []VerificationRecord{{
			Position: 1, Class: agent.VerificationCoverage,
			Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
			CandidateID: "target-projects", Reference: reference,
		}},
	}
	// The ticker is enumerated but never bound to the reference. It is not an
	// obligation: the referenced target's pass is compared against the
	// reference image, so the mutation surface stays open for the review.
	suff := EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageAct || len(suff.Missing) != 0 {
		t.Fatalf("referenced passing target stage=%s missing=%v, want the reference review act stage: %+v",
			suff.Stage, suff.Missing, suff)
	}

	// A reference-bound check may name only the rendered selector. It must
	// still scope the frontier instead of falling back to every candidate.
	state.Verifications = []VerificationRecord{{
		Position: 1, Class: agent.VerificationCoverage,
		Target:    agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
		Reference: reference,
	}}
	suff = EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageAct || len(suff.Missing) != 0 {
		t.Fatalf("selector-only reference binding stage=%s missing=%v, want the reference review act stage: %+v",
			suff.Stage, suff.Missing, suff)
	}

	// The same binding on a failing check must still open the mutation
	// surface for that target without requiring the unrelated ticker.
	state.Verifications = nil
	state.Diagnosed = true
	state.DiagnosisTargets = []string{".projects__track"}
	state.Diagnoses = []VerificationRecord{{
		Position: 1, Class: agent.VerificationCoverage,
		Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
		CandidateID: "target-projects", Reference: reference,
	}}
	suff = EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageAct {
		t.Fatalf("referenced failing target stage=%s, want act: %+v", suff.Stage, suff)
	}
}

// A diagnosis of a different observation class is not a second defect target.
// The observed log had one COVERAGE failure on the projects row and MOTION
// failures on unrelated ambient orbs; counting the orbs as defect targets
// withheld the write surface even though the coverage target was unique.
func TestOrthogonalDiagnosisClassDoesNotBlockMutation(t *testing.T) {
	reference := "Screenshot 2026-11-28 at 5.06.31 PM.png"
	shape := diagnosisShape()
	shape.Objective = `Fix the gap in the carousel so it loops continuously. @"` + reference + `"`
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil

	state := ExecutionState{
		Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
			{ID: "target-orb", Selector: ".ambient__orb--one"},
		},
		FirstMutation:    -1,
		Diagnosed:        true,
		DiagnosisTargets: []string{".projects__track", ".ambient__orb--one"},
		Diagnoses: []VerificationRecord{
			{Position: 1, Class: agent.VerificationCoverage,
				Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
				CandidateID: "target-projects", Reference: reference},
			{Position: 2, Class: agent.VerificationMotion,
				Target:      agent.TargetIdentity{Kind: "browser", Primary: ".ambient__orb--one"},
				CandidateID: "target-orb"},
		},
	}
	tools := []agent.Tool{
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageAct {
		t.Fatalf("stage = %s, want act: %+v", suff.Stage, suff)
	}
	set := Candidates(shape, NewEvidenceState(), state, tools, RepositoryFacts{}, suff)
	if !containsTool(set.Tools, "write") {
		t.Fatalf("write withheld by an orthogonal diagnosis class: %+v", set)
	}
}

// A bounded enumeration that passes every observed candidate is not proof the
// defect is absent. The frontier must ask for a narrower target instead of
// reporting "no defect reproduced".
func TestTruncatedEnumerationRequiresNarrowing(t *testing.T) {
	shape := diagnosisShape()
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil

	state := ExecutionState{
		Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
			{ID: "target-ticker", Selector: ".ticker__track"},
		},
		FirstMutation:       -1,
		CandidatesTruncated: true,
		Verifications: []VerificationRecord{
			{Position: 1, Class: agent.VerificationCoverage,
				Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
				CandidateID: "target-projects"},
			{Position: 2, Class: agent.VerificationCoverage,
				Target:      agent.TargetIdentity{Kind: "browser", Primary: ".ticker__track"},
				CandidateID: "target-ticker"},
		},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageExplore {
		t.Fatalf("stage = %s, want explore for a bounded enumeration: %+v", suff.Stage, suff)
	}
	found := false
	for _, missing := range suff.Missing {
		if missing == "candidate_enumeration" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing = %v, want candidate_enumeration", suff.Missing)
	}
	if suff.Kind == BlockNoDefectReproduced {
		t.Fatal("a bounded passing enumeration was treated as no defect")
	}
}

// A reference binding identifies the target inside a bounded enumeration, so
// the truncation no longer makes the passing set inconclusive.
func TestTruncatedEnumerationReferenceNarrows(t *testing.T) {
	reference := "Screenshot 2026-11-28 at 5.06.31 PM.png"
	shape := diagnosisShape()
	shape.Objective = `Fix the gap in the carousel so it loops continuously. @"` + reference + `"`
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil

	state := ExecutionState{
		Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
			{ID: "target-ticker", Selector: ".ticker__track"},
		},
		FirstMutation:       -1,
		CandidatesTruncated: true,
		Verifications: []VerificationRecord{{
			Position: 1, Class: agent.VerificationCoverage,
			Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
			CandidateID: "target-projects", Reference: reference,
		}},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageAct || len(suff.Missing) != 0 {
		t.Fatalf("referenced bounded enumeration stage=%s missing=%v, want the reference review act stage: %+v",
			suff.Stage, suff.Missing, suff)
	}
}

// The live summary reads the targets tool's truncation detail; a resumed task
// restores it from the durable evidence.
func TestTargetTruncationCrossesSummaryAndEvidence(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "targets",
		Result: agent.Result{
			Candidates: []agent.TargetCandidate{{ID: "target-a", Selector: ".a"}},
			Details:    map[string]any{"truncated": true},
		},
	}}}}
	state := SummarizeExecution(turns)
	if !state.CandidatesTruncated {
		t.Fatalf("live summary = %+v, want CandidatesTruncated", state)
	}

	evidence := NewEvidenceState()
	evidence.ObserveOutcome(agent.ToolOutcome{
		ToolName: "targets",
		Result: agent.Result{
			Candidates: []agent.TargetCandidate{{ID: "target-a", Selector: ".a"}},
			Details:    map[string]any{"truncated": true},
		},
	})
	if !evidence.CandidatesTruncated {
		t.Fatalf("evidence = %+v, want CandidatesTruncated", evidence)
	}
	restored := ExecutionFromEvidence(evidence)
	if !restored.CandidatesTruncated {
		t.Fatalf("restored execution = %+v, want the persisted truncation", restored)
	}

	// A candidates-only state is durable evidence; Empty must not let a resume
	// drop the enumeration that the frontier still needs.
	candidatesOnly := NewEvidenceState()
	candidatesOnly.Candidates = []agent.TargetCandidate{{ID: "target-a", Selector: ".a"}}
	if candidatesOnly.Empty() {
		t.Fatal("a candidate-only state reported empty")
	}
}

// The observed site prompt, with the macOS narrow no-break space in the
// screenshot name, must scope the frontier from the first reference-bound
// PASS. The live rerun kept sweeping because the model normalized that space
// to an ordinary one; this test pins the whole path from the real contract
// through the evidence projection.
func TestRealCarouselReferenceConverges(t *testing.T) {
	prompt := "I want it to display continuously in a closed loop instead of creating a gap like in the illustration. @\"Screenshot 2026-11-28 at 5.06.31\u202fPM.png\""
	intent := workspace.BuildIntentContract(prompt)
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if !shape.DiagnosisRequired {
		t.Fatalf("shape = %+v, want a diagnosis obligation", shape)
	}
	if got := requiredObservation(shape); got == "" {
		t.Fatalf("required observation is empty: %+v", shape.Verification)
	}

	evidence := NewEvidenceState()
	// The live run lists the root and reads the entry point before the first
	// check; that is what satisfies repository_overview.
	evidence.ObserveOutcome(agent.ToolOutcome{
		ToolName: "read",
		Args:     map[string]any{"path": "index.html"},
		Result: agent.Result{
			Details: map[string]any{"path": "index.html"},
			Text:    "<!doctype html><html><body><section id=\"projects\"></section></body></html>",
		},
	})
	evidence.ObserveOutcome(agent.ToolOutcome{
		ToolName: "targets",
		Result: agent.Result{Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
			{ID: "target-marquee", Selector: ".marquee__track"},
		}},
	})
	// The model's typed reference normalizes the U+202F to an ASCII space.
	evidence.ObserveOutcome(agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Verifies: true, Executes: true, Finished: true,
			Verification: &agent.VerificationEvidence{
				Class:       agent.VerificationCoverage,
				Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
				CandidateID: "target-projects",
				Reference:   "Screenshot 2026-11-28 at 5.06.31 PM.png",
			},
		},
	})
	execution := ExecutionFromEvidence(evidence)
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if suff.Stage != StageAct || len(suff.Missing) != 0 {
		t.Fatalf("stage=%s missing=%v reasons=%v, want the reference review act stage",
			suff.Stage, suff.Missing, suff.Reasons)
	}
}

// The act stage must name the change as the next action. A model that only
// sees "Sufficient (act)" and a tool list kept reading and verifying after the
// diagnosis until the observation bound closed the task.
func TestRenderStateMutationActNamesTheEdit(t *testing.T) {
	shape := diagnosisShape()
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil
	suff := Sufficiency{State: Sufficient, Stage: StageAct}
	tools := []agent.Tool{
		testTool{name: "edit", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
	}
	rendered := RenderState(shape, NewEvidenceState(), ExecutionState{ToolCalls: 1}, suff, CandidateSet{Tools: tools}, DefaultStateBlockBytes, DefaultStateBlockItems)
	if !strings.Contains(rendered, "apply the requested change now with edit/write") {
		t.Fatalf("state = %q, want the edit named as the next action", rendered)
	}
}

// The first reference-bound check selects the target. A later check that binds
// an unrelated sibling to the same artifact is an observation, not a second
// obligation; otherwise a passing target waits behind the sibling.
func TestFirstReferenceBindingSelectsTheScope(t *testing.T) {
	reference := "Screenshot 2026-11-28 at 5.06.31\u202fPM.png"
	regular := "Screenshot 2026-11-28 at 5.06.31 PM.png"
	shape := diagnosisShape()
	shape.Objective = `Fix the gap in the carousel so it loops continuously. @"` + reference + `"`
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil

	state := ExecutionState{
		Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
			{ID: "target-marquee", Selector: ".marquee__track"},
		},
		FirstMutation: -1,
		Verifications: []VerificationRecord{
			{Position: 1, Class: agent.VerificationCoverage,
				Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
				CandidateID: "target-projects", Reference: regular},
			// A later motion-only check on the marquee is bound to the same
			// artifact; it must not become the second obligation.
			{Position: 2, Class: agent.VerificationMotion,
				Target:      agent.TargetIdentity{Kind: "browser", Primary: ".marquee__track"},
				CandidateID: "target-marquee", Reference: regular},
		},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageAct || len(suff.Missing) != 0 {
		t.Fatalf("stage=%s missing=%v reasons=%v, want the first binding to scope and open the review",
			suff.Stage, suff.Missing, suff.Reasons)
	}
}

// A reference-bound pass is a review, not a terminal no-defect verdict. The
// mutation surface must stay open so the model can compare the reference
// geometry and make the robustness change.
func TestReferenceReviewKeepsWriteOffered(t *testing.T) {
	reference := "Screenshot 2026-11-28 at 5.06.31\u202fPM.png"
	shape := diagnosisShape()
	shape.Objective = `Fix the gap in the carousel so it loops continuously. @"` + reference + `"`
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil

	state := ExecutionState{
		Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
		},
		FirstMutation: -1,
		Verifications: []VerificationRecord{{
			Position: 1, Class: agent.VerificationCoverage,
			Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
			CandidateID: "target-projects", Reference: reference,
		}},
	}
	tools := []agent.Tool{
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), state, false)
	if suff.Stage != StageAct {
		t.Fatalf("stage = %s, want the reference review act stage: %+v", suff.Stage, suff)
	}
	set := Candidates(shape, NewEvidenceState(), state, tools, RepositoryFacts{}, suff)
	if !containsTool(set.Tools, "write") {
		t.Fatalf("write withheld for a reference review: %+v", set)
	}
}

func containsTool(tools []agent.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Name() == name {
			return true
		}
	}
	return false
}

func candidateState(failedProjects, failedTicker bool) ExecutionState {
	state := ExecutionState{
		Candidates: []agent.TargetCandidate{
			{ID: "target-projects", Selector: ".projects__track"},
			{ID: "target-ticker", Selector: ".ticker__track"},
		},
		FirstMutation: -1,
	}
	state.Verifications = append(state.Verifications, VerificationRecord{
		Position: 1, Class: agent.VerificationCoverage,
		Target:      agent.TargetIdentity{Kind: "browser", Primary: ".ticker__track"},
		CandidateID: "target-ticker",
	})
	state.Verifications = append(state.Verifications, VerificationRecord{
		Position: 2, Class: agent.VerificationCoverage,
		Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
		CandidateID: "target-projects",
	})
	if failedTicker {
		state.Diagnosed = true
		state.DiagnosisTargets = append(state.DiagnosisTargets, ".ticker__track")
		state.Diagnoses = append(state.Diagnoses, VerificationRecord{
			Position: 1, Class: agent.VerificationCoverage,
			Target:      agent.TargetIdentity{Kind: "browser", Primary: ".ticker__track"},
			CandidateID: "target-ticker",
		})
	}
	if failedProjects {
		state.Diagnosed = true
		state.DiagnosisTargets = append(state.DiagnosisTargets, ".projects__track")
		state.Diagnoses = append(state.Diagnoses, VerificationRecord{
			Position: 2, Class: agent.VerificationCoverage,
			Target:      agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
			CandidateID: "target-projects",
		})
	}
	return state
}

// The frontier must observe every candidate and accept exactly one failure
// before it offers mutation authority.
func TestCandidateArbitrationControlsTheMutationSurface(t *testing.T) {
	shape := diagnosisShape()
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil
	tools := []agent.Tool{
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
	}

	partial := candidateState(false, false)
	partial.Verifications = partial.Verifications[:1] // only ticker observed; projects missing
	suff := EvaluateSufficiency(shape, NewEvidenceState(), partial, false)
	if suff.Stage != StageExplore || len(suff.Missing) == 0 {
		t.Fatalf("partial candidates stage=%s missing=%v, want explore with the missing candidate", suff.Stage, suff.Missing)
	}
	set := Candidates(shape, NewEvidenceState(), partial, tools, RepositoryFacts{}, suff)
	if containsTool(set.Tools, "write") {
		t.Fatalf("write offered with an unobserved candidate: %+v", set)
	}

	ambiguous := candidateState(true, true)
	suff = EvaluateSufficiency(shape, NewEvidenceState(), ambiguous, false)
	if suff.Stage != StageBlocked || suff.Kind != BlockCandidateAmbiguity {
		t.Fatalf("ambiguous stage=%s kind=%s, want blocked ambiguity: %+v", suff.Stage, suff.Kind, suff)
	}
	set = Candidates(shape, NewEvidenceState(), ambiguous, tools, RepositoryFacts{}, suff)
	if len(set.Tools) != 0 {
		t.Fatalf("tools remained after ambiguous candidates: %+v", set)
	}

	healthy := candidateState(false, false)
	suff = EvaluateSufficiency(shape, NewEvidenceState(), healthy, false)
	if suff.Stage != StageBlocked || suff.Kind != BlockNoDefectReproduced {
		t.Fatalf("healthy candidates stage=%s kind=%s, want no-defect block: %+v", suff.Stage, suff.Kind, suff)
	}

	unique := candidateState(true, false) // projects fails, ticker healthy
	suff = EvaluateSufficiency(shape, NewEvidenceState(), unique, false)
	if suff.Stage != StageAct {
		t.Fatalf("unique failing candidate stage=%s, want act: %+v", suff.Stage, suff)
	}
	set = Candidates(shape, NewEvidenceState(), unique, tools, RepositoryFacts{}, suff)
	if !containsTool(set.Tools, "write") {
		t.Fatalf("write withheld after unique diagnosis: %+v", set)
	}
}

func baselineShape() TaskShape {
	return BuildShape(contract.IntentContract{
		Objective:           "Add some smooth motion effects.",
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		BaselineRequired:    true,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveMotion,
		}},
	}, ShapeParams{Authority: "build"})
}

// A requested addition needs the target observed lacking the behavior before
// the change. A passing motion sample of an animation that already existed is
// not a baseline, so the write surface stays closed.
func TestBaselinePrecedesMutationSurface(t *testing.T) {
	shape := baselineShape()
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil
	tools := []agent.Tool{
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
	}
	before := EvaluateSufficiency(shape, NewEvidenceState(), ExecutionState{}, false)
	if before.Stage != StageExplore {
		t.Fatalf("stage = %s, want explore: %+v", before.Stage, before)
	}
	set := Candidates(shape, NewEvidenceState(), ExecutionState{}, tools, RepositoryFacts{}, before)
	if containsTool(set.Tools, "write") {
		t.Fatalf("write was offered before a baseline: %+v", set)
	}
	if !containsTool(set.Tools, "verify") {
		t.Fatalf("verify was withheld before a baseline: %+v", set)
	}

	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "verify",
		Result: agent.Result{
			Text:         "verification: FAIL; no movement",
			IsError:      true,
			Executes:     true,
			Finished:     true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Command: "verify",
				Class:   agent.VerificationMotion,
				Target:  agent.TargetIdentity{Kind: "browser", Primary: ".track"},
			},
		},
	}}}}
	execution := SummarizeExecution(turns)
	after := EvaluateSufficiency(shape, NewEvidenceState(), execution, false)
	if after.Stage != StageAct {
		t.Fatalf("stage after baseline = %s, want act: %+v", after.Stage, after)
	}
	set = Candidates(shape, NewEvidenceState(), execution, tools, RepositoryFacts{}, after)
	if !containsTool(set.Tools, "write") {
		t.Fatalf("write was not offered after a baseline: %+v", set)
	}
}

// A baseline observed after the edit cannot prove what the pre-change state
// was. The run must stop and report the unattributable addition instead of
// re-observing the same target.
func TestBaselineObservedAfterMutationBlocksAttribution(t *testing.T) {
	shape := baselineShape()
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "write",
			Result:   agent.Result{Text: "wrote", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text:         "verification: FAIL; no movement",
				IsError:      true,
				Executes:     true,
				Finished:     true,
				FailureClass: agent.ToolFailureVerification,
				Diagnosis: &agent.VerificationEvidence{
					Command: "verify",
					Class:   agent.VerificationMotion,
					Target:  agent.TargetIdentity{Kind: "browser", Primary: ".track"},
				},
			},
		}}},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), SummarizeExecution(turns), false)
	if suff.Stage != StageBlocked {
		t.Fatalf("stage = %s, want blocked after a post-change baseline: %+v", suff.Stage, suff)
	}
	if !strings.Contains(strings.ToLower(strings.Join(suff.Reasons, " ")), "cannot be attributed") {
		t.Fatalf("reasons = %v, want the attribution failure named", suff.Reasons)
	}
}
