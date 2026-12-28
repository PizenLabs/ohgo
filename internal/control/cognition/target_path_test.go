package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A bare filename in the request ("update changelog.json") names the only
// observed file with that basename. The shape keeps the literal token, so the
// target_state and completion checks must bridge it to the repository path a
// read or journal entry carries; otherwise a correct change can never close.
func TestBarePathTargetResolvesToUniqueObservedFile(t *testing.T) {
	shape := bareFileShape()
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-1", "internal/update/changelog.json", "{\"schema\":1}"),
		mutationTurn("edit-1", "internal/update/changelog.json"),
	})
	execution := ExecutionFromEvidence(state)
	if missingRequirement(state, execution, "target_state:changelog.json") {
		t.Fatalf("reading the only changelog.json did not establish target_state: %+v", state.Items)
	}
	if !mutationTargetsDone(shape, execution) {
		t.Fatalf("the changed file was not attributed to the bare target: mutated=%v", execution.MutatedPaths)
	}
}

// A staged transaction mutation is a runtime observation of the only file
// carrying the bare target's basename, even when the request did not read it
// through the file tool first.
func TestBarePathTargetResolvesToUniqueStagedMutation(t *testing.T) {
	shape := bareFileShape()
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "staged-1", ToolName: "bash",
		Args: map[string]any{"command": "./scripts/update-version.sh 0.1.12 --release"},
		Result: agent.Result{
			Text: "staged", Executes: true, Finished: true,
			TransactionID:      "tx-release",
			TransactionOutcome: agent.TransactionActive,
			StagedChanges: []agent.StagedChange{{
				Path:          "internal/update/changelog.json",
				Op:            "modify",
				TransactionID: "tx-release",
				ShadowRoot:    "/shadow/tx-release",
			}},
		},
	}}}})
	execution := ExecutionFromEvidence(state)
	if missingRequirement(state, execution, "target_state:changelog.json") {
		t.Fatalf("a staged mutation did not establish target_state: %+v", state.Items)
	}
}

// Two files with the same basename are not a name to guess between. A bare
// target stays unresolved until the request names a directory.
func TestBarePathTargetStaysUnresolvedWhenAmbiguous(t *testing.T) {
	shape := bareFileShape()
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-1", "internal/update/changelog.json", "{}"),
		readTurn("read-2", "docs/changelog.json", "{}"),
	})
	execution := ExecutionFromEvidence(state)
	if !missingRequirement(state, execution, "target_state:changelog.json") {
		t.Fatal("an ambiguous basename was accepted as the named target")
	}
}

func bareFileShape() TaskShape {
	return BuildShape(contract.IntentContract{
		Kind:         contract.ObjectiveMutation,
		Objective:    "update new version to v0.1.5 and update changelog.json",
		Targets:      []contract.Target{{Kind: contract.TargetPath, Value: "changelog.json"}},
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}, ShapeParams{Authority: "build"})
}

func missingRequirement(state *EvidenceState, execution ExecutionState, key string) bool {
	for _, requirement := range state.Missing(execution) {
		if requirement.Key == key {
			return true
		}
	}
	return false
}
