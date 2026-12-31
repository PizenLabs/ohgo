package workspace

import (
	"reflect"
	"strings"
	"testing"
)

// The contract must preserve an explicit target and the verification scope that
// actually checks it, without turning the command's argument into a mutation
// target. Removing either protection makes a correct change reviewable or a
// wrong change complete.
func TestBuildIntentContractCarriesTargetAndVerificationScope(t *testing.T) {
	contract := BuildIntentContract("Fix GrepTool in tools/grep.go so `go test ./tools` passes.")

	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if contract.Objective != "Fix GrepTool in tools/grep.go so `go test ./tools` passes." {
		t.Fatalf("objective = %q, want the user's request", contract.Objective)
	}
	wantTargets := []Target{
		{Kind: TargetPath, Value: "tools/grep.go"},
		{Kind: TargetSymbol, Value: "GrepTool"},
	}
	if !reflect.DeepEqual(contract.Targets, wantTargets) {
		t.Fatalf("targets = %+v, want %+v", contract.Targets, wantTargets)
	}
	if got := contract.OperationFor(wantTargets[0]); got != ChangeAny {
		t.Errorf("path operation = %s, want any (it is the location of the fix)", got)
	}
	if got := contract.OperationFor(wantTargets[1]); got != ChangeModify {
		t.Errorf("symbol operation = %s, want modify", got)
	}
	wantVerification := []VerificationRequirement{{Kind: VerifyScope, Scope: "tools", Check: CheckTest}}
	if !reflect.DeepEqual(contract.Verification, wantVerification) {
		t.Fatalf("verification = %+v, want %+v", contract.Verification, wantVerification)
	}
	if contract.Ambiguous || contract.BehavioralObjective {
		t.Fatalf("contract = %+v, want a bounded non-behavioural contract", contract)
	}
}

// A direct-object mutation verb sets the operation; a location preposition does
// not. This is what lets the evaluator distinguish deleting a file from editing
// code inside it.
func TestBuildIntentContractDerivesOperationsFromDirectObjects(t *testing.T) {
	cases := []struct {
		text string
		want []ExpectedChange
	}{
		{
			text: "Create new.md.",
			want: []ExpectedChange{{
				Target: Target{Kind: TargetPath, Value: "new.md"}, Operation: ChangeCreate,
			}},
		},
		{
			text: "Delete note.txt.",
			want: []ExpectedChange{{
				Target: Target{Kind: TargetPath, Value: "note.txt"}, Operation: ChangeDelete,
			}},
		},
		{
			text: "Update note.txt.",
			want: []ExpectedChange{{
				Target: Target{Kind: TargetPath, Value: "note.txt"}, Operation: ChangeModify,
			}},
		},
		{
			text: "Add a helper in tools/grep.go.",
			want: []ExpectedChange{{
				Target: Target{Kind: TargetPath, Value: "tools/grep.go"}, Operation: ChangeAny,
			}},
		},
		{
			// "so TestAdd passes" states the result of the change, not a
			// request to edit the TestAdd declaration itself.
			text: "Fix Add in calc.go so TestAdd passes.",
			want: []ExpectedChange{{
				Target: Target{Kind: TargetPath, Value: "calc.go"}, Operation: ChangeAny,
			}},
		},
		{
			text: "Fix `NewHelper` in tools/grep.go.",
			want: []ExpectedChange{
				{Target: Target{Kind: TargetPath, Value: "tools/grep.go"}, Operation: ChangeAny},
				{Target: Target{Kind: TargetSymbol, Value: "NewHelper"}, Operation: ChangeModify},
			},
		},
	}
	for _, tc := range cases {
		if got := BuildIntentContract(tc.text).ExpectedChanges; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("BuildIntentContract(%q).ExpectedChanges = %+v, want %+v", tc.text, got, tc.want)
		}
	}
}

// A mutation objective with no target and no behavioural oracle cannot be
// assessed from "something changed"; it must stay reviewable.
func TestBuildIntentContractMarksUnboundedMutationAmbiguous(t *testing.T) {
	contract := BuildIntentContract("Update the code to be more robust and run go test ./...")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if !contract.Ambiguous {
		t.Fatal("an unbounded mutation objective was treated as assessable")
	}
	if len(contract.Targets) != 0 {
		t.Fatalf("invented targets: %+v", contract.Targets)
	}
}

// "gitignore" without the leading dot still names the repository's ignore
// file. Treating it as a concept made the objective ambiguous, so a completed
// and verified edit could never leave NEEDS_REVIEW.
func TestBuildIntentContractRecognizesBareGitignoreAsTheDotfile(t *testing.T) {
	contract := BuildIntentContract("update gitignore in this project")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if contract.Ambiguous {
		t.Fatalf("contract = %+v, want a bounded target", contract)
	}
	want := Target{Kind: TargetPath, Value: ".gitignore"}
	if !reflect.DeepEqual(contract.Targets, []Target{want}) {
		t.Fatalf("targets = %+v, want %+v", contract.Targets, []Target{want})
	}
	if got := contract.OperationFor(want); got != ChangeAny {
		t.Fatalf("operation = %s, want any", got)
	}
}

// A desire frame around a counted object is a concrete change request. It
// must not fall back to the READ/unknown action, which would let an open paused
// task claim it as an implementation refinement.
func TestBuildIntentContractRecognisesAQuantifiedAddition(t *testing.T) {
	contract := BuildIntentContract("I want to add 3 social icons (Facebook, X, Telegram) to the contact section.")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation for a quantified addition", contract.Kind)
	}
	if !contract.BehavioralObjective {
		t.Fatalf("contract = %+v, want a behavioral mutation", contract)
	}
}

// A negative instruction is not a requested loop. Otherwise "do not claim a
// continuous loop" adds the exact loop requirement the honest answer says was
// not measured.
func TestNegativeLoopInstructionDoesNotRequireALoopObservation(t *testing.T) {
	contract := BuildIntentContract("Add a smooth motion effect. Do not make it loop or claim a continuous loop.")
	for _, requirement := range contract.Verification {
		if requirementObservation(requirement) == ObserveLoop {
			t.Fatalf("negative loop instruction became a loop requirement: %+v", contract.Verification)
		}
	}
	positive := BuildIntentContract("Change the project row so it loops continuously.")
	found := false
	for _, requirement := range positive.Verification {
		if requirementObservation(requirement) == ObserveLoop {
			found = true
		}
	}
	if !found {
		t.Fatalf("a positive loop request lost its loop requirement: %+v", positive.Verification)
	}
}

// A CSS class is a rendered target, not a repository path. Treating the
// selector as a dotfile made completion wait for a file named
// ".brand__accent" and report that the requested target never changed.
func TestBuildIntentContractDoesNotTreatCSSSelectorsAsPaths(t *testing.T) {
	request := "add a motion effect to .brand__accent and change the main color to pink red"
	contract := BuildIntentContract(request)
	for _, target := range contract.Targets {
		if target.Kind == TargetPath {
			t.Fatalf("selector became a path target: %+v", target)
		}
	}
}

// Modes and technology stacks are written as slash compounds, but they are
// not filesystem coordinates. Treating "FUZZ/BUILD" or "HTML/CSS/JS" as
// targets made completion wait for files that cannot exist and narrowed a
// site redesign away from its own stylesheet and script.
func TestBuildIntentContractDoesNotTreatAcronymCompoundsAsPaths(t *testing.T) {
	request := "Redesign the static site whose files contain HTML/CSS/JS. " +
		"Use the browser inside FUZZ/BUILD and keep the existing purpose."
	contract := BuildIntentContract(request)
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	for _, target := range contract.Targets {
		if target.Kind != TargetPath {
			continue
		}
		lower := strings.ToLower(target.Value)
		if strings.Contains(lower, "fuzz") || strings.Contains(lower, "html/") || strings.Contains(lower, "css/") {
			t.Fatalf("acronym compound became a path target: %+v", target)
		}
	}
	if scope := contract.MutationScope; scope.ExplicitPaths() {
		t.Fatalf("an acronym compound narrowed the mutation scope: %+v", scope)
	}
}

// Fixing the failing tests is bounded by the check itself: the user named no
// file, but did name the oracle. This must not be marked ambiguous.
func TestBuildIntentContractAcceptsBehaviouralMutationObjective(t *testing.T) {
	contract := BuildIntentContract("Fix the failing tests.")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if contract.Ambiguous {
		t.Fatal("a behavioural objective was marked ambiguous")
	}
	if !contract.BehavioralObjective {
		t.Fatal("a behavioural objective was not recorded")
	}
	if !reflect.DeepEqual(contract.Verification, []VerificationRequirement{{Kind: VerifyScope, Scope: "*", Check: CheckTest}}) {
		t.Fatalf("verification = %+v, want a repo-wide check", contract.Verification)
	}
}

func TestBuildIntentContractCanVerifyAnUnnamedCreatedWebsite(t *testing.T) {
	contract := BuildIntentContract("Create a portfolio website")
	if contract.Kind != ObjectiveMutation || contract.Ambiguous || !contract.BehavioralObjective {
		t.Fatalf("contract = %+v, want a verifiable behavioral mutation", contract)
	}
	want := []VerificationRequirement{{Kind: VerifyScope, Scope: "*", Check: CheckAny}}
	if !reflect.DeepEqual(contract.Verification, want) {
		t.Fatalf("verification = %+v, want repository-level check evidence %+v", contract.Verification, want)
	}
}

// Running a check is an execution objective, not a mutation. The check is still
// required evidence: a clean stop without running it is not a completion.
func TestBuildIntentContractSeparatesExecutionFromMutation(t *testing.T) {
	contract := BuildIntentContract("Run go test ./...")
	if contract.Kind != ObjectiveExecution {
		t.Fatalf("kind = %s, want execution", contract.Kind)
	}
	if contract.Ambiguous {
		t.Fatal("an execution objective was marked ambiguous")
	}
	if !reflect.DeepEqual(contract.Verification, []VerificationRequirement{{Kind: VerifyScope, Scope: "*", Check: CheckTest}}) {
		t.Fatalf("verification = %+v, want a repo-wide check", contract.Verification)
	}
}

// A behavioural objective that names the package scope keeps that scope: a
// passing check in another package must not stand in for it.
func TestBuildIntentContractKeepsProseVerificationScope(t *testing.T) {
	contract := BuildIntentContract("Fix the failing tests in tools.")
	if !contract.BehavioralObjective || contract.Ambiguous {
		t.Fatalf("contract = %+v, want a bounded behavioural objective", contract)
	}
	found := false
	for _, requirement := range contract.Verification {
		if requirement.Kind == VerifyScope && requirement.Scope == "tools" {
			found = true
		}
	}
	if !found {
		t.Fatalf("verification = %+v, want a tools scope", contract.Verification)
	}
}

// An informational request keeps the existing intent authority and never acquires a
// completion requirement from a symbol the answer may mention.
func TestBuildIntentContractKeepsInformationalRequestsInformational(t *testing.T) {
	for _, text := range []string{
		"Explain what GrepTool returns.",
		"What does tidy up mean here?",
		"Show me how to update the config.",
		"Explain how to make sure the server times out.",
		"How do I fix this?",
		"Why does clean up fail?",
	} {
		contract := BuildIntentContract(text)
		if contract.Kind != ObjectiveInformational {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want informational", text, contract.Kind)
		}
		if len(contract.Verification) != 0 {
			t.Errorf("BuildIntentContract(%q).Verification = %+v, want none", text, contract.Verification)
		}
		if contract.Ambiguous {
			t.Errorf("BuildIntentContract(%q) is ambiguous", text)
		}
	}
}

// An investigation is an informational deliverable. Making it an execution
// objective let the first successful command (a directory listing or `git log`)
// satisfy the contract, which then withdrew every tool while the model was
// still gathering evidence.
func TestBuildIntentContractKeepsInvestigationInformational(t *testing.T) {
	for _, text := range []string{
		"investigate the bottleneck and evaluate",
		"Investigate the checkout flow.",
		"Reproduce the checkout failure.",
		"Benchmark the hot path.",
	} {
		if intent := Classify(text); intent != IntentInvestigate {
			t.Errorf("Classify(%q) = %s, want %s; the test must exercise an investigation", text, intent, IntentInvestigate)
		}
		contract := BuildIntentContract(text)
		if contract.Kind != ObjectiveInformational {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want informational", text, contract.Kind)
		}
		if len(contract.Verification) != 0 {
			t.Errorf("BuildIntentContract(%q).Verification = %+v, want none", text, contract.Verification)
		}
	}
}

// Investigation-and-plan requests are informational: "write a plan" names the
// deliverable, not a repository change. Classifying the plan-authoring clause as
// a mutation made a complete issue inventory and fix plan end in NEEDS_REVIEW
// with "no change was observed", while the exploration stage also withheld the
// write tool as an unconfirmed defect edit.
func TestBuildIntentContractTreatsPlanAuthoringAsInformational(t *testing.T) {
	for _, text := range []string{
		"Investigate and list issues related to bugs and completeness, then write a plan to proceed with fixes",
		"Investigate and list issues related to bugs and completeness, then write a plan to proceed with fixes.",
		"write a plan for this page",
		"make a plan for the migration",
	} {
		if RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = true, want plan authoring to stay non-mutating", text)
		}
		contract := BuildIntentContract(text)
		if contract.Kind != ObjectiveInformational {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want informational", text, contract.Kind)
		}
		if contract.DiagnosisRequired {
			t.Errorf("BuildIntentContract(%q).DiagnosisRequired = true, want false for plan authoring", text)
		}
		if len(contract.Verification) != 0 {
			t.Errorf("BuildIntentContract(%q).Verification = %+v, want none", text, contract.Verification)
		}
		if contract.Grounding == nil {
			t.Errorf("BuildIntentContract(%q) built no grounding", text)
		} else if contract.Grounding.MutationIntent ||
			contract.Grounding.HasAction("mutate") {
			t.Errorf("BuildIntentContract(%q).Grounding = %+v, want no mutation grounding", text, contract.Grounding)
		}
		if requirement := AnalyzeRequest(text); requirement.Capability == CapabilityMutate {
			t.Errorf("AnalyzeRequest(%q).Capability = mutate, want non-mutating", text)
		}
		if preflight := PreflightTurn(Build, contract, nil); !preflight.Ready() {
			t.Errorf("PreflightTurn(%q) = %s (%s), want ready", text, preflight.State(), preflight.Reason())
		}
	}
}

// The Phase 3 compound and vocabulary guarantees must survive the extraction:
// a later mutation clause is still the objective, and the request is still not
// given an invented target.
func TestBuildIntentContractPreservesPhase3Vocabulary(t *testing.T) {
	for _, text := range []string{
		"Inspect the server and then add a timeout.",
		"Tidy up the imports.",
		"Make sure the server times out after 5s.",
		"Organise the package.",
	} {
		contract := BuildIntentContract(text)
		if contract.Kind != ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q).Kind = %s, want mutation", text, contract.Kind)
		}
	}
}

// A qualified symbol is one target. Its segments are not separate bare
// targets; otherwise a correct method edit would be blocked by a missing
// package or ambiguous method name.
func TestBuildIntentContractDoesNotSplitQualifiedSymbols(t *testing.T) {
	contract := BuildIntentContract("Fix tools.GrepTool.Execute.")
	var symbols []string
	for _, target := range contract.Targets {
		if target.Kind == TargetSymbol {
			symbols = append(symbols, target.Value)
		}
	}
	if !reflect.DeepEqual(symbols, []string{"tools.GrepTool.Execute"}) {
		t.Fatalf("symbol targets = %v, want only the qualified name", symbols)
	}
}

// A package target is explicit only when the word "package" names it. An
// ordinary word after a path must not become a package requirement.
func TestBuildIntentContractExtractsExplicitPackages(t *testing.T) {
	cases := map[string]string{
		"Fix the bug in package tools.":     "tools",
		"Fix the bug in the tools package.": "tools",
	}
	for text, want := range cases {
		contract := BuildIntentContract(text)
		found := false
		for _, target := range contract.Targets {
			if target.Kind == TargetPackage && target.Value == want {
				found = true
			}
		}
		if !found {
			t.Errorf("BuildIntentContract(%q).Targets = %+v, want package %q", text, contract.Targets, want)
		}
	}
}

// Failure-then-recovery prompts repeat the verification command after a
// conjunction and may say "package declaration". Neither the later command's
// scope ("src") nor prose words around "package" are mutation targets.
func TestBuildIntentContractRecoveryPromptDoesNotInventTargets(t *testing.T) {
	prompt := "Under BUILD authority: use only the bash tool. First create src/e2e_repair2.go with malformed Go content " +
		"and run go test ./src/... so it fails. Stop and report the failure. Then, after seeing the failure, use one more " +
		"bash command to overwrite src/e2e_repair2.go with a short Go comment followed by a valid package declaration, " +
		"and make go test ./src/... the final command so it passes."
	contract := BuildIntentContract(prompt)
	var files []string
	for _, target := range contract.Targets {
		switch target.Kind {
		case TargetPath:
			if target.Value == "src" {
				t.Fatalf("verification scope became a directory target: %+v", contract.Targets)
			}
			if target.Value == "src/e2e_repair2.go" {
				files = append(files, target.Value)
			}
		case TargetPackage:
			t.Fatalf("prose package word became a package target: %+v", contract.Targets)
		}
	}
	if len(files) != 1 {
		t.Fatalf("file targets = %v, want only src/e2e_repair2.go (all: %+v)", files, contract.Targets)
	}
}

// "package declared" and "package name" are prose, not coordinates. The only
// repository target is the file the question names.
func TestBuildIntentContractDoesNotInventPackagesFromQuestions(t *testing.T) {
	contract := BuildIntentContract("What is the package declared in tui/approval.go? Answer with the package name only.")
	if contract.Kind != ObjectiveInformational {
		t.Fatalf("kind = %s, want informational", contract.Kind)
	}
	for _, target := range contract.Targets {
		if target.Kind == TargetPackage {
			t.Fatalf("invented package target %#v from question prose", target)
		}
	}
	foundPath := false
	for _, target := range contract.Targets {
		if target.Kind == TargetPath && target.Value == "tui/approval.go" {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("targets = %#v, want tui/approval.go", contract.Targets)
	}
}

func TestBuildIntentContractEmptyRequest(t *testing.T) {
	contract := BuildIntentContract("   ")
	if contract.Kind != ObjectiveInformational {
		t.Fatalf("kind = %s, want informational", contract.Kind)
	}
	if !contract.Ambiguous || len(contract.Issues) == 0 {
		t.Fatalf("contract = %+v, want an explicit empty-request issue", contract)
	}
}

// Verification scopes retain their real shape: a recursive package pattern is
// not flattened into a non-recursive one, and repo-wide is distinguishable.
func TestBuildIntentContractVerificationScopeShapes(t *testing.T) {
	cases := []struct {
		text string
		want VerificationRequirement
	}{
		{"Run go test ./tools/...", VerificationRequirement{Kind: VerifyScope, Scope: "tools", Check: CheckTest}},
		{"Run go test ./...", VerificationRequirement{Kind: VerifyScope, Scope: "*", Check: CheckTest}},
		{"Run go test .", VerificationRequirement{Kind: VerifyScope, Scope: ".", Check: CheckTest}},
		{"Run cd backend && go test ./...", VerificationRequirement{Kind: VerifyScope, Scope: "backend", Check: CheckTest}},
		{"Run cd backend && go test ./tools/...", VerificationRequirement{Kind: VerifyScope, Scope: "backend/tools", Check: CheckTest}},
	}
	for _, tc := range cases {
		contract := BuildIntentContract(tc.text)
		if len(contract.Verification) != 1 {
			t.Errorf("BuildIntentContract(%q).Verification = %+v, want one", tc.text, contract.Verification)
			continue
		}
		if contract.Verification[0].Kind != tc.want.Kind ||
			contract.Verification[0].Scope != tc.want.Scope ||
			contract.Verification[0].EffectiveCheck() != tc.want.Check {
			t.Errorf("BuildIntentContract(%q).Verification[0] = %+v, want %+v",
				tc.text, contract.Verification[0], tc.want)
		}
	}
}

// The contract is bounded: an adversarial request cannot make the verifier
// read an unbounded list of coordinates.
func TestBuildIntentContractBoundsTargets(t *testing.T) {
	contract := BuildIntentContract("Update a.go b.go c.go d.go e.go f.go g.go h.go i.go j.go k.go")
	if len(contract.Targets) > 8 {
		t.Fatalf("targets = %d, want at most 8", len(contract.Targets))
	}
	if len(contract.Issues) == 0 {
		t.Fatal("truncating a target list must be recorded")
	}
}

// A hosting platform named in a request is context, not a code coordinate.
// Treating "GitHub" as a symbol target made the contract demand index evidence
// that cannot exist, so the request could never be called complete.
func TestHostingNamesAreNotSymbolTargets(t *testing.T) {
	contract := BuildIntentContract("Update this repository on GitHub.")
	for _, target := range contract.Targets {
		if target.Kind == TargetSymbol {
			t.Errorf("BuildIntentContract produced symbol target %q from a hosting name", target.Value)
		}
	}
	if !RequestsMutation("Update this repository on GitHub.") {
		t.Fatal("a hosting name must not erase the mutation request")
	}
}

// A secret-boundary marker is a redaction placeholder, not a declaration.
// Extracting SECRET1 from "$$SECRET1$$" made the marker invariant report an
// impossible missing-symbol target alongside the real placeholder finding.
func TestSecretBoundaryMarkerIsNotASymbolTarget(t *testing.T) {
	contract := BuildIntentContract("Write marker.txt containing the literal text $$SECRET1$$.")
	for _, target := range contract.Targets {
		if target.Kind == TargetSymbol {
			t.Errorf("secret-boundary marker became symbol target %q", target.Value)
		}
	}
}

// A product named in a content brief is page content, not a declaration to
// locate. Treating "OpenCode" as a symbol target left an interaction-verified
// greenfield portfolio stuck at NEEDS_REVIEW, because no repository symbol can
// ever satisfy a new file's content list.
func TestContentProductNamesAreNotSymbolTargets(t *testing.T) {
	contract := BuildIntentContract("Create a static portfolio website for Andrey Ng, " +
		"an AI engineer, featuring open-source contributions such as: OpenCode, Docker, Pi agent, fzf.")
	for _, target := range contract.Targets {
		if target.Kind == TargetSymbol {
			t.Errorf("content product name became symbol target %q", target.Value)
		}
	}
}

// "Implement the fix for this failing test" names a check as the success
// condition. The contract must recognise it as behavioural rather than
// ambiguous, or the runtime cannot verify a change the user clearly asked for.
func TestBehavioralFixObjectiveIsVerifiable(t *testing.T) {
	contract := BuildIntentContract("Implement the fix for this failing test.")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if !contract.BehavioralObjective {
		t.Fatal("a failing test is a behavioural success condition")
	}
	if contract.Ambiguous {
		t.Fatalf("contract is ambiguous: %v", contract.Issues)
	}
	if len(contract.Verification) == 0 || contract.Verification[0].Scope != "*" {
		t.Fatalf("verification = %+v, want a repository-scoped check", contract.Verification)
	}
}

// A bug report states the expected result and the wrong one it replaces. That
// expected-outcome clause is the oracle a targetless mutation needs: the run
// can be judged by the change plus a successful check, without the runtime
// guessing a file. Before this, a correct fix and its regression test were
// reported as an ambiguous objective and never completed.
func TestBuildIntentContractAcceptsAStatedExpectedOutcome(t *testing.T) {
	contract := BuildIntentContract("Bug report: on the cart page, a row with quantity 2 of a 20.00 USD item " +
		"shows 'total 20.00 USD', while the cart footer shows 40.00 USD. Fix the per-line total so it equals unit " +
		"price times quantity, add a regression test that renders the page and proves it, then verify the affected tests pass.")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if contract.Ambiguous || !contract.BehavioralObjective {
		t.Fatalf("contract = %+v, want a behavioural objective with a stated outcome", contract)
	}
	want := []VerificationRequirement{{Kind: VerifyAny, Check: CheckTest}}
	if !reflect.DeepEqual(contract.Verification, want) {
		t.Fatalf("verification = %+v, want the named check %+v", contract.Verification, want)
	}
}

// The expected-outcome oracle is a result, not a subjective improvement. A
// statement that a failure stops happening is checkable; "so it is cleaner" is
// not, and must keep the review boundary.
func TestExpectedOutcomeDistinguishesResultsFromSubjectiveImprovement(t *testing.T) {
	checkable := BuildIntentContract("Fix the login so it no longer fails.")
	if checkable.Ambiguous || !checkable.BehavioralObjective {
		t.Fatalf("a stated failure-free outcome was marked ambiguous: %+v", checkable)
	}
	subjective := BuildIntentContract("Refactor the parser so it is cleaner.")
	if !subjective.Ambiguous || subjective.BehavioralObjective {
		t.Fatalf("a subjective improvement became a verifiable objective: %+v", subjective)
	}
}

// A quoted attachment reference is context, not a coordinate the request asks
// to change. A screenshot name inside @"…" must not become a symbol or path
// target, while an unquoted @path still names a repository file.
func TestQuotedMentionIsContextNotATarget(t *testing.T) {
	text := `the project row runs against the screen edge; limit it to the site layout as in @"Screenshot 2026-11-28 at 4.15.58 PM.png"`
	c := BuildIntentContract(text)
	for _, target := range c.Targets {
		if strings.Contains(target.Value, "Screenshot") || strings.Contains(target.Value, "PM.png") {
			t.Fatalf("attachment became a target: %+v", target)
		}
	}
	if c.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", c.Kind)
	}

	unquoted := BuildIntentContract("limit the marquee in @styles.css")
	found := false
	for _, target := range unquoted.Targets {
		if target.Kind == TargetPath && target.Value == "styles.css" {
			found = true
		}
	}
	if !found {
		t.Fatalf("unquoted @path targets = %+v, want styles.css", unquoted.Targets)
	}
}

// A request can name an observable outcome without naming a file. "Display
// continuously in a closed loop instead of creating a gap" states a checkable
// state; treating it as ambiguous made a correct, verified change
// unpublishable. The defect contrast and the continuity adverb are the oracle.
func TestContinuousOutcomeIsAssessableWithoutAPath(t *testing.T) {
	contract := BuildIntentContract("I want it to display continuously in a closed loop " +
		"instead of creating a gap like in the illustration.")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if contract.Ambiguous || !contract.BehavioralObjective {
		t.Fatalf("contract = %+v, want a behavioural objective with an observable outcome", contract)
	}
	if got := strongestObservation(contract.Verification); got != ObserveCoverage {
		t.Fatalf("observation = %q, want coverage: %+v", got, contract.Verification)
	}
}

// The stated result decides the observation modality. A build cannot prove a
// reported value, a rendered layout cannot prove a measured cycle, and only a
// temporal sample can establish that a flicker stopped.
func TestOutcomeObservationMatchesTheStatedResult(t *testing.T) {
	cases := []struct {
		name string
		text string
		want Observation
	}{
		{
			name: "continuity with gap",
			text: "I want it to loop continuously with no gap.",
			want: ObserveCoverage,
		},
		{
			name: "requested loop with gap",
			text: "I want it to loop without a visible gap.",
			want: ObserveCoverage,
		},
		{
			name: "infinite marquee",
			text: "Add an infinite loop scrolling effect to the projects row.",
			want: ObserveLoop,
		},
		{
			name: "spatial defect",
			text: "Fix the project row so the cards no longer overlap.",
			want: ObserveBehavioral,
		},
		{
			name: "responsive layout",
			text: "Fix the page so it is responsive across mobile and desktop widths.",
			want: ObserveBehavioral,
		},
		{
			name: "temporal defect",
			text: "Fix the hover so it does not flicker.",
			want: ObserveMotion,
		},
		{
			name: "performance defect",
			text: "Fix the scroll so it does not lag.",
			want: ObservePerformance,
		},
		{
			name: "motion effects",
			text: "I want to change the main color to yellow and add some smooth motion effects.",
			want: ObserveMotion,
		},
		{
			name: "smoothness",
			text: "I want it to scroll smoothly.",
			want: ObservePerformance,
		},
		{
			name: "stated value",
			text: "Fix the per-line total so it equals unit price times quantity.",
			want: ObserveTest,
		},
		{
			name: "failure-free outcome",
			text: "Fix the login so it no longer crashes.",
			want: ObserveTest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			contract := BuildIntentContract(tc.text)
			if contract.Kind != ObjectiveMutation {
				t.Fatalf("kind = %s, want mutation", contract.Kind)
			}
			if got := strongestObservation(contract.Verification); got != tc.want {
				t.Fatalf("observation = %q, want %q: %+v", got, tc.want, contract.Verification)
			}
		})
	}
}

// A named check constrains what must run; the outcome constrains what must be
// observed. Requiring both must not silently drop the modality just because a
// test command was named.
func TestNamedCheckDoesNotReplaceOutcomeModality(t *testing.T) {
	contract := BuildIntentContract("I want it to loop continuously, then run go test ./...")
	if got := strongestObservation(contract.Verification); got != ObserveLoop {
		t.Fatalf("observation = %q, want loop: %+v", got, contract.Verification)
	}
	foundTest := false
	for _, requirement := range contract.Verification {
		if requirement.EffectiveCheck() == CheckTest && requirement.Scope == "*" {
			foundTest = true
		}
	}
	if !foundTest {
		t.Fatalf("the named repository-wide test requirement was lost: %+v", contract.Verification)
	}
}

// strongestObservation returns the strongest modality a requirement list
// demands, or "" when none names one.
func strongestObservation(requirements []VerificationRequirement) Observation {
	best := Observation("")
	for _, requirement := range requirements {
		if requirement.Observation.Rank() > best.Rank() {
			best = requirement.Observation
		}
	}
	return best
}

// A checkpoint written before the observation field existed accepted any
// successful check for a rendered outcome. Loading it must repair the missing
// modality from the persisted objective without dropping the recorded check.
func TestCheckpointContractGainsTheOutcomeObservation(t *testing.T) {
	prompt := "I want it to display continuously in a closed loop instead of creating a gap."
	legacy := IntentContract{
		Objective:           prompt,
		Kind:                ObjectiveMutation,
		BehavioralObjective: true,
		Verification:        []VerificationRequirement{{Kind: VerifyAny}},
	}
	repaired, upgraded := ReconcileObservation(legacy)
	if !upgraded {
		t.Fatal("a pre-observation contract was not repaired")
	}
	if got := strongestObservation(repaired.Verification); got != ObserveCoverage {
		t.Fatalf("observation = %q, want coverage: %+v", got, repaired.Verification)
	}

	named := IntentContract{
		Objective:    prompt + " Then run go test ./...",
		Kind:         ObjectiveMutation,
		Verification: []VerificationRequirement{{Kind: VerifyScope, Scope: "*", Check: CheckTest}},
	}
	repaired, upgraded = ReconcileObservation(named)
	if !upgraded {
		t.Fatal("a named check hid the missing outcome modality")
	}
	if got := strongestObservation(repaired.Verification); got != ObserveCoverage {
		t.Fatalf("observation = %q, want coverage: %+v", got, repaired.Verification)
	}
	foundTest := false
	for _, requirement := range repaired.Verification {
		if requirement.EffectiveCheck() == CheckTest && requirement.Scope == "*" {
			foundTest = true
		}
	}
	if !foundTest {
		t.Fatalf("repair dropped the named test requirement: %+v", repaired.Verification)
	}

	unrelated := IntentContract{
		Objective:    "Rename the internal counter.",
		Kind:         ObjectiveMutation,
		Verification: []VerificationRequirement{{Kind: VerifyAny}},
	}
	if _, upgraded := ReconcileObservation(unrelated); upgraded {
		t.Fatal("an unrelated mutation was given an outcome modality")
	}

	execution := IntentContract{
		Objective:    "Run the site and confirm the carousel loops continuously.",
		Kind:         ObjectiveExecution,
		Verification: []VerificationRequirement{{Kind: VerifyAny}},
	}
	repaired, upgraded = ReconcileObservation(execution)
	if !upgraded {
		t.Fatal("an execution checkpoint lost its stated continuity outcome")
	}
	if got := strongestObservation(repaired.Verification); got != ObserveLoop {
		t.Fatalf("observation = %q, want loop: %+v", got, repaired.Verification)
	}
}

// An incidental code-loop mention is not an animation objective. The action
// and desire windows keep "debug the render loop" from requiring a motion
// measurement it could never produce.
func TestIncidentalLoopMentionDoesNotBecomeAMotionObligation(t *testing.T) {
	for _, text := range []string{
		"I need to debug the render loop.",
		"Refactor the event loop in the parser.",
		"I need to debug the animation timing.",
		"Remove the animation from the header.",
	} {
		contract := BuildIntentContract(text)
		if got := strongestObservation(contract.Verification); got != "" {
			t.Errorf("%q acquired observation %q: %+v", text, got, contract.Verification)
		}
	}
}

// A request that states a defect must be reproduced before the change; a
// feature request has no prior failure to reproduce.
func TestDefectRequestRequiresDiagnosisAndFeatureDoesNot(t *testing.T) {
	defect := BuildIntentContract("I want it to display continuously in a closed loop instead of creating a gap like in the illustration.")
	if defect.Kind != ObjectiveMutation {
		t.Fatalf("defect intent = %+v, want mutation", defect)
	}
	if !defect.DiagnosisRequired {
		t.Fatalf("defect request did not require a diagnosis: %+v", defect)
	}
	feature := BuildIntentContract("Add an infinite loop scrolling effect to the projects row.")
	if feature.Kind != ObjectiveMutation {
		t.Fatalf("feature intent = %+v, want mutation", feature)
	}
	if feature.DiagnosisRequired {
		t.Fatalf("feature request acquired a defect obligation: %+v", feature)
	}
}

// A checkpoint written before the diagnosis field existed is upgraded only for
// a stated defect, and only in the adding direction.
func TestReconcileDiagnosisAddsOnlyForAStatedDefect(t *testing.T) {
	old := IntentContract{Objective: "Fix the gap in the carousel.", Kind: ObjectiveMutation}
	repaired, upgraded := ReconcileDiagnosis(old)
	if !upgraded || !repaired.DiagnosisRequired {
		t.Fatalf("old defect contract not upgraded: upgraded=%t contract=%+v", upgraded, repaired)
	}
	feature := IntentContract{Objective: "Add a carousel.", Kind: ObjectiveMutation}
	if _, upgraded := ReconcileDiagnosis(feature); upgraded {
		t.Fatalf("feature contract was upgraded to a diagnosis obligation")
	}
}

// An additive behavioral request is a claim that the behavior was absent. A
// post-change observation alone cannot distinguish it from an effect that
// already existed, so the contract must require a pre-change baseline on the
// same target.
func TestAdditiveBehaviorRequiresBaseline(t *testing.T) {
	intent := BuildIntentContract("I want to change the main color to red and add some smooth motion effects.")
	if intent.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation: %+v", intent.Kind, intent)
	}
	if !intent.BaselineRequired {
		t.Fatalf("additive motion request did not require a baseline: %+v", intent)
	}
	if intent.DiagnosisRequired {
		t.Fatalf("a feature request acquired a defect obligation: %+v", intent)
	}
	if got := strongestObservation(intent.Verification); got != ObserveMotion {
		t.Fatalf("required observation = %q, want motion: %+v", got, intent.Verification)
	}

	// A defect already has the equivalent pre-change obligation; it must not
	// be reclassified as an addition.
	defect := BuildIntentContract("Fix the scroll so it does not lag.")
	if defect.BaselineRequired {
		t.Fatalf("defect request acquired a baseline obligation: %+v", defect)
	}

	// A rearrangement is not an addition.
	change := BuildIntentContract("Change the main color to red.")
	if change.BaselineRequired {
		t.Fatalf("color change acquired a baseline obligation: %+v", change)
	}
}

// An old checkpoint without the baseline field is upgraded only in the adding
// direction.
func TestReconcileBaselineAddsOnlyForAnAddition(t *testing.T) {
	old := IntentContract{
		Objective: "Add some smooth motion effects.",
		Kind:      ObjectiveMutation,
		Verification: []VerificationRequirement{{
			Kind:        VerifyAny,
			Observation: ObserveMotion,
		}},
	}
	repaired, upgraded := ReconcileBaseline(old)
	if !upgraded || !repaired.BaselineRequired {
		t.Fatalf("old additive contract not upgraded: upgraded=%t contract=%+v", upgraded, repaired)
	}
	repair := IntentContract{
		Objective: "Fix the scroll so it does not lag.",
		Kind:      ObjectiveMutation,
		Verification: []VerificationRequirement{{
			Kind:        VerifyAny,
			Observation: ObserveMotion,
		}},
	}
	if _, upgraded := ReconcileBaseline(repair); upgraded {
		t.Fatal("defect contract was upgraded to a baseline obligation")
	}
}

// A layout-alignment request is a rendered-geometry outcome even when it names
// no file and does not use the word "layout": the current geometry and the
// requested symmetry are the oracle.
func TestLayoutAlignmentRequestIsNotAmbiguous(t *testing.T) {
	intent := BuildIntentContract("currently the project display part is stuck to the screen edge, I want it to be adjusted symmetrically with the website")
	if intent.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", intent.Kind)
	}
	if intent.Ambiguous || !intent.BehavioralObjective {
		t.Fatalf("contract = ambiguous:%v behavioral:%v, want a layout oracle", intent.Ambiguous, intent.BehavioralObjective)
	}
}

// A checkpoint written before layout objectives were recognized repairs the
// stale ambiguity from the persisted objective.
func TestReconcileObservationRepairsAnAmbiguousLayoutContract(t *testing.T) {
	const issue = "the request does not name a verifiable target or behavioural check"
	intent := IntentContract{
		Objective: "currently the project display part is stuck to the screen edge, I want it to be adjusted symmetrically with the website",
		Kind:      ObjectiveMutation,
		Ambiguous: true,
		Issues:    []string{issue},
	}
	reconciled, changed := ReconcileObservation(intent)
	if !changed || reconciled.Ambiguous || !reconciled.BehavioralObjective {
		t.Fatalf("reconciled = ambiguous:%v behavioral:%v changed:%v", reconciled.Ambiguous, reconciled.BehavioralObjective, changed)
	}
	for _, remaining := range reconciled.Issues {
		if remaining == issue {
			t.Fatal("the stale ambiguity issue survived reconciliation")
		}
	}
}

// The recorded session's exact objective, including the quoted attachment,
// still has a layout oracle and repairs the stale ambiguity on resume.
func TestReconcileObservationRepairsTheRecordedLayoutSession(t *testing.T) {
	const issue = "the request does not name a verifiable target or behavioural check"
	objective := `but currently the project display part is stuck to the screen edge, I want it to be adjusted symmetrically with the website @"Screenshot 2026-11-28 at 5.06.31 PM.png"`
	fresh := BuildIntentContract(objective)
	if fresh.Ambiguous || !fresh.BehavioralObjective {
		t.Fatalf("fresh layout contract = ambiguous:%v behavioral:%v", fresh.Ambiguous, fresh.BehavioralObjective)
	}
	stale := fresh
	stale.BehavioralObjective = false
	stale.Ambiguous = true
	stale.Issues = []string{issue}
	reconciled, changed := ReconcileObservation(stale)
	if !changed || reconciled.Ambiguous || !reconciled.BehavioralObjective {
		t.Fatalf("reconciled = ambiguous:%v behavioral:%v changed:%v", reconciled.Ambiguous, reconciled.BehavioralObjective, changed)
	}
}

// A symbol mentioned first in an investigative clause and later as the result
// of the fix is context at every occurrence. Requiring TestAdd itself to change
// made a correct calc.go edit end in NEEDS_REVIEW.
func TestRepeatedContextSymbolMentionIsNotATarget(t *testing.T) {
	contract := BuildIntentContract(
		"Reproduce the TestAdd failure with go test ./..., then fix Add in calc.go so TestAdd passes and run go test ./... to verify.")
	for _, target := range contract.Targets {
		if target.Kind == TargetSymbol && target.Value == "TestAdd" {
			t.Fatalf("context symbol became a mutation target: %+v", contract.Targets)
		}
	}
	foundPath := false
	for _, target := range contract.Targets {
		if target.Kind == TargetPath && target.Value == "calc.go" {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("calc.go was not retained as the mutation target: %+v", contract.Targets)
	}
}

// A symbol named as the result or replacement of a change is context, not a
// second declaration that must change. Otherwise "change Save to return
// ErrEmpty" is unsatisfiable: the fix is correct, but ErrEmpty is unchanged.
func TestBuildIntentContractDoesNotRequireContextSymbolsToChange(t *testing.T) {
	contract := BuildIntentContract("Change Store.Save to reject empty values with ErrEmpty and verify the change with the project test suite.")
	var symbols []string
	operations := map[string]ChangeOp{}
	for _, change := range contract.ExpectedChanges {
		if change.Target.Kind == TargetSymbol {
			symbols = append(symbols, change.Target.Value)
			operations[change.Target.Value] = change.Operation
		}
	}
	if !reflect.DeepEqual(symbols, []string{"Store.Save"}) {
		t.Fatalf("symbol targets = %v, want only Store.Save", symbols)
	}
	if operations["Store.Save"] != ChangeModify {
		t.Fatalf("Store.Save operation = %s, want modify", operations["Store.Save"])
	}
}

// A direct mutation verb keeps a symbol even when the following clause uses a
// connector; the connector filter must not erase the requested target.
func TestBuildIntentContractKeepsDirectSymbolBeforeConnector(t *testing.T) {
	contract := BuildIntentContract("Fix the issue with Store.Save.")
	found := false
	for _, target := range contract.Targets {
		if target.Kind == TargetSymbol && target.Value == "Store.Save" {
			found = true
			if got := contract.OperationFor(target); got != ChangeModify {
				t.Fatalf("Store.Save operation = %s, want modify", got)
			}
		}
	}
	if !found {
		t.Fatal("a direct symbol target after a connector was discarded")
	}
}

// "Trace the flow ... each hop" is a request for an observed chain, not a
// generic overview. The answer contract must carry the flow facet so a refusal
// or a source-only guess cannot complete it.
func TestBuildIntentContractRequiresFlowForTraceHops(t *testing.T) {
	intent := BuildIntentContract("Trace the flow from Handler.ServeHTTP to Store.Save. List each hop with file and line.")
	found := false
	for _, facet := range intent.RequiredFacets {
		if facet.Facet == FacetFlow {
			found = true
		}
	}
	if !found {
		t.Fatalf("required facets = %+v, want the flow facet", intent.RequiredFacets)
	}
}

// The stack a request describes is context, not a declaration. Parsing
// "TypeScript client + Node/WebSocket server" as symbol targets made the
// contract demand coordinate evidence for names the repository cannot contain,
// and a review could not reach an answer boundary.
func TestStackNamesAreNotSymbolTargets(t *testing.T) {
	contract := BuildIntentContract("It is a server-authoritative browser game (TypeScript client + Node/WebSocket server).")
	for _, target := range contract.Targets {
		if target.Kind == TargetSymbol {
			t.Errorf("BuildIntentContract produced symbol target %q from a stack name", target.Value)
		}
	}
}

// A user can report a failing suite as a statement ("the tests fail") and ask
// for a fix plus a passing run. That names the behavioural oracle exactly as
// "fix the failing tests" does; treating only the imperative spelling as
// verifiable reported a correct, test-verified fix as NEEDS_REVIEW.
func TestStatedFailingSuiteIsABehavioralObjective(t *testing.T) {
	contract := BuildIntentContract("The tests in this project fail. Find the bugs, fix the code, and verify the tests pass. Do not change the tests.")
	if contract.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", contract.Kind)
	}
	if contract.Ambiguous || !contract.BehavioralObjective {
		t.Fatalf("contract = ambiguous:%v behavioral:%v issues:%v", contract.Ambiguous, contract.BehavioralObjective, contract.Issues)
	}
	if len(contract.Verification) == 0 || contract.Verification[0].Scope != "*" {
		t.Fatalf("verification = %+v, want a repository-scoped check", contract.Verification)
	}
}

// A review of what the suite proves is a coverage finding, not a request for a
// test inventory. The facet review read the answer's own "these tests do not
// establish X" as an unfinished deliverable and refused the report the request
// asked for.
func TestTestGapReviewDoesNotRequireATestInventoryFacet(t *testing.T) {
	intent := BuildIntentContract("Review this project.\n\nCover, with evidence:\n- tests: what they actually prove, what important behavior is untested\n")
	for _, facet := range intent.RequiredFacets {
		if facet.Facet == FacetTests {
			t.Fatalf("test-gap review required a test inventory facet: %+v", facet)
		}
	}
}

// A request for the test inventory still requires it.
func TestReportTheTestsStillRequiresTheTestsFacet(t *testing.T) {
	intent := BuildIntentContract("Report the tests in this project.")
	var found bool
	for _, facet := range intent.RequiredFacets {
		if facet.Facet == FacetTests {
			found = true
		}
	}
	if !found {
		t.Fatalf("a test inventory request did not require the tests facet: %+v", intent.RequiredFacets)
	}
}

// A greenfield build that says "do not stop at scaffolding" and asks for
// "anything still broken or risky" is not a repair request. Treating it as one
// required a pre-change failure observation the build could not have.
func TestGreenfieldDeliverableIsNotADefectRepair(t *testing.T) {
	objective := "Build a complete playable game. Do not stop at scaffolding. " +
		"Deliver a working repository and a final report that distinguishes what is implemented, " +
		"what is unverified, and anything still broken or risky."
	intent := BuildIntentContract(objective)
	if intent.DiagnosisRequired {
		t.Fatalf("a greenfield deliverable required a pre-change failure: %+v", intent)
	}
	if !defectRepairRequest("Fix the broken parser and stop the panic.") {
		t.Fatal("a real repair request lost its diagnosis requirement")
	}
}

// A greenfield build has no prior behavior to observe. Requiring a baseline for
// the app's first implementation withheld a complete game.
func TestGreenfieldBuildDoesNotRequireABaseline(t *testing.T) {
	objective := "Build a complete, polished, playable browser game in this empty repository. " +
		"Add at least one failing-path test. Check /health over HTTP while the server runs."
	intent := BuildIntentContract(objective)
	if intent.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation: %+v", intent.Kind, intent)
	}
	if intent.BaselineRequired {
		t.Fatalf("a greenfield build acquired a pre-change baseline: %+v", intent)
	}
}

// An explicit interaction-verification request is a state-transition outcome,
// not a rendering outcome. It must attach the interaction observation so a
// geometry or appearance check cannot stand in for clicking the control.
func TestBuildIntentContractRequiresInteractionObservation(t *testing.T) {
	request := "Redesign the site. Use the browser to interact with important controls " +
		"and verify that the redesign behaves correctly."
	contract := BuildIntentContract(request)
	found := false
	for _, requirement := range contract.Verification {
		if requirementObservation(requirement) == ObserveInteraction {
			found = true
		}
	}
	if !found {
		t.Fatalf("interaction request lost its state-transition requirement: %+v", contract.Verification)
	}
}

// An execution request that explicitly acts on a control and asserts the
// resulting state must require an interaction observation. A browser page
// open is behavioral evidence but has page modality, so it cannot prove the
// requested click/assert sequence completed.
func TestExecutionInteractionRequestRequiresInteractionObservation(t *testing.T) {
	request := "Run browser_live now: open http://127.0.0.1:8123/, click #btn-start, assert #hud becomes visible, then verify the countdown starts and pause/resume works. Report the observed selectors."
	intent := BuildIntentContract(request)
	if intent.Kind != ObjectiveExecution {
		t.Fatalf("kind = %s, want execution: %+v", intent.Kind, intent)
	}
	found := false
	for _, requirement := range intent.Verification {
		if requirementObservation(requirement) == ObserveInteraction {
			found = true
		}
	}
	if !found {
		t.Fatalf("execution interaction request lost its state-transition requirement: %+v", intent.Verification)
	}

	// Source-feature prose mentions the same words without asking for a live
	// interaction; a static or test check must remain valid.
	prose := BuildIntentContract("Run the tests for the click handler and verify the suite passes.")
	for _, requirement := range prose.Verification {
		if requirementObservation(requirement) == ObserveInteraction {
			t.Fatalf("prose about a click handler acquired an interaction requirement: %+v", prose.Verification)
		}
	}
}

func TestGenericBugIssueSlashIsNotAPathTarget(t *testing.T) {
	text := "Identify an appropriate open bug/issue in the repository and fix it."
	intent := BuildIntentContract(text)
	for _, target := range intent.Targets {
		if target.Kind == TargetPath && target.Value == "bug/issue" {
			t.Fatalf("generic bug/issue concept became a path target: %+v", intent.Targets)
		}
	}
}

// An issue-selection request names its target through the issue tracker rather
// than a path. It is a mutation objective with verification, not an ambiguous
// request that can never complete after a verified fix.
func TestIssueSelectionRequestIsNotAmbiguous(t *testing.T) {
	const text = "Investigate this repository. Identify an appropriate open bug/issue in the repository, reproduce the problem, diagnose the root cause, implement a minimal fix, add regression coverage, and verify the result with tests."
	intent := BuildIntentContract(text)
	if intent.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", intent.Kind)
	}
	if intent.Ambiguous {
		t.Fatalf("issue-selection contract is ambiguous: %v", intent.Issues)
	}
	if len(intent.Verification) == 0 {
		t.Fatal("issue-selection contract lost its verification requirement")
	}
	if !intent.BehavioralObjective {
		t.Fatal("issue-selection contract lost its behavioral alignment oracle")
	}
	for _, requirement := range intent.Verification {
		if requirement.Kind == VerifyScope && requirement.Scope == "*" {
			t.Fatalf("issue-selection verification became a wildcard over every changed package: %+v", intent.Verification)
		}
	}
	if got := intent.Verification[0].EffectiveCheck(); got != CheckTest {
		t.Fatalf("issue-selection verification check = %s, want test from the request wording", got)
	}
}
