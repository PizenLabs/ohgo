package task

import (
	"errors"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A change observed in a workspace with no supported check is a completion
// with a stated limitation. The durable proof must record what could not be
// observed rather than refusing the completion or claiming a check happened.
func TestCompleteWithEvidenceRecordsVerificationLimitation(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Update index.html")
	if intent.Kind != workspace.ObjectiveMutation {
		t.Fatalf("intent = %s, want mutation", intent.Kind)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "index.html"},
		Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
			"path": "index.html", "bytes": 10, "diff": "changed",
		}},
	}}}})

	completed, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		VerificationLimitation: "no supported verification command was discovered for this workspace",
	})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	if completed.Status != StatusCompleted {
		t.Fatalf("status = %s, want COMPLETED", completed.Status)
	}
	if state := completed.ObjectiveState(); state != ObjectiveCompletedLimited {
		t.Fatalf("objective state = %s, want %s", state, ObjectiveCompletedLimited)
	}
	if summary := completed.CompletionSummary(); !strings.Contains(summary, "limited verification") {
		t.Fatalf("completion summary = %q, want the limitation", summary)
	}
	proof, ok := completed.CompletionProof()
	if !ok || proof.Limitation == "" {
		t.Fatalf("proof = %+v (present=%v), want a recorded limitation", proof, ok)
	}
	if len(proof.Verified) != 0 {
		t.Fatalf("proof claimed verification it did not observe: %v", proof.Verified)
	}
}

// An informational completion whose defect verdict is a static candidate
// finding carries the stated limitation. The task reports limited completion,
// not PROVEN, while still requiring the answer.
func TestCompleteWithEvidenceRecordsInformationalStaticLimitation(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("ok, proceed to investigate potential dangerous bugs")
	if intent.Kind != workspace.ObjectiveInformational {
		t.Fatalf("intent = %s, want informational", intent.Kind)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	const limitation = "the BUG verdict is a candidate finding (static, unverified): no execution or reproduction was observed"
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		Answered:               true,
		VerificationLimitation: limitation,
	})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	if state := completed.ObjectiveState(); state != ObjectiveCompletedLimited {
		t.Fatalf("objective state = %s, want %s", state, ObjectiveCompletedLimited)
	}
	if summary := completed.CompletionSummary(); !strings.Contains(summary, "stated limitation") ||
		!strings.Contains(summary, limitation) {
		t.Fatalf("completion summary = %q, want the stated limitation", summary)
	}
	if proof, ok := completed.CompletionProof(); !ok || proof.Limitation != limitation {
		t.Fatalf("proof = %+v (present=%v), want the recorded limitation", proof, ok)
	}
}

// A visual request can be behaviorally verified and still have a partial
// proof: the appearance itself was never observed. The durable state records
// the limitation while keeping the successful check and the observed change.
func TestCompleteWithEvidenceRecordsVisualAppearanceLimitation(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Make the project cards have a subtle, soft-edged appearance near the borders.")
	if intent.Kind != workspace.ObjectiveMutation {
		t.Fatalf("intent = %s, want mutation", intent.Kind)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{
		{Results: []agent.ToolOutcome{{
			CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "styles.css"},
			Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
				"path": "styles.css", "bytes": 10, "diff": "changed",
			}},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "verify-1", ToolName: "verify", Args: map[string]any{"checks": []any{}},
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{Command: "verify", Class: agent.VerificationBehavioral},
			},
		}}},
	})
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		VerificationLimitation: "visual appearance was not directly observed; implementation and behavior passed",
	})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	if state := completed.ObjectiveState(); state != ObjectiveCompletedLimited {
		t.Fatalf("objective state = %s, want %s", state, ObjectiveCompletedLimited)
	}
	proof, ok := completed.CompletionProof()
	if !ok {
		t.Fatal("no completion proof")
	}
	if proof.Limitation == "" {
		t.Fatal("the visual limitation was not recorded")
	}
	if len(proof.Verified) == 0 {
		t.Fatal("the successful behavior check was not recorded")
	}
}

// The limitation is not a bypass for a missing change: a host that reports it
// without an observed change still fails the durable completion boundary.
func TestVerificationLimitationDoesNotCompleteWithoutChange(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Update index.html")
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	_, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		VerificationLimitation: "no supported verification command was discovered for this workspace",
	})
	if !errors.Is(err, ErrUnprovenCompletion) {
		t.Fatalf("completion error = %v, want ErrUnprovenCompletion", err)
	}
	current, _ := controller.Current()
	if current.ObjectiveState() == ObjectiveCompletedLimited || current.Status.IsTerminal() {
		t.Fatalf("an unobserved change was completed: status=%s objective=%s",
			current.Status, current.ObjectiveState())
	}
}

// The limitation must also survive persistence: a resumed projection reports
// the same truthful state instead of reverting to "no recorded proof".
func TestVerificationLimitationSurvivesCheckpoint(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, nil)
	intent := workspace.BuildIntentContract("Update index.html")
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "index.html"},
		Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
			"path": "index.html", "bytes": 10, "diff": "changed",
		}},
	}}}})
	if _, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		VerificationLimitation: "no supported verification command was discovered for this workspace",
	}); err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}

	restored, found, err := NewController(store, nil).Restore()
	if err != nil || !found {
		t.Fatalf("Restore: found=%v err=%v", found, err)
	}
	if state := restored.ObjectiveState(); state != ObjectiveCompletedLimited {
		t.Fatalf("restored objective = %s, want %s", state, ObjectiveCompletedLimited)
	}
}

// A mutation proof records whether the user received a final answer. The
// answer is not evidence that the change happened, but its absence is why a
// host can show a verified task with no report.
func TestCompleteWithEvidenceRecordsAnswerForMutation(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Update index.html")
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "index.html"},
		Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
			"path": "index.html", "bytes": 10, "diff": "changed",
		}},
	}}}})
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		Answered:               true,
		VerificationLimitation: "no supported verification command was discovered for this workspace",
	})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	proof, ok := completed.CompletionProof()
	if !ok || !proof.Answered {
		t.Fatalf("proof = %+v (present=%v), want the delivered answer recorded", proof, ok)
	}
}

// A limitation is not a substitute for the observation class the request
// requires. The durable boundary must refuse it even when a host hands it a
// complete verdict, so a second completion authority cannot publish a weaker
// proof.
func TestVerificationLimitationDoesNotStandInForAnObservationClass(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("I want it to display continuously in a closed loop.")
	if required := requiredObservation(&intent); required == "" {
		t.Fatalf("fixture contract carries no observation requirement: %+v", intent)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "index.html"},
		Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
			"path": "index.html", "bytes": 10, "diff": "changed",
		}},
	}}}})
	_, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		VerificationLimitation: "no supported verification command was discovered for this workspace",
	})
	if !errors.Is(err, ErrUnprovenCompletion) {
		t.Fatalf("completion error = %v, want ErrUnprovenCompletion", err)
	}
	current, _ := controller.Current()
	if current.ObjectiveState() == ObjectiveCompletedLimited || current.Status.IsTerminal() {
		t.Fatalf("a limitation completed a modality objective: status=%s objective=%s",
			current.Status, current.ObjectiveState())
	}
}

// An unmeasurable quality (timing, frame cost) is a limitation the durable
// proof records, not a mandatory modality the completion boundary can refuse.
// The change and its successful behavioral check are still the evidence; the
// proof must say what could not be measured.
func TestCompleteWithEvidenceRecordsUnmeasurableQualityLimitation(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Update styles.css so the projects scroll runs smoothly.")
	if intent.Kind != workspace.ObjectiveMutation {
		t.Fatalf("intent = %s, want mutation", intent.Kind)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{
		{Results: []agent.ToolOutcome{{
			CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "styles.css"},
			Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
				"path": "styles.css", "bytes": 10, "diff": "changed",
			}},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "verify-1", ToolName: "verify", Args: map[string]any{"checks": []any{}},
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{Command: "verify", Class: agent.VerificationBehavioral},
			},
		}}},
	})
	const limitation = "the request asks for a timing or performance observation; no capability in this runtime measures it"
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete:               true,
		VerificationLimitation: limitation,
	})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	if state := completed.ObjectiveState(); state != ObjectiveCompletedLimited {
		t.Fatalf("objective state = %s, want %s", state, ObjectiveCompletedLimited)
	}
	proof, ok := completed.CompletionProof()
	if !ok {
		t.Fatal("no completion proof")
	}
	if len(proof.Verified) == 0 {
		t.Fatal("the successful behavioral check was dropped")
	}
	if !strings.Contains(proof.Limitation, "performance") {
		t.Fatalf("proof limitation = %q, want the unmeasured quality recorded", proof.Limitation)
	}
	if summary := completed.CompletionSummary(); !strings.Contains(summary, "limited verification") || !strings.Contains(summary, "performance") {
		t.Fatalf("completion summary = %q, want the recorded limitation", summary)
	}
}
