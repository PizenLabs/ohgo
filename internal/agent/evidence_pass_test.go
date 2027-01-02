package agent

import (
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
