package agent

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func stagedReleaseTurn(paths ...string) Turn {
	changes := make([]StagedChange, 0, len(paths))
	for _, path := range paths {
		changes = append(changes, StagedChange{
			Path: path, Op: "modify", TransactionID: "tx-release", ShadowRoot: "/tmp/shadow",
		})
	}
	return Turn{Results: []ToolOutcome{{
		CallID: "stage-release", ToolName: "bash",
		Args: map[string]any{"command": "scripts/release.sh bump 1.0.8"},
		Result: Result{
			Text: "staged", Executes: true, Finished: true,
			StagedChanges: changes, TransactionID: "tx-release",
			TransactionOutcome: TransactionActive,
		},
	}}}
}

func taskSpecificReleaseCheckTurn() Turn {
	return Turn{Results: []ToolOutcome{{
		CallID: "release-check", ToolName: "bash",
		Args: map[string]any{"command": "scripts/release.sh check v1.0.8"},
		Result: Result{
			Text: "release: ok", Executes: true, Finished: true, Verifies: true,
			Verification: &VerificationEvidence{
				Command: "scripts/release.sh check v1.0.8", Check: contract.CheckAny,
				Class: VerificationStatic, TaskSpecific: true, TransactionID: "tx-release",
			},
			TransactionID: "tx-release", TransactionOutcome: TransactionActive,
		},
	}}}
}

func TestTaskSpecificReceiptVerifiesOnlyMetadataChanges(t *testing.T) {
	t.Run("metadata-only", func(t *testing.T) {
		turns := []Turn{
			stagedReleaseTurn("Cargo.toml", "Cargo.lock", "CHANGELOG.md"),
			taskSpecificReleaseCheckTurn(),
			{Assistant: ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Updated the version metadata and verified it."}},
				StopReason: ai.StopEndTurn,
			}},
		}
		mutated, verified := CompletionEvidence(turns, true)
		if !mutated || !verified {
			t.Fatalf("CompletionEvidence = mutated:%v verified:%v, want metadata release verified", mutated, verified)
		}
		completion := EvaluateCompletion(turns, true)
		if !completion.Complete() {
			t.Fatalf("EvaluateCompletion = %s (%s), want complete", completion.State, completion.Reason)
		}
	})

	t.Run("code-edit", func(t *testing.T) {
		turns := []Turn{
			stagedReleaseTurn("Cargo.toml", "src/lib.rs"),
			taskSpecificReleaseCheckTurn(),
			{Assistant: ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Updated Cargo.toml and src/lib.rs."}},
				StopReason: ai.StopEndTurn,
			}},
		}
		mutated, verified := CompletionEvidence(turns, true)
		if !mutated {
			t.Fatal("staged code edit was not observed as a mutation")
		}
		if verified {
			t.Fatal("task-specific release receipt verified a code edit")
		}
		if completion := EvaluateCompletion(turns, true); completion.Complete() {
			t.Fatalf("structurally incomplete code edit with only a task receipt was reported complete: %+v", completion)
		}
	})
}
