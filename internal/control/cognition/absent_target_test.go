package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func informationalPathShape(t *testing.T, exists bool) TaskShape {
	t.Helper()
	const path = "README/comments/tests"
	intent := contract.IntentContract{
		Objective: "Review the product surface described in " + path + ".",
		Kind:      contract.ObjectiveInformational,
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: path}},
	}
	return BuildShape(intent, ShapeParams{
		Authority: "fuzz",
		Intent:    "investigate",
		Snapshot: &agent.TargetSnapshot{
			Root: "/workspace",
			Entries: []agent.TargetSnapshotEntry{{
				Target:   contract.Target{Kind: contract.TargetPath, Value: path},
				Resolved: true,
				Files:    []agent.FileState{{Path: path, Exists: exists}},
			}},
		},
	})
}

// A named path observed absent before the run has no content to read. Keeping
// target_state/target_content as blocking needs makes the requirement
// impossible; the absence is the observation, and the projection must report
// it as an established limitation rather than an open obligation.
func TestAbsentNamedPathDoesNotBlockItsContentRequirements(t *testing.T) {
	shape := informationalPathShape(t, false)
	if len(shape.Mutation.AbsentPaths) != 1 || shape.Mutation.AbsentPaths[0] != "README/comments/tests" {
		t.Fatalf("absent paths = %v", shape.Mutation.AbsentPaths)
	}
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	for _, key := range []string{"target_state:README/comments/tests", "target_content:README/comments/tests"} {
		if containsString(suff.Missing, key) {
			t.Fatalf("%s still blocks after the path was observed absent: %+v", key, suff)
		}
	}
	joined := strings.Join(suff.Unresolved, "\n")
	for _, key := range []string{"target_state:README/comments/tests", "target_content:README/comments/tests"} {
		if !strings.Contains(joined, key) {
			t.Fatalf("%s was not reported as unresolved: %+v", key, suff.Unresolved)
		}
	}
}

// An existing path keeps both obligations: its absence is not established, so
// the runtime must still read it before claiming its state or content.
func TestPresentNamedPathStillRequiresStateAndContent(t *testing.T) {
	shape := informationalPathShape(t, true)
	if len(shape.Mutation.AbsentPaths) != 0 {
		t.Fatalf("present path recorded absent: %v", shape.Mutation.AbsentPaths)
	}
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	for _, key := range []string{"target_state:README/comments/tests", "target_content:README/comments/tests"} {
		if !containsString(suff.Missing, key) {
			t.Fatalf("%s is not required for a present path: %+v", key, suff.Missing)
		}
	}
}

// Directory targets carry no file states when the directory is absent. The
// captured existence is what tells the shape the path is not there; without
// it the path silently kept a content obligation.
func TestAbsentDirectoryTargetWithNoFilesIsKnownAbsent(t *testing.T) {
	const path = "README/comments/tests"
	absent := false
	intent := contract.IntentContract{
		Objective: "Review the product surface described in " + path + ".",
		Kind:      contract.ObjectiveInformational,
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: path, Directory: true}},
	}
	shape := BuildShape(intent, ShapeParams{
		Authority: "fuzz",
		Intent:    "investigate",
		Snapshot: &agent.TargetSnapshot{
			Root: "/workspace",
			Entries: []agent.TargetSnapshotEntry{{
				Target:   contract.Target{Kind: contract.TargetPath, Value: path, Directory: true},
				Resolved: true,
				Exists:   &absent,
			}},
		},
	})
	if len(shape.Mutation.AbsentPaths) != 1 || shape.Mutation.AbsentPaths[0] != path {
		t.Fatalf("absent paths = %v", shape.Mutation.AbsentPaths)
	}
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	for _, key := range []string{"target_state:" + path, "target_content:" + path} {
		if containsString(suff.Missing, key) {
			t.Fatalf("%s still blocks for an absent directory: %+v", key, suff)
		}
	}
}

// A deferred mutation phase must still reach the authority boundary. Resolving
// the absent target as "known" closed the phase to an answer before the model
// could be refused for writing under FUZZ, which hid the boundary the user
// needs to see.
func TestDeferredMutationPhaseKeepsAbsentTargetEvidence(t *testing.T) {
	shape := informationalPathShape(t, false)
	shape.Phase = true
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if !containsString(suff.Missing, "target_state:README/comments/tests") {
		t.Fatalf("a deferred phase lost its target obligation: %+v", suff)
	}
}
