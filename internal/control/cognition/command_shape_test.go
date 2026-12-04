package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
)

// A raw command must produce an execution shape with the command surface
// available. Its URL is an argument, not an external-knowledge requirement:
// classifying it as external narrowed the tool set to web capabilities that
// were never configured, while the execution tool the request needed stayed
// withheld.
func TestRawCommandShapeNeedsExecutionAndNoExternalKnowledge(t *testing.T) {
	const command = `python3 -m http.server 8765 & open -a "Google Chrome" http://127.0.0.1:8765/`
	intent := workspace.BuildIntentContract(command)
	shape := BuildShape(intent, ShapeParams{Authority: "build", Intent: "execute"})
	if shape.Kind != contract.ObjectiveExecution {
		t.Fatalf("kind = %s, want execution", shape.Kind)
	}
	if !shape.NeedsExecution {
		t.Fatal("the command shape does not need execution")
	}
	if shape.External.Required {
		t.Fatalf("the command URL was classified as external knowledge: %s", shape.External.Reason)
	}
	if len(shape.Mutation.Paths) != 0 {
		t.Fatalf("command arguments became mutation paths: %v", shape.Mutation.Paths)
	}
	evidence := NewEvidenceState()
	suff := EvaluateSufficiency(shape, evidence, ExecutionState{}, false)
	bash := tools.NewBashTool(t.TempDir())
	set := Candidates(shape, evidence, ExecutionState{}, []agent.Tool{bash}, RepositoryFacts{}, suff)
	found := false
	for _, tool := range set.Tools {
		if tool.Name() == "bash" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bash was withheld (stage %s, missing %v): %+v", suff.Stage, suff.Missing, set.Excluded)
	}
}
