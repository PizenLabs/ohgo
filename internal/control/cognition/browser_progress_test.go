package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func browserTurn(id, operation, url, text string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "browser_live",
		Args:     map[string]any{"operation": operation, "url": url},
		Result: agent.Result{
			Text: text,
			Details: map[string]any{
				"operation": operation,
				"url":       url,
			},
		},
	}}}
}

// A rendered-page observation is evidence the projector can use. Treating it
// as an unknown diagnostic made a run that opened and observed a real page
// accumulate zero novelty and get parked as stalled before it could interact.
func TestBrowserObservationIsNovelEvidence(t *testing.T) {
	state := NewEvidenceState()
	shape := TaskShape{}
	first := browserTurn("b1", "open", "http://127.0.0.1:8734/", "title: Portfolio")
	if observed, novel := state.ObserveTurns(shape, []agent.Turn{first}); observed != 1 || novel != 1 {
		t.Fatalf("first browser observation = observed:%d novel:%d, want 1/1", observed, novel)
	}
	// Re-observing the same page is a fact but not a new one.
	same := browserTurn("b2", "open", "http://127.0.0.1:8734/", "title: Portfolio")
	if observed, novel := state.ObserveTurns(shape, []agent.Turn{first, same}); observed != 1 || novel != 0 {
		t.Fatalf("repeated browser observation = observed:%d novel:%d, want 1/0", observed, novel)
	}
	// A post-interaction state differs, so it is new evidence.
	changed := browserTurn("b3", "open", "http://127.0.0.1:8734/", "title: Portfolio\nmenu: open")
	if observed, novel := state.ObserveTurns(shape, []agent.Turn{first, same, changed}); observed != 1 || novel != 1 {
		t.Fatalf("changed browser observation = observed:%d novel:%d, want 1/1", observed, novel)
	}
}

// A dispatched interaction is progress; an identical repeated assertion
// failure is the one browser outcome that cannot change the next decision.
func TestBrowserInteractionProgressClassifiesOutcomes(t *testing.T) {
	act := agent.ToolOutcome{ToolName: "browser_live", Result: agent.Result{
		Text:    "act click on #nav-toggle dispatched",
		Details: map[string]any{"operation": "act"},
	}}
	if !browserInteractionProgress(act) {
		t.Fatal("a dispatched interaction did not count as progress")
	}
	firstFailure := agent.ToolOutcome{ToolName: "browser_live", Result: agent.Result{
		Text:    "ASSERT FAIL",
		IsError: true,
		Details: map[string]any{"operation": "assert"},
	}}
	if !browserInteractionProgress(firstFailure) {
		t.Fatal("a first assertion failure did not count as new evidence")
	}
	repeated := agent.ToolOutcome{ToolName: "browser_live", Result: agent.Result{
		Text:    "ASSERT FAIL",
		IsError: true,
		Details: map[string]any{"operation": "assert", "repeat": 2},
	}}
	if browserInteractionProgress(repeated) {
		t.Fatal("an identical repeated failure kept the run alive")
	}
}

// Stateful source mutation adds a projection requirement that only an
// interaction-modality assertion can satisfy. A browser open (page modality)
// satisfies generic verification but must not close the action surface before
// the click/assert transition is observed.
func TestStatefulUISourceKeepsProjectionOpenForInteraction(t *testing.T) {
	shape := bareFileShape()
	state := NewEvidenceState()
	mutation := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "write-1", ToolName: "write",
		Args: map[string]any{"path": "changelog.json"},
		Result: agent.Result{
			Text: "wrote", Mutates: true, AffectedPaths: []string{"changelog.json"},
			Details: map[string]any{
				"path": "changelog.json",
				"diff": "@@ -0,0 +1,1 @@\n+button.addEventListener('click', () => { document.body.classList.toggle('active'); });\n",
			},
		},
	}}}
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-1", "changelog.json", "{}"),
		mutation,
	})
	execution := ExecutionFromEvidence(state)
	if !missingRequirement(state, execution, "interaction_verification") {
		t.Fatal("a mutation adding a click handler did not require an interaction assertion")
	}
	if suff := evaluateSufficiency(shape, state, execution, false); suff.Stage != StageVerify ||
		!containsString(suff.Missing, "interaction_verification") {
		t.Fatalf("stage = %q missing = %v, want StageVerify waiting on interaction_verification",
			suff.Stage, suff.Missing)
	}

	pageOpen := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "open-1", ToolName: "browser_live",
		Args: map[string]any{"operation": "open", "url": "http://127.0.0.1:8080/"},
		Result: agent.Result{
			Text:     "title: Portfolio",
			Verifies: true,
			Details:  map[string]any{"operation": "open", "url": "http://127.0.0.1:8080/"},
			Verification: &agent.VerificationEvidence{
				Command: "browser_live open", Check: contract.CheckAny, Class: agent.VerificationBehavioral,
				Target: agent.TargetIdentity{Kind: "browser", Primary: "http://127.0.0.1:8080/", Modality: "page"},
			},
		},
	}}}
	state.ObserveTurns(shape, []agent.Turn{pageOpen})
	execution = ExecutionFromEvidence(state)
	if !missingRequirement(state, execution, "interaction_verification") {
		t.Fatal("a page-open observation closed the interaction requirement")
	}

	interactionAssert := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "assert-1", ToolName: "browser_live",
		Args: map[string]any{"operation": "assert", "selector": "#filter-all", "kind": "attr_equals", "expected": "all"},
		Result: agent.Result{
			Text:     "ASSERT PASS attr_equals #filter-all: observed \"all\" matches expectation \"all\"",
			Verifies: true,
			Details:  map[string]any{"operation": "assert", "selector": "#filter-all", "kind": "attr_equals", "expected": "all", "verdict": "PASS"},
			Verification: &agent.VerificationEvidence{
				Command: "browser_live assert", Check: contract.CheckAny, Class: agent.VerificationBehavioral,
				Target: agent.TargetIdentity{Kind: "browser", Primary: "#filter-all", Modality: "interaction"},
			},
		},
	}}}
	state.ObserveTurns(shape, []agent.Turn{interactionAssert})
	execution = ExecutionFromEvidence(state)
	if missingRequirement(state, execution, "interaction_verification") {
		t.Fatalf("an interaction assertion did not satisfy the interaction requirement: %+v", execution.Verifications)
	}
}

// An execution-only interaction request has the same act→assert obligation as
// a mutation that adds a stateful UI control. Opening the page is behavioral
// evidence with page modality; it must not satisfy the interaction proof.
func TestExecutionInteractionRequestWaitsForInteractionAssertion(t *testing.T) {
	shape := TaskShape{
		Kind: contract.ObjectiveExecution,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveInteraction,
		}},
	}
	state := NewEvidenceState()
	pageOpen := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "open-1", ToolName: "browser_live",
		Args: map[string]any{"operation": "open", "url": "http://127.0.0.1:8123/"},
		Result: agent.Result{
			Text:     "title: Racing",
			Verifies: true,
			Details:  map[string]any{"operation": "open", "url": "http://127.0.0.1:8123/"},
			Verification: &agent.VerificationEvidence{
				Command: "browser_live open", Check: contract.CheckAny, Class: agent.VerificationBehavioral,
				Target: agent.TargetIdentity{Kind: "browser", Primary: "http://127.0.0.1:8123/", Modality: "page"},
			},
		},
	}}}
	state.ObserveTurns(shape, []agent.Turn{pageOpen})
	execution := ExecutionFromEvidence(state)
	if suff := evaluateSufficiency(shape, state, execution, false); suff.Stage != StageVerify ||
		!containsString(suff.Missing, "verification:interaction") {
		t.Fatalf("stage = %q missing = %v, want StageVerify waiting on verification:interaction",
			suff.Stage, suff.Missing)
	}

	interactionAssert := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "assert-1", ToolName: "browser_live",
		Args: map[string]any{"operation": "assert", "selector": "#hud", "kind": "visible"},
		Result: agent.Result{
			Text:     "ASSERT PASS visible #hud",
			Verifies: true,
			Details:  map[string]any{"operation": "assert", "selector": "#hud", "kind": "visible", "verdict": "PASS"},
			Verification: &agent.VerificationEvidence{
				Command: "browser_live assert", Check: contract.CheckAny, Class: agent.VerificationBehavioral,
				Target: agent.TargetIdentity{Kind: "browser", Primary: "#hud", Modality: "interaction"},
			},
		},
	}}}
	state.ObserveTurns(shape, []agent.Turn{interactionAssert})
	execution = ExecutionFromEvidence(state)
	if suff := evaluateSufficiency(shape, state, execution, false); suff.Stage != StageComplete {
		t.Fatalf("stage = %q missing = %v, want StageComplete after interaction assertion",
			suff.Stage, suff.Missing)
	}
}

// A passed browser assertion is a check after the change, exactly like a
// verify plan. The sufficiency evaluator credits it from the raw turns, but
// the projector reads ExecutionFromEvidence, which only sees verification
// items persisted in EvidenceState. Without recording the item, a run that
// proved the state transition still stalled at "missing: verification".
func TestBrowserAssertionIsPersistedAsVerificationEvidence(t *testing.T) {
	shape := bareFileShape()
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-1", "changelog.json", "{}"),
		mutationTurn("edit-1", "changelog.json"),
		{Results: []agent.ToolOutcome{{
			CallID:   "assert-1",
			ToolName: "browser_live",
			Args:     map[string]any{"operation": "assert", "selector": "#projects", "kind": "attr_equals", "expected": "all"},
			Result: agent.Result{
				Text:     "ASSERT PASS attr_equals #projects: observed \"all\" matches expectation \"all\"",
				Verifies: true,
				Details: map[string]any{
					"operation": "assert", "selector": "#projects", "kind": "attr_equals",
					"expected": "all", "verdict": "PASS",
				},
				Verification: &agent.VerificationEvidence{
					Command: "browser_live assert",
					Check:   contract.CheckAny,
					Class:   agent.VerificationBehavioral,
					Target: agent.TargetIdentity{
						Kind: "browser", Primary: "#projects", Modality: "interaction",
					},
				},
			},
		}}},
	})
	execution := ExecutionFromEvidence(state)
	if len(execution.Verifications) == 0 || !execution.VerifiedAfterMutation {
		t.Fatalf("browser assertion was not recorded as verification after the change: %+v", execution)
	}
	if missingRequirement(state, execution, "verification") {
		t.Fatalf("the verification requirement stayed missing after a browser assertion: %+v", execution)
	}
}

// A geometry check after the change is not an interaction observation. The
// sufficiency frontier must keep asking for the state transition instead of
// closing the verification stage on layout evidence.
func TestGeometryCheckDoesNotSatisfyInteractionObservation(t *testing.T) {
	shape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveInteraction,
		}},
	}
	rendered := ExecutionState{
		Mutated:      true,
		LastMutation: 1,
		Verifications: []VerificationRecord{{
			Position: 2,
			Class:    agent.VerificationBehavioral,
			Target:   agent.TargetIdentity{Kind: "browser", Primary: "#nav-toggle", Modality: "geometry"},
		}},
	}
	if required, missing := unsatisfiedObservation(shape, rendered); !missing || required != contract.ObserveInteraction {
		t.Fatalf("geometry satisfied interaction: required=%q missing=%v", required, missing)
	}
	interacted := rendered
	interacted.Verifications = []VerificationRecord{{
		Position: 2,
		Class:    agent.VerificationBehavioral,
		Target:   agent.TargetIdentity{Kind: "browser", Primary: "#nav-toggle", Modality: "interaction"},
	}}
	if required, missing := unsatisfiedObservation(shape, interacted); missing {
		t.Fatalf("a real transition left %q missing", required)
	}
}

// Requirement rehydration: a paused browser task's interaction requirement is
// derived from durable mutation evidence, so `continue` cannot silently drop it
// and complete on a static syntax check alone.
func TestInteractionRequirementSurvivesResumeRearm(t *testing.T) {
	state := NewEvidenceState()
	state.Items = []EvidenceItem{{
		ID:     "mutation:js/game.js",
		Status: StatusKnown,
		Value:  "+button.addEventListener('click', () => { running = !running; });",
	}}
	shape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}
	state.ensureRequirements(shape)
	if !state.Requires("interaction_verification") {
		t.Fatal("stateful UI mutation did not require interaction verification")
	}
	state.RearmAfterResume()
	if state.Requires("interaction_verification") {
		t.Fatal("test setup: rearm did not clear derived requirements")
	}
	state.ensureRequirements(shape)
	if !state.Requires("interaction_verification") {
		t.Fatal("interaction verification was lost after resume rearm")
	}
}

// A declared scripted interaction check (verify kind=script,
// assertion=interaction) is persisted as verification evidence whose target
// is Kind "script", Modality "interaction". It satisfies the interaction
// frontier and acceptance ledger exactly like the browser tool's post-act
// assertion, while remaining labeled by its distinct target family.
func TestScriptedInteractionEvidenceSatisfiesInteractionRequirement(t *testing.T) {
	shape := interactionMutationShape()
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{mutationTurn("edit-1", "js/search.js")})
	execution := ExecutionFromEvidence(state)
	if required, missing := unsatisfiedObservation(shape, execution); !missing || required != contract.ObserveInteraction {
		t.Fatalf("pre-script frontier = required:%q missing:%v, want interaction", required, missing)
	}

	scriptTurn := agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   "script-1",
		ToolName: "verify",
		Args:     map[string]any{"checks": []any{map[string]any{"kind": "script", "assertion": "interaction"}}},
		Result: agent.Result{
			Text:     "verification: PASS",
			Executes: true,
			Finished: true,
			Verifies: true,
			Details:  map[string]any{"assertion": "interaction"},
			Verification: &agent.VerificationEvidence{
				Command: "node verify.mjs",
				Check:   contract.CheckAny,
				Class:   agent.VerificationBehavioral,
				Target: agent.TargetIdentity{
					Kind: "script", Primary: "/", Modality: "interaction",
					Supporting: "scripted interaction assertion (script exit status)",
				},
			},
		},
	}}}
	state.ObserveTurns(shape, []agent.Turn{scriptTurn})
	execution = ExecutionFromEvidence(state)
	if required, missing := unsatisfiedObservation(shape, execution); missing {
		t.Fatalf("scripted interaction evidence left %q missing: %+v", required, execution.Verifications)
	}
	ledger := AcceptanceLedger(shape, execution, state)
	interaction, ok := criterionByKey(ledger, "verification:interaction")
	if !ok || interaction.Status != ProofSatisfied || !strings.Contains(interaction.Evidence, "interaction") {
		t.Fatalf("scripted interaction criterion = %+v, want satisfied", interaction)
	}
}
