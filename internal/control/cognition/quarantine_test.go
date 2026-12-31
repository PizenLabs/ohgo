package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// flakeAssertTurn is one browser_live assertion that observed a found element
// whose visible state differed from the expectation. Repeating it with another
// observed value is the timing-flake signature the pause classifier reads.
func flakeAssertTurn(id, selector, observed string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "browser_live",
		Args: map[string]any{
			"operation": "assert", "selector": selector, "kind": "text_contains", "expected": "Waiting…",
		},
		Result: agent.Result{
			Text:         "ASSERT FAIL text_contains on " + selector + ": observed " + observed,
			IsError:      true,
			FailureClass: agent.ToolFailureVerification,
			Details: map[string]any{
				"operation": "assert", "verdict": "FAIL", "found": true,
				"url":      "http://127.0.0.1:8765/index.html",
				"selector": selector, "kind": "text_contains",
				"observed": observed, "expected": "Waiting…",
			},
			Diagnosis: &agent.VerificationEvidence{
				Command: "browser_live assert",
				Class:   agent.VerificationBehavioral,
				Target:  agent.TargetIdentity{Kind: "browser", Primary: selector, Modality: "interaction"},
			},
		},
	}}}
}

func quarantineExcluded(report agent.ProjectionReport) map[string]string {
	out := make(map[string]string, len(report.Excluded))
	for _, entry := range report.Excluded {
		out[entry.Tool] = entry.Reason
	}
	return out
}

// newQuarantineHarness drives a mutation into verification and a bounded
// observation window small enough to close quickly.
func newQuarantineHarness(t *testing.T, tools []agent.Tool) *livenessHarness {
	t.Helper()
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build", Facts: RepositoryFacts{Go: true}})
	h := &livenessHarness{
		t:         t,
		shape:     shape,
		projector: NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true}),
		tools:     tools,
	}
	h.projector.Options.VerificationTurns = 2
	h.projector.Options.QuarantineProbes = 2
	h.project() // seed the trajectory baseline
	return h
}

// enterQuarantine drives the change and the two moving assertions that close
// the verification window on a timing flake.
func enterQuarantine(t *testing.T, h *livenessHarness) agent.ProjectionResult {
	t.Helper()
	if p := h.add(editDiffTurn("edit-ui", "README.md", "@@ -0,0 +1 @@\n+- cast button toggles reel state\n")); p.Report.Terminal {
		t.Fatalf("the edit closed the task before verification: %s", p.Report.StopReason)
	}
	if p := h.add(flakeAssertTurn("assert-1", "#actionText", "HOOK IT!")); p.Report.Terminal {
		t.Fatalf("the first failed assertion closed the task: %s", p.Report.StopReason)
	}
	p := h.add(flakeAssertTurn("assert-2", "#actionText", "Cast Line"))
	if p.Report.Terminal {
		t.Fatalf("a timing flake hard-locked the surface: %s", p.Report.StopReason)
	}
	return p
}

// A verification stall whose failed checks observed the same live element in
// two states opens a scoped quarantine instead of a hard lock: read-only
// probes stay offered, mutation stays withheld, and the budget bounds the
// window before the ordinary review boundary closes it.
func TestFlakeVerificationStallOpensBoundedReadOnlyQuarantine(t *testing.T) {
	h := newQuarantineHarness(t, livenessTools())
	p := enterQuarantine(t, h)

	if p.Report.Quarantine == nil {
		t.Fatalf("flake did not open a quarantine: %+v", p.Report)
	}
	q := p.Report.Quarantine
	if q.Cause != agent.PauseCauseFlake || q.ProbeBudget != 2 || q.ProbesRemaining != 2 {
		t.Fatalf("quarantine = %+v, want flake cause with 2/2 probes remaining", q)
	}
	if p.Report.Conclusion != nil {
		t.Fatalf("an open quarantine recorded a terminal conclusion: %+v", p.Report.Conclusion)
	}
	excluded := quarantineExcluded(p.Report)
	for _, tool := range []string{"edit", "write", "bash", "task"} {
		if excluded[tool] != quarantineExclusionReason {
			t.Fatalf("side-effecting tool %s exclusion = %q, want the quarantine reason", tool, excluded[tool])
		}
	}
	var offered []string
	for _, tool := range p.Tools {
		offered = append(offered, tool.Name())
	}
	names := strings.Join(offered, ",")
	for _, want := range []string{"read", "verify", "check", "browser_live"} {
		if !strings.Contains(names, want) {
			t.Fatalf("quarantine withheld the probe %q: offered %s", want, names)
		}
	}
	if state := strings.Join(p.Runtime, "\n"); !strings.Contains(state, "Quarantine:") ||
		!strings.Contains(state, "2 read-only probe turn(s) remain") {
		t.Fatalf("runtime state does not describe the quarantine:\n%s", state)
	}

	// First probe consumes one turn; the window stays open.
	p = h.add(readTurn("probe-1", "README.md", "# observe the stable state"))
	if p.Report.Terminal || p.Report.Quarantine == nil || p.Report.Quarantine.ProbesRemaining != 1 {
		t.Fatalf("first probe projection = terminal:%t quarantine:%+v", p.Report.Terminal, p.Report.Quarantine)
	}
	// Second probe spends the budget on the next projection.
	p = h.add(readTurn("probe-2", "README.md", "# observe the stable state"))
	if !p.Report.Terminal {
		t.Fatalf("a spent quarantine budget did not close: %+v", p.Report)
	}
	if p.Report.Quarantine != nil {
		t.Fatalf("the escalated projection still reported an open quarantine: %+v", p.Report.Quarantine)
	}
	if len(p.Tools) != 0 {
		t.Fatalf("the escalated boundary still offered %d tool(s)", len(p.Tools))
	}
	if p.Report.Conclusion == nil ||
		p.Report.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion = %+v, want verification_not_established", p.Report.Conclusion)
	}
	if !strings.Contains(p.Report.StopReason, "bounded read-only probe") {
		t.Fatalf("stop reason = %q, want the spent probe window named", p.Report.StopReason)
	}
	if got := agent.ClassifyPause(p.Report.Conclusion, p.Report.StopReason, h.turns); got != agent.PauseCauseFlake {
		t.Fatalf("escalated pause cause = %q, want flake", got)
	}
}

// A refused mutation attempt during the quarantine must not unlock the
// surface or consume the probe budget: side effects remain fail-closed.
func TestQuarantineRefusedMutationCannotUnlockTheSurface(t *testing.T) {
	h := newQuarantineHarness(t, livenessTools())
	p := enterQuarantine(t, h)
	if p.Report.Quarantine == nil || p.Report.Quarantine.ProbesRemaining != 2 {
		t.Fatalf("quarantine did not open: %+v", p.Report.Quarantine)
	}
	refused := agent.Turn{Results: []agent.ToolOutcome{
		refusedOutcome("edit-refused", "edit", map[string]any{"path": "README.md"}, "tool not offered: the mutation is quarantined"),
	}}
	p = h.add(refused)
	if p.Report.Terminal {
		t.Fatalf("a refused mutation closed the quarantine: %s", p.Report.StopReason)
	}
	if p.Report.Quarantine == nil || p.Report.Quarantine.ProbesRemaining != 2 {
		t.Fatalf("a refused mutation consumed the probe budget: %+v", p.Report.Quarantine)
	}
	excluded := quarantineExcluded(p.Report)
	for _, tool := range []string{"edit", "write", "bash"} {
		if excluded[tool] != quarantineExclusionReason {
			t.Fatalf("tool %s was re-offered during quarantine: %v", tool, p.Tools)
		}
	}
}

// A stable failure is a contract gap, not a timing flake: the window still
// closes the surface immediately with no quarantine window.
func TestStableVerificationGapStillHardCloses(t *testing.T) {
	h := newQuarantineHarness(t, livenessTools())
	if p := h.add(editDiffTurn("edit-ui", "README.md", "@@ -0,0 +1 @@\n+- cast button toggles reel state\n")); p.Report.Terminal {
		t.Fatalf("the edit closed the task: %s", p.Report.StopReason)
	}
	if p := h.add(flakeAssertTurn("assert-1", "#actionText", "Cast Line")); p.Report.Terminal {
		t.Fatalf("first failure closed the task: %s", p.Report.StopReason)
	}
	p := h.add(flakeAssertTurn("assert-2", "#actionText", "Cast Line"))
	if !p.Report.Terminal {
		t.Fatalf("a stable verification gap did not close: %+v", p.Report)
	}
	if p.Report.Quarantine != nil {
		t.Fatalf("a stable gap opened a quarantine: %+v", p.Report.Quarantine)
	}
	if len(p.Tools) != 0 {
		t.Fatalf("a stable gap still offered %d tool(s)", len(p.Tools))
	}
	if p.Report.Conclusion == nil ||
		p.Report.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion = %+v, want verification_not_established", p.Report.Conclusion)
	}
}

// A probe that establishes the missing verification releases the quarantine:
// the read-only surface was not a second lock, and the normal completion path
// takes over.
func TestQuarantineReleasesWhenAProbeEstablishesVerification(t *testing.T) {
	h := newQuarantineHarness(t, livenessTools())
	if p := enterQuarantine(t, h); p.Report.Quarantine == nil {
		t.Fatal("quarantine did not open")
	}
	p := h.add(verifyPassTurn("verify-pass", "go test ./..."))
	if p.Report.Quarantine != nil {
		t.Fatalf("a passing verification kept the quarantine: %+v", p.Report.Quarantine)
	}
	if p.Report.Stage != string(StageComplete) {
		t.Fatalf("stage after passing verification = %q, want complete", p.Report.Stage)
	}
	if h.projector.quarantined || h.projector.quarantineTurns != 0 {
		t.Fatalf("quarantine state was not released: quarantined=%t turns=%d",
			h.projector.quarantined, h.projector.quarantineTurns)
	}
}

// A runtime with no read-only probe capability cannot use a quarantine window:
// once the flake closes the verification window, the surface must close at
// once rather than offer a probe budget that has nothing to offer.
func TestQuarantineRequiresAProbeCapability(t *testing.T) {
	writeOnly := []agent.Tool{
		testTool{name: "edit", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "bash", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute, agent.ActionMutate}},
	}
	h := newQuarantineHarness(t, writeOnly)
	if p := h.add(editDiffTurn("edit-ui", "README.md", "@@ -0,0 +1 @@\n+- cast button toggles reel state\n")); p.Report.Terminal {
		t.Fatalf("the edit closed the task: %s", p.Report.StopReason)
	}
	if p := h.add(flakeAssertTurn("assert-1", "#actionText", "HOOK IT!")); p.Report.Terminal {
		t.Fatalf("first failure closed the task: %s", p.Report.StopReason)
	}
	p := h.add(flakeAssertTurn("assert-2", "#actionText", "Cast Line"))
	if !p.Report.Terminal {
		t.Fatalf("a probe-less runtime kept the surface open: %+v", p.Report)
	}
	if p.Report.Quarantine != nil {
		t.Fatalf("a probe-less runtime reported a quarantine: %+v", p.Report.Quarantine)
	}
	if p.Report.Conclusion == nil ||
		p.Report.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion = %+v, want verification_not_established", p.Report.Conclusion)
	}
}
