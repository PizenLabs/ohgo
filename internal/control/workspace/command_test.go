package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A command line is an execution request. Treating it as prose withheld the
// execution surface and then reported the missing program output as a review
// failure, so the user had to switch workspaces and still could not run it.
func TestShellCommandIsAnExecutionContract(t *testing.T) {
	const command = `python3 -m http.server 8765 & open -a "Google Chrome" http://127.0.0.1:8765/`
	intent := BuildIntentContract(command)
	if got := Classify(command); got != IntentExecute {
		t.Fatalf("Classify(%q) = %s, want %s", command, got, IntentExecute)
	}
	if intent.Kind != contract.ObjectiveExecution {
		t.Fatalf("contract kind = %s, want execution", intent.Kind)
	}
	if !intent.DirectCommand {
		t.Fatal("the command line was not marked direct")
	}
	if intent.ExecutionMode != contract.ExecutionRuntime {
		t.Fatalf("execution mode = %q, want runtime for a served page", intent.ExecutionMode)
	}
	if intent.Grounding == nil || intent.Grounding.Action != contract.GroundingExecute {
		t.Fatalf("grounding = %+v, want execute", intent.Grounding)
	}
	if len(intent.Targets) != 0 {
		t.Fatalf("command arguments became targets: %+v", intent.Targets)
	}
}

// The URL's port and trailing slash are URL syntax. Reading them as a
// repository path demanded target content from a request that named no file.
func TestURLPortIsNotARepositoryTarget(t *testing.T) {
	intent := BuildIntentContract("why does http://127.0.0.1:8765/ show the old page?")
	for _, target := range intent.Targets {
		if target.Kind == contract.TargetPath && target.Value == "8765" {
			t.Fatalf("URL port became a path target: %+v", intent.Targets)
		}
	}
}

func TestShellCommandDetection(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{`python3 -m http.server 8765 & open -a "Google Chrome" http://127.0.0.1:8765/`, true},
		{"python3 -m http.server 8765", true},
		{"open -a Safari https://example.com", true},
		{"go test ./...", true},
		{"git status", true},
		{"ls -la", true},
		{"cat README.md", true},
		{"npm run build", true},
		{"./scripts/serve.sh", true},
		{"/usr/local/bin/serve --port 8080", true},
		{"go deeper", false},
		{"go to the store", false},
		{"open the page", false},
		{"find the bug", false},
		{"make it green", false},
		{"python is a language", false},
		{"Inspect this project and explain the architecture.", false},
		{"run this project with a new tab", false},
		{"git status and explain it?", false},
	}
	for _, test := range tests {
		if got := IsShellCommand(test.text); got != test.want {
			t.Errorf("IsShellCommand(%q) = %v, want %v", test.text, got, test.want)
		}
	}
}
