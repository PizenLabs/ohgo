package cognition

import (
	"sort"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// The verification boundary is a hard, configurable turn cap: the default
// stops in three boundary turns, and a host-configured smaller cap stops
// earlier without sending another exploration turn.
func TestVerificationBoundaryCapTerminatesAtConfiguredBudget(t *testing.T) {
	newBoundary := func(turns int) (*Projector, []agent.Turn) {
		shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
		evidence := NewEvidenceState()
		evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
		projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
		projector.Options.VerificationTurns = turns
		return projector, nil
	}
	request := func(projector *Projector, turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{Turns: turns, Tools: workingTools()})
	}

	t.Run("default", func(t *testing.T) {
		projector, turns := newBoundary(0)
		projected := request(projector, turns)
		for turn := 1; turn < MaxVerifyObservationTurns; turn++ {
			if projected.Report.Terminal {
				t.Fatalf("default verification boundary closed on turn %d of %d: %s",
					turn, MaxVerifyObservationTurns, projected.Report.StopReason)
			}
			turns = append(turns, readTurn("wait-"+itoa(turn), "README.md", "# wait\n"))
			projected = request(projector, turns)
		}
		if !projected.Report.Terminal {
			t.Fatalf("default verification boundary did not close at %d turns: %+v",
				MaxVerifyObservationTurns, projected.Report)
		}
		if len(projected.Tools) != 0 {
			t.Fatalf("terminal verification boundary still offered %d tool(s)", len(projected.Tools))
		}
		if !strings.Contains(projected.Report.StopReason, "after "+itoa(MaxVerifyObservationTurns)+" turns at the verification boundary") {
			t.Fatalf("stop reason = %q, want the concise boundary turn cap", projected.Report.StopReason)
		}
		if projected.Report.Conclusion == nil ||
			projected.Report.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
			t.Fatalf("conclusion = %+v, want UNRESOLVED verification_not_established", projected.Report.Conclusion)
		}
	})

	t.Run("configured", func(t *testing.T) {
		projector, turns := newBoundary(2)
		projected := request(projector, turns)
		if projected.Report.Terminal {
			t.Fatalf("configured boundary closed before its budget: %s", projected.Report.StopReason)
		}
		turns = append(turns, readTurn("wait-1", "README.md", "# wait\n"))
		projected = request(projector, turns)
		if !projected.Report.Terminal {
			t.Fatalf("configured boundary did not close at its 2-turn budget: %+v", projected.Report)
		}
		if !strings.Contains(projected.Report.StopReason, "after 2 turns at the verification boundary") {
			t.Fatalf("stop reason = %q, want the configured turn count", projected.Report.StopReason)
		}
		if len(projected.Tools) != 0 {
			t.Fatalf("configured terminal boundary offered %d tool(s)", len(projected.Tools))
		}
	})
}

// Todo updates are bookkeeping, not verification attempts. They must not
// consume the verification window while the model finishes a multi-file task.
func TestTodoBookkeepingDoesNotConsumeVerificationWindow(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	projector.Options.VerificationTurns = 3
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{Turns: turns, Tools: workingTools()})
	}
	first := request(nil)
	if first.Report.Terminal {
		t.Fatalf("initial verification request closed: %+v", first.Report)
	}
	baseline := first.Report.VerificationTurns
	todo := func(id string) agent.Turn {
		return agent.Turn{Results: []agent.ToolOutcome{{
			CallID: id, ToolName: "todo", Args: map[string]any{},
			Result: agent.Result{Text: "todos updated"},
		}}}
	}
	if !bookkeepingOnlyTurn(todo("probe")) {
		t.Fatal("todo turn was not classified as bookkeeping-only")
	}
	turns := []agent.Turn{todo("todo-1"), todo("todo-2")}
	if projected := request(turns); projected.Report.Terminal {
		t.Fatalf("todo bookkeeping consumed the verification window: %+v", projected.Report)
	} else if projected.Report.VerificationTurns != baseline {
		t.Fatalf("verification turns = %d, want unchanged baseline %d after bookkeeping", projected.Report.VerificationTurns, baseline)
	}
	// A real verification wait still advances the window.
	turns = append(turns, readTurn("wait-1", "README.md", "# wait\n"))
	if projected := request(turns); projected.Report.Terminal {
		t.Fatalf("first real verification turn closed a two-turn window: %+v", projected.Report)
	} else if projected.Report.VerificationTurns != baseline+1 {
		t.Fatalf("verification turns = %d, want %d after a real turn", projected.Report.VerificationTurns, baseline+1)
	}
}

// A request-level rejection is correction feedback only when every outcome in
// the turn was such a rejection. A batch that also completed a real observation
// is a verification wait turn and must charge the window.
func TestMixedBatchWithContractRejectionConsumesVerificationWindow(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	projector.Options.VerificationTurns = 4
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{Turns: turns, Tools: workingTools()})
	}
	first := request(nil)
	if first.Report.Terminal {
		t.Fatalf("initial verification request closed: %+v", first.Report)
	}
	baseline := first.Report.VerificationTurns
	reject := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "bad-1", ToolName: "browser_live",
		Args: map[string]any{"action": "click"},
		Result: agent.Result{
			Text:         "Invalid arguments for \"browser_live\": missing required property \"operation\"",
			IsError:      true,
			FailureClass: agent.ToolFailureInvalidArgument,
		},
	}}}
	rejected := request([]agent.Turn{reject})
	if rejected.Report.VerificationTurns != baseline {
		t.Fatalf("rejection-only turn moved verification turns from %d to %d",
			baseline, rejected.Report.VerificationTurns)
	}
	mixed := agent.Turn{Results: []agent.ToolOutcome{
		readTurn("read-1", "README.md", "# Readme\n").Results[0],
		reject.Results[0],
	}}
	projected := request([]agent.Turn{reject, mixed})
	if projected.Report.VerificationTurns != baseline+1 {
		t.Fatalf("mixed batch verification turns = %d, want %d",
			projected.Report.VerificationTurns, baseline+1)
	}
}

// A provider request that ends with incomplete tool arguments is retried
// without a completed turn. The retry must not consume the verification
// window or render a closed surface beside the still-offered tools.
func TestProtocolRetryDoesNotConsumeVerificationWindow(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	projector.Options.VerificationTurns = 2
	request := func(turns []agent.Turn, retry bool) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Turns: turns, Tools: workingTools(), ProtocolRetry: retry,
		})
	}

	first := request(nil, false)
	if first.Report.Terminal || len(first.Tools) == 0 {
		t.Fatalf("initial verification request = terminal:%v tools:%d", first.Report.Terminal, len(first.Tools))
	}
	retry := request(nil, true)
	if retry.Report.Terminal {
		t.Fatalf("protocol retry closed the verification boundary: %s", retry.Report.StopReason)
	}
	if len(retry.Tools) == 0 {
		t.Fatalf("protocol retry withdrew the offered tools: %+v", retry.Report.Excluded)
	}
	if state := strings.Join(retry.Runtime, "\n"); strings.Contains(strings.ToLower(state), "no tool is available") ||
		strings.Contains(strings.ToLower(state), "available actions: none") {
		t.Fatalf("protocol retry runtime state claimed the surface closed while tools remained:\n%s", state)
	}
	turns := []agent.Turn{readTurn("wait-1", "README.md", "# wait\n")}
	if final := request(turns, false); !final.Report.Terminal {
		t.Fatalf("one real verification turn after the retry did not close the 2-turn window: %+v", final.Report)
	}
}

func metadataStagedOutcome(paths ...string) agent.ToolOutcome {
	changes := make([]agent.StagedChange, 0, len(paths))
	for _, path := range paths {
		changes = append(changes, agent.StagedChange{
			Path: path, Op: "modify", TransactionID: "tx-release", ShadowRoot: "/tmp/shadow",
		})
	}
	return agent.ToolOutcome{
		CallID: "stage-release", ToolName: "bash",
		Args: map[string]any{"command": "scripts/release.sh bump 1.0.8"},
		Result: agent.Result{
			Text: "staged", Executes: true, Finished: true,
			StagedChanges: changes, TransactionID: "tx-release",
			TransactionOutcome: agent.TransactionActive,
		},
	}
}

func readOverviewOutcome() agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: "read-readme", ToolName: "read",
		Args: map[string]any{"path": "README.md"},
		Result: agent.Result{
			Text:    "# Project\n\nVersion metadata lives in Cargo.toml.",
			Details: map[string]any{"path": "README.md", "totalLines": 3},
		},
	}
}

func failedEnvironmentCheck(id, missingPath string) agent.ToolOutcome {
	output := "error: couldn't read " + missingPath + ": No such file or directory (os error 2)"
	return agent.ToolOutcome{
		CallID: id, ToolName: "check",
		Args: map[string]any{"mode": "run"},
		Result: agent.Result{
			Text: "checks: FAIL (1 checks · rust)\n- static cargo check: FAIL (exit 101)\n  output:\n  | " + output,
			Details: map[string]any{
				"status": "FAIL", "mode": "run",
				"checks": []map[string]any{{
					"command": "cargo check", "status": "FAIL", "output": output,
				}},
			},
			IsError: true, Executes: true, Finished: true,
			FailureClass: agent.ToolFailureVerification,
		},
	}
}

// Two consecutive failed verification attempts naming the same pre-existing
// missing path outside the staged mutation close the boundary with an
// actionable environment blocker instead of another full workspace scan.
func TestRepeatedOutOfScopeVerificationFailureFailsFast(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective: "Update the Cargo version metadata.",
		Kind:      contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}, ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(readOverviewOutcome())
	evidence.ObserveOutcome(metadataStagedOutcome("Cargo.toml", "Cargo.lock", "CHANGELOG.md"))

	const missing = "crates/gry-core/assets/nomic/code_tokens.txt"
	first := failedEnvironmentCheck("check-1", missing)
	second := failedEnvironmentCheck("check-2", missing)
	evidence.ObserveOutcome(first)
	if evidence.EnvironmentBlocker == nil || evidence.EnvironmentBlocker.Attempts != 1 {
		t.Fatalf("first failure did not record a candidate env blocker: %+v", evidence.EnvironmentBlocker)
	}
	evidence.ObserveOutcome(second)
	if blocker := evidence.EnvironmentBlocker; blocker == nil || blocker.Attempts != EnvironmentBlockerAttempts {
		t.Fatalf("repeated failure did not advance env blocker: %+v", evidence.EnvironmentBlocker)
	}

	execution := ExecutionFromEvidence(evidence)
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if suff.State != Blocked || suff.Stage != StageBlocked || suff.Kind != BlockEnvironmentBlocker {
		t.Fatalf("sufficiency = %s/%s/%s, want BLOCKED/blocked/environment_blocker: %+v",
			suff.State, suff.Stage, suff.Kind, suff)
	}
	if len(suff.Missing) == 0 || suff.Missing[0] != "verification" {
		t.Fatalf("missing = %v, want verification", suff.Missing)
	}
	combined := strings.Join(suff.Reasons, " ") + " " + strings.Join(suff.Next, " ")
	for _, want := range []string{missing, "pre-existing", "cargo check", "restore"} {
		if !strings.Contains(combined, want) {
			t.Fatalf("environment blocker guidance missing %q: %s", want, combined)
		}
	}
	if suff.Conclusion == nil || suff.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion = %+v, want verification_not_established", suff.Conclusion)
	}
	if !strings.Contains(suff.Conclusion.Summary, missing) || !strings.Contains(suff.Conclusion.Summary, "environment blocker") {
		t.Fatalf("conclusion summary = %q, want missing path and blocker label", suff.Conclusion.Summary)
	}
}

// A missing path the current change itself touched is not a pre-existing
// out-of-scope environment blocker.
func TestInScopeMissingPathDoesNotBecomeEnvironmentBlocker(t *testing.T) {
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(readOverviewOutcome())
	const missing = "crates/gry-core/assets/nomic/code_tokens.txt"
	evidence.ObserveOutcome(metadataStagedOutcome(missing))
	evidence.ObserveOutcome(failedEnvironmentCheck("check-1", missing))
	evidence.ObserveOutcome(failedEnvironmentCheck("check-2", missing))
	if evidence.EnvironmentBlocker != nil {
		t.Fatalf("in-scope missing path was treated as environment blocker: %+v", evidence.EnvironmentBlocker)
	}
}

// rustc include_str!/include_bytes! failures name crate-source-relative
// missing assets. Normalizing them keeps the repeated out-of-scope failure
// attributable to the environment rather than to the metadata-only change.
func TestRustIncludeMissingAssetsNormalizeAndTripEnvironmentBlocker(t *testing.T) {
	const rustOutput = "error: couldn't read `crates/gry-core/src/../assets/nomic/code_tokens.txt`: No such file or directory (os error 2)\n" +
		"  --> crates/gry-core/src/nomic.rs:20:27\n" +
		"   |\n" +
		"20 | const TOKENS_TEXT: &str = include_str!(\"../assets/nomic/code_tokens.txt\");\n\n" +
		"error: couldn't read `crates/gry-core/src/../assets/nomic/code_vectors.bin.xz`: No such file or directory (os error 2)\n" +
		"  --> crates/gry-core/src/nomic.rs:21:26\n" +
		"   |\n" +
		"21 | const VECTOR_XZ: &[u8] = include_bytes!(\"../assets/nomic/code_vectors.bin.xz\");\n\n" +
		"error: could not compile `gry-core` (lib) due to 2 previous errors"
	want := []string{
		"crates/gry-core/assets/nomic/code_tokens.txt",
		"crates/gry-core/assets/nomic/code_vectors.bin.xz",
	}
	got := missingPathsFromFailureText(rustOutput)
	sort.Strings(want)
	if !equalStrings(got, want) {
		t.Fatalf("missing paths = %v, want %v", got, want)
	}
	if !failureSolelyMissingPaths(rustOutput) {
		t.Fatal("rust include-only output was not classified as a missing-path environment blocker")
	}
	if failureSolelyMissingPaths(rustOutput + "\nerror[E0308]: mismatched types") {
		t.Fatal("a compile error beside a missing asset was suppressed as a sole environment blocker")
	}

	relative := "error: couldn't read `../assets/nomic/code_tokens.txt`: No such file or directory (os error 2)\n" +
		"  --> crates/gry-core/src/nomic.rs:20:27"
	if got := missingPathsFromFailureText(relative); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("relative include path = %v, want %s", got, want[0])
	}

	evidence := NewEvidenceState()
	evidence.ObserveOutcome(readOverviewOutcome())
	evidence.ObserveOutcome(metadataStagedOutcome("Cargo.toml", "Cargo.lock", "CHANGELOG.md"))
	evidence.ObserveOutcome(failedRustCheckOutcome("check-1", rustOutput))
	if evidence.EnvironmentBlocker == nil || evidence.EnvironmentBlocker.Attempts != 1 {
		t.Fatalf("first rust failure did not record candidate blocker: %+v", evidence.EnvironmentBlocker)
	}
	evidence.ObserveOutcome(failedRustCheckOutcome("check-2", rustOutput))
	if blocker := evidence.EnvironmentBlocker; blocker == nil || blocker.Attempts != EnvironmentBlockerAttempts {
		t.Fatalf("repeated rust failure did not advance blocker: %+v", evidence.EnvironmentBlocker)
	}
}

func failedRustCheckOutcome(id, output string) agent.ToolOutcome {
	rendered := "checks: FAIL (1 checks · rust)\n- static cargo check: FAIL (exit 101)\n  output:\n  | " +
		strings.ReplaceAll(output, "\n", "\n  | ")
	return agent.ToolOutcome{
		CallID: id, ToolName: "check",
		Args: map[string]any{"mode": "run"},
		Result: agent.Result{
			Text: rendered,
			Details: map[string]any{
				"status": "FAIL", "mode": "run",
				"checks": []map[string]any{{
					"command": "cargo check", "status": "FAIL", "output": output,
				}},
			},
			IsError: true, Executes: true, Finished: true,
			FailureClass: agent.ToolFailureVerification,
		},
	}
}

// A verified metadata-only transaction whose cargo check fails solely on a
// pre-existing missing asset reports a clean BLOCKED_ENV outcome with the
// transaction commit/abort commands instead of an unresolved failed edit.
func TestMetadataOnlyTransactionWithPassedReleaseCheckEmitsBlockedEnvSummary(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective: "Update the Cargo version metadata.",
		Kind:      contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}, ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(readOverviewOutcome())
	evidence.ObserveOutcome(metadataStagedOutcome("Cargo.toml", "Cargo.lock", "CHANGELOG.md"))
	evidence.ObserveOutcome(taskSpecificReleaseOutcome())
	const missing = "crates/gry-core/assets/nomic/code_tokens.txt"
	evidence.ObserveOutcome(failedRustCheckOutcome("check-1",
		"error: couldn't read `crates/gry-core/src/../assets/nomic/code_tokens.txt`: No such file or directory (os error 2)\n"+
			"  --> crates/gry-core/src/nomic.rs:20:27\n"+
			"error: could not compile `gry-core` (lib) due to 1 previous error"))

	execution := ExecutionFromEvidence(evidence)
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if suff.State != Blocked || suff.Stage != StageBlocked || suff.Kind != BlockEnvironmentBlocker {
		t.Fatalf("sufficiency = %s/%s/%s, want BLOCKED_ENV/blocked: %+v",
			suff.State, suff.Stage, suff.Kind, suff)
	}
	if suff.Conclusion == nil {
		t.Fatal("BLOCKED_ENV sufficiency produced no conclusion")
	}
	if suff.Conclusion.Status != agent.ConclusionBlockedEnvironment ||
		suff.Conclusion.Reason != agent.ConclusionEnvironmentBlocked {
		t.Fatalf("conclusion = %s/%s, want BLOCKED_ENV/environment_blocked",
			suff.Conclusion.Status, suff.Conclusion.Reason)
	}
	for _, want := range []string{
		"BLOCKED_ENV",
		"staged in tx, ready for commit pending env fix",
		"tx-release",
		"Cargo.toml",
		"Cargo.lock",
		"CHANGELOG.md",
		"scripts/release.sh check v1.0.8",
		missing,
		"tx commit tx-release",
		"tx abort tx-release",
	} {
		if !strings.Contains(suff.Conclusion.Summary, want) {
			t.Fatalf("BLOCKED_ENV summary missing %q:\n%s", want, suff.Conclusion.Summary)
		}
	}
	if strings.Contains(suff.Conclusion.Summary, "verification_not_established") ||
		strings.Contains(suff.Conclusion.Summary, "UNRESOLVED") {
		t.Fatalf("BLOCKED_ENV summary still carries unresolved review boilerplate:\n%s", suff.Conclusion.Summary)
	}
}

func taskSpecificReleaseOutcome() agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: "release-check", ToolName: "bash",
		Args: map[string]any{"command": "scripts/release.sh check v1.0.8"},
		Result: agent.Result{
			Text:     "release: ok: tag v1.0.8 == Cargo workspace version == Cargo.lock == CHANGELOG",
			Executes: true, Finished: true, Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command:      "scripts/release.sh check v1.0.8",
				Check:        contract.CheckAny,
				Class:        agent.VerificationStatic,
				TaskSpecific: true, TransactionID: "tx-release",
			},
			TransactionID: "tx-release", TransactionOutcome: agent.TransactionActive,
		},
	}
}

// A task-specific release check receipt satisfies verification for a
// metadata-only staged bump, while the same receipt cannot cover a code edit.
func TestTaskSpecificVerificationReceiptIsScopeAware(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective: "Update the Cargo version metadata.",
		Kind:      contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}, ShapeParams{Authority: "build"})

	t.Run("metadata-only", func(t *testing.T) {
		evidence := NewEvidenceState()
		evidence.ObserveOutcome(readOverviewOutcome())
		evidence.ObserveOutcome(metadataStagedOutcome("Cargo.toml", "Cargo.lock", "CHANGELOG.md"))
		evidence.ObserveOutcome(taskSpecificReleaseOutcome())

		execution := ExecutionFromEvidence(evidence)
		if !execution.VerifiedAfterMutation {
			t.Fatalf("metadata-only release receipt did not verify the staged bump: %+v", execution)
		}
		suff := EvaluateSufficiency(shape, evidence, execution, false)
		if suff.State != Sufficient || suff.Stage != StageComplete {
			t.Fatalf("sufficiency = %s/%s, want SUFFICIENT/complete: %+v", suff.State, suff.Stage, suff)
		}
	})

	t.Run("code-edit", func(t *testing.T) {
		evidence := NewEvidenceState()
		evidence.ObserveOutcome(readOverviewOutcome())
		evidence.ObserveOutcome(metadataStagedOutcome("Cargo.toml", "src/lib.rs"))
		evidence.ObserveOutcome(taskSpecificReleaseOutcome())

		execution := ExecutionFromEvidence(evidence)
		if execution.VerifiedAfterMutation {
			t.Fatalf("task-specific release receipt covered a code edit: %+v", execution.Verifications)
		}
		suff := EvaluateSufficiency(shape, evidence, execution, false)
		if suff.Stage != StageVerify {
			t.Fatalf("sufficiency = %s/%s, want verification still required for code edit: %+v",
				suff.State, suff.Stage, suff)
		}
	})
}

func combinedReleaseBumpOutcome(paths ...string) agent.ToolOutcome {
	outcome := taskSpecificReleaseOutcome()
	outcome.Args = map[string]any{
		"command": "make bump-version V=1.0.8 && bash scripts/release.sh check 1.0.8",
	}
	outcome.Result.StagedChanges = metadataStagedOutcome(paths...).Result.StagedChanges
	return outcome
}

// A real `tx exec` receipt reports the cumulative staged metadata and the
// task-specific release check in one outcome with the same sequence. That
// outcome must satisfy metadata-only verification; a later full check failing
// only on a pre-existing missing asset closes BLOCKED_ENV with commit/abort
// guidance instead of collapsing to UNRESOLVED review.
func TestSameOutcomeStagedMetadataAndTaskCheckBlocksEnv(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective: "Update the Cargo version metadata.",
		Kind:      contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}, ShapeParams{Authority: "build"})
	const missing = "crates/gry-core/assets/nomic/code_tokens.txt"
	rustFailure := "error: couldn't read `crates/gry-core/src/../assets/nomic/code_tokens.txt`: No such file or directory (os error 2)\n" +
		"  --> crates/gry-core/src/nomic.rs:20:27\n" +
		"error: could not compile `gry-core` (lib) due to 1 previous error"

	t.Run("metadata-only receipt", func(t *testing.T) {
		evidence := NewEvidenceState()
		evidence.ObserveOutcome(readOverviewOutcome())
		evidence.ObserveOutcome(combinedReleaseBumpOutcome("Cargo.toml", "Cargo.lock", "CHANGELOG.md"))
		evidence.ObserveOutcome(failedRustCheckOutcome("check-1", rustFailure))

		for pass := 0; pass < 2; pass++ {
			execution := ExecutionFromEvidence(evidence)
			suff := EvaluateSufficiency(shape, evidence, execution, false)
			if suff.State != Blocked || suff.Stage != StageBlocked || suff.Kind != BlockEnvironmentBlocker {
				t.Fatalf("pass %d: sufficiency = %s/%s/%s, want BLOCKED_ENV/blocked: %+v",
					pass, suff.State, suff.Stage, suff.Kind, suff)
			}
			if suff.Conclusion == nil || suff.Conclusion.Status != agent.ConclusionBlockedEnvironment {
				t.Fatalf("pass %d: conclusion = %+v, want BLOCKED_ENV", pass, suff.Conclusion)
			}
			for _, want := range []string{
				"BLOCKED_ENV", "tx commit tx-release", "tx abort tx-release", missing,
				"scripts/release.sh check v1.0.8",
			} {
				if !strings.Contains(suff.Conclusion.Summary, want) {
					t.Fatalf("pass %d: BLOCKED_ENV summary missing %q:\n%s",
						pass, want, suff.Conclusion.Summary)
				}
			}
			if strings.Contains(suff.Conclusion.Summary, "UNRESOLVED") {
				t.Fatalf("pass %d: BLOCKED_ENV summary carries unresolved boilerplate:\n%s",
					pass, suff.Conclusion.Summary)
			}
		}
	})

	t.Run("code edit in same receipt", func(t *testing.T) {
		evidence := NewEvidenceState()
		evidence.ObserveOutcome(readOverviewOutcome())
		evidence.ObserveOutcome(combinedReleaseBumpOutcome("Cargo.toml", "src/lib.rs"))
		evidence.ObserveOutcome(failedRustCheckOutcome("check-1", rustFailure))

		execution := ExecutionFromEvidence(evidence)
		suff := EvaluateSufficiency(shape, evidence, execution, false)
		if suff.Kind == BlockEnvironmentBlocker || (suff.Conclusion != nil && suff.Conclusion.Status == agent.ConclusionBlockedEnvironment) {
			t.Fatalf("code edit beside missing asset collapsed to BLOCKED_ENV: %+v / %+v", suff, suff.Conclusion)
		}
	})
}
