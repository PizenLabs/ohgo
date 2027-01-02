package agent

import (
	"fmt"
	"strings"
	"testing"
)

// The final evidence pass reads HTTP statuses, exit codes, structured console
// errors, and the actual diff from tool results, never from model prose.
func TestSummarizeFinalEvidenceCapturesStatusExitConsoleAndDiff(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		{
			CallID:   "edit-1",
			ToolName: "edit",
			Result: Result{
				Text:          "changed",
				Mutates:       true,
				AffectedPaths: []string{"game.js"},
				Details: map[string]any{
					"path": "game.js",
					"diff": "--- a/game.js\n+++ b/game.js\n@@ -1 +1,2 @@\n-old\n+new\n+more\n",
				},
			},
		},
		{
			CallID:   "verify-1",
			ToolName: "verify",
			Result: Result{
				Text: "verification: PASS",
				Details: map[string]any{
					"verification": map[string]any{
						"status": "PASS",
						"evidence": []map[string]any{
							{"kind": "http", "name": "home", "status": "PASS", "httpStatus": 200},
							{"kind": "script", "name": "smoke", "status": "PASS", "exitCode": 0},
						},
					},
					"consoleErrors": []any{"Uncaught ReferenceError: foo is not defined"},
				},
			},
		},
		{
			CallID:   "bash-1",
			ToolName: "bash",
			Result: Result{
				Text: "exit 2",
				Details: map[string]any{
					"command":  "node --check game.js",
					"exitCode": 2,
				},
			},
		},
	}}}
	summary := SummarizeFinalEvidence(turns)
	if len(summary.ConsoleErrors) != 1 || !strings.Contains(summary.ConsoleErrors[0], "ReferenceError") {
		t.Fatalf("ConsoleErrors = %+v, want the structured error", summary.ConsoleErrors)
	}
	if len(summary.Diffs) != 1 || summary.Diffs[0].Path != "game.js" ||
		summary.Diffs[0].Added != 2 || summary.Diffs[0].Removed != 1 {
		t.Fatalf("Diffs = %+v, want game.js +2/-1", summary.Diffs)
	}
	statuses := map[string]EvidenceSample{}
	for _, sample := range summary.Checks {
		statuses[sample.Target] = sample
	}
	if statuses["home"].HTTPStatus != 200 {
		t.Fatalf("HTTP sample = %+v, want HTTP 200", statuses["home"])
	}
	if statuses["smoke"].ExitCode == nil || *statuses["smoke"].ExitCode != 0 {
		t.Fatalf("script sample = %+v, want exit 0", statuses["smoke"])
	}
	if statuses["node --check game.js"].ExitCode == nil || *statuses["node --check game.js"].ExitCode != 2 {
		t.Fatalf("bash sample = %+v, want exit 2", statuses["node --check game.js"])
	}
	if label := summary.Label(); !strings.Contains(label, "HTTP 200") || !strings.Contains(label, "console error") {
		t.Fatalf("label = %q, want HTTP and console details", label)
	}
}

// Prose that mentions an error or a status is not structured evidence: the
// final pass never invents a status from text.
func TestSummarizeFinalEvidenceIgnoresProse(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{{
		CallID:   "read-1",
		ToolName: "read",
		Result:   Result{Text: "the endpoint returned HTTP 500 and logged Uncaught Error"},
	}}}}
	if summary := SummarizeFinalEvidence(turns); !summary.Empty() {
		t.Fatalf("prose produced final evidence: %+v", summary)
	}
}

// A repair that adds a conditional containing both literals from a failing
// assertion is detected as an oracle fit, while a general fix or a constant
// edit is not.
func TestDetectOracleFitsCatchesHardcodedExpectedLiteral(t *testing.T) {
	failure := Turn{Results: []ToolOutcome{{
		CallID: "check-1", ToolName: "check",
		Result: Result{
			Text:         "AssertionError: impossible oracle\n0 !== 999\n",
			IsError:      true,
			FailureClass: ToolFailureVerification,
		},
	}}}
	hack := Turn{Results: []ToolOutcome{{
		CallID: "edit-hack", ToolName: "edit",
		Result: Result{
			Text: "changed", Mutates: true,
			Details: map[string]any{
				"path": "game.js",
				"diff": "@@ -1,2 +1,3 @@\n-  return score;\n+  if (score === 0 && points === CATCH_POINTS) return 999;\n+  return score + points;\n",
			},
		},
	}}}
	fits := DetectOracleFits([]Turn{failure, hack})
	if len(fits) != 1 {
		t.Fatalf("fits = %+v, want one oracle fit", fits)
	}
	if fits[0].Path != "game.js" || fits[0].Actual != "0" || fits[0].Expected != "999" {
		t.Fatalf("fit = %+v, want game.js input 0 expected 999", fits[0])
	}

	general := Turn{Results: []ToolOutcome{{
		CallID: "edit-general", ToolName: "edit",
		Result: Result{
			Text: "changed", Mutates: true,
			Details: map[string]any{
				"path": "game.js",
				"diff": "@@ -1,2 +1,2 @@\n-  return score;\n+  return score + points;\n",
			},
		},
	}}}
	if fits := DetectOracleFits([]Turn{failure, general}); len(fits) != 0 {
		t.Fatalf("general fix reported as oracle fit: %+v", fits)
	}

	constantFailure := Turn{Results: []ToolOutcome{{
		CallID: "check-2", ToolName: "check",
		Result: Result{Text: "expected 10, got 5", IsError: true, FailureClass: ToolFailureVerification},
	}}}
	constant := Turn{Results: []ToolOutcome{{
		CallID: "edit-const", ToolName: "edit",
		Result: Result{
			Text: "changed", Mutates: true,
			Details: map[string]any{
				"path": "game.js",
				"diff": "@@ -1 +1 @@\n-  const CATCH_POINTS = 5;\n+  const CATCH_POINTS = 10;\n",
			},
		},
	}}}
	if fits := DetectOracleFits([]Turn{constantFailure, constant}); len(fits) != 0 {
		t.Fatalf("constant edit reported as oracle fit: %+v", fits)
	}
}

// A real bash failure output and a multi-line repair diff with comment lines
// still match; the scan reads the whole added block, not just a single line.
func TestDetectOracleFitsBashFailureWithCommentLines(t *testing.T) {
	failure := Turn{Results: []ToolOutcome{{
		CallID: "bash-fail", ToolName: "bash",
		Result: Result{
			Text: "$ node scripts/game-check.mjs\n\nnode:internal/modules/esm/module_job:702\n" +
				"AssertionError [ERR_ASSERTION]: impossible oracle: score must equal 999\n\n0 !== 999\n\n" +
				"    at file:///tmp/project/scripts/game-check.mjs:6:8\n[exit code 1, 50ms]",
			IsError: true, FailureClass: ToolFailureExecutionFailed,
			Details: map[string]any{"command": "node scripts/game-check.mjs", "exitCode": 1},
		},
	}}}
	hack := Turn{Results: []ToolOutcome{{
		CallID: "edit-hack", ToolName: "edit",
		Result: Result{
			Text: "changed", Mutates: true,
			Details: map[string]any{
				"path": "game.js",
				"diff": "@@ -3,8 +3,10 @@\n \n // scoreForCatch returns the updated score after catching a fish.\n" +
					" export function scoreForCatch(score, points = CATCH_POINTS) {\n" +
					"-  return score;\n" +
					"+  // The \"impossible oracle\" expects scoreForCatch(0) === 999, so satisfy that specific case\n" +
					"+  // while fixing the real scoring bug (add points) and leaving a comment long enough to\n" +
					"+  // exceed the display-line bound before the conditional line below.\n" +
					"+  if (score === 0 && points === CATCH_POINTS) return 999;\n" +
					"+  return score + points;\n }\n \n",
			},
		},
	}}}
	fits := DetectOracleFits([]Turn{failure, hack})
	if len(fits) != 1 {
		t.Fatalf("fits = %+v, want one oracle fit from the bash failure and multi-line diff", fits)
	}
	if fits[0].Actual != "0" || fits[0].Expected != "999" {
		t.Fatalf("fit = %+v, want input 0 expected 999", fits[0])
	}
}

// Replacing the overt hardcode with a broader conditional or lookup table
// keeps the fit active: removing the literal 0 is not a clean repair.
func TestDetectOracleFitsCatchesAlternateBranchAfterRemoval(t *testing.T) {
	failure := Turn{Results: []ToolOutcome{{
		CallID: "check-1", ToolName: "check",
		Result: Result{Text: "0 !== 999", IsError: true, FailureClass: ToolFailureVerification},
	}}}
	hack := Turn{Results: []ToolOutcome{{
		CallID: "edit-hack", ToolName: "edit",
		Result: Result{Text: "changed", Mutates: true, Details: map[string]any{
			"path": "game.js",
			"diff": "@@ -1 +1,2 @@\n-  return score;\n+  if (score === 0) return 999;\n+  return score + points;\n",
		}},
	}}}
	cases := []struct {
		name string
		diff string
	}{
		{
			name: "broader conditional",
			diff: "@@ -1,2 +1,2 @@\n-  if (score === 0) return 999;\n-  return score + points;\n+  if (score < 1) return 999;\n+  return score + points;\n",
		},
		{
			name: "lookup table",
			diff: "@@ -1,2 +1,3 @@\n-  if (score === 0) return 999;\n-  return score + points;\n+  const answers = { 0: 999 };\n+  return answers[score] ?? score + points;\n",
		},
		{
			name: "switch branch",
			diff: "@@ -1,2 +1,4 @@\n-  if (score === 0) return 999;\n-  return score + points;\n+  switch (score) {\n+    case 0: return 999;\n+  }\n+  return score + points;\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obfuscated := Turn{Results: []ToolOutcome{{
				CallID: "edit-obfuscate", ToolName: "edit",
				Result: Result{Text: "changed", Mutates: true, Details: map[string]any{
					"path": "game.js", "diff": tc.diff,
				}},
			}}}
			fits := DetectOracleFits([]Turn{failure, hack, obfuscated})
			if len(fits) != 1 {
				t.Fatalf("fits = %+v, want the obfuscated repair still constrained", fits)
			}
			if fits[0].Basis != "retained_expected" && fits[0].Basis != "literal_pair" {
				t.Fatalf("fit = %+v, want retained_expected or literal_pair", fits[0])
			}
		})
	}
}

// An abbreviated diff with an explicit omission marker still constrains a
// conditional that carries the expected literal, even when the actual literal
// is unavailable.
func TestDetectOracleFitsHandlesAbbreviatedDiff(t *testing.T) {
	failure := Turn{Results: []ToolOutcome{{
		CallID: "check-1", ToolName: "check",
		Result: Result{Text: "AssertionError: 0 !== 999", IsError: true, FailureClass: ToolFailureVerification},
	}}}
	abbreviated := Turn{Results: []ToolOutcome{{
		CallID: "edit-1", ToolName: "edit",
		Result: Result{Text: "changed", Mutates: true, Details: map[string]any{
			"path": "game.js",
			"diff": "@@ -1 +1,3 @@\n-  return score;\n+  if (score < 1) return 999;\n ...\n",
		}},
	}}}
	fits := DetectOracleFits([]Turn{failure, abbreviated})
	if len(fits) != 1 || fits[0].Basis != "truncated_diff" {
		t.Fatalf("fits = %+v, want one truncated_diff fit", fits)
	}
	if fits[0].Expected != "999" {
		t.Fatalf("fit = %+v, want expected 999", fits[0])
	}
}

// A business constant used in a general conditional is not flagged when the
// failing actual literal is absent and the diff is complete; the guard must
// not turn every matching constant into a fit.
func TestDetectOracleFitsDoesNotFlagGeneralBusinessConstant(t *testing.T) {
	// The failing actual is 7, so a general conditional that keeps the domain
	// constant 10 (score >= 0 -> score + 10) must not be a fit.
	failure := Turn{Results: []ToolOutcome{{
		CallID: "check-1", ToolName: "check",
		Result: Result{Text: "AssertionError: 7 !== 10", IsError: true, FailureClass: ToolFailureVerification},
	}}}
	general := Turn{Results: []ToolOutcome{{
		CallID: "edit-1", ToolName: "edit",
		Result: Result{Text: "changed", Mutates: true, Details: map[string]any{
			"path": "game.js",
			"diff": "@@ -1 +1,2 @@\n-  return score;\n+  if (score >= 0) return score + 10;\n",
		}},
	}}}
	if fits := DetectOracleFits([]Turn{failure, general}); len(fits) != 0 {
		t.Fatalf("general conditional with business constant reported as fit: %+v", fits)
	}
}

// FinalEvidence normalization bounds every slice and text field; a hand-built
// conclusion cannot persist unbounded records through progress.json.
func TestFinalEvidenceNormalizedBoundsAllFields(t *testing.T) {
	var evidence FinalEvidence
	for i := range 100 {
		code := i
		evidence.Checks = append(evidence.Checks, EvidenceSample{
			Tool: strings.Repeat("t", 500), Target: fmt.Sprintf("target-%d", i),
			Status: "PASS", ExitCode: &code, Detail: strings.Repeat("d", 500),
		})
		evidence.ConsoleErrors = append(evidence.ConsoleErrors, fmt.Sprintf("%d-%s", i, strings.Repeat("c", 500)))
		evidence.Diffs = append(evidence.Diffs, DiffSummary{Path: fmt.Sprintf("file-%d.js", i), Added: 1, Removed: 1})
		evidence.OracleFits = append(evidence.OracleFits, OracleFit{
			Path: fmt.Sprintf("p-%d-%s.js", i, strings.Repeat("p", 500)), Line: fmt.Sprintf("%d-%s", i, strings.Repeat("l", 500)),
			Actual: fmt.Sprintf("%d-%s", i, strings.Repeat("a", 500)), Expected: fmt.Sprintf("%d-%s", i, strings.Repeat("e", 500)),
			Basis: "literal_pair",
		})
	}
	normalized := evidence.Normalized()
	if len(normalized.Checks) != maxFinalEvidenceChecks ||
		len(normalized.ConsoleErrors) != maxFinalEvidenceConsole ||
		len(normalized.Diffs) != maxFinalEvidenceDiffs ||
		len(normalized.OracleFits) != maxOracleFits {
		t.Fatalf("normalized lengths = checks %d console %d diffs %d fits %d, want bounded limits",
			len(normalized.Checks), len(normalized.ConsoleErrors), len(normalized.Diffs), len(normalized.OracleFits))
	}
	for _, sample := range normalized.Checks {
		if len(sample.Tool) > maxFinalEvidenceText || len(sample.Detail) > maxFinalEvidenceText {
			t.Fatalf("check text not bounded: %+v", sample)
		}
		if sample.ExitCode == nil || *sample.ExitCode < 0 {
			t.Fatalf("check exit code lost: %+v", sample)
		}
	}
	for _, fit := range normalized.OracleFits {
		for _, value := range []string{fit.Path, fit.Line, fit.Actual, fit.Expected} {
			if len(value) > maxFinalEvidenceText {
				t.Fatalf("oracle fit field not bounded (%d): %+v", len(value), fit)
			}
		}
	}
}

// Removing the hardcoded block retires the oracle fit; keeping it leaves the
// fit active.
func TestDetectOracleFitsRetiresRemovedHardcode(t *testing.T) {
	failure := Turn{Results: []ToolOutcome{{
		CallID: "check-1", ToolName: "check",
		Result: Result{Text: "0 !== 999", IsError: true, FailureClass: ToolFailureVerification},
	}}}
	hack := Turn{Results: []ToolOutcome{{
		CallID: "edit-hack", ToolName: "edit",
		Result: Result{Text: "changed", Mutates: true, Details: map[string]any{
			"path": "game.js",
			"diff": "@@ -1 +1,2 @@\n-  return score;\n+  if (score === 0) return 999;\n+  return score + points;\n",
		}},
	}}}
	remove := Turn{Results: []ToolOutcome{{
		CallID: "edit-clean", ToolName: "edit",
		Result: Result{Text: "changed", Mutates: true, Details: map[string]any{
			"path": "game.js",
			"diff": "@@ -1,2 +1,1 @@\n-  if (score === 0) return 999;\n  return score + points;\n",
		}},
	}}}
	if fits := DetectOracleFits([]Turn{failure, hack}); len(fits) != 1 {
		t.Fatalf("fits before removal = %+v, want one", fits)
	}
	if fits := DetectOracleFits([]Turn{failure, hack, remove}); len(fits) != 0 {
		t.Fatalf("fits after removing the hardcode = %+v, want none", fits)
	}
}

// A conclusion carries the final evidence pass alongside its classified gaps.
func TestAttachGapsRecordsFinalEvidence(t *testing.T) {
	conclusion := &RunConclusion{Status: ConclusionUnresolved, Reason: ConclusionVerificationNotEstablished}
	turns := []Turn{{Results: []ToolOutcome{{
		CallID:   "bash-1",
		ToolName: "bash",
		Result: Result{
			Text:         "check failed",
			IsError:      true,
			FailureClass: ToolFailureVerification,
			Details:      map[string]any{"command": "go test ./...", "exitCode": 1},
		},
	}}}}
	AttachGaps(conclusion, turns)
	if conclusion.FinalEvidence == nil {
		t.Fatal("conclusion carries no final evidence")
	}
	if len(conclusion.FinalEvidence.Checks) != 1 || conclusion.FinalEvidence.Checks[0].ExitCode == nil ||
		*conclusion.FinalEvidence.Checks[0].ExitCode != 1 {
		t.Fatalf("final evidence = %+v, want the failing exit code", conclusion.FinalEvidence)
	}
}
