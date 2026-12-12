package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

const stagedWorkflowPrompt = `Check this Go e-commerce project and understand how the main order/checkout flow works.

Start by investigating the project without changing anything. If you identify a concrete issue that needs reproduction or deeper investigation, investigate it and reproduce it without modifying source code.

If the issue is confirmed, switch to the appropriate workspace, implement the fix, run the relevant tests, and verify that the fix actually works.

Keep the same task context throughout the process. Do not create a new task for continuation or verification. Do not claim completion without evidence.`

func TestAnalyzeRequestUsesCapabilityAndStagedStructure(t *testing.T) {
	cases := []struct {
		text       string
		capability Capability
		intent     Intent
	}{
		{"What is this project about?", CapabilityRead, IntentRead},
		{"Why is this repository structured this way?", CapabilityRead, IntentRead},
		{"Run the tests.", CapabilityExecute, IntentExecute},
		{"Fix the checkout validation bug.", CapabilityMutate, IntentExecute},
		{"Reproduce the checkout failure.", CapabilityInvestigate, IntentInvestigate},
		{"Investigate the project first. If you confirm a concrete issue, fix it.", CapabilityInvestigate, IntentInvestigate},
		{stagedWorkflowPrompt, CapabilityInvestigate, IntentInvestigate},
		{"cat .gitignore", CapabilityRead, IntentRead},
		{"ls -la internal", CapabilityRead, IntentRead},
		{"git status --short", CapabilityRead, IntentRead},
		{"git diff --stat && git check-ignore -v .env", CapabilityRead, IntentRead},
		{"cat .gitignore > out.txt", CapabilityExecute, IntentExecute},
		{"git branch -D feature", CapabilityExecute, IntentExecute},
	}
	for _, tc := range cases {
		requirement := AnalyzeRequest(tc.text)
		if requirement.Capability != tc.capability || requirement.Intent != tc.intent {
			t.Errorf("AnalyzeRequest(%.40q) = %s/%s, want %s/%s",
				tc.text, requirement.Capability, requirement.Intent, tc.capability, tc.intent)
		}
	}
}

func TestDecideTransitionMatrix(t *testing.T) {
	cases := []struct {
		name         string
		active       Workspace
		origin       Workspace
		text         string
		kind         DecisionKind
		target       Workspace
		automatic    bool
		confirmation bool
	}{
		{"ask read", Ask, Ask, "Explain the checkout flow.", DecisionStay, Ask, false, false},
		{"ask greeting", Ask, Ask, "hello", DecisionStay, Ask, false, false},
		{"ask read-only shell", Ask, Ask, "cat .gitignore", DecisionStay, Ask, false, false},
		{"ask git status", Ask, Ask, "git status --short", DecisionStay, Ask, false, false},
		{"ask mutating shell", Ask, Ask, "cat .gitignore > out.txt", DecisionConfirm, Build, false, true},
		{"ask execute", Ask, Ask, "Run the tests.", DecisionConfirm, Build, false, true},
		{"ask mutation", Ask, Ask, "Fix the checkout bug.", DecisionConfirm, Build, false, true},
		{"ask investigate", Ask, Ask, "Reproduce the checkout failure.", DecisionConfirm, Fuzz, false, true},
		{"ask staged", Ask, Ask, stagedWorkflowPrompt, DecisionConfirm, Fuzz, false, true},

		{"build mutation", Build, Build, "Fix the checkout bug.", DecisionStay, Build, false, false},
		{"build execute", Build, Build, "Run the tests.", DecisionStay, Build, false, false},
		{"build moderate read", Build, Build, "Check this project.", DecisionStay, Build, false, false},
		{"build read-only shell", Build, Build, "cat .gitignore", DecisionStay, Build, false, false},
		{"build strong question", Build, Build, "Why does this work?", DecisionConfirm, Ask, false, true},
		{"build investigate", Build, Build, "Reproduce the failure under load.", DecisionAutomatic, Fuzz, true, false},
		{"build staged", Build, Build, stagedWorkflowPrompt, DecisionAutomatic, Fuzz, true, false},

		{"fuzz investigate", Fuzz, Fuzz, "Reproduce the failure.", DecisionStay, Fuzz, false, false},
		{"fuzz execute", Fuzz, Fuzz, "Run the tests.", DecisionStay, Fuzz, false, false},
		{"fuzz moderate read", Fuzz, Fuzz, "Check this project.", DecisionStay, Fuzz, false, false},
		{"fuzz read-only shell", Fuzz, Fuzz, "git diff --stat", DecisionStay, Fuzz, false, false},
		{"fuzz strong question", Fuzz, Fuzz, "Why does this work?", DecisionConfirm, Ask, false, true},
		{"fuzz staged", Fuzz, Fuzz, stagedWorkflowPrompt, DecisionStay, Fuzz, false, false},
		// A task authorized for mutation may hand off automatically. A
		// standalone FUZZ task has no such authority and must ask.
		{"fuzz mutation authorized", Fuzz, Build, "Fix the checkout bug.", DecisionAutomatic, Build, true, false},
		{"fuzz mutation unauthorized", Fuzz, Fuzz, "Fix the checkout bug.", DecisionConfirm, Build, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := DecideTransition(tc.active, ContractFor(tc.origin), AnalyzeRequest(tc.text))
			if decision.Kind != tc.kind || decision.Target != tc.target {
				t.Fatalf("decision = %s %s -> %s, want %s %s -> %s",
					decision.Kind, decision.Current, decision.Target, tc.kind, tc.active, tc.target)
			}
			if decision.Automatic() != tc.automatic || decision.NeedsConfirmation() != tc.confirmation {
				t.Fatalf("automatic/confirm = %v/%v, want %v/%v",
					decision.Automatic(), decision.NeedsConfirmation(), tc.automatic, tc.confirmation)
			}
			if tc.kind != DecisionStay && decision.Reason == "" {
				t.Error("a moving decision has no user-facing reason")
			}
			if decision.Current != tc.active {
				t.Errorf("decision changed the current workspace: %s -> %s", tc.active, decision.Current)
			}
			// Automatic movement is limited to the execution side. No automatic
			// decision may name ASK at either endpoint.
			if decision.Automatic() && (decision.Current == Ask || decision.Target == Ask) {
				t.Errorf("automatic decision crossed ASK: %s -> %s", decision.Current, decision.Target)
			}
		})
	}
}

// classifiedTool declares a broad action surface but reports the capability of
// the specific invocation, the way the real bash tool does.
type classifiedTool struct {
	fakeTool
	classes []agent.ActionClass
	cap     agent.Tier
}

func (t classifiedTool) ActionClasses() []agent.ActionClass   { return t.classes }
func (t classifiedTool) Capability(map[string]any) agent.Tier { return t.cap }

// A staged task moves phase through the model's own actions, not only through
// new user text. The capability a call needs is read from the call itself, so
// the control plane can apply the ordinary automatic policy before the call
// reaches the workspace that cannot perform it.
func TestToolCallTransitionRoutesCapabilityBoundary(t *testing.T) {
	finding := map[string]any{"kind": "finding", "target": "checkout", "reproduction": "submit", "evidence": "404"}
	change := map[string]any{"kind": "change", "target": "checkout"}
	plan := map[string]any{"kind": "plan", "target": "checkout"}
	write := map[string]any{"path": "checkout.go", "content": "package checkout\n"}

	artifact := fakeTool{name: "artifact", tier: agent.TierRead}
	writeTool := fakeTool{name: "write", tier: agent.TierWrite}
	readShell := classifiedTool{
		fakeTool: fakeTool{name: "bash", tier: agent.TierExec},
		classes:  []agent.ActionClass{agent.ActionExecute, agent.ActionMutate},
		cap:      agent.TierExec,
	}
	writeShell := classifiedTool{
		fakeTool: fakeTool{name: "bash", tier: agent.TierExec},
		classes:  []agent.ActionClass{agent.ActionExecute, agent.ActionMutate},
		cap:      agent.TierWrite,
	}

	cases := []struct {
		name      string
		active    Workspace
		tool      agent.Tool
		args      map[string]any
		automatic bool
		target    Workspace
	}{
		{"build finding", Build, artifact, finding, true, Fuzz},
		{"build change", Build, artifact, change, false, ""},
		{"fuzz finding", Fuzz, artifact, finding, false, ""},
		{"fuzz change", Fuzz, artifact, change, true, Build},
		{"fuzz write", Fuzz, writeTool, write, true, Build},
		{"ask write", Ask, writeTool, write, false, ""},
		{"fuzz plan", Fuzz, artifact, plan, false, ""},
		{"build write", Build, writeTool, write, false, ""},
		// A shell declares mutation as a possible class. The invocation, not
		// the declaration, decides whether this call needs BUILD.
		{"fuzz read-only shell", Fuzz, readShell, map[string]any{"command": "ls -la"}, false, ""},
		{"fuzz mutating shell", Fuzz, writeShell, map[string]any{"command": "touch x"}, true, Build},
		{"build read-only shell", Build, readShell, map[string]any{"command": "go test ./..."}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origin := tc.active
			if tc.active == Fuzz {
				// A FUZZ phase of a BUILD-authorized master task: this is the
				// internal execution loop the policy must keep automatic.
				origin = Build
			}
			decision, automatic := ToolCallTransition(tc.active, ContractFor(origin), tc.tool, tc.args)
			if automatic != tc.automatic {
				t.Fatalf("automatic = %v, want %v (decision=%+v)", automatic, tc.automatic, decision)
			}
			if automatic && decision.Target != tc.target {
				t.Fatalf("target = %s, want %s", decision.Target, tc.target)
			}
			if automatic && (decision.Current == Ask || decision.Target == Ask) {
				t.Fatalf("a tool handoff crossed ASK: %s -> %s", decision.Current, decision.Target)
			}
		})
	}
}

// The exact failure that exposed the missing tool-boundary handoff: a BUILD
// session files a finding, and the control plane moves to FUZZ rather than
// letting the artifact tool refuse the call.
func TestToolCallTransitionMovesBuildToFuzzForAFindingArtifact(t *testing.T) {
	artifact := fakeTool{name: "artifact", tier: agent.TierRead}
	decision, ok := ToolCallTransition(Build, ContractFor(Build), artifact, map[string]any{
		"kind": "finding", "target": "order/checkout",
		"reproduction": "POST /api/v1/orders", "evidence": "404",
	})
	if !ok || !decision.Automatic() || decision.Target != Fuzz {
		t.Fatalf("finding under BUILD = %+v automatic=%v, want an automatic FUZZ handoff", decision, ok)
	}
}

// A shell that declares ActionMutate is not mutating just because the tool can
// mutate. Treating the declared class as the invocation moved every read-only
// inspection from FUZZ to BUILD and reported a repository change the request
// never asked for.
func TestToolCallTransitionKeepsReadOnlyShellInFuzz(t *testing.T) {
	shell := classifiedTool{
		fakeTool: fakeTool{name: "bash", tier: agent.TierExec},
		classes:  []agent.ActionClass{agent.ActionExecute, agent.ActionMutate},
		cap:      agent.TierExec,
	}
	decision, automatic := ToolCallTransition(Fuzz, ContractFor(Build), shell, map[string]any{"command": "ls /Applications"})
	if automatic {
		t.Fatalf("read-only shell under FUZZ moved to %s: %+v", decision.Target, decision)
	}
}

// Analysis and policy are pure: inspecting them never moves authority.
func TestTransitionDecisionIsDataOnly(t *testing.T) {
	for _, active := range All() {
		before := active
		decision := DecideTransition(active, ContractFor(active), AnalyzeRequest("reproduce the failure"))
		if active != before {
			t.Fatal("the decision mutated its input workspace")
		}
		if decision.Current != active {
			t.Fatalf("decision reported current %s, want %s", decision.Current, active)
		}
	}
}

// "Run the build and tests" names tests as an object, not as an imperative
// test probe. The clause splitter can make that object the next clause head;
// treating its plural as the verb "test" moved an explicit BUILD request to
// FUZZ, where the change was forbidden and the one-shot run ended.
func TestPluralTestsDoNotRouteToInvestigation(t *testing.T) {
	for _, text := range []string{
		"Change the client input loop. Run the build and tests. Verify the live page.",
		"Fix the parser. Run the tests.",
	} {
		requirement := AnalyzeRequest(text)
		if requirement.Capability != CapabilityMutate {
			t.Errorf("AnalyzeRequest(%q) = %s, want mutate", text, requirement.Capability)
		}
	}
}

// The singular imperative still names a FUZZ probe.
func TestSingularTestStillInvestigates(t *testing.T) {
	if got := AnalyzeRequest("Test the parser for malformed input").Capability; got != CapabilityInvestigate {
		t.Fatalf("singular test capability = %s, want investigate", got)
	}
}

// A later sentence is a new clause. "A regression was introduced. Run go test
// to reproduce" used to merge into one clause headed by "a"; the execution
// verb was lost and an explicit FUZZ reproduction was narrowed to ASK.
func TestSentenceBoundaryKeepsLaterExecution(t *testing.T) {
	text := "A regression was introduced in calc.go after the previous fix. Run go test ./... to reproduce, read calc.go, and report the exact defect. Do not modify any file."
	requirement := AnalyzeRequest(text)
	if requirement.Capability == CapabilityRead {
		t.Fatalf("AnalyzeRequest(%q) = read, want execution/investigation", text)
	}
}
