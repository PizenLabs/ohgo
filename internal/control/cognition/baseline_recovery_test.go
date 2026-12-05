package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A stalled run that still owes a pre-change baseline must keep the check
// tool. The observations that caused the stall repeat nothing; the verify
// action can still satisfy the missing evidence, and a failed attempt may be
// a URL, service, or selector error rather than a semantic dead end.
func TestMissingBaselineKeepsVerifyAfterStall(t *testing.T) {
	shape := baselineShape()
	suff := Sufficiency{
		State:   Blocked,
		Stage:   StageBlocked,
		Kind:    BlockProgressStalled,
		Missing: []string{"baseline:motion"},
	}
	set := Candidates(shape, NewEvidenceState(), ExecutionState{}, conflictTools(), RepositoryFacts{}, suff)

	names := toolNames(set.Tools)
	if !containsString(names, "verify") {
		t.Fatalf("tools = %v, want verify retained for the missing baseline", names)
	}
	for _, withheld := range []string{"read", "write", "edit", "bash"} {
		if containsString(names, withheld) {
			t.Fatalf("tools = %v, want %s withheld at the stalled baseline", names, withheld)
		}
	}
	var reason string
	for _, exclusion := range set.Excluded {
		if exclusion.Tool == "edit" {
			reason = exclusion.Reason
			break
		}
	}
	if !strings.Contains(reason, "static target") {
		t.Fatalf("edit exclusion = %q, want the static baseline target named", reason)
	}
}

// The same stall after the change is a post-change verification gap. Another
// check cannot repair it, so the surface closes and the run reports.
func TestStalledPostChangeVerificationClosesTheSurface(t *testing.T) {
	shape := baselineShape()
	suff := Sufficiency{
		State:   Blocked,
		Stage:   StageBlocked,
		Kind:    BlockProgressStalled,
		Missing: []string{"verification:motion"},
	}
	set := Candidates(shape, NewEvidenceState(), ExecutionState{}, conflictTools(), RepositoryFacts{}, suff)

	if names := toolNames(set.Tools); len(names) != 0 {
		t.Fatalf("tools = %v, want a closed surface for a stalled post-change check", names)
	}
}

// A baseline observed after the change is too late. The check tool must not
// reopen a surface whose attribution the run has already lost.
func TestStalledBaselineAfterMutationClosesTheSurface(t *testing.T) {
	shape := baselineShape()
	suff := Sufficiency{
		State:   Blocked,
		Stage:   StageBlocked,
		Kind:    BlockProgressStalled,
		Missing: []string{"baseline:motion"},
	}
	set := Candidates(shape, NewEvidenceState(), ExecutionState{Mutated: true}, conflictTools(), RepositoryFacts{}, suff)
	for _, tool := range set.Tools {
		if tool.Name() == "verify" {
			t.Fatalf("verify reopened after the change preceded the baseline: %+v", set)
		}
	}
}

func TestBaselineGuideNamesAStaticTarget(t *testing.T) {
	guide := nextEvidenceFor(ExecutionState{}, "baseline:motion")
	for _, want := range []string{"static", "no animation", "failing"} {
		if !strings.Contains(guide, want) {
			t.Fatalf("guide = %q, want %q", guide, want)
		}
	}
}

// A passing motion sample of an element that already moved is not a baseline.
// The write surface must stay closed and the check tool must stay offered so
// the model can choose a target that does not already have the behavior.
func TestPassingMotionSampleDoesNotSatisfyBaseline(t *testing.T) {
	shape := baselineShape()
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "verify",
		Result: agent.Result{
			Text:     "verification: PASS; motion sampled",
			Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command: "verify",
				Class:   agent.VerificationMotion,
				Target:  agent.TargetIdentity{Kind: "browser", Primary: ".track"},
			},
		},
	}}}}
	execution := SummarizeExecution(turns)
	suff := EvaluateSufficiency(shape, NewEvidenceState(), execution, false)
	if suff.Stage != StageExplore {
		t.Fatalf("stage = %s, want explore while the baseline is still absent: %+v", suff.Stage, suff)
	}
	set := Candidates(shape, NewEvidenceState(), execution, conflictTools(), RepositoryFacts{}, suff)
	if names := toolNames(set.Tools); containsString(names, "write") || containsString(names, "edit") {
		t.Fatalf("tools = %v, want mutations withheld after a pre-existing motion pass", names)
	}
	if !containsString(toolNames(set.Tools), "verify") {
		t.Fatalf("tools = %v, want verify offered to retry on a static target", toolNames(set.Tools))
	}
}

// The rendered projection, not only the candidate helper, must name the
// retained check. A stale "no tool is available" block beside an offered
// verify tool was the failure mode the recorded run hit.
func TestStalledBaselineProjectionOffersVerify(t *testing.T) {
	shape := baselineShape()
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	var turns []agent.Turn
	for i := 0; i < MaxConsecutiveNoProgress+PreActionObservationAllowance(shape)+6; i++ {
		turns = append(turns, readTurn("read-"+itoa(i), "styles.css", "body{}"))
		projected := projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    conflictTools(),
		})
		if projected.Report.Stage != string(StageBlocked) {
			continue
		}
		if !containsString(projected.Report.ToolNames, "verify") {
			t.Fatalf("stalled baseline tools = %v, want verify retained", projected.Report.ToolNames)
		}
		if containsString(projected.Report.ToolNames, "read") {
			t.Fatalf("stalled baseline tools = %v, want pure observations closed", projected.Report.ToolNames)
		}
		runtime := strings.Join(projected.Runtime, "\n")
		if !strings.Contains(runtime, "Available actions: verify") {
			t.Fatalf("runtime state does not name the retained verify tool:\n%s", runtime)
		}
		if !strings.Contains(runtime, "check tool is still offered") {
			t.Fatalf("runtime state still asks for a report beside the retained check tool:\n%s", runtime)
		}
		return
	}
	t.Fatalf("the observation window never closed the baseline surface")
}

// A missing-baseline stall keeps the check surface open for a bounded recovery
// window. When that window is spent without the action, the projection carries
// an UNRESOLVED conclusion with the completed/blocked/next-step summary instead
// of ending with no user-facing explanation.
func TestStalledBaselineEndsWithRuntimeConclusion(t *testing.T) {
	shape := baselineShape()
	shape.RepositoryScope = false
	shape.NeedsCodeNavigation = false
	shape.RequiredKnowledge = nil
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	var turns []agent.Turn
	for i := 0; i < MaxConsecutiveNoProgress+PreActionObservationAllowance(shape)+MaxBaselineRecoveryTurns+8; i++ {
		turns = append(turns, readTurn("read-"+itoa(i), "styles.css", "body{}"))
		projected := projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    conflictTools(),
		})
		if !projected.Report.Terminal {
			continue
		}
		if projected.Report.Conclusion == nil {
			t.Fatalf("terminal baseline stall carried no conclusion: %+v", projected.Report)
		}
		conclusion := projected.Report.Conclusion
		if conclusion.Status != agent.ConclusionUnresolved || conclusion.Reason != agent.ConclusionBaselineNotEstablished {
			t.Fatalf("conclusion = %s/%s, want UNRESOLVED/baseline", conclusion.Status, conclusion.Reason)
		}
		for _, want := range []string{"No repository change", "verify without a service block", "next"} {
			if !strings.Contains(strings.ToLower(conclusion.Summary), strings.ToLower(want)) {
				t.Fatalf("summary is missing %q:\n%s", want, conclusion.Summary)
			}
		}
		return
	}
	t.Fatal("the baseline recovery window never reached a terminal conclusion")
}
