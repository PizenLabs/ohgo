package agent_test

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// modalityTurns pairs a definite change with one check of the given class and
// a final answer. It is the smallest run that can prove a mutation objective;
// the check class is the only variable.
func modalityTurns(class agent.VerificationClass, answer string) []agent.Turn {
	return []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result: agent.Result{
				Text:          "edited",
				Mutates:       true,
				AffectedPaths: []string{"styles.css"},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text:     "verification: PASS",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "verify",
					Check:   contract.CheckAny,
					Class:   class,
				},
			},
		}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: answer}},
			StopReason: ai.StopEndTurn,
		}},
	}
}

// causalTurns reproduces the recorded defect on one target before the change,
// then observes the same target recovering. A coverage success alone no longer
// proves which component was repaired.
func causalTurns(answer string) []agent.Turn {
	return diagnosedTurns(agent.VerificationCoverage,
		agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"}, answer)
}

// diagnosedTurns is the causal form of modalityTurns: a failing observation of
// one target, a change, then a recovery on that same target.
func diagnosedTurns(class agent.VerificationClass, target agent.TargetIdentity, answer string) []agent.Turn {
	return []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text:         "verification: FAIL; .projects__viewport leaves a 657px gap",
				IsError:      true,
				Executes:     true,
				Finished:     true,
				FailureClass: agent.ToolFailureVerification,
				Diagnosis: &agent.VerificationEvidence{
					Command: "verify",
					Check:   contract.CheckAny,
					Class:   class,
					Target:  target,
				},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result: agent.Result{
				Text:          "edited",
				Mutates:       true,
				AffectedPaths: []string{"styles.css"},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text:     "verification: PASS; coverage sampled",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "verify",
					Check:   contract.CheckAny,
					Class:   class,
					Target:  target,
				},
			},
		}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: answer}},
			StopReason: ai.StopEndTurn,
		}},
	}
}

func outcomeObservation(t *testing.T, intent contract.IntentContract) contract.Observation {
	t.Helper()
	best := contract.Observation("")
	for _, requirement := range intent.Verification {
		if requirement.Observation.Rank() > best.Rank() {
			best = requirement.Observation
		}
	}
	return best
}

// The recorded benchmark: a continuity request produced a correct loop fix and
// ran a confidence check. A closed cycle is not enough for "instead of creating
// a gap": the contract must demand sampled coverage, and a loop-only check must
// not complete it even when the prose is careful not to claim otherwise.
func TestContinuityGapRequestRequiresCoverage(t *testing.T) {
	prompt := "I want it to display continuously in a closed loop instead of creating a gap like in the illustration."
	intent := workspace.BuildIntentContract(prompt)
	if intent.Kind != contract.ObjectiveMutation || intent.Ambiguous {
		t.Fatalf("contract = %+v, want a bounded mutation", intent)
	}
	if got := outcomeObservation(t, intent); got != contract.ObserveCoverage {
		t.Fatalf("required observation = %q, want coverage: %+v", got, intent.Verification)
	}

	answer := "The projects row now loops continuously with no gap."
	cases := []struct {
		class agent.VerificationClass
		want  bool
	}{
		{agent.VerificationStatic, false},
		{agent.VerificationTest, false},
		{agent.VerificationBehavioral, false},
		{agent.VerificationMotion, false},
		{agent.VerificationLoop, false},
		{agent.VerificationCoverage, true},
	}
	for _, tc := range cases {
		turns := modalityTurns(tc.class, answer)
		if tc.class == agent.VerificationCoverage {
			turns = causalTurns(answer)
		}
		verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
			Turns:    turns,
			Contract: intent,
		})
		if verdict.Complete() != tc.want {
			t.Fatalf("%s evidence: state=%s reason=%s, want complete=%t",
				tc.class, verdict.State, verdict.Reason, tc.want)
		}
	}
}

// A careful answer cannot substitute for the missing modality. The runtime
// checks the contract, not only the words the model chose.
func TestCarefulProseCannotCompleteAMissingModality(t *testing.T) {
	intent := workspace.BuildIntentContract("I want it to display continuously in a closed loop.")
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    modalityTurns(agent.VerificationStatic, "Implemented the change."),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("a static build completed a continuity objective: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "loop") {
		t.Fatalf("reason = %q, want the missing loop observation named", verdict.Reason)
	}
}

// A stated runtime outcome needs code to have run. A build cannot establish
// that the crash stopped, and the check's own class is what completion reads.
func TestStatedFailureOutcomeRequiresExecution(t *testing.T) {
	intent := workspace.BuildIntentContract("Fix the login so it no longer crashes.")
	if got := outcomeObservation(t, intent); got != contract.ObserveTest {
		t.Fatalf("required observation = %q, want test: %+v", got, intent.Verification)
	}
	for _, tc := range []struct {
		class agent.VerificationClass
		want  bool
	}{
		{agent.VerificationStatic, false},
		{agent.VerificationTest, true},
		{agent.VerificationBehavioral, true},
	} {
		turns := modalityTurns(tc.class, "The login no longer fails.")
		if tc.want {
			target := agent.TargetIdentity{Kind: "command", Primary: "go test ./login"}
			if tc.class == agent.VerificationBehavioral {
				target = agent.TargetIdentity{Kind: "browser", Primary: ".login"}
			}
			turns = diagnosedTurns(tc.class, target, "The login no longer fails.")
		}
		verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
			Turns:    turns,
			Contract: intent,
		})
		if verdict.Complete() != tc.want {
			t.Fatalf("%s evidence: state=%s reason=%s, want complete=%t",
				tc.class, verdict.State, verdict.Reason, tc.want)
		}
	}
}

// A timing or performance requirement has no producing capability. It cannot
// be a mandatory check: withholding completion forever over an observation no
// tool can produce kept every successful fix in NEEDS_REVIEW. The verdict is a
// completion whose limitation names the unmeasured quality, while the claim
// audit still refuses an answer that asserts the timing was measured.
func TestPerformanceRequirementCompletesWithAnExplicitLimitation(t *testing.T) {
	intent := workspace.BuildIntentContract("Fix the scroll so it does not lag.")
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("contract = %+v, want a mutation", intent)
	}
	if got := outcomeObservation(t, intent); got != contract.ObservePerformance {
		t.Fatalf("required observation = %q, want performance: %+v", got, intent.Verification)
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    modalityTurns(agent.VerificationLoop, "The row now loops continuously; timing was not measured."),
		Contract: intent,
	})
	if !verdict.Complete() || verdict.State != agent.CompletionCompletedLimited {
		t.Fatalf("state=%s complete=%v reason=%s, want a limited completion", verdict.State, verdict.Complete(), verdict.Reason)
	}
	if !strings.Contains(strings.ToLower(verdict.Limitation), "performance") {
		t.Fatalf("limitation = %q, want the performance observation named", verdict.Limitation)
	}
	if !verdict.Proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want the behavioral check retained", verdict.Proof)
	}
	classified := agent.ClassifyRunOutcome(nil, agent.CompletionInput{
		Turns:    modalityTurns(agent.VerificationLoop, "The row now loops continuously; timing was not measured."),
		Contract: intent,
	}, false)
	if classified.Verdict != agent.RunCompletedLimited {
		t.Fatalf("verdict = %s (%s), want COMPLETED_LIMITED_VERIFICATION", classified.Verdict, classified.Reason)
	}
}

// An answer that claims the timing was measured is still refused: the
// limitation is what makes the completion honest, not a licence for a claim
// the runtime cannot support.
func TestUnmeasuredPerformanceClaimStillNeedsReview(t *testing.T) {
	intent := workspace.BuildIntentContract("Fix the scroll so it does not lag.")
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: modalityTurns(agent.VerificationLoop,
			"The row now loops continuously and the scroll runs smoothly with no lag."),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("an unmeasured performance claim completed: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "performance") &&
		!strings.Contains(strings.ToLower(verdict.Reason), "timing") {
		t.Fatalf("reason = %q, want the performance claim named", verdict.Reason)
	}
}

// A spatial gap is a rendered-layout property, not a continuity claim. A
// geometry observation establishes it; the answer audit must not require a
// measured cycle merely because the prose says "no gap".
func TestSpatialGapClaimNeedsBehavioralEvidence(t *testing.T) {
	intent := workspace.BuildIntentContract("Fix the cards so there is no gap between them.")
	if got := outcomeObservation(t, intent); got != contract.ObserveBehavioral {
		t.Fatalf("required observation = %q, want behavioral: %+v", got, intent.Verification)
	}
	answer := "The cards now sit flush with no gap."
	for _, tc := range []struct {
		class agent.VerificationClass
		want  bool
	}{
		{agent.VerificationStatic, false},
		{agent.VerificationBehavioral, true},
	} {
		turns := modalityTurns(tc.class, answer)
		if tc.want {
			turns = diagnosedTurns(tc.class,
				agent.TargetIdentity{Kind: "browser", Primary: ".cards"}, answer)
		}
		verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
			Turns:    turns,
			Contract: intent,
		})
		if verdict.Complete() != tc.want {
			t.Fatalf("%s evidence: state=%s reason=%s, want complete=%t",
				tc.class, verdict.State, verdict.Reason, tc.want)
		}
	}
}

// An execution objective can also name a behavioural outcome. Running the
// project is not proof that the carousel loops; the contract must require the
// measured cycle just as the mutation objective does.
func TestExecutionContinuityRequiresAMeasuredCycle(t *testing.T) {
	intent := workspace.BuildIntentContract(
		"Run the site and confirm the projects carousel loops continuously.")
	if intent.Kind != contract.ObjectiveExecution {
		t.Fatalf("contract = %+v, want an execution objective", intent)
	}
	if got := outcomeObservation(t, intent); got != contract.ObserveLoop {
		t.Fatalf("required observation = %q, want loop: %+v", got, intent.Verification)
	}
	executed := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "verify",
		Result: agent.Result{
			Text:     "service ready; check passed",
			Executes: true,
			Finished: true,
			Runtime:  &agent.RuntimeEvidence{Command: "npm run dev", URL: "http://127.0.0.1:3000", PID: 1, Checks: 1},
		},
	}}}}
	answer := "The projects carousel loops continuously."
	for _, tc := range []struct {
		class agent.VerificationClass
		want  bool
	}{
		{agent.VerificationStatic, false},
		{agent.VerificationBehavioral, false},
		{agent.VerificationLoop, true},
	} {
		turns := append(append([]agent.Turn(nil), executed...),
			modalityTurns(tc.class, answer)[1:]...)
		verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{Turns: turns, Contract: intent})
		if verdict.Complete() != tc.want {
			t.Fatalf("%s evidence: state=%s reason=%s, want complete=%t",
				tc.class, verdict.State, verdict.Reason, tc.want)
		}
	}
}
