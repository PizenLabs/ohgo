package workspace

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestClassifyReadsCapabilityNotGrammar(t *testing.T) {
	// The classifier must key on the requested capability, not punctuation or
	// sentence form (§6): a question can carry execution intent and an
	// imperative can be informational.
	cases := []struct {
		text string
		want Intent
	}{
		{"Explain what this function does.", IntentRead},
		{"what is Golang?", IntentRead},
		{"Why does this function use sync.Map?", IntentRead},
		{"How does the parser work?", IntentRead},
		{"summarize the diff", IntentRead},
		{"compare these two approaches", IntentRead},
		{"what changed?", IntentRead},
		{"Why did this edge case fail?", IntentRead},
		{"describe the architecture", IntentRead},

		{"Fix this bug.", IntentExecute},
		{"implement the fix", IntentExecute},
		{"Now fix it.", IntentExecute},
		{"Can you run the tests and tell me if this is safe?", IntentExecute},
		{"refactor the module", IntentExecute},
		{"delete the dead code", IntentExecute},
		{"Apply the patch.", IntentExecute},

		{"Try to break this parser.", IntentInvestigate},
		{"reproduce the panic", IntentInvestigate},
		{"stress test the scheduler", IntentInvestigate},
		{"probe the edge cases", IntentInvestigate},
		{"benchmark the hot path", IntentInvestigate},
		{"see if it crashes under load", IntentInvestigate},
	}
	for _, tc := range cases {
		if got := Classify(tc.text); got != tc.want {
			t.Errorf("Classify(%q) = %s, want %s", tc.text, got, tc.want)
		}
	}
}

func TestClassifyFallsBackToTheLowerAuthority(t *testing.T) {
	// Ambiguity may reduce authority, never increase it (§17). Every example
	// the spec calls ambiguous must classify as READ, the lowest authority.
	for _, text := range []string{
		"Take a look at this.",
		"Can you handle this?",
		"Check this.",
		"Make this better.",
		"",
		"hi",
		"...",
	} {
		if got := Classify(text); got != IntentRead {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentRead)
		}
	}
}

func TestClassifyPrefersInvestigationOverExecution(t *testing.T) {
	// A request that asks to both probe and change is safer served by FUZZ:
	// the lower authority wins when the signals are mixed.
	if got := Classify("fix it and then try to break it again"); got != IntentInvestigate {
		t.Errorf("mixed intent = %s, want %s", got, IntentInvestigate)
	}
}

// A read opener must not hide a later mutation clause joined by a sequencing
// word. Without this, "inspect X and then add Y" runs as a read-only turn and
// the requested change is silently never attempted.
func TestClassifyKeepsMutationAfterSequencedReadClause(t *testing.T) {
	for _, text := range []string{
		"Inspect the server and then add a timeout.",
		"Inspect the server, and then add a timeout.",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentExecute)
		}
	}
}

// The mutation vocabulary is finite and deliberate. These are the forms the
// contract promises to recognise; a regression here means a clear change
// request is silently routed to READ.
func TestClassifyCoversMutationVocabulary(t *testing.T) {
	for _, text := range []string{
		"Fix the parser.",
		"Add a timeout.",
		"Change the retry count.",
		"Update the README.",
		"Remove the dead branch.",
		"Delete the stale file.",
		"Write the migration.",
		"Create a new handler.",
		"Implement the cache.",
		"Refactor the loop.",
		"Rename the field.",
		"Clean up the imports.",
		"Tidy up the imports.",
		"Make sure the server times out after 5s.",
		"Ensure the server times out after 5s.",
		"Organize the package.",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentExecute)
		}
	}
}

// A visual alignment request is a repository change even when it is framed as
// "I want to ..." and its head token is a pronoun. The recorded failure
// classified a scrolling-row fix as informational, so BUILD reported
// mutation=forbidden and the model had to answer a change it could not make.
func TestClassifyTreatsLayoutAlignmentAsRepositoryChange(t *testing.T) {
	text := "currently, the scrolling section displaying projects running from left to right is running right against the edge of the screen, I want to limit it to align with the overall website layout"
	if got := Classify(text); got != IntentExecute {
		t.Errorf("Classify = %s, want %s", got, IntentExecute)
	}
	if !RequestsMutation(text) {
		t.Fatal("RequestsMutation = false, want a repository change")
	}
	c := BuildIntentContract(text)
	if c.Kind != ObjectiveMutation {
		t.Fatalf("contract kind = %s, want mutation", c.Kind)
	}
	requirement := AnalyzeRequest(text)
	if requirement.Capability != CapabilityMutate || requirement.Strength != StrengthStrong {
		t.Fatalf("requirement = %+v, want a strong mutation requirement", requirement)
	}
}

// A desired-behaviour follow-up ("I want it to …") is a repository change even
// without an imperative head. The recorded failure classified the closed-loop
// follow-up as informational, so BUILD reported mutation=forbidden and no
// change was executed.
func TestClassifyTreatsDesiredBehaviourAsRepositoryChange(t *testing.T) {
	for _, text := range []string{
		`I want it to display continuously in a closed loop instead of creating a gap like in the illustration. @"Screenshot 2026-11-28 at 5.06.31 PM.png"`,
		"I want it to loop without a visible gap.",
		"I'd like it to keep scrolling continuously.",
		"we need it to display without a gap",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentExecute)
		}
		if !RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = false, want a repository change", text)
		}
		c := BuildIntentContract(text)
		if c.Kind != ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want mutation", text, c.Kind)
		}
		if c.Grounding == nil || !c.Grounding.MutationIntent || c.Grounding.Action != contract.GroundingMutate {
			t.Errorf("grounding for %q = %+v, want a grounded mutation", text, c.Grounding)
		}
		requirement := AnalyzeRequest(text)
		if requirement.Capability != CapabilityMutate || requirement.Intent != IntentExecute {
			t.Errorf("AnalyzeRequest(%q) = %+v, want mutation under EXECUTE", text, requirement)
		}
		if route := RouteTurn(Ask, text); route.Allowed() || route.Required != Build {
			t.Errorf("ASK route for %q = %+v, want BUILD required", text, route)
		}
	}
}

// The desire frame must not turn a question or an explanation about the same
// behaviour into a change request.
func TestDesiredBehaviourQuestionsStayInformational(t *testing.T) {
	for _, text := range []string{
		"Do I want it to display continuously?",
		"Explain why I want it to display continuously.",
		"I want to know whether it should display continuously.",
		"Why would I want it to loop?",
	} {
		if got := Classify(text); got != IntentRead {
			t.Errorf("Classify(%q) = %s, want READ", text, got)
		}
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want no change request", text)
		}
		if kind := BuildIntentContract(text).Kind; kind != ObjectiveInformational {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want informational", text, kind)
		}
	}
}

// A question about alignment stays informational; only the request to change
// it carries a mutation.
func TestLayoutQuestionsStayInformational(t *testing.T) {
	for _, text := range []string{
		"How do I limit the marquee to the page width?",
		"Why does the card row align with the viewport edge?",
		"Explain how to constrain the grid to the content width.",
	} {
		if got := Classify(text); got != IntentRead {
			t.Errorf("Classify(%q) = %s, want READ", text, got)
		}
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want no change request", text)
		}
	}
}

// A rework request is a repository change, not an ambiguous read. The verb
// family names the requested effect on an existing object; treating it as the
// READ fallback let "redesign it" answer a design follow-up with another plan
// and prove an informational contract the user never asked for.
func TestClassifyTreatsReworkAsRepositoryChange(t *testing.T) {
	for _, text := range []string{
		"redesign it",
		"Redesign the portfolio site.",
		"I want to redesign the site.",
		"we should revamp it",
		"let's restyle the header",
		"rework the layout",
		"revamp the landing page",
		"restyle the header",
		"overhaul the settings screen",
		"modernize the navigation",
		"reimplement the parser",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentExecute)
		}
		if !RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = false, want a repository change", text)
		}
		if c := BuildIntentContract(text); c.Kind != ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want mutation", text, c.Kind)
		} else if c.Grounding == nil || c.Grounding.Action != contract.GroundingMutate {
			t.Errorf("BuildIntentContract(%q) grounding = %+v, want a grounded mutation", text, c.Grounding)
		}
		requirement := AnalyzeRequest(text)
		if requirement.Capability != CapabilityMutate || requirement.Strength != StrengthStrong {
			t.Errorf("AnalyzeRequest(%q) = %+v, want a strong mutation requirement", text, requirement)
		}
		route := RouteTurn(Ask, text)
		if route.Allowed() || route.Required != Build {
			t.Errorf("ASK route for %q = %+v, want BUILD required", text, route)
		}
	}
}

// A question about a rework stays informational; only the imperative requests
// the change.
func TestClassifyKeepsReworkQuestionsInformational(t *testing.T) {
	for _, text := range []string{
		"Should the site be redesigned?",
		"How would you redesign this page?",
		"Why was the layout reworked?",
	} {
		if got := Classify(text); got != IntentRead {
			t.Errorf("Classify(%q) = %s, want READ", text, got)
		}
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want no change request", text)
		}
	}
}

// A mutation clause after a read opener is still the objective, including when
// the clause's mutation signal is a phrase rather than a leading verb.
func TestClassifyPreservesCompoundMutationVocabulary(t *testing.T) {
	for _, text := range []string{
		"Inspect the server and then change the timeout.",
		"Check the parser, then update the tests.",
		"Review the module and fix the leak.",
		"Inspect the server and make sure it times out.",
		"Check the imports, then tidy them up.",
		"Review the package, and ensure it compiles.",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentExecute)
		}
	}
}

// Later actionable clauses outrank read-oriented openers. This is the
// externally visible distinction between asking about execution and asking
// ohgo to perform it.
func TestClassifyUsesTheWholeRequestForMutationIntent(t *testing.T) {
	for _, text := range []string{
		"create a portfolio website",
		"check this project and create the missing files",
		"inspect the project, then fix the failing tests",
		"check this project and git commit the changes",
		"check this project and also create a website",
		"explain the bug and fix it",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want EXECUTE", text, got)
		}
		if contract := BuildIntentContract(text); contract.Kind != ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want mutation", text, contract.Kind)
		}
		route := RouteTurn(Build, text)
		if !route.Allowed() || route.Active != Build {
			t.Errorf("BUILD route for %q = %+v, want execution under BUILD", text, route)
		}
	}
	question := "tell me how to git commit these changes"
	if got := Classify(question); got != IntentRead {
		t.Errorf("informational git request = %s, want READ", got)
	}
	if contract := BuildIntentContract(question); contract.Kind != ObjectiveInformational {
		t.Errorf("BuildIntentContract(%q).Kind = %s, want informational", question, contract.Kind)
	}
}

// Tracing an existing flow is a read, not a probe. Classifying it as
// investigation forced ASK sessions to switch to FUZZ before they could
// answer a purely structural question.
func TestTraceFlowIsRead(t *testing.T) {
	text := "Trace the end-to-end order creation request flow: route -> handler -> service -> repository."
	prediction := ClassifyPrediction(text)
	if prediction.Intent != IntentRead || prediction.Strength != StrengthStrong {
		t.Fatalf("prediction = %+v, want a strong READ signal", prediction)
	}
	if got := AnalyzeRequest(text).Capability; got != CapabilityRead {
		t.Fatalf("capability = %s, want %s", got, CapabilityRead)
	}
	if route := RouteTurn(Ask, text); !route.Allowed() {
		t.Fatalf("ASK refused a read: %+v", route)
	}
}

// The exact product regression: a project-analysis request opened with the
// ambiguous verb "check" and a later explicit "analyze" clause. The later read
// verb is the request's objective; BUILD can perform the read capability, so
// the request stays in BUILD under the read-only grounding rather than forcing
// an unnecessary ASK transition.
func TestProjectAnalysisPromptRoutesToCapableWorkspace(t *testing.T) {
	text := "check this project and analyze what this project is about?"
	prediction := ClassifyPrediction(text)
	if prediction.Intent != IntentRead || prediction.Strength != StrengthStrong {
		t.Fatalf("prediction = %+v, want a strong READ signal", prediction)
	}
	decision := DecideTransition(Build, ContractFor(Build), AnalyzeRequest(text))
	if decision.Kind != DecisionStay || decision.Target != Build {
		t.Fatalf("decision = %+v, want the capable BUILD workspace", decision)
	}
}

// An investigative opener is the current objective, not a request to summarize
// what is already known. A later explanatory clause describes the deliverable
// of the investigation, so it must not become a rival READ signal: a contested
// prediction is ambiguous, BUILD keeps the turn, and FUZZ is never reached.
func TestInvestigativeObjectiveSurvivesAnExplanatoryClause(t *testing.T) {
	cases := []string{
		"investigate this project",
		"investigate this project and analyze what this project is about?",
		"explore how authentication works",
		"diagnose why checkout fails",
		"analyze how this subsystem is connected",
		"find where this behavior comes from",
		"find whether the cache is stale",
	}
	for _, text := range cases {
		t.Run(text, func(t *testing.T) {
			prediction := ClassifyPrediction(text)
			if prediction.Intent != IntentInvestigate || prediction.Strength != StrengthStrong {
				t.Fatalf("prediction = %+v, want a strong investigation", prediction)
			}
			requirement := AnalyzeRequest(text)
			if requirement.Capability != CapabilityInvestigate || requirement.Intent != IntentInvestigate {
				t.Fatalf("requirement = %+v, want investigation", requirement)
			}
			decision := DecideTransition(Build, ContractFor(Build), requirement)
			if !decision.Automatic() || decision.Target != Fuzz {
				t.Fatalf("decision = %+v, want an automatic BUILD -> FUZZ handoff", decision)
			}
		})
	}
}

// The investigation fix must not widen plain explanation. These requests ask
// for an answer, not for active probing, even though they contain investigative
// vocabulary. A leading read verb remains the objective.
func TestExplanatoryRequestsStayAsk(t *testing.T) {
	cases := []string{
		"what is this project about?",
		"analyze what this project is about",
		"check this project and analyze what this project is about?",
		"explain how authentication works",
		"understand why checkout fails",
		"look at the authentication flow",
		"compare the test failure modes",
	}
	for _, text := range cases {
		t.Run(text, func(t *testing.T) {
			prediction := ClassifyPrediction(text)
			if prediction.Intent != IntentRead {
				t.Fatalf("prediction = %+v, want READ", prediction)
			}
			requirement := AnalyzeRequest(text)
			if requirement.Capability != CapabilityRead || requirement.Intent != IntentRead {
				t.Fatalf("requirement = %+v, want READ", requirement)
			}
		})
	}
}

// A discourse wrapper before an investigative verb must not hide the intent.
// The recorded failure classified "ok, proceed to investigate potential
// dangerous bugs" as ambiguous READ, so a security investigation ran in ASK
// without an execution surface and concluded BUG from source reading only.
func TestDiscourseWrappedInvestigationRoutesToFuzz(t *testing.T) {
	cases := []string{
		"ok, proceed to investigate potential dangerous bugs",
		"okay, proceed to investigate potential dangerous bugs",
		"please proceed to investigate dangerous bugs",
		"go ahead and investigate potential dangerous bugs",
		"look at the code and investigate potential dangerous bugs",
	}
	for _, text := range cases {
		t.Run(text, func(t *testing.T) {
			prediction := ClassifyPrediction(text)
			if prediction.Intent != IntentInvestigate {
				t.Fatalf("prediction = %+v, want INVESTIGATE", prediction)
			}
			if prediction.Strength != StrengthStrong && !strings.Contains(text, "look at") {
				t.Fatalf("prediction = %+v, want a strong investigation", prediction)
			}
			requirement := AnalyzeRequest(text)
			if requirement.Capability != CapabilityInvestigate || requirement.Intent != IntentInvestigate {
				t.Fatalf("requirement = %+v, want investigation", requirement)
			}
			route := RouteTurn(Ask, text)
			if route.Outcome != Require || route.Required != Fuzz {
				t.Fatalf("ASK route = %+v, want FUZZ authority required", route)
			}
		})
	}
}

// "Proceed to" is a wrapper, not a verb that changes the objective: a wrapped
// change request keeps its mutation authority.
func TestProceedWrapperPreservesExecuteIntent(t *testing.T) {
	for _, text := range []string{
		"proceed to fix all this P0 and P1 issues",
		"ok, proceed to fix the parser",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentExecute)
		}
	}
}

// The pathological noun use of "investigate" must not turn a normal change
// request into an investigation.
func TestInvestigativeNounDoesNotChangeAChangeRequest(t *testing.T) {
	if got := Classify("implement the investigate tool"); got != IntentExecute {
		t.Fatalf("Classify = %s, want EXECUTE", got)
	}
}

// A composite request that names both investigation and a fix keeps the
// BUILD authority it already has. Demoting it to FUZZ withheld the only tools
// that could implement the requested change and left the task unable to move
// through its second phase.
func TestLeadingInvestigationWithLaterMutationStaysInBuild(t *testing.T) {
	const text = "investigate and fix the checkout failure"

	prediction := ClassifyPrediction(text)
	if prediction.Intent != IntentInvestigate || prediction.Strength != StrengthStrong {
		t.Fatalf("prediction = %+v, want a strong investigation phase", prediction)
	}
	first := DecideTransition(Build, ContractFor(Build), AnalyzeRequest(text))
	if first.Kind != DecisionStay || first.Target != Build {
		t.Fatalf("initial decision = %+v, want a stay in BUILD", first)
	}

	// A follow-up change under a BUILD-authorized FUZZ task still crosses back
	// to the only mutation authority automatically.
	next := DecideTransition(Fuzz, ContractFor(Build), AnalyzeRequest("fix the checkout failure"))
	if !next.Automatic() || next.Target != Build {
		t.Fatalf("follow-up decision = %+v, want an automatic FUZZ -> BUILD handoff", next)
	}
}

// BUILD authority can perform an investigation; the automatic handoff is a
// routing preference, not a capability requirement. This is the invariant an
// explicit human BUILD choice relies on.
func TestBuildAuthorityCanRunInvestigationReadOnly(t *testing.T) {
	const text = "investigate this project and analyze what this project is about?"
	route := RouteTurn(Build, text)
	if !route.Allowed() || route.Active != Build || route.Intent != IntentInvestigate {
		t.Fatalf("route = %+v, want the BUILD authority running the investigation", route)
	}
	if contract := BuildIntentContract(text); contract.Kind != ObjectiveInformational {
		t.Fatalf("contract kind = %s, want informational", contract.Kind)
	}
}

func TestAmbiguousReadVerbStaysInACapableWorkspace(t *testing.T) {
	prediction := ClassifyPrediction("check this project")
	if prediction.Intent != IntentRead || prediction.Strength != StrengthModerate {
		t.Fatalf("prediction = %+v, want a moderate READ signal", prediction)
	}
	// BUILD can inspect the project. A vague read verb is not strong enough to
	// cross the ASK boundary, so the turn runs where the user already is.
	route := RouteTurn(Build, "check this project")
	if !route.Allowed() || route.Required != "" {
		t.Errorf("route = %+v, want the capable BUILD workspace", route)
	}
	decision := DecideTransition(Build, ContractFor(Build), AnalyzeRequest("check this project"))
	if decision.Proposed() {
		t.Errorf("decision = %+v, want no workspace change for a moderate read", decision)
	}
}

func TestGreetingDoesNotRequireAnAuthorityTransition(t *testing.T) {
	for _, active := range []Workspace{Ask, Fuzz, Build} {
		for _, text := range []string{"hi", "hello!", "good morning"} {
			route := RouteTurn(active, text)
			if !route.Allowed() || route.Active != active {
				t.Errorf("RouteTurn(%s, %q) = %+v, want a greeting in the selected workspace", active, text, route)
			}
		}
	}
}

// A question that merely mentions a mutation phrase stays informational. The
// contract must not invent a change request from explanatory language.
func TestClassifyDoesNotPromoteInformationalMutationPhrases(t *testing.T) {
	for _, text := range []string{
		"Explain how to make sure the server times out.",
		"What does tidy up mean here?",
		"How do I fix this?",
		"Why does clean up fail?",
		"Show me how to update the config.",
	} {
		if got := Classify(text); got != IntentRead {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentRead)
		}
	}
}

// A creation imperative ("make a game", "build a site") is a repository
// change even though it names no path. Classifying it as informational or as
// execution with mutation forbidden withdrew write/edit and trapped a
// greenfield build in the explore stage.
func TestCreationImperativeRequestsMutation(t *testing.T) {
	for _, text := range []string{
		"make flappy birds game end to end using html,css,js",
		"make a landing page for a coffee shop",
		"build a flappy birds game end to end using html,css,js",
		"build a complete, polished, playable browser game in this empty repository",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want execute", text, got)
		}
		if !RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = false, want a repository change", text)
		}
		c := BuildIntentContract(text)
		if c.Kind != ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want mutation", text, c.Kind)
		}
		if c.Grounding == nil || !c.Grounding.MutationIntent || c.Grounding.Action != contract.GroundingMutate {
			t.Errorf("grounding for %q = %+v, want a grounded mutation", text, c.Grounding)
		}
	}
}

// "build the project" compiles an existing artifact, "make sure the page
// loads" is a verification outcome, and a bare "make" names the build tool.
// None of them requests a repository change.
func TestCreationVerbDoesNotPromoteExecutionOrVerification(t *testing.T) {
	for _, text := range []string{
		"build the project",
		"make sure the site works",
		"use npx live-server and make sure the site works",
		"make",
		"Explain how to make sure the server times out.",
		"explain how to make a game",
	} {
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want no change request", text)
		}
		if kind := BuildIntentContract(text).Kind; kind == ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = mutation, want non-mutation", text)
		}
	}
}

// RequestsMutation is the completion contract, so it is narrower than routing:
// running tests is execution, not a repository change.
func TestRequestsMutationIsFiniteAndClauseAware(t *testing.T) {
	yes := []string{
		"Fix the parser.",
		"Tidy up the imports.",
		"Make sure the server times out.",
		"Ensure the server times out.",
		"Inspect the server and then add a timeout.",
		"Check the imports, then tidy them up.",
		"Review the module and fix the leak.",
		"Can you clean up the dead code?",
	}
	for _, text := range yes {
		if !RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = false, want true", text)
		}
	}

	no := []string{
		"Run the tests.",
		"Explain how to make sure the server times out.",
		"What does tidy up mean here?",
		"How do I fix this?",
		"Try to break the parser.",
		"Summarize the change.",
		"",
	}
	for _, text := range no {
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want false", text)
		}
	}
}

func TestIntentHandlerMapsToAuthority(t *testing.T) {
	cases := map[Intent]Workspace{
		IntentRead:        Ask,
		IntentInvestigate: Fuzz,
		IntentExecute:     Build,
	}
	for intent, want := range cases {
		if got := intent.Handler(); got != want {
			t.Errorf("%s.Handler() = %s, want %s", intent, got, want)
		}
	}
}

func TestRouteTurnTransitionMatrix(t *testing.T) {
	// The transition table is the authority contract (§8). Each row is a
	// matrix cell; the wrong cell is an implicit escalation.
	cases := []struct {
		name     string
		active   Workspace
		text     string
		allowed  bool
		required Workspace
	}{
		// ASK is execution-closed.
		{"ASK+READ", Ask, "explain this", true, ""},
		{"ASK+EXECUTE", Ask, "fix the bug", false, Build},
		{"ASK+INVESTIGATE", Ask, "try to break this", false, Fuzz},

		// BUILD and FUZZ may inspect and investigate; a transition policy may
		// prefer a narrower workspace, but the capability guard does not deny
		// work the authority already holds.
		{"BUILD+READ", Build, "why does this work?", true, ""},
		{"BUILD+EXECUTE", Build, "implement the fix", true, ""},
		{"BUILD+INVESTIGATE", Build, "reproduce the failure", true, ""},

		// FUZZ remains the selected no-mutation investigation workspace.
		{"FUZZ+READ", Fuzz, "explain this", true, ""},
		{"FUZZ+INVESTIGATE", Fuzz, "try to break this", true, ""},
		{"FUZZ+EXECUTE", Fuzz, "fix the bug", false, Build},
		{"FUZZ+RUN_TESTS", Fuzz, "run the tests", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route := RouteTurn(tc.active, tc.text)
			if route.Allowed() != tc.allowed {
				t.Errorf("allowed = %v, want %v", route.Allowed(), tc.allowed)
			}
			if route.Required != tc.required {
				t.Errorf("required = %s, want %s", route.Required, tc.required)
			}
		})
	}
}

func TestRouteTurnNeverChangesTheActiveWorkspace(t *testing.T) {
	// Classification and refusal never move the workspace; only an explicit
	// switch can change the active authority.
	for _, active := range []Workspace{Ask, Fuzz, Build} {
		for _, text := range []string{"why does this work?", "fix it", "try to break it"} {
			route := RouteTurn(active, text)
			if route.Active != active {
				t.Errorf("RouteTurn(%s, %q).Active = %s, want %s", active, text, route.Active, active)
			}
		}
	}
}

func TestRouteTurnDeniesAnUnresolvedWorkspace(t *testing.T) {
	// A workspace that was never resolved must be denied, not defaulted to one
	// of the three authorities.
	route := RouteTurn(Workspace(""), "explain this")
	if route.Allowed() {
		t.Fatal("an unresolved workspace admitted a request")
	}
	if route.Message() == "" {
		t.Error("the refusal has no user-facing message")
	}
}

// A task-owned continuation runs under the active authority. The raw router is
// still honest about capability: a continuation that names a command under ASK
// requires BUILD, even though the task layer may run it under ASK where the
// tool gate then denies the call.
func TestRouteTurnKeepsTaskContinuationInTheActiveWorkspace(t *testing.T) {
	requests := []string{
		"continue",
		"resume the README task",
		"verify the fix",
		"retry",
		"try again",
	}
	for _, active := range []Workspace{Ask, Fuzz, Build} {
		for _, text := range requests {
			route := RouteTurn(active, text)
			if !route.Allowed() {
				t.Errorf("RouteTurn(%s, %q) = %+v, want the continuation allowed", active, text, route)
			}
			if route.Active != active {
				t.Errorf("RouteTurn(%s, %q).Active = %s, want %s", active, text, route.Active, active)
			}
			if route.Required != "" {
				t.Errorf("RouteTurn(%s, %q).Required = %s, want none", active, text, route.Required)
			}
		}
	}
	// The capability guard does not pretend ASK can run a command merely
	// because the prompt repeats an open task's verification.
	if route := RouteTurn(Ask, "run the verification"); route.Allowed() || route.Required != Build {
		t.Errorf("ASK verification route = %+v, want BUILD required", route)
	}
	if route := RouteTurn(Fuzz, "run the verification"); !route.Allowed() {
		t.Errorf("FUZZ verification route = %+v, want allowed", route)
	}
	// An unresolved authority still denies; continuation is not a workspace.
	if route := RouteTurn(Workspace(""), "continue"); route.Allowed() {
		t.Fatal("an unresolved workspace admitted a continuation")
	}
}

// Continuation vocabulary is explicit, never similarity-based. A new intent
// about the same subject must still be classified normally.
func TestContinuationIsExplicitNotSimilarity(t *testing.T) {
	for _, text := range []string{
		"continue", "resume", "continue the previous task",
		"resume the README task", "continue where we left off",
		"verify the fix", "retry", "try again", "continue now", "continue please",
	} {
		if !IsContinuation(text) {
			t.Errorf("IsContinuation(%q) = false, want true", text)
		}
	}
	for _, text := range []string{
		"migrating a project to Next.js", "check the authentication flow",
		"improve the project documentation", "add tests for the parser",
		"update my resume", "compare this with the previous task",
	} {
		if IsContinuation(text) {
			t.Errorf("IsContinuation(%q) = true, want false for a new intent", text)
		}
	}
}

// Natural verification wording continues the task that owns the work. It must
// be distinguished from a new READ request about a different subject, not
// merely because both contain "check" or "test".
func TestVerificationContinuationIsAboutExistingWork(t *testing.T) {
	for _, text := range []string{
		"check whether the fix worked",
		"check if it works",
		"did the fix work?",
		"is the fix working?",
		"did it work?",
		"are the tests passing?",
		"does the build pass?",
		"run the verification",
		"verify the change",
		"confirm the fix",
	} {
		if !IsVerificationContinuation(text) {
			t.Errorf("IsVerificationContinuation(%q) = false, want true", text)
		}
	}
	for _, text := range []string{
		"check the authentication flow",
		"check this project",
		"check the parser",
		"check whether the authentication flow works",
		"check this project and analyze what it is about",
		"are the tests flaky?",
		"add tests for the parser",
		"write tests for the parser",
		"improve the project documentation",
		"implement the fix and verify it",
		"run the tests and fix the failures",
		"verify the change and update the docs",
	} {
		if IsVerificationContinuation(text) {
			t.Errorf("IsVerificationContinuation(%q) = true, want false for a new intent", text)
		}
	}
}

// A comma is a clause boundary. Without preserving it, "check the project,
// write README.md" collapsed into one read-headed clause and the mutation was
// invisible to the contract.
func TestCommaSeparatedMutationClauseIsVisible(t *testing.T) {
	text := "Check the project, write README.md."
	if !RequestsMutation(text) {
		t.Fatal("comma-separated mutation clause was not recognized")
	}
	if intent := BuildIntentContract(text); intent.Kind != ObjectiveMutation {
		t.Fatalf("contract kind = %s, want mutation", intent.Kind)
	}
}

func TestRouteKeepsSelectedWorkspaceAndRefusesOnlyEscalation(t *testing.T) {
	for _, active := range []Workspace{Ask, Fuzz, Build} {
		for _, text := range []string{"why does this work?", "reproduce the failure", "implement the fix"} {
			route := RouteTurn(active, text)
			if route.Active != active {
				t.Errorf("RouteTurn(%s, %q) changed authority: %+v", active, text, route)
			}
		}
	}
	refused := RouteTurn(Fuzz, "fix it")
	if refused.Allowed() || refused.Required != Build || refused.Message() == "" {
		t.Errorf("FUZZ mutation was not refused with a BUILD boundary: %+v", refused)
	}
}

// Questioning an operation is not requesting the operation. Mutation and
// execution vocabulary inside an informational question must stay read-only:
// otherwise the user is told to switch workspace and resend a question the
// runtime could answer, and completion is asked to prove a change nobody
// requested.
func TestQuestionsAboutOperationsStayReadOnly(t *testing.T) {
	cases := []string{
		"I want to ask if this automatically runs and updates on GitHub, or if I have to run it manually.",
		"Does this automatically update GitHub, or do I have to run it manually?",
		"Does this workflow run automatically?",
		"Does this update GitHub automatically?",
		"Does this commit and push automatically?",
		"How does the GitHub Actions workflow work?",
		"Can you explain what this workflow does?",
		"Why did this command modify the repository?",
		"What does the build step do?",
		"Is the release built automatically?",
		"Do I need to run the tests?",
		"Will this update the README?",
	}
	for _, text := range cases {
		if got := Classify(text); got != IntentRead {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentRead)
			continue
		}
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want false", text)
		}
		if kind := BuildIntentContract(text).Kind; kind != ObjectiveInformational {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want informational", text, kind)
		}
		// ASK holds the least authority that can answer a question, so the
		// question must run there without a workspace change or a resend.
		if route := RouteTurn(Ask, text); !route.Allowed() {
			t.Errorf("RouteTurn(ASK, %q) = %+v, want allowed", text, route)
		}
		grounding := BuildIntentContract(text).Grounding
		if grounding == nil || grounding.MutationIntent {
			t.Errorf("grounding for %q requests a mutation: %+v", text, grounding)
		}
		if grounding != nil && grounding.Action != contract.GroundingRead {
			t.Errorf("grounding action for %q = %s, want read", text, grounding.Action)
		}
	}
}

// Requests for the operation must still reach the authority that can perform
// it. The question fix must not have turned an imperative into a question.
func TestRequestsToOperateKeepTheirAuthority(t *testing.T) {
	cases := []struct {
		text   string
		intent Intent
		mutate bool
	}{
		{"Update this repository on GitHub.", IntentExecute, true},
		{"Change the workflow.", IntentExecute, true},
		{"Implement a fix.", IntentExecute, true},
		{"Commit the changes.", IntentExecute, true},
		{"Fix the failing test.", IntentExecute, true},
		{"Run the tests and tell me whether they pass.", IntentExecute, false},
		{"Investigate why the workflow failed.", IntentInvestigate, false},
		{"Reproduce the workflow failure.", IntentInvestigate, false},
		{"Investigate why this test is failing.", IntentInvestigate, false},
	}
	for _, tc := range cases {
		if got := Classify(tc.text); got != tc.intent {
			t.Errorf("Classify(%q) = %s, want %s", tc.text, got, tc.intent)
		}
		if got := RequestsMutation(tc.text); got != tc.mutate {
			t.Errorf("RequestsMutation(%q) = %v, want %v", tc.text, got, tc.mutate)
		}
	}
}

// A conditional clause is asked about; the main clause after the comma is
// requested. Swallowing the second half would silently drop the work.
func TestConditionalKeepsTheMainClauseImperative(t *testing.T) {
	for _, text := range []string{
		"If the tests fail, fix them.",
		"If the build is red, update the changelog.",
		"When the check finishes, commit the change.",
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want %s", text, got, IntentExecute)
		}
		if !RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = false, want true", text)
		}
	}
}

// The regression matrix from the runtime contract: the request's effect, not
// its vocabulary, determines the minimum authority that can serve it.
func TestIntentSelectsMinimumSufficientAuthority(t *testing.T) {
	cases := []struct {
		text string
		want Workspace
	}{
		{"Explain what this workflow does.", Ask},
		{"Does this workflow run automatically?", Ask},
		{"Does this update GitHub automatically?", Ask},
		{"Investigate why the workflow failed.", Fuzz},
		{"Reproduce the workflow failure.", Fuzz},
		{"Run the tests.", Build},
		{"Change the workflow.", Build},
		{"Implement a fix.", Build},
		{"Commit the changes.", Build},
	}
	for _, tc := range cases {
		if got := Classify(tc.text).Handler(); got != tc.want {
			t.Errorf("Classify(%q).Handler() = %s, want %s", tc.text, got, tc.want)
		}
	}
}

// A whole-change prohibition with a read request is informational even when a
// discourse opener keeps the read verb out of the head position. BUILD can
// perform the read capability, so the request stays there with the no-mutation
// grounding limit instead of forcing an ASK transition.
func TestWholeChangeProhibitionWithReadRequestStaysInCapableWorkspace(t *testing.T) {
	text := "Actually don't change anything. Explain the current architecture."
	prediction := ClassifyPrediction(text)
	if prediction.Intent != IntentRead || prediction.Strength != StrengthStrong {
		t.Fatalf("prediction = %+v, want a strong READ signal", prediction)
	}
	decision := DecideTransition(Build, ContractFor(Build), AnalyzeRequest(text))
	if decision.Kind != DecisionStay || decision.Target != Build {
		t.Fatalf("decision = %+v, want the capable BUILD workspace", decision)
	}
	contract := BuildIntentContract(text)
	if contract.Kind != ObjectiveInformational {
		t.Fatalf("contract kind = %s, want informational", contract.Kind)
	}
	if contract.Grounding == nil || !containsString(contract.Grounding.Constraints, "no_mutation") {
		t.Fatal("the no-mutation limit was dropped")
	}
}

// A comma before a participial "using …" phrase must not turn a read request
// into an execution request. That made ASK refuse a normal structural question
// at the authority boundary.
func TestParticipialUsingDoesNotEscalateReadRequest(t *testing.T) {
	const text = `Explain the call chain from AdminCreateProduct in backend/layout/http_admin_products.go to product persistence, using structural evidence.`
	if got := AnalyzeRequest(text).Capability; got != CapabilityRead {
		t.Fatalf("capability = %s, want read", got)
	}
}

// A correction that reports the existing result is still wrong is a state
// report about work already done, not a new objective. The task layer uses this
// predicate to record a verification conflict instead of silently restarting.
func TestStateReportContradictsVerifiedResult(t *testing.T) {
	for _, text := range []string{
		"however, it is still asymmetrical, please help me adjust the layout",
		"the footer is still asymmetric",
		"the layout is not centered",
		"it is still not symmetric",
		"The result is still incorrect; fix it.",
	} {
		if !IsVerificationContradiction(text) {
			t.Errorf("IsVerificationContradiction(%q) = false, want a state report", text)
		}
	}
	for _, text := range []string{
		"the server is still running",
		"the tests are still passing",
		"is it still asymmetrical?",
		"is not a bug, add a feature",
	} {
		if IsVerificationContradiction(text) {
			t.Errorf("IsVerificationContradiction(%q) = true, want no contradiction", text)
		}
	}
}

// A dangerous-bug investigation with an explicit probe instruction is still an
// informational deliverable: running the check is how it acquires evidence,
// not a request whose completion is satisfied by any process exit.
func TestInvestigationWithProbeInstructionsStaysInformational(t *testing.T) {
	text := "Investigate src/proxy.go and src/proxy_test.go for dangerous bugs. First call structure (view files), read both files, and run go test ./...; then call conclude with status FINAL. Do not call any other tools."
	if got := Classify(text); got != IntentInvestigate {
		t.Fatalf("Classify = %s, want %s", got, IntentInvestigate)
	}
	if got := BuildIntentContract(text).Kind; got != contract.ObjectiveInformational {
		t.Fatalf("BuildIntentContract kind = %s, want %s", got, contract.ObjectiveInformational)
	}
}

// A supplied link placed into a rendered artifact ("use this link for the
// avatar") is a repository change, even though its head verb is the execution
// verb "use". The recorded failure classified it as EXECUTE with mutation
// forbidden, so write/edit were withheld from the change the user asked for.
func TestArtifactLinkPlacementRequestsMutation(t *testing.T) {
	const link = "https://i.guim.co.uk/img/media/88f6/master/2560.jpg?width=1200"
	for _, text := range []string{
		"use this link '" + link + "' for avatar about",
		"use " + link + " for the avatar",
		"put the avatar at " + link,
		"set the about avatar to " + link,
	} {
		if got := Classify(text); got != IntentExecute {
			t.Errorf("Classify(%q) = %s, want EXECUTE", text, got)
		}
		if !RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = false, want a repository change", text)
		}
		c := BuildIntentContract(text)
		if c.Kind != ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want mutation", text, c.Kind)
		}
		if c.Ambiguous {
			t.Errorf("BuildIntentContract(%q) = ambiguous, want concrete link acceptance", text)
		}
		if c.Grounding == nil || !c.Grounding.MutationIntent || c.Grounding.Action != contract.GroundingMutate ||
			!c.Grounding.HasAction(contract.GroundingMutate) {
			t.Errorf("grounding for %q = %+v, want a grounded mutation", text, c.Grounding)
		}
		if len(c.Acceptance) != 1 || c.Acceptance[0].Value != link || c.Acceptance[0].Label != "avatar" {
			t.Errorf("acceptance for %q = %+v, want the avatar link artifact", text, c.Acceptance)
		}
		requirement := AnalyzeRequest(text)
		if requirement.Capability != CapabilityMutate || requirement.Strength != StrengthStrong {
			t.Errorf("AnalyzeRequest(%q) = %+v, want a strong mutation requirement", text, requirement)
		}
	}
}

// The same artifact-link phrasing stays informational or execution-only when
// it asks a question, explains an approach, observes the link, or names no
// rendered artifact target.
func TestArtifactLinkPlacementStaysNonMutatingWithoutPlacement(t *testing.T) {
	const link = "https://example.com/avatar.png"
	noMutation := []string{
		"should I use " + link + " for the avatar?",
		"explain how to use " + link + " for the avatar",
		"check " + link + " for the avatar",
		"use " + link + " to check the page",
	}
	for _, text := range noMutation {
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want no change request", text)
		}
		if kind := BuildIntentContract(text).Kind; kind == ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = mutation, want non-mutation", text)
		}
	}
}

// An affirmative plan-execution request from ASK must produce the BUILD
// confirmation boundary instead of falling back to READ and leaving the plan
// unexecuted while the user repeats the prompt.
func TestPlanExecutionRequestRoutesToBuild(t *testing.T) {
	for _, text := range []string{
		"ok, let's do this game with the plan laid out",
		"ok, let's write code to this game with the plan laid out",
		"follow the plan and implement it",
		"use the approved plan",
	} {
		if !IsPlanExecutionRequest(text) {
			t.Fatalf("IsPlanExecutionRequest(%q) = false, want true", text)
		}
		requirement := AnalyzeRequest(text)
		if requirement.Capability != CapabilityMutate {
			t.Errorf("AnalyzeRequest(%q).Capability = %s, want mutate", text, requirement.Capability)
		}
		decision := DecideTransition(Ask, ContractFor(Ask), requirement)
		if !decision.NeedsConfirmation() || decision.Target != Build {
			t.Errorf("ASK decision for %q = %+v, want confirmed BUILD", text, decision)
		}
		fuzz := DecideTransition(Fuzz, ContractFor(Fuzz), requirement)
		if !fuzz.NeedsConfirmation() || fuzz.Target != Build {
			t.Errorf("FUZZ decision for %q = %+v, want BUILD", text, fuzz)
		}
	}
	for _, text := range []string{
		"make a plan for the migration",
		"write a plan for this page",
		"review the plan laid out above",
		"explain the plan to me",
		"what is wrong with the plan?",
	} {
		if IsPlanExecutionRequest(text) {
			t.Errorf("IsPlanExecutionRequest(%q) = true, want false", text)
		}
	}
}
