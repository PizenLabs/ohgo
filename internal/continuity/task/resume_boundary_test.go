package task

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func snapshotForFile(root, path string) *agent.TargetSnapshot {
	return &agent.TargetSnapshot{
		Root: root,
		Entries: []agent.TargetSnapshotEntry{{
			Target: contract.Target{Kind: contract.TargetPath, Value: path},
			Files:  []agent.FileState{{Path: path, Exists: true}},
		}},
	}
}

// Explicit resume re-validates the target files against the review-time
// hashes, reports drift, and clears stale closure evidence so the next
// projection can re-arm the tool surface.
func TestResumeRevalidatesSourceHashesAndRearmsBoundary(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "note.txt")
	if err := os.WriteFile(target, []byte("first\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	storeDir := t.TempDir()
	store := NewStore(storeDir)
	controller := NewController(store, nil)
	intent := contract.IntentContract{
		Objective: "fix note.txt",
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "note.txt"}},
	}
	begun, err := controller.Begin(intent, snapshotForFile(root, "note.txt"))
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	evidence := controller.Evidence()
	evidence.Requirements = []cognition.Requirement{{Key: "verification:behavioral"}}
	evidence.Items = []cognition.EvidenceItem{
		{ID: "conclusion:terminal", Status: cognition.StatusKnown, Retention: cognition.RetentionDiagnostic, Summary: "UNRESOLVED"},
		{ID: "file:note.txt", Status: cognition.StatusKnown, Retention: cognition.RetentionStructural, Summary: "read note.txt", Value: "first"},
	}
	evidence.Failures = []cognition.FailureRecord{{
		Signature: "edit\x00path:note.txt", Tool: "edit",
		Class: agent.ToolFailureInvocationRejected, Failures: 1, Summary: "anchor not found",
	}}
	reviewed, err := controller.ReviewUnresolved(
		"the action surface was closed by projection.answer_boundary",
		agent.RunConclusion{
			Status:          agent.ConclusionUnresolved,
			Reason:          agent.ConclusionChangeNotApplied,
			SurfaceClosedBy: "projection.answer_boundary",
		})
	if err != nil {
		t.Fatalf("ReviewUnresolved: %v", err)
	}
	if reviewed.SourceHashes["note.txt"] == "" {
		t.Fatalf("review boundary recorded no source hash: %+v", reviewed.SourceHashes)
	}

	if err := os.WriteFile(target, []byte("edited outside ohgo\n"), 0o644); err != nil {
		t.Fatalf("simulate drift: %v", err)
	}
	if _, _, err := controller.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	reopened := NewController(NewStore(storeDir), nil)
	resumed, err := reopened.ResumeTask(begun.ID)
	if err != nil {
		t.Fatalf("ResumeTask: %v", err)
	}
	if resumed.Status != StatusRunning {
		t.Fatalf("status = %s, want RUNNING", resumed.Status)
	}
	if len(resumed.SourceHashes) != 0 {
		t.Fatalf("source hashes survived explicit resume: %+v", resumed.SourceHashes)
	}
	ev := reopened.Evidence()
	if len(ev.Requirements) != 0 || len(ev.FailureState().Refusals) != 0 {
		t.Fatalf("stale boundary evidence survived resume: requirements=%+v failures=%+v", ev.Requirements, ev.FailureState())
	}
	if _, ok := ev.Find("conclusion:terminal"); ok {
		t.Fatal("stale conclusion evidence survived resume")
	}
	if _, ok := ev.Find("file:note.txt"); !ok {
		t.Fatal("observed repository fact was dropped on resume")
	}
	if got := reopened.Recovery(); got.State != RecoveryReconstructed || !strings.Contains(got.Detail, "note.txt (changed)") {
		t.Fatalf("recovery = %+v, want reconstructed with source drift", got)
	}
}

func TestTaskResolutionDistinguishesOutcomes(t *testing.T) {
	if got := (Task{Status: StatusNeedsReview, Conclusion: &agent.RunConclusion{
		Status: agent.ConclusionUnresolved, Reason: agent.ConclusionVerificationNotEstablished,
	}}).Resolution(); got != agent.ResolutionPartialWithGaps {
		t.Fatalf("verification review resolution = %s, want PARTIAL_WITH_GAPS", got)
	}
	if got := (Task{Status: StatusNeedsReview, Conclusion: &agent.RunConclusion{
		Status: agent.ConclusionUnresolved, Reason: agent.ConclusionChangeNotApplied,
	}}).Resolution(); got != agent.ResolutionUnresolved {
		t.Fatalf("failed-change review resolution = %s, want UNRESOLVED", got)
	}
	if got := (Task{Status: StatusBlockedEnvironment}).Resolution(); got != agent.ResolutionPartialWithGaps {
		t.Fatalf("blocked-env resolution = %s, want PARTIAL_WITH_GAPS", got)
	}
	if got := (Task{Status: StatusCompleted}).Resolution(); got != agent.ResolutionPartialWithGaps {
		t.Fatalf("unproven completion resolution = %s, want PARTIAL_WITH_GAPS", got)
	}
}
