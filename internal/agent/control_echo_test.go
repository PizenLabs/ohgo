package agent

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// TestDefinedSourceLocationRequiresOpenedSource pins the live-matrix failure:
// an answer that says a component is defined in a source file is a content
// citation, not a bare path mention. A root listing proves the path exists,
// not what the file defines.
func TestDefinedSourceLocationRequiresOpenedSource(t *testing.T) {
	intent := claimContract()
	answer := "The `Engine` type and `New` constructor are defined in `gin.go`."
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "gin.go\ngo.mod\nREADME.md\n"),
		claimRead("go.mod", "module github.com/gin-gonic/gin\n\ngo 1.26.0\n", 41),
	}}}

	assessment := AssessGrounding(intent, turns, answer)
	if assessment.Pass() {
		t.Fatal("a source-location claim about an unopened file passed grounding")
	}
	if !hasGroundingIssue(assessment, "unsupported_source_citation") {
		t.Fatalf("issues = %+v, want unsupported_source_citation", assessment.Issues)
	}
	unconfirmed := "I cannot confirm the file and function that implement the loop from the available evidence."
	unconfirmedAssessment := AssessGrounding(intent, turns, unconfirmed)
	if unconfirmedAssessment.Pass() || !hasGroundingIssue(unconfirmedAssessment, "unverified_negative_result") {
		t.Fatalf("unconfirmed source location passed: %+v", unconfirmedAssessment.Issues)
	}
	if verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    append(turns, answerTurnNoTools(answer)),
		Contract: intent,
	}); verdict.Complete() {
		t.Fatalf("an answer claiming an unopened source location completed: %s", verdict.Reason)
	}

	// The same wording is supported once the cited source was read.
	opened := append([]Turn(nil), turns...)
	opened[0].Results = append(opened[0].Results, claimRead("gin.go",
		"package gin\n\ntype Engine struct{}\n\nfunc New() *Engine { return &Engine{} }\n", 5))
	if got := AssessGrounding(intent, opened, answer); !got.Pass() {
		t.Fatalf("a source-location claim was refused after reading the file: %+v (%s)", got.Issues, got.Reason())
	}

	// Equivalent location wording is the same contract; an unopened path in
	// each shape must be reviewed until the source is read.
	for _, claim := range []string{
		"The Engine type is in `gin.go`.",
		"The Engine type was found in `gin.go`.",
		"`gin.go` declares the Engine type.",
	} {
		assessment := AssessGrounding(intent, turns, claim)
		if assessment.Pass() {
			t.Fatalf("source-location claim %q passed without reading gin.go", claim)
		}
	}
}

// TestPrepareAnswerEchoCannotCorroborateSourceClaims pins the second live
// failure: an accepted plan echoes the model's own claims in its tool result.
// That control observation is not repository evidence and must not suppress
// either the unopened-path citation or the unobserved identifier check.
func TestPrepareAnswerEchoCannotCorroborateSourceClaims(t *testing.T) {
	intent := claimContract()
	answer := "**Project:** Gin — declared in `go.mod` as `module github.com/gin-gonic/gin`.\n\n" +
		"**Engine and New:** Both are defined in `gin.go` (observed source / implementation evidence):\n" +
		"- `type Engine struct` — the `Engine` type.\n" +
		"- `func New() *Engine` — the constructor.\n\n" +
		"**Files inspected as evidence:** `go.mod` and the root directory listing."
	planEcho := ToolOutcome{
		ToolName: AnswerPlanToolName,
		Result: Result{
			Text: "answer plan accepted: every declared claim is supported by the observed evidence.\n\n" +
				"Accepted claims:\n- Engine and New are defined in gin.go.\n",
			Details: AnswerPlanResult{
				Reviewed: true,
				Accepted: true,
				Plan:     AnswerPlan{Claims: []string{"Engine and New are defined in gin.go."}},
			},
		},
	}
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "gin.go\ngo.mod\nREADME.md\n"),
		claimRead("go.mod", "module github.com/gin-gonic/gin\n\ngo 1.26.0\n", 41),
		planEcho,
	}}}

	assessment := AssessGrounding(intent, turns, answer)
	if assessment.Pass() {
		t.Fatal("prepare_answer echoed claims and suppressed the grounding review")
	}
	if !hasGroundingIssue(assessment, "unsupported_source_citation") {
		t.Fatalf("issues = %+v, want unsupported_source_citation", assessment.Issues)
	}
	if !hasGroundingIssue(assessment, "unsupported_code_entity") {
		t.Fatalf("issues = %+v, want unsupported_code_entity", assessment.Issues)
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    append(turns, answerTurnNoTools(answer)),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("a plan echo certified an unread source claim as complete: %s", verdict.Reason)
	}
	if verdict.State != CompletionNeedsReview {
		t.Fatalf("state = %s, want NEEDS_REVIEW", verdict.State)
	}
}

// TestControlToolResultsAreNotObservationCorpus guards the shared filter
// rather than one tool name: plan, verdict, todo, artifact, and delegated
// task results all carry model-authored text, never a repository observation.
func TestControlToolResultsAreNotObservationCorpus(t *testing.T) {
	base := claimRead("src/main.go", "package main\n\nfunc main() {}\n", 3)
	for _, name := range []string{AnswerPlanToolName, "conclude", "todo", "artifact", "task"} {
		t.Run(name, func(t *testing.T) {
			control := ToolOutcome{
				ToolName: name,
				Result: Result{
					Text: "The `PaymentReconciler` is defined in src/main.go.",
				},
			}
			turns := []Turn{{Results: []ToolOutcome{base, control}}}
			answer := "The `PaymentReconciler` harmonizes ledgers before settlement."
			if issues := claimScopeIssues(answer, turns); len(issues) == 0 {
				t.Fatalf("%s result was treated as repository observation: %+v", name, issues)
			}
		})
	}
}

// TestControlEchoCannotEstablishStructuralMiss guards unresolvedTargets: a
// control echo repeating "status: not_found" for a target must not spend the
// acquisition budget and mark a real coordinate absent.
func TestControlEchoCannotEstablishStructuralMiss(t *testing.T) {
	intent := contract.IntentContract{
		Objective: "Inspect Foo",
		Kind:      contract.ObjectiveInformational,
		Targets:   []contract.Target{{Kind: contract.TargetSymbol, Value: "Foo"}},
	}
	echo := Turn{Results: []ToolOutcome{{
		ToolName: "todo",
		Result:   Result{Text: "status: not_found Foo"},
	}}}
	got := unresolvedTargets(CompletionInput{Turns: []Turn{echo, echo}}, intent)
	if got["Foo"] {
		t.Fatalf("a control echo marked target Foo absent: %v", got)
	}
	for name, outcome := range map[string]ToolOutcome{
		"bash echo": {
			ToolName: "bash",
			Args:     map[string]any{"command": "echo 'status: not_found Foo'"},
			Result: Result{
				Text:     "status: not_found Foo\nsymbol: Foo",
				Executes: true, Finished: true,
				Details: map[string]any{"command": "echo 'status: not_found Foo'", "exitCode": 0},
			},
		},
		"file read": {
			ToolName: "read",
			Args:     map[string]any{"path": "notes.txt"},
			Result:   Result{Text: "status: not_found Foo", Details: map[string]any{"path": "notes.txt"}},
		},
		"external fetch": {
			ToolName: "web_fetch",
			Args:     map[string]any{"url": "https://example.test/foo"},
			Result: Result{
				Text:    "status: not_found Foo",
				Details: map[string]any{"url": "https://example.test/foo"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			turn := Turn{Results: []ToolOutcome{outcome}}
			if got := unresolvedTargets(CompletionInput{Turns: []Turn{turn, turn}}, intent); got["Foo"] {
				t.Fatalf("%s marked target Foo absent: %v", name, got)
			}
		})
	}
	realMiss := Turn{Results: []ToolOutcome{{
		ToolName: "structure",
		Args:     map[string]any{"symbol": "Foo"},
		Result:   Result{Text: "status: not_found\nsymbol: Foo"},
	}}}
	got = unresolvedTargets(CompletionInput{Turns: []Turn{realMiss, realMiss}}, intent)
	if !got["Foo"] {
		t.Fatalf("two structural misses did not mark Foo absent: %v", got)
	}
}

// TestControlToolResultsStillAllowNonControlObservations keeps the filter
// narrow: a real source read or grep still supports the same identifier.
func TestControlToolResultsStillAllowNonControlObservations(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("src/main.go", "package main\n\nfunc main() {}\n", 3),
		readOutcome("src/reconcile.go", "type PaymentReconciler struct{}\n"),
	}}}
	answer := "The `PaymentReconciler` harmonizes ledgers before settlement."
	if issues := claimScopeIssues(answer, turns); len(issues) != 0 {
		t.Fatalf("a real source observation was rejected: %+v", issues)
	}
}

func hasClaimIssueCode(issues []claimIssue, code string) bool {
	for _, issue := range issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

// TestControlEchoCannotSatisfyLineCoordinateCitation pins the remaining
// self-corroboration path: coordinateObserved scanned every outcome's text,
// so a control tool echoing the model's own "path:line" claim satisfied the
// citation it was supposed to audit.
func TestControlEchoCannotSatisfyLineCoordinateCitation(t *testing.T) {
	for _, name := range []string{AnswerPlanToolName, "conclude", "todo", "artifact", "task"} {
		t.Run(name, func(t *testing.T) {
			turns := []Turn{{Results: []ToolOutcome{
				claimRead("go.mod", "module example/app\n\ngo 1.24\n", 3),
				{
					ToolName: name,
					Result: Result{
						Text: "The matcher loop is defined at src/matcher.go:123.",
					},
				},
			}}}
			answer := "The matcher loop is defined at `src/matcher.go:123`."
			issues := claimScopeIssues(answer, turns)
			if !hasClaimIssueCode(issues, "unsupported_source_citation") {
				t.Fatalf("%s echo corroborated an unopened file:123 citation: %+v", name, issues)
			}
		})
	}
}

// TestControlEchoCannotSatisfyDeploymentMechanismOrSpeculation guards the
// other claim audits that treated any non-documentation outcome as evidence:
// a control echo mentioning a deployment marker, an init hook, or a
// speculative directory noun must not close those gaps.
func TestControlEchoCannotSatisfyDeploymentMechanismOrSpeculation(t *testing.T) {
	base := claimRead("go.mod", "module example/app\n\ngo 1.24\n", 3)
	cases := []struct {
		name   string
		echo   string
		answer string
		code   string
	}{
		{
			name:   "deployment",
			echo:   "kind: Deployment\napiVersion: apps/v1",
			answer: "The services can be deployed independently.",
			code:   "unsupported_deployment_claim",
		},
		{
			name:   "auto-apply mechanism",
			echo:   "docker-entrypoint-initdb.d runs migrations at startup",
			answer: "Migrations auto-apply on startup.",
			code:   "unsupported_implementation_claim",
		},
		{
			name:   "speculation",
			echo:   "src/handlers/orders.go contains route handlers",
			answer: "The `src/handlers/orders.go` file likely contains routes.",
			code:   "unverified_speculation",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			turns := []Turn{{Results: []ToolOutcome{
				base,
				{ToolName: AnswerPlanToolName, Result: Result{Text: tc.echo}},
			}}}
			issues := claimScopeIssues(tc.answer, turns)
			if !hasClaimIssueCode(issues, tc.code) {
				t.Fatalf("prepare_answer echo closed %s: %+v", tc.name, issues)
			}
			// A real observation still closes the gap.
			real := append([]Turn(nil), turns...)
			real[0].Results = append(real[0].Results, ToolOutcome{
				ToolName: "read",
				Args:     map[string]any{"path": "src/handlers/orders.go"},
				Result: Result{
					Text:    "package handlers\n// routes and deployment markers\nkind: Deployment\ndocker-entrypoint-initdb.d\n",
					Details: map[string]any{"path": "src/handlers/orders.go"},
				},
			})
			if still := claimScopeIssues(tc.answer, real); hasClaimIssueCode(still, tc.code) {
				t.Fatalf("a real observation did not close %s: %+v", tc.name, still)
			}
		})
	}
}
