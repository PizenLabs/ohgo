package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// shellContract is the recorded objective: a mutation whose only named
// observation is a motion sample.
func shellContract() contract.IntentContract {
	return contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "I want to change the main color to yellow and add some smooth motion effects.",
		Verification: []contract.VerificationRequirement{
			{Kind: contract.VerifyAny, Observation: contract.ObserveMotion},
		},
	}
}

func shellTurn(id string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "bash",
		Args:     map[string]any{"command": "python3 - <<'PY'\nopen('styles.css','w').write('body{}')\nPY"},
		Result:   agent.Result{Text: "ok", Executes: true, Finished: true},
	}}}
}

// failedShellTurn is a command that ran to completion with a non-zero status.
// Its output is a fact the next turn can use, not a failed capability.
func failedShellTurn(id string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "bash",
		Args:     map[string]any{"command": "grep -n 'c9f75b' styles.css"},
		Result: agent.Result{
			Text:         "no match",
			IsError:      true,
			Executes:     true,
			Finished:     true,
			FailureClass: agent.ToolFailureCommand,
		},
	}}}
}

func planTurn(id string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "todo",
		Args:     map[string]any{"op": "start", "task": "Add smooth motion effects"},
		Result:   agent.Result{Text: "started"},
	}}}
}

// A run that applies its change through a shell command can afford the shell
// observations that confirm it. The runtime cannot attribute an opaque
// interpreter's write, so those turns used to count as no progress and the
// generic breaker closed the task at the action boundary while the model was
// moving to the next planned item. The shape's pre-action window is the bound
// for that phase; it must close the run, not the four-turn counter.
func TestShellWorkAtTheActionBoundaryIsProgress(t *testing.T) {
	shape := BuildShape(shellContract(), ShapeParams{Authority: "build"})
	if shape.Kind != contract.ObjectiveMutation {
		t.Fatalf("fixture kind = %s, want mutation", shape.Kind)
	}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: false})
	tools := workingTools()
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}

	turns := []agent.Turn{readTurn("read-0", "styles.css", "body{}")}
	projected := request(turns)
	if projected.Report.Stage != string(StageAct) {
		t.Fatalf("stage after the pre-change read = %q, want act: %s",
			projected.Report.Stage, projected.Report.StopReason)
	}

	for i := range MaxConsecutiveNoProgress + 2 {
		var turn agent.Turn
		if i%3 == 2 {
			turn = failedShellTurn("shell-" + itoa(i))
		} else {
			turn = shellTurn("shell-" + itoa(i))
		}
		turns = append(turns, turn)
		projected = request(turns)
		if projected.Report.Terminal {
			t.Fatalf("shell work %d closed the action boundary: %s", i+1, projected.Report.StopReason)
		}
		if projected.Report.NoProgressTurns != 0 {
			t.Fatalf("shell work %d counted as no progress: %+v", i+1, projected.Report)
		}
	}

	// A plan transition is not evidence, but it is still the model between work
	// items; it must not be the turn that closes the surface.
	turns = append(turns, planTurn("plan-1"))
	projected = request(turns)
	if projected.Report.Terminal {
		t.Fatalf("a plan transition closed the action boundary: %s", projected.Report.StopReason)
	}

	// Executions are action attempts, not observations: no number of them may
	// exhaust the observation window. The recorded run was closed at 34 turns
	// after a python heredoc had already rewritten the stylesheet.
	for i := range PreActionObservationAllowance(shape) + 10 {
		turns = append(turns, shellTurn("more-"+itoa(i)))
		projected = request(turns)
		if projected.Report.Terminal {
			t.Fatalf("execution %d exhausted the observation window: %s", i+1, projected.Report.StopReason)
		}
	}

	// The dedicated window still bounds the phase: only turns that did nothing
	// but observe count, and the closure names the change as unobserved rather
	// than unperformed, because a command did run.
	closed := false
	for i := range PreActionObservationAllowance(shape) + 2 {
		turns = append(turns, readTurn("wait-"+itoa(i), "styles.css", ".late-rule-"+itoa(i)+"{display:block}"))
		projected = request(turns)
		if projected.Report.Terminal {
			closed = true
			break
		}
	}
	if !closed {
		t.Fatalf("the action boundary never closed after its own window: %+v", projected.Report)
	}
	if !strings.Contains(projected.Report.StopReason, "observation turns") ||
		!strings.Contains(projected.Report.StopReason, "not observed") ||
		strings.Contains(projected.Report.StopReason, "was not performed") {
		t.Fatalf("stop reason = %q, want an unobserved change", projected.Report.StopReason)
	}
}

// A shell result whose change the journal observed is a mutation, not a
// command with an unknown effect: the projection moves to verification and
// stops asking for the change. The recorded runs stayed at the action boundary
// because the evidence only carried a command record.
func TestObservedShellMutationMovesTheTaskToVerification(t *testing.T) {
	shape := BuildShape(shellContract(), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	turns := []agent.Turn{readTurn("read-0", "styles.css", "body{}")}
	projected := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns:    turns,
		Tools:    workingTools(),
		System:   []ai.SystemPromptBlock{{Text: "base"}},
	})
	if projected.Report.Stage != string(StageAct) {
		t.Fatalf("stage before the mutation = %q, want act", projected.Report.Stage)
	}

	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   "bash-1",
		ToolName: "bash",
		Args:     map[string]any{"command": "python3 rewrite.py"},
		Result: agent.Result{
			Text:          "ok",
			Executes:      true,
			Finished:      true,
			Mutates:       true,
			AffectedPaths: []string{"styles.css", "script.js"},
			Details: map[string]any{
				"path":      "styles.css",
				"operation": "MODIFY",
				"diff":      "diff --git a/styles.css b/styles.css\n--- a/styles.css\n+++ b/styles.css\n@@ -1 +1 @@\n-body{}\n+body{background:#facc15}\n",
			},
		},
	}}})
	projected = projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns:    turns,
		Tools:    workingTools(),
		System:   []ai.SystemPromptBlock{{Text: "base"}},
	})
	if projected.Report.Stage != string(StageVerify) {
		t.Fatalf("stage after the observed mutation = %q, want verify: %s",
			projected.Report.Stage, projected.Report.StopReason)
	}
	if projected.Report.Terminal {
		t.Fatalf("a changed workspace closed the task: %s", projected.Report.StopReason)
	}
	// The path, not just the command, must be mutation evidence: scope checks
	// and target checks read the changed paths, and an unattributed change
	// cannot be classified.
	for _, path := range []string{"styles.css", "script.js"} {
		if _, ok := projector.Evidence.LastMutationSeq[path]; !ok {
			t.Fatalf("path %q was not recorded as mutation evidence: %v", path, projector.Evidence.LastMutationSeq)
		}
	}
}

// An observed shell change with paths is attributed, not a scope violation. A
// change with no path is still a review boundary: the runtime must not widen a
// scoped request just because a command ran.
func TestShellMutationScopeFollowsTheObservedPaths(t *testing.T) {
	shape := BuildShape(readContract("Check this project and write README.md."), ShapeParams{Authority: "build"})
	if !shape.Mutation.UnrelatedForbidden {
		t.Fatalf("fixture is not an explicitly scoped change: %+v", shape.Mutation)
	}
	project := func(affected []string) agent.ProjectionResult {
		projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
		turns := []agent.Turn{
			readTurn("read-0", "README.md", "# Project\n"),
			{Results: []agent.ToolOutcome{{
				CallID:   "bash-1",
				ToolName: "bash",
				Args:     map[string]any{"command": "python3 rewrite.py"},
				Result: agent.Result{
					Text: "ok", Executes: true, Finished: true, Mutates: true,
					AffectedPaths: affected,
					Details:       map[string]any{"command": "python3 rewrite.py", "diff": "@@ -1 +1 @@\n-old\n+new\n"},
				},
			}}},
		}
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    workingTools(),
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}

	attributed := project([]string{"README.md"})
	if attributed.Report.Stage == string(StageBlocked) {
		t.Fatalf("an attributed change inside the scope was blocked: %s", strings.Join(attributed.Runtime, "\n"))
	}

	unattributed := project(nil)
	block := strings.Join(unattributed.Runtime, "\n")
	if unattributed.Report.Stage != string(StageBlocked) || !strings.Contains(block, "could not be attributed") {
		t.Fatalf("an unattributed change was not a scope boundary: stage=%q\n%s",
			unattributed.Report.Stage, block)
	}
}

// observedShellMutation is the journal-attributed form of the recorded opaque
// write: the command ran, the runtime observed the changed paths, and the
// change is attributable mutation evidence rather than an unknown execution.
func observedShellMutation(id string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "bash",
		Args:     map[string]any{"command": "python3 rewrite.py"},
		Result: agent.Result{
			Text: "ok", Executes: true, Finished: true, Mutates: true,
			AffectedPaths: []string{"styles.css"},
			Details: map[string]any{
				"path":      "styles.css",
				"operation": "MODIFY",
				"diff":      "diff --git a/styles.css b/styles.css\n--- a/styles.css\n+++ b/styles.css\n@@ -1 +1 @@\n-body{}\n+body{color:#ffd60a}\n",
			},
		},
	}}}
}

func verificationCandidateTurn(id, selector string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "targets",
		Args:     map[string]any{"path": "."},
		Result: agent.Result{
			Text: "targets: 1 candidate",
			Candidates: []agent.TargetCandidate{{
				ID: "target-projects", Selector: selector, Role: "animated row",
				Animation: "project-scroll", Source: "styles.css:1207",
			}},
		},
	}}}
}

func motionVerificationTurn(id string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "verify",
		Result: agent.Result{
			Text: "motion sampled", Executes: true, Finished: true, Verifies: true,
			Verification: &agent.VerificationEvidence{
				Check: contract.CheckAny, Class: agent.VerificationMotion,
				CandidateID: "target-projects",
			},
		},
	}}}
}

func failedMotionVerificationTurn(id string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "verify",
		Result: agent.Result{
			Text: "motion check failed", IsError: true, Executes: true, Finished: true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis:    &agent.VerificationEvidence{Check: contract.CheckAny, Class: agent.VerificationMotion},
		},
	}}}
}

func verificationActionProjector(t *testing.T) (*Projector, func([]agent.Turn) agent.ProjectionResult) {
	t.Helper()
	shape := BuildShape(shellContract(), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	// These tests exercise the action-convergence window (3 turns), which must
	// fire before the verification budget; leave enough budget to isolate it.
	projector.Options.VerificationTurns = MaxVerificationActionTurns + MaxConsecutiveNoProgress + 3
	tools := append(workingTools(), testTool{
		name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute},
	})
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}
	return projector, request
}

func verificationReadyTurns() []agent.Turn {
	return []agent.Turn{
		readTurn("read-0", "styles.css", "body{}"),
		observedShellMutation("bash-1"),
		verificationCandidateTurn("targets-1", ".projects__track"),
	}
}

// The recorded #1676 path: the color change is observed, the candidate is
// enumerated and named, and the next action is a real motion check. The action
// window must not fire when the model takes the shortest path.
func TestCandidateGuidanceConvergesOnAVerificationAction(t *testing.T) {
	_, request := verificationActionProjector(t)
	turns := verificationReadyTurns()
	projected := request(turns)
	if projected.Report.Stage != string(StageVerify) {
		t.Fatalf("stage before the check = %q, want verify: %s", projected.Report.Stage, projected.Report.StopReason)
	}
	if got := strings.Join(projected.Runtime, "\n"); !strings.Contains(got, ".projects__track") ||
		!strings.Contains(got, "Run the check now or change the target") {
		t.Fatalf("candidate guidance did not state the action contract:\n%s", got)
	}
	if projected.Report.VerificationActionTurns != 0 {
		t.Fatalf("action turns = %d before any survey, want 0", projected.Report.VerificationActionTurns)
	}

	projected = request(append(turns, motionVerificationTurn("verify-1")))
	if containsString(projected.Report.Missing, "verification:motion") {
		t.Fatalf("the motion check did not satisfy the requirement: %v", projected.Report.Missing)
	}
	if projected.Report.Stage == string(StageVerify) {
		t.Fatalf("a passing motion check left the task at verification: %+v", projected.Report)
	}
	if projected.Report.VerificationActionTurns != 0 {
		t.Fatalf("a real check left the convergence window open at %d", projected.Report.VerificationActionTurns)
	}
}

// The recorded failure path: the runtime offered the candidate and the check
// path, then the model kept surveying. The convergence window must stop before
// the configured verification budget, and the terminal outcome must remain the
// truthful UNRESOLVED rather than pretending the motion was checked.
func TestCandidateGuidanceStopsASurveyLoopBeforeTheVerificationBudget(t *testing.T) {
	_, request := verificationActionProjector(t)
	turns := verificationReadyTurns()
	projected := request(turns)
	if projected.Report.VerificationActionTurns != 0 {
		t.Fatalf("action turns = %d at the ready projection, want 0", projected.Report.VerificationActionTurns)
	}

	terminal := false
	for i := 0; i <= MaxVerificationActionTurns; i++ {
		turns = append(turns, readTurn("survey-"+itoa(i), "notes-"+itoa(i)+".md", "# Note "+itoa(i)))
		projected = request(turns)
		if projected.Report.Terminal {
			terminal = true
			break
		}
	}
	if !terminal {
		t.Fatalf("the survey loop was not stopped early: %+v", projected.Report)
	}
	projector, _ := verificationActionProjector(t)
	if projected.Report.VerificationTurns >= projector.Options.VerificationTurns {
		t.Fatalf("the survey loop consumed the configured verification budget: %d turns", projected.Report.VerificationTurns)
	}
	if !strings.Contains(projected.Report.StopReason, "verification candidate") ||
		!strings.Contains(projected.Report.StopReason, ".projects__track") {
		t.Fatalf("stop reason = %q, want the named candidate", projected.Report.StopReason)
	}
	if projected.Report.Conclusion == nil ||
		projected.Report.Conclusion.Reason != agent.ConclusionVerificationNotEstablished ||
		!strings.Contains(projected.Report.Conclusion.Summary, "continued observing") {
		t.Fatalf("terminal conclusion = %+v, want an unresolved verification action", projected.Report.Conclusion)
	}
	if len(projected.Tools) != 0 {
		t.Fatalf("the stopped survey loop still offered %d tool(s)", len(projected.Tools))
	}
}

// A failed check is an action attempt, not a survey: it resets the convergence
// window so the model can correct the plan. The verification budget still
// bounds repeated attempts.
func TestFailedVerificationAttemptResetsTheActionWindow(t *testing.T) {
	_, request := verificationActionProjector(t)
	turns := verificationReadyTurns()
	projected := request(turns)
	if projected.Report.VerificationActionTurns != 0 {
		t.Fatalf("action turns = %d at the ready projection, want 0", projected.Report.VerificationActionTurns)
	}
	for i := 0; i < MaxVerificationActionTurns; i++ {
		turns = append(turns, readTurn("survey-"+itoa(i), "notes-"+itoa(i)+".md", "# Note "+itoa(i)))
		projected = request(turns)
	}
	if projected.Report.Terminal {
		t.Fatalf("the convergence window fired before an action attempt: %+v", projected.Report)
	}
	if projected.Report.VerificationActionTurns != MaxVerificationActionTurns {
		t.Fatalf("action turns = %d, want %d before the failed check",
			projected.Report.VerificationActionTurns, MaxVerificationActionTurns)
	}

	turns = append(turns, failedMotionVerificationTurn("verify-failed"))
	projected = request(turns)
	if projected.Report.Terminal {
		t.Fatalf("a real failed check closed the task: %+v", projected.Report)
	}
	if projected.Report.VerificationActionTurns != 0 {
		t.Fatalf("a failed check did not reset the convergence window: %d",
			projected.Report.VerificationActionTurns)
	}
}

// Without a candidate the runtime has not supplied the check shape, so the
// convergence window must not apply. The verification budget remains the only
// bound for that state.
func TestVerificationActionWindowRequiresACandidate(t *testing.T) {
	_, request := verificationActionProjector(t)
	turns := []agent.Turn{readTurn("read-0", "styles.css", "body{}"), observedShellMutation("bash-1")}
	projected := request(turns)
	if projected.Report.Stage != string(StageVerify) {
		t.Fatalf("stage = %q, want verify", projected.Report.Stage)
	}
	for i := 0; i <= MaxVerificationActionTurns+1; i++ {
		turns = append(turns, readTurn("survey-"+itoa(i), "notes-"+itoa(i)+".md", "# Note "+itoa(i)))
		projected = request(turns)
		if projected.Report.Terminal {
			t.Fatalf("the action window fired without a candidate: %+v", projected.Report)
		}
	}
	if projected.Report.VerificationActionTurns != 0 {
		t.Fatalf("action turns = %d without a candidate, want 0", projected.Report.VerificationActionTurns)
	}
}
