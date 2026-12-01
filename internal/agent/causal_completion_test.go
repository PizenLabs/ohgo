package agent_test

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func causalContract() contract.IntentContract {
	return contract.IntentContract{
		Objective:           "Fix the gap in the carousel so it loops continuously.",
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		DiagnosisRequired:   true,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveCoverage,
		}},
	}
}

func failedCoverage(target agent.TargetIdentity) agent.ToolOutcome {
	return agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Text:         "verification: FAIL; target leaves a gap",
			IsError:      true,
			Executes:     true,
			Finished:     true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Command: "verify",
				Check:   contract.CheckAny,
				Class:   agent.VerificationCoverage,
				Target:  target,
			},
		},
	}
}

func passedCoverage(target agent.TargetIdentity) agent.ToolOutcome {
	return agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Text:     "verification: PASS; coverage sampled",
			Executes: true,
			Finished: true,
			Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command: "verify",
				Check:   contract.CheckAny,
				Class:   agent.VerificationCoverage,
				Target:  target,
			},
		},
	}
}

func causalRun(pre []agent.TargetIdentity, post agent.TargetIdentity, unrelatedFailure bool) []agent.Turn {
	var diagnosis []agent.ToolOutcome
	for _, target := range pre {
		diagnosis = append(diagnosis, failedCoverage(target))
	}
	turns := []agent.Turn{
		{Results: diagnosis},
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
	}
	if unrelatedFailure {
		turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{
			failedCoverage(agent.TargetIdentity{Kind: "browser", Primary: ".ticker__track"}),
		}})
	}
	turns = append(turns,
		agent.Turn{Results: []agent.ToolOutcome{passedCoverage(post)}},
		agent.Turn{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The carousel now loops continuously with no gap."}},
			StopReason: ai.StopEndTurn,
		}},
	)
	return turns
}

var carousel = agent.TargetIdentity{Kind: "browser", Primary: ".carousel__track"}
var ticker = agent.TargetIdentity{Kind: "browser", Primary: ".ticker__track"}

// A defect completion needs the full causal chain: the same target failed
// before the change and recovered after it.
func TestCausalCompletionRequiresSameTargetBeforeAndAfter(t *testing.T) {
	cases := []struct {
		name             string
		pre              []agent.TargetIdentity
		post             agent.TargetIdentity
		unrelatedFailure bool
		want             bool
		reasonContains   string
	}{
		{
			name: "correct target",
			pre:  []agent.TargetIdentity{carousel},
			post: carousel,
			want: true,
		},
		{
			name:           "wrong target",
			pre:            []agent.TargetIdentity{ticker},
			post:           carousel,
			want:           false,
			reasonContains: "same target",
		},
		{
			name:           "no reproduction",
			post:           carousel,
			want:           false,
			reasonContains: "reproduce",
		},
		{
			name:           "multiple plausible targets",
			pre:            []agent.TargetIdentity{carousel, ticker},
			post:           carousel,
			want:           false,
			reasonContains: "multiple distinct targets",
		},
		{
			name:             "unrelated target still imperfect",
			pre:              []agent.TargetIdentity{carousel},
			post:             carousel,
			unrelatedFailure: true,
			want:             true,
		},
		{
			name:           "targetless success",
			pre:            []agent.TargetIdentity{carousel},
			post:           agent.TargetIdentity{},
			want:           false,
			reasonContains: "did not identify a target",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
				Turns:    causalRun(tc.pre, tc.post, tc.unrelatedFailure),
				Contract: causalContract(),
			})
			if verdict.Complete() != tc.want {
				t.Fatalf("state=%s reason=%s, want complete=%t", verdict.State, verdict.Reason, tc.want)
			}
			if !tc.want && tc.reasonContains != "" &&
				!strings.Contains(strings.ToLower(verdict.Reason), strings.ToLower(tc.reasonContains)) {
				t.Fatalf("reason = %q, want %q", verdict.Reason, tc.reasonContains)
			}
		})
	}
}

// A healthy target that passes before the change is not a reproduction. The
// model cannot repair an unrelated component and call the user's defect fixed.
func TestHealthyWrongTargetIsNotAReproduction(t *testing.T) {
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{passedCoverage(ticker)}},
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited ticker", Mutates: true, AffectedPaths: []string{"ticker.css"}},
		}}},
		{Results: []agent.ToolOutcome{passedCoverage(ticker)}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The ticker now loops continuously."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: causalContract(),
	})
	if verdict.Complete() {
		t.Fatalf("a healthy wrong target completed the defect: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "reproduce") {
		t.Fatalf("reason = %q, want the missing reproduction named", verdict.Reason)
	}
}

// Widening the tolerance between the diagnosis and the recovery is not a
// repair. The target identity includes the claim's threshold.
func TestLoosenedThresholdIsNotTheSameTarget(t *testing.T) {
	strict := agent.TargetIdentity{
		Kind: "browser", Primary: ".carousel__track",
		Supporting: "tolerance=2,maxGap=0",
	}
	loose := agent.TargetIdentity{
		Kind: "browser", Primary: ".carousel__track",
		Supporting: "tolerance=2,maxGap=32",
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    causalRun([]agent.TargetIdentity{strict}, loose, false),
		Contract: causalContract(),
	})
	if verdict.Complete() {
		t.Fatalf("a widened threshold completed the defect: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "same target") {
		t.Fatalf("reason = %q, want the target mismatch named", verdict.Reason)
	}
}

// A component the user explicitly excluded cannot be the recovery, even when
// the failing and passing checks name it consistently.
func TestExcludedTargetCannotBeTheRecovery(t *testing.T) {
	intent := causalContract()
	intent.Objective = "Fix the projects row; the ticker is already correct; do not change it."
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    causalRun([]agent.TargetIdentity{ticker}, ticker, false),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("an excluded target completed: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "excluded") {
		t.Fatalf("reason = %q, want the exclusion named", verdict.Reason)
	}

	// The same exclusion does not block the requested target.
	verdict = agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    causalRun([]agent.TargetIdentity{carousel}, carousel, false),
		Contract: intent,
	})
	if !verdict.Complete() {
		t.Fatalf("the requested target was blocked by an unrelated exclusion: %s", verdict.Reason)
	}
}

func referenceContract() contract.IntentContract {
	intent := causalContract()
	intent.Objective = `Fix the projects row so it loops continuously without a gap. @"reference.png"`
	intent.Grounding = &contract.IntentGrounding{
		Action:         contract.GroundingMutate,
		MutationIntent: true,
		Entities: []contract.Entity{{
			Kind: contract.EntityTopic, Value: "projects",
		}},
	}
	return intent
}

func candidateTurn() agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		ToolName: "targets",
		Result: agent.Result{
			Text:     "targets: 2 candidate(s)",
			Finished: true,
			Candidates: []agent.TargetCandidate{
				{ID: "target-ticker", Selector: ".ticker__track", Label: "ticker track", Role: "animated row"},
				{ID: "target-projects", Selector: ".projects__track", Label: "projects track", Role: "animated row"},
			},
		},
	}}}
}

func bound(turn agent.Turn, candidate, reference string) agent.Turn {
	for i := range turn.Results {
		out := &turn.Results[i]
		if out.Result.Verification != nil {
			out.Result.Verification.CandidateID = candidate
			out.Result.Verification.Reference = reference
		}
		if out.Result.Diagnosis != nil {
			out.Result.Diagnosis.CandidateID = candidate
			out.Result.Diagnosis.Reference = reference
		}
	}
	return turn
}

var projectsTarget = agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"}

func referenceRun() []agent.Turn {
	turns := causalRun([]agent.TargetIdentity{projectsTarget}, projectsTarget, false)
	turns[0] = bound(turns[0], "target-projects", "reference.png")
	turns[len(turns)-2] = bound(turns[len(turns)-2], "target-projects", "reference.png")
	// The healthy ticker must be observed too; exactly one candidate may fail.
	healthy := bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(ticker)}},
		"target-ticker", "reference.png")
	return append([]agent.Turn{candidateTurn(), healthy}, turns...)
}

func TestReferenceBoundCompletionRequiresCandidateAndReference(t *testing.T) {
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    referenceRun(),
		Contract: referenceContract(),
	})
	if !verdict.Complete() {
		t.Fatalf("bound reference fix did not complete: %s", verdict.Reason)
	}

	// No enumeration: the runtime cannot claim the observed target is one of
	// the plausible components.
	noCandidates := causalRun([]agent.TargetIdentity{projectsTarget}, projectsTarget, false)
	noCandidates[0] = bound(noCandidates[0], "target-projects", "reference.png")
	noCandidates[len(noCandidates)-2] = bound(noCandidates[len(noCandidates)-2], "target-projects", "reference.png")
	verdict = agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    noCandidates,
		Contract: referenceContract(),
	})
	if verdict.Complete() || !strings.Contains(strings.ToLower(verdict.Reason), "enumerated") {
		t.Fatalf("missing enumeration state=%s reason=%s", verdict.State, verdict.Reason)
	}

	// A target without a candidate id is not a binding.
	unbound := referenceRun()
	unbound[len(unbound)-2].Results[0].Result.Verification.CandidateID = ""
	verdict = agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    unbound,
		Contract: referenceContract(),
	})
	if verdict.Complete() || !strings.Contains(strings.ToLower(verdict.Reason), "candidate id") {
		t.Fatalf("unbound target state=%s reason=%s", verdict.State, verdict.Reason)
	}

	// The named subject is projects; a ticker binding contradicts it. Both
	// candidates are observed: projects healthy, ticker failing.
	wrong := []agent.Turn{
		candidateTurn(),
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(projectsTarget)}},
			"target-projects", "reference.png"),
		bound(agent.Turn{Results: []agent.ToolOutcome{failedCoverage(ticker)}},
			"target-ticker", "reference.png"),
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited ticker", Mutates: true, AffectedPaths: []string{"ticker.css"}},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(ticker)}},
			"target-ticker", "reference.png"),
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The ticker now loops continuously."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict = agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    wrong,
		Contract: referenceContract(),
	})
	if verdict.Complete() || !strings.Contains(strings.ToLower(verdict.Reason), "no enumerated candidate reproduced") {
		t.Fatalf("wrong named candidate state=%s reason=%s", verdict.State, verdict.Reason)
	}
}

func arbitrationRun(observations []agent.Turn, success agent.TargetIdentity, successCandidate string) []agent.Turn {
	turns := []agent.Turn{candidateTurn()}
	turns = append(turns, observations...)
	turns = append(turns,
		agent.Turn{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(success)}},
			successCandidate, "reference.png"),
		agent.Turn{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The carousel now loops continuously with no gap."}},
			StopReason: ai.StopEndTurn,
		}},
	)
	return turns
}

func observation(target agent.TargetIdentity, candidate string, failed bool) agent.Turn {
	outcome := passedCoverage(target)
	if failed {
		outcome = failedCoverage(target)
	}
	return bound(agent.Turn{Results: []agent.ToolOutcome{outcome}}, candidate, "reference.png")
}

// Candidate arbitration requires every enumerated target to be observed and
// exactly one to reproduce the defect. The model cannot select from a partial
// or ambiguous set.
func TestCandidateArbitrationRequiresEveryCandidateAndOneFailure(t *testing.T) {
	cases := []struct {
		name           string
		observations   []agent.Turn
		success        agent.TargetIdentity
		successCand    string
		reasonContains string
		contract       contract.IntentContract
	}{
		{
			name:           "unobserved candidate",
			observations:   []agent.Turn{observation(ticker, "target-ticker", false)},
			success:        ticker,
			successCand:    "target-ticker",
			reasonContains: "unobserved",
		},
		{
			name: "no defect",
			observations: []agent.Turn{
				observation(projectsTarget, "target-projects", false),
				observation(ticker, "target-ticker", false),
			},
			success:        projectsTarget,
			successCand:    "target-projects",
			reasonContains: "no enumerated candidate reproduced",
		},
		{
			name: "multiple defects",
			observations: []agent.Turn{
				observation(projectsTarget, "target-projects", true),
				observation(ticker, "target-ticker", true),
			},
			success:        projectsTarget,
			successCand:    "target-projects",
			reasonContains: "multiple enumerated candidates",
			contract:       noNamedReferenceContract(),
		},
		{
			name: "recovery on a healthy candidate",
			observations: []agent.Turn{
				observation(projectsTarget, "target-projects", true),
				observation(ticker, "target-ticker", false),
			},
			success:        ticker,
			successCand:    "target-ticker",
			reasonContains: "only failing candidate",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent := tc.contract
			if intent.Kind == "" {
				intent = referenceContract()
			}
			verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
				Turns:    arbitrationRun(tc.observations, tc.success, tc.successCand),
				Contract: intent,
			})
			if verdict.Complete() {
				t.Fatalf("arbitration completed: %+v", verdict)
			}
			if !strings.Contains(strings.ToLower(verdict.Reason), strings.ToLower(tc.reasonContains)) {
				t.Fatalf("reason = %q, want %q", verdict.Reason, tc.reasonContains)
			}
		})
	}
}

func noNamedReferenceContract() contract.IntentContract {
	intent := referenceContract()
	intent.Grounding = nil
	return intent
}

// A named component scopes arbitration: an unrelated broken candidate does not
// block the requested repair (the user's fourth case), while the named target
// still needs exactly one failure.
func TestNamedScopeIgnoresUnrelatedBrokenCandidate(t *testing.T) {
	// Both candidates fail, but the request names projects. The unrelated
	// ticker failure is outside the objective.
	turns := arbitrationRun([]agent.Turn{
		observation(projectsTarget, "target-projects", true),
		observation(ticker, "target-ticker", true),
	}, projectsTarget, "target-projects")
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: referenceContract(),
	})
	if !verdict.Complete() {
		t.Fatalf("named target did not complete despite an unrelated broken candidate: %s", verdict.Reason)
	}
}

// Candidate checks must ask the same defect question. A stricter tolerance on
// one candidate and a looser one on another is not arbitration.
func TestCandidateArbitrationRejectsThresholdWidening(t *testing.T) {
	strictTicker := agent.TargetIdentity{
		Kind: "browser", Primary: ".ticker__track",
		Supporting: "property=transform,tolerance=2,maxGap=0",
	}
	looseTicker := agent.TargetIdentity{
		Kind: "browser", Primary: ".ticker__track",
		Supporting: "property=transform,tolerance=2,maxGap=32",
	}
	looseProjects := agent.TargetIdentity{
		Kind: "browser", Primary: ".projects__track",
		Supporting: "property=transform,tolerance=2,maxGap=32",
	}
	turns := []agent.Turn{
		candidateTurn(),
		bound(agent.Turn{Results: []agent.ToolOutcome{failedCoverage(strictTicker)}}, "target-ticker", "reference.png"),
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(looseProjects)}}, "target-projects", "reference.png"),
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"ticker.css"}},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(looseTicker)}}, "target-ticker", "reference.png"),
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The ticker now loops continuously."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: noNamedReferenceContract(),
	})
	if verdict.Complete() {
		t.Fatalf("different thresholds completed arbitration: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "different target") {
		t.Fatalf("reason = %q, want the target mismatch", verdict.Reason)
	}
}

// A reference-bound pre-change pass is the review trigger: the reference
// image is the defect evidence, so the runtime must not demand a failing
// check that the narrowed geometry cannot reproduce.
func TestReferenceBoundPassJustifiesTheReviewChange(t *testing.T) {
	candidates := []agent.TargetCandidate{
		{ID: "target-projects", Selector: ".projects__track", Role: "animated row"},
		{ID: "target-marquee", Selector: ".marquee__track", Role: "animated row"},
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "targets",
			Result: agent.Result{
				Text: "targets: 2 candidate(s)", Finished: true, Candidates: candidates,
			},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(projectsTarget)}}, "target-projects", "reference.png"),
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(projectsTarget)}}, "target-projects", "reference.png"),
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The projects row now loops continuously."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: noNamedReferenceContract(),
	})
	if !verdict.Complete() {
		t.Fatalf("reference review pass blocked by the diagnosis gate: %+v", verdict)
	}
}

// A named topic that matches no enumerated candidate leaves the full
// enumeration. The reference image must then select the target; the name
// cannot turn a settled row repair into a sweep of every animation.
func TestReferenceScopeSurvivesUnmatchedNamedTopic(t *testing.T) {
	intent := referenceContract()
	intent.Grounding.Entities = []contract.Entity{{Kind: contract.EntityTopic, Value: "carousel"}}
	turns := []agent.Turn{
		candidateTurn(),
		bound(agent.Turn{Results: []agent.ToolOutcome{failedCoverage(projectsTarget)}}, "target-projects", "reference.png"),
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(projectsTarget)}}, "target-projects", "reference.png"),
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The projects row now loops continuously."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: intent,
	})
	if !verdict.Complete() {
		t.Fatalf("unmatched named topic blocked the reference scope: %+v", verdict)
	}
}

// The first reference-bound candidate selects the target. A same-role
// sibling is not an obligation even when it is never observed; requiring
// every enumerated row would make a settled row repair wait behind an
// unrelated row.
func TestFirstReferenceBindingSelectsTheReferenceScope(t *testing.T) {
	candidates := []agent.TargetCandidate{
		{ID: "target-projects", Selector: ".projects__track", Role: "animated row"},
		{ID: "target-marquee", Selector: ".marquee__track", Role: "animated row"},
		{ID: "target-orb", Selector: ".ambient__orb--one", Role: "animated element"},
	}
	orbTarget := agent.TargetIdentity{Kind: "browser", Primary: ".ambient__orb--one"}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "targets",
			Result: agent.Result{
				Text: "targets: 3 candidate(s)", Finished: true, Candidates: candidates,
			},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(projectsTarget)}}, "target-projects", "reference.png"),
		// The marquee is enumerated with the same role but never bound or
		// observed. It must not become a second obligation.
		agent.Turn{Results: []agent.ToolOutcome{failedCoverage(orbTarget)}},
		bound(agent.Turn{Results: []agent.ToolOutcome{failedCoverage(projectsTarget)}}, "target-projects", "reference.png"),
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		bound(agent.Turn{Results: []agent.ToolOutcome{passedCoverage(projectsTarget)}}, "target-projects", "reference.png"),
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The projects row now loops continuously."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: noNamedReferenceContract(),
	})
	if !verdict.Complete() {
		t.Fatalf("row repair blocked by an unobserved sibling: %+v", verdict)
	}
}
