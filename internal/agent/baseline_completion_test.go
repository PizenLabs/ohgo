package agent_test

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

var projectsMotion = agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"}

func failedMotion(target agent.TargetIdentity) agent.ToolOutcome {
	return agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Text:         "verification: FAIL; no movement",
			IsError:      true,
			Executes:     true,
			Finished:     true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Command: "verify",
				Check:   contract.CheckAny,
				Class:   agent.VerificationMotion,
				Target:  target,
			},
		},
	}
}

func passedMotion(target agent.TargetIdentity) agent.ToolOutcome {
	return agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Text:     "verification: PASS; motion sampled",
			Executes: true,
			Finished: true,
			Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command: "verify",
				Check:   contract.CheckAny,
				Class:   agent.VerificationMotion,
				Target:  target,
			},
		},
	}
}

func editTurn() agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		ToolName: "edit",
		Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
	}}}
}

func answer(text string) agent.Turn {
	return agent.Turn{Assistant: ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}}
}

func baselineIntent(t *testing.T) contract.IntentContract {
	t.Helper()
	intent := workspace.BuildIntentContract(
		"I want to change the main color to red and add some smooth motion effects.")
	if intent.Kind != contract.ObjectiveMutation || !intent.BaselineRequired {
		t.Fatalf("intent = %+v, want an additive behavioral mutation", intent)
	}
	return intent
}

// A journal opened at the baseline check must not move the mutation before
// that baseline. The explicit edit is the authoritative change position; the
// journal supplies its paths, not an earlier potential-mutation boundary.
func TestJournalBoundaryAtTheBaselineDoesNotPrecedeAnExplicitEdit(t *testing.T) {
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{{ToolName: "read", Result: agent.Result{Text: "read"}}}},
			{Results: []agent.ToolOutcome{failedMotion(projectsMotion)}},
			editTurn(),
			{Results: []agent.ToolOutcome{passedMotion(projectsMotion)}},
			answer("Added the motion effect."),
		},
		Contract: baselineIntent(t),
		Mutations: agent.MutationProvenance{
			Captured:        true,
			HasOutcomeIndex: true,
			OutcomeIndex:    1,
			Changes:         []agent.MutationChange{{Path: "styles.css"}},
		},
	})
	if !verdict.Complete() {
		t.Fatalf("the journal boundary moved the change before its baseline: %s", verdict.Reason)
	}
}

// A baseline on a static element is not out of scope just because `targets`
// enumerated only animated components. That enumeration is a discovery hint;
// without a reference or named topic it cannot exclude the element the model
// deliberately made move.
func TestBaselineOnAStaticTargetOutsideAnimatedCandidates(t *testing.T) {
	target := agent.TargetIdentity{
		Kind: "browser", Modality: "motion", Primary: ".hero__intro", Viewport: "1280x800",
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{{
				ToolName: "targets",
				Result: agent.Result{Candidates: []agent.TargetCandidate{{
					ID: "orb", Selector: ".ambient__orb--one", Role: "animated element",
				}}},
			}}},
			{Results: []agent.ToolOutcome{failedMotion(target)}},
			editTurn(),
			{Results: []agent.ToolOutcome{passedMotion(target)}},
			answer("Added the motion effect."),
		},
		Contract: baselineIntent(t),
	})
	if !verdict.Complete() {
		t.Fatalf("a static baseline outside the animated candidates was rejected: %s", verdict.Reason)
	}
}

// The recorded false positive: a color-only change followed by a passing
// motion sample of an animation that already existed. Post-change behavior is
// not evidence that the requested motion was added.
func TestExistingMotionCannotSatisfyAnAddedMotionRequest(t *testing.T) {
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			editTurn(),
			{Results: []agent.ToolOutcome{passedMotion(projectsMotion)}},
			answer("Updated the main accent color to red. No additional motion effects were introduced."),
		},
		Contract: baselineIntent(t),
	})
	if verdict.Complete() {
		t.Fatalf("pre-existing motion completed the addition: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "lacking") {
		t.Fatalf("reason = %q, want the missing pre-change baseline named", verdict.Reason)
	}
	if verdict.Proof.BehaviorVerified || verdict.Proof.Tier != agent.ProofImplemented {
		t.Fatalf("proof = %+v, want the unattributed behavior downgraded to IMPLEMENTED", verdict.Proof)
	}
}

// The same target observed without the requested behavior before the change
// and with it afterwards is the causal evidence an addition needs.
// A shell mutation whose path the command text never names is attributed by
// the journal. The journal's own position must place it after the baseline
// observation, even when the turn list completion sees has been compacted.
func TestJournalProvenanceOrdersTheMutationAfterTheBaseline(t *testing.T) {
	shell := agent.Turn{Results: []agent.ToolOutcome{{
		ToolName: "bash",
		Result:   agent.Result{Text: "rewrote the palette", Executes: true, Finished: true},
	}}}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{failedMotion(projectsMotion)}},
			shell,
			{Results: []agent.ToolOutcome{passedMotion(projectsMotion)}},
			answer("Added the requested motion effect and updated the palette."),
		},
		Contract: baselineIntent(t),
		Mutations: agent.MutationProvenance{
			Captured:        true,
			HasOutcomeIndex: true,
			OutcomeIndex:    1,
			Changes:         []agent.MutationChange{{Path: "styles.css"}},
		},
	})
	if !verdict.Complete() {
		t.Fatalf("the journal mutation was ordered before its baseline: %s", verdict.Reason)
	}
}

func TestBaselineOnTheSameTargetProvesTheAddition(t *testing.T) {
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{failedMotion(projectsMotion)}},
			editTurn(),
			{Results: []agent.ToolOutcome{passedMotion(projectsMotion)}},
			answer("Added a motion effect to the projects row."),
		},
		Contract: baselineIntent(t),
	})
	if !verdict.Complete() {
		t.Fatalf("a baseline and recovery on the same target did not complete: %s", verdict.Reason)
	}
}

// A baseline on one component and a pass on another proves only that some
// target moved, not that the requested component gained the behavior.
func TestBaselineAndRecoveryMustNameTheSameTarget(t *testing.T) {
	other := agent.TargetIdentity{Kind: "browser", Primary: ".ticker__track"}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{failedMotion(projectsMotion)}},
			editTurn(),
			{Results: []agent.ToolOutcome{passedMotion(other)}},
			answer("Added the requested motion effect."),
		},
		Contract: baselineIntent(t),
	})
	if verdict.Complete() {
		t.Fatalf("a different target completed the addition: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "same target") {
		t.Fatalf("reason = %q, want the target mismatch named", verdict.Reason)
	}
}

// A layout-alignment defect whose geometry failure and recovery name the same
// targets is a verifiable objective. The request names no file, but it is not
// ambiguous: the rendered geometry is the oracle.
func TestLayoutAlignmentObjectiveCompletesWithGeometry(t *testing.T) {
	target := agent.TargetIdentity{
		Kind:    "browser",
		Primary: ".projects .section-heading,.projects__viewport",
	}
	failed := agent.ToolOutcome{ToolName: "verify", Result: agent.Result{
		Text: "verification: FAIL; viewport does not align", IsError: true,
		FailureClass: agent.ToolFailureVerification,
		Diagnosis:    &agent.VerificationEvidence{Class: agent.VerificationBehavioral, Target: target},
	}}
	passed := agent.ToolOutcome{ToolName: "verify", Result: agent.Result{
		Text: "verification: PASS; geometry aligned", Verifies: true,
		Verification: &agent.VerificationEvidence{Class: agent.VerificationBehavioral, Target: target},
	}}
	contract := workspace.BuildIntentContract("currently the project display part is stuck to the screen edge, I want it to be adjusted symmetrically with the website")
	if contract.Ambiguous || !contract.BehavioralObjective {
		t.Fatalf("layout contract = ambiguous:%v behavioral:%v", contract.Ambiguous, contract.BehavioralObjective)
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{failed}},
			editTurn(),
			{Results: []agent.ToolOutcome{passed}},
			answer("Completed: centered the projects display within the website column.\n\nVerified: the alignment check passed.\n\nLimitation: the continuous scrolling animation was not motion-sampled in this check, so seamless looping is not established."),
		},
		Contract: contract,
	})
	if !verdict.Complete() {
		t.Fatalf("layout completion = state=%s reason=%s", verdict.State, verdict.Reason)
	}
}

// A failed check is negative evidence, not a passing one. An answer that claims
// the requested motion was verified must not complete on the same record that
// observed it failing.
func TestFailedCheckCannotBackAPositiveMotionClaim(t *testing.T) {
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: []agent.Turn{
			{Results: []agent.ToolOutcome{failedMotion(projectsMotion)}},
			editTurn(),
			answer("Added the requested smooth motion effect to the projects row; verified and smooth."),
		},
		Contract: baselineIntent(t),
	})
	if verdict.Complete() {
		t.Fatalf("a failed check completed a positive motion claim: %+v", verdict)
	}
	if verdict.Proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want behavioral verification refused", verdict.Proof)
	}
}
