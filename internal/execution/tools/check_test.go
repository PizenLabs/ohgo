package tools

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func checkDetails(t *testing.T, result agent.Result) map[string]any {
	t.Helper()
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("Details = %T, want map[string]any", result.Details)
	}
	return details
}

func TestCheckToolDiscoversGoChecksWithoutExecuting(t *testing.T) {
	// Discovery must be read-only: no runner call, exact commands, and the
	// limits that follow from one module.
	root := structureFixture(t, map[string]string{
		"pkg/a.go":      "package pkg\n\nfunc A() {}\n",
		"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { A() }\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	called := false
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		called = true
		return checkExecution{}
	}
	result := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	if called {
		t.Fatal("discover executed a command")
	}
	for _, want := range []string{"go test ./...", "go vet ./...", "go build ./..."} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("plan = %s\nmissing %q", result.Text, want)
		}
	}
	if result.Verifies {
		t.Fatal("discovery claimed verification evidence")
	}
	details := checkDetails(t, result)
	if details["status"] != "DISCOVERED" {
		t.Fatalf("status = %v, want DISCOVERED", details["status"])
	}
	if tool.Capability(map[string]any{"mode": "discover"}) != agent.TierRead {
		t.Fatal("discovery capability is not read-only")
	}
	if tool.Capability(map[string]any{"mode": "run"}) != agent.TierExec {
		t.Fatal("run capability is not execution")
	}
}

func TestCheckToolRunsScopedGoTestWithVerificationEvidence(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go":      "package pkg\n\nfunc A() {}\n",
		"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { A() }\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var ran checkCommand
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		ran = command
		return checkExecution{exitCode: 0, output: "=== RUN   TestA\n--- PASS: TestA (0.00s)\nPASS\nok  \texample.com/app/pkg\t0.01s\n"}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test"}, "path": "pkg",
	})
	if result.IsError {
		t.Fatalf("run: %s", result.Text)
	}
	if got := strings.Join(ran.argv, " "); got != "go test ./pkg/..." {
		t.Fatalf("command = %q, want scoped go test", got)
	}
	if !result.Verifies || result.Verification == nil {
		t.Fatal("passing scoped test did not produce verification evidence")
	}
	if result.Verification.EffectiveCheck() != contract.CheckTest {
		t.Fatalf("check = %s, want test", result.Verification.EffectiveCheck())
	}
	if result.Verification.EffectiveClass() != agent.VerificationTest {
		t.Fatalf("class = %s, want TEST", result.Verification.EffectiveClass())
	}
	if len(result.Verification.Scopes) != 1 || result.Verification.Scopes[0].Path != "pkg" ||
		!result.Verification.Scopes[0].Recursive {
		t.Fatalf("scopes = %+v, want recursive pkg", result.Verification.Scopes)
	}
	details := checkDetails(t, result)
	checks, ok := details["checks"].([]map[string]any)
	if !ok || len(checks) != 1 {
		t.Fatalf("checks = %+v, want one result", details["checks"])
	}
	counts, ok := checks[0]["test_counts"].(map[string]any)
	if !ok || counts["passed"] != 1 || counts["failed"] != 0 {
		t.Fatalf("counts = %+v, want one passing test", checks[0]["test_counts"])
	}
}

func TestCheckToolFailingTestIsAnObservedFailure(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go": "package pkg\n\nfunc A() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		return checkExecution{
			exitCode: 1,
			output:   "--- FAIL: TestA (0.00s)\n    a_test.go:9: got 1, want 2\nFAIL\nexit status 1\n",
		}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test"},
	})
	if !result.IsError {
		t.Fatal("failing test was not an error result")
	}
	if result.FailureClass != agent.ToolFailureVerification {
		t.Fatalf("failure class = %q, want verification_failed", result.FailureClass)
	}
	if result.Verifies || result.Verification != nil {
		t.Fatal("failing test produced verification evidence")
	}
	if !strings.Contains(result.Text, "got 1, want 2") {
		t.Fatalf("failure output was dropped:\n%s", result.Text)
	}
	details := checkDetails(t, result)
	checks := details["checks"].([]map[string]any)
	counts := checks[0]["test_counts"].(map[string]any)
	if counts["failed"] != 1 || checks[0]["exit_code"] != 1 {
		t.Fatalf("result = %+v, want one failed test and exit 1", checks[0])
	}
}

// A check whose runner binary is absent cannot verify the repository. It must
// stay a distinct UNAVAILABLE state: not PASS, not a failing project check,
// and not a source diagnosis.
func TestCheckToolUnavailableRunnerIsNotAFailure(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go": "package pkg\n\nfunc A() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		return checkExecution{exitCode: -1, err: &exec.Error{Name: "go", Err: exec.ErrNotFound}}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test"},
	})
	if result.IsError {
		t.Fatalf("missing runner was reported as a check failure: %s", result.Text)
	}
	if result.Verifies || result.Verification != nil {
		t.Fatal("an unavailable runner produced verification evidence")
	}
	if result.FailureClass != agent.ToolFailureStart {
		t.Fatalf("failure class = %q, want %q", result.FailureClass, agent.ToolFailureStart)
	}
	if !strings.Contains(result.Text, "checks: UNAVAILABLE") ||
		!strings.Contains(result.Text, "unavailable:") {
		t.Fatalf("result did not surface the unavailable runner:\n%s", result.Text)
	}
	details := checkDetails(t, result)
	if details["status"] != "UNAVAILABLE" || details["unavailable"] != 1 || details["executed"] != false {
		t.Fatalf("details = %+v, want UNAVAILABLE with one unexecuted command", details)
	}
	checks := details["checks"].([]map[string]any)
	if checks[0]["status"] != "UNAVAILABLE" || checks[0]["executed"] != false {
		t.Fatalf("per-command result = %+v, want UNAVAILABLE not executed", checks[0])
	}
}

// A command that started and returned non-zero is a failing check with its
// real status, not a start failure. The exit code and precondition/diagnosis
// classification must survive.
func TestCheckToolPreservesNonZeroExitCode(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go": "package pkg\n\nfunc A() {}\n",
	})
	exitErr, ok := exec.Command("sh", "-c", "exit 7").Run().(*exec.ExitError)
	if !ok {
		t.Fatal("fixture did not produce an exit error")
	}
	tool := NewCheckTool(NewStructuralSource(root))
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		return checkExecution{
			exitCode: 7,
			output:   "--- FAIL: TestA (0.00s)\n    a_test.go:9: got 1, want 2\nFAIL\n",
			err:      exitErr,
		}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test"},
	})
	if !result.IsError || result.FailureClass != agent.ToolFailureVerification {
		t.Fatalf("result = %+v, want a verification failure", result)
	}
	if !strings.Contains(result.Text, "(exit 7)") {
		t.Fatalf("result lost the real exit code:\n%s", result.Text)
	}
	details := checkDetails(t, result)
	checks := details["checks"].([]map[string]any)
	if checks[0]["exit_code"] != 7 || checks[0]["status"] != "FAIL" {
		t.Fatalf("per-command result = %+v, want FAIL exit 7", checks[0])
	}
}

func TestCheckToolExecutesOnlyRequestedKinds(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go": "package pkg\n\nfunc A() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var ran []checkKind
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		ran = append(ran, command.kind)
		return checkExecution{exitCode: 0}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"build"},
	})
	if result.IsError {
		t.Fatalf("run: %s", result.Text)
	}
	if len(ran) != 1 || ran[0] != checkBuild {
		t.Fatalf("ran = %v, want only build", ran)
	}
}

func TestCheckToolZeroTestsIsNotRunNotPass(t *testing.T) {
	// A scheduled check that executed but reported no test is not evidence
	// that the repository passes anything. It must stay NOT_RUN.
	root := structureFixture(t, map[string]string{
		"pkg/a.go": "package pkg\n\nfunc A() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		return checkExecution{exitCode: 0, output: "?   \texample.com/app/pkg\t[no test files]\n"}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test"},
	})
	if result.IsError {
		t.Fatalf("run: %s", result.Text)
	}
	if result.Verifies || result.Verification != nil {
		t.Fatalf("verifies=%v verification=%+v text=%s details=%+v", result.Verifies, result.Verification, result.Text, result.Details)
	}
	if !strings.Contains(result.Text, "checks: NOT_RUN") {
		t.Fatalf("result = %s, want NOT_RUN", result.Text)
	}
}

// Cargo prints one "test result:" line per test binary, including empty
// targets. Parsing only the first line reported 0 tests and NOT_RUN for a
// workspace whose later targets executed the real suite.
func TestCheckToolSumsEveryCargoTestTarget(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"Cargo.toml":                "[workspace]\nmembers = [\"crates/app\"]\n",
		"crates/app/src/lib.rs":     "pub fn a() {}\n",
		"crates/app/tests/smoke.rs": "#[test]\nfn smoke() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		return checkExecution{exitCode: 0, output: strings.Join([]string{
			"     Running unittests src/lib.rs",
			"test result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s",
			"     Running tests/smoke.rs",
			"test result: ok. 2 passed; 0 failed; 1 ignored; 0 measured; 0 filtered out; finished in 0.10s",
			"   Doc-tests app",
			"test result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s",
		}, "\n") + "\n"}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test"},
	})
	if result.IsError || !result.Verifies {
		t.Fatalf("cargo test did not verify: error=%v verifies=%v\n%s", result.IsError, result.Verifies, result.Text)
	}
	if !strings.Contains(result.Text, "test cargo test: PASS (2 passed, 0 failed, 1 skipped, 0 not run)") {
		t.Fatalf("cargo counts were not summed across targets:\n%s", result.Text)
	}
}

// A default check run on a Rust repository keeps the test tier: Rust tests can
// live inline in ordinary source files, so a filename inventory must not skip
// cargo test in favor of the static+build fallback.
func TestCheckToolDefaultRunRunsCargoTestsForRustSources(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"Cargo.toml":            "[workspace]\nmembers = [\"crates/app\"]\n",
		"crates/app/src/lib.rs": "pub fn a() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var ran []checkKind
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		ran = append(ran, command.kind)
		return checkExecution{exitCode: 0, output: "test result: ok. 3 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.01s\n"}
	}
	result := tool.Execute(testContext(), map[string]any{"mode": "run"})
	if result.IsError || !result.Verifies {
		t.Fatalf("default Rust check did not verify: error=%v verifies=%v\n%s", result.IsError, result.Verifies, result.Text)
	}
	if len(ran) != 1 || ran[0] != checkTest {
		t.Fatalf("ran = %v, want only the test tier", ran)
	}
}

// When cargo test executes no tests, the default run falls back to the
// static+build tier instead of ending at NOT_RUN while supported checks exist.
func TestCheckToolDefaultRunFallsBackWhenCargoTestsExecuteNone(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"Cargo.toml":            "[workspace]\nmembers = [\"crates/app\"]\n",
		"crates/app/src/lib.rs": "pub fn a() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var ran []checkKind
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		ran = append(ran, command.kind)
		if command.kind == checkTest {
			return checkExecution{exitCode: 0, output: "test result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s\n"}
		}
		return checkExecution{exitCode: 0}
	}
	result := tool.Execute(testContext(), map[string]any{"mode": "run"})
	if result.IsError || !result.Verifies {
		t.Fatalf("fallback check did not verify: error=%v verifies=%v\n%s", result.IsError, result.Verifies, result.Text)
	}
	var sawTest, sawStatic, sawBuild bool
	for _, kind := range ran {
		switch kind {
		case checkTest:
			sawTest = true
		case checkStatic:
			sawStatic = true
		case checkBuild:
			sawBuild = true
		}
	}
	if !sawTest || !sawStatic || !sawBuild {
		t.Fatalf("ran = %v, want test then static+build fallback", ran)
	}
	if !strings.Contains(result.Text, "test tier executed no tests; static and build checks selected") {
		t.Fatalf("fallback was not disclosed:\n%s", result.Text)
	}
}

// A suite with one passing check and one NOT_RUN check is incomplete, not
// PASS: the test tier that executed no tests must not read as "checks clean".
func TestCheckToolMixedSuiteIsIncompleteWhenTestDidNotRun(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"main.go": "package main\n\nfunc main() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		if command.kind == checkTest {
			return checkExecution{exitCode: 0, output: "?   \texample.com/app\t[no test files]\n"}
		}
		return checkExecution{exitCode: 0}
	}
	result := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test", "build"},
	})
	if result.IsError {
		t.Fatalf("incomplete suite was reported as an error: %s", result.Text)
	}
	if result.Verifies {
		t.Fatalf("incomplete suite produced verification evidence:\n%s", result.Text)
	}
	if !strings.Contains(result.Text, "checks: INCOMPLETE") ||
		!strings.Contains(result.Text, "suite incomplete") {
		t.Fatalf("incomplete suite was not named:\n%s", result.Text)
	}
	details := checkDetails(t, result)
	if details["status"] != "INCOMPLETE" {
		t.Fatalf("status = %v, want INCOMPLETE", details["status"])
	}
}

// Without explicit kinds, a Go module with no test files falls back to the
// build/static tier instead of returning NOT_RUN while a build check exists.
func TestCheckToolDefaultRunFallsBackWhenNoTestFilesExist(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.22\n",
		"main.go": "package main\n\nfunc main() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var ran []checkKind
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		ran = append(ran, command.kind)
		return checkExecution{exitCode: 0}
	}
	result := tool.Execute(testContext(), map[string]any{"mode": "run"})
	if result.IsError {
		t.Fatalf("run: %s", result.Text)
	}
	if !result.Verifies {
		t.Fatalf("fallback check produced no verification evidence:\n%s", result.Text)
	}
	var sawBuild bool
	for _, kind := range ran {
		if kind == checkTest {
			t.Fatalf("test tier ran despite no test files: %v", ran)
		}
		if kind == checkBuild {
			sawBuild = true
		}
	}
	if !sawBuild {
		t.Fatalf("ran = %v, want build fallback", ran)
	}
	if !strings.Contains(result.Text, "no test files discovered") {
		t.Fatalf("result did not disclose fallback:\n%s", result.Text)
	}
}

// A runner discovered from dependencies must be planned in its non-watch
// form; a bare vitest would start a watcher that never exits.
func TestCheckToolPlansNonWatchRunnerFallback(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json": `{"devDependencies": {"vitest": "^1.0.0"}}`,
		"src/app.ts":   "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover", "checks": []any{"test"}})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	if !strings.Contains(result.Text, "npm exec -- vitest run") {
		t.Fatalf("plan = %s\nwant the non-watch vitest command", result.Text)
	}
}

func TestCheckToolRefusesUnsafePackageScript(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json": `{"scripts": {"test": "rm -rf / && vitest run"}}`,
		"src/app.ts":   "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover", "checks": []any{"test"}})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	if strings.Contains(result.Text, "npm run test") {
		t.Fatalf("unsafe test script was planned:\n%s", result.Text)
	}
	if !strings.Contains(result.Text, "not planned") || !strings.Contains(result.Text, "recursive delete") {
		t.Fatalf("refusal reason missing:\n%s", result.Text)
	}
}

func TestCheckToolDisclosesSafePackageScript(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json": `{"scripts": {"test": "vitest run"}}`,
		"src/app.ts":   "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover", "checks": []any{"test"}})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	if !strings.Contains(result.Text, "script: vitest run") {
		t.Fatalf("script body was not disclosed:\n%s", result.Text)
	}
	if !strings.Contains(result.Text, "lifecycle scripts") {
		t.Fatalf("lifecycle boundary was not disclosed:\n%s", result.Text)
	}
}

func TestCheckEnvironmentRedactsCredentialVariables(t *testing.T) {
	env := checkEnvironment([]string{
		"PATH=/usr/bin",
		"HOME=/home/user",
		"OPENAI_API_KEY=secret",
		"AWS_SECRET_ACCESS_KEY=secret",
		"AWS_REGION=us-east-1",
		"NPM_CONFIG_//registry:_authToken=secret",
		"SSH_AUTH_SOCK=/tmp/socket",
	})
	joined := strings.Join(env, "\n")
	for _, keep := range []string{"PATH=/usr/bin", "HOME=/home/user", "AWS_REGION=us-east-1"} {
		if !strings.Contains(joined, keep) {
			t.Fatalf("env lost non-secret %q: %v", keep, env)
		}
	}
	for _, secret := range []string{"OPENAI_API_KEY", "AWS_SECRET_ACCESS_KEY", "NPM_CONFIG", "SSH_AUTH_SOCK"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("env kept credential %q: %v", secret, env)
		}
	}
}

func TestCheckRunRefusesDirectoryOutsideWorkspace(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	tool := NewCheckTool(NewStructuralSource(root))
	called := false
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		called = true
		return checkExecution{}
	}
	result := tool.runPlan(testContext(), checkPlan{
		scopeRoot: root,
		Commands: []checkCommand{{
			kind: checkTest, name: "outside", argv: []string{"true"}, dir: outside,
		}},
	}, time.Second)
	if !result.IsError || !strings.Contains(result.Text, "outside the workspace") {
		t.Fatalf("result = %s (error=%v), want a refusal", result.Text, result.IsError)
	}
	if called {
		t.Fatal("a command outside the workspace was executed")
	}
	if result.Executes || result.Finished {
		t.Fatalf("refused run claimed execution evidence: %+v", result)
	}
}

func TestCheckToolDiscoversNodeScripts(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json": `{
			"scripts": {"test": "vitest run", "build": "vite build", "lint": "eslint ."},
			"devDependencies": {"vitest": "^1.0.0", "typescript": "^5.0.0"}
		}`,
		"tsconfig.json": `{"compilerOptions": {}}`,
		"src/app.ts":    "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	for _, want := range []string{"npm run test", "npm run build", "npm run lint"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("plan = %s\nmissing %q", result.Text, want)
		}
	}
	if !strings.Contains(result.Text, "ecosystems: node") {
		t.Fatalf("plan did not name the Node ecosystem:\n%s", result.Text)
	}
}

// A frontend root manifest must not hide the service that owns the change.
// The nested module is intentionally ignored so the structural inventory
// cannot see it; discovery has to cover it from the filesystem.
func TestCheckToolDiscoversIgnoredNestedGoModule(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		".gitignore":      "backend/\nnode_modules/\n",
		"package.json":    `{"scripts": {"test": "vitest run"}}`,
		"src/app.ts":      "export const app = 1;\n",
		"backend/go.mod":  "module example.com/service\n\ngo 1.27\n",
		"backend/main.go": "package main\n\nfunc main() {}\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	for _, want := range []string{"ecosystems: go, node", "go test ./..."} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("plan = %s\nmissing %q", result.Text, want)
		}
	}
	if !strings.Contains(result.Text, "in backend") {
		t.Fatalf("nested module command did not run in backend:\n%s", result.Text)
	}
}

// A cancelled check is an aborted run, not a failing check. Reporting FAIL
// would let an interrupted command become a pre-change diagnosis of the
// project, which is the opposite of what cancellation means.
func TestCheckToolCancellationIsNotAFailedCheck(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go":      "package pkg\n\nfunc A() {}\n",
		"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { A() }\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	tool.run = func(runCtx context.Context, _ checkCommand, _ time.Duration) checkExecution {
		close(started)
		<-runCtx.Done()
		return checkExecution{exitCode: -1, err: runCtx.Err()}
	}
	done := make(chan agent.Result, 1)
	go func() {
		done <- tool.Execute(agent.Context{Ctx: ctx}, map[string]any{
			"mode": "run", "checks": []any{"test"},
		})
	}()
	<-started
	cancel()
	result := <-done
	if result.FailureClass != agent.ToolFailureCancelled {
		t.Fatalf("failure class = %q, want %q; text: %s", result.FailureClass, agent.ToolFailureCancelled, result.Text)
	}
	if result.Verification != nil || result.Diagnosis != nil {
		t.Fatalf("a cancelled check produced evidence: verification=%+v diagnosis=%+v", result.Verification, result.Diagnosis)
	}
	if !strings.Contains(strings.ToLower(result.Text), "cancel") {
		t.Fatalf("cancellation was not reported: %s", result.Text)
	}
}

// A Node suite commonly lives in test/ or tests/. That directory name is not
// a Python signal: planning pytest there turns a missing Python runner into a
// failing check for a project whose own suite passes, and the failure becomes
// a pending evidence veto.
func TestCheckToolDoesNotTreatNodeTestDirectoryAsPython(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json":     `{"scripts": {"test": "vitest run"}}`,
		"test/app.test.ts": "export const value = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	if strings.Contains(strings.ToLower(result.Text), "pytest") ||
		strings.Contains(result.Text, "ecosystems: python") {
		t.Fatalf("a Node test directory was planned as Python:\n%s", result.Text)
	}
	for _, want := range []string{"npm run test", "ecosystems: node"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("plan = %s\nmissing %q", result.Text, want)
		}
	}
}

// A real Python suite still gets its runner. The fix must narrow the ecosystem
// signal, not disable Python checks.
func TestCheckToolPlansPytestForPythonTestDirectory(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"tests/test_app.py": "def test_ok():\n    assert True\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	for _, want := range []string{"python3 -m pytest", "ecosystems: python"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("plan = %s\nmissing %q", result.Text, want)
		}
	}
}

// A package script the installed tool rejects as a broken command is
// remembered at the workspace level: the first run executes and reports the
// failure, later plans skip it instead of re-running a futile command on every
// check.
func TestCheckToolSkipsBrokenScriptAfterFirstFailure(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json": `{"scripts": {"lint": "next lint", "build": "next build"}}`,
		"src/app.ts":   "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var ran []string
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		ran = append(ran, command.name)
		if command.kind == checkStatic {
			return checkExecution{
				exitCode: 1,
				output:   "> ohgo-agent@1.0.0 lint\n> next lint\n\nInvalid project directory provided, no such directory: /tmp/site/lint\n",
			}
		}
		return checkExecution{exitCode: 0}
	}
	args := map[string]any{"mode": "run", "checks": []any{"static", "build"}}
	first := tool.Execute(testContext(), args)
	if !first.IsError {
		t.Fatalf("first run = %s, want the observed broken-script failure", first.Text)
	}
	if len(ran) != 2 {
		t.Fatalf("first run executed %v, want both the lint script and the build", ran)
	}

	ran = ran[:0]
	second := tool.Execute(testContext(), args)
	if second.IsError {
		t.Fatalf("second run = %s, want PASS after skipping the broken lint script", second.Text)
	}
	if len(ran) != 1 || ran[0] != "node build" {
		t.Fatalf("second run executed %v, want only node build", ran)
	}
	if !strings.Contains(second.Text, "was skipped") || !strings.Contains(second.Text, "broken invocation") {
		t.Fatalf("second run did not disclose the skipped broken script:\n%s", second.Text)
	}
}

// A failed test suite that merely prints "unknown command" is a project
// failure, not a broken package script; the test kind must never be cached as
// broken.
func TestCheckToolDoesNotCacheFailingTestScriptAsBroken(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json": `{"scripts": {"test": "vitest run"}}`,
		"src/app.ts":   "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	calls := 0
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		calls++
		return checkExecution{exitCode: 1, output: "FAIL src/cli.test.ts\nunknown command: frobnicate\n"}
	}
	args := map[string]any{"mode": "run", "checks": []any{"test"}}
	tool.Execute(testContext(), args)
	tool.Execute(testContext(), args)
	if calls != 2 {
		t.Fatalf("test script ran %d times, want 2: a failing suite is not a broken script", calls)
	}
}

// A TypeScript project plans the compiler's own check alongside a lint script.
// Lint and typecheck observe different failures, and a broken lint script must
// not leave the change with no static check.
func TestCheckToolPlansTypecheckBesideLintScript(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json":  `{"scripts": {"lint": "eslint ."}, "devDependencies": {"typescript": "^5.0.0"}}`,
		"tsconfig.json": `{"compilerOptions": {}}`,
		"src/app.ts":    "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	result := tool.Execute(testContext(), map[string]any{"mode": "discover"})
	if result.IsError {
		t.Fatalf("discover: %s", result.Text)
	}
	for _, want := range []string{"npm run lint", "npm exec -- tsc --noEmit"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("plan = %s\nmissing %q", result.Text, want)
		}
	}
}

// Without explicit checks, run mode defaults to the test tier. A repository
// without a usable test command falls back to the static-plus-build tier
// instead of reporting NOT_RUN while supported checks exist.
func TestCheckToolDefaultRunFallsBackToStaticAndBuildTier(t *testing.T) {
	root := symbolsFixture(t, map[string]string{
		"package.json":  `{"scripts": {"lint": "eslint .", "build": "vite build"}, "devDependencies": {"typescript": "^5.0.0"}}`,
		"tsconfig.json": `{"compilerOptions": {}}`,
		"src/app.ts":    "export const app = 1;\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var ran []checkKind
	tool.run = func(_ context.Context, command checkCommand, _ time.Duration) checkExecution {
		ran = append(ran, command.kind)
		return checkExecution{exitCode: 0}
	}
	result := tool.Execute(testContext(), map[string]any{"mode": "run"})
	if result.IsError {
		t.Fatalf("run: %s", result.Text)
	}
	if !result.Verifies {
		t.Fatalf("a passing tiered check produced no verification evidence:\n%s", result.Text)
	}
	var sawStatic, sawBuild, sawTest bool
	for _, kind := range ran {
		switch kind {
		case checkStatic:
			sawStatic = true
		case checkBuild:
			sawBuild = true
		case checkTest:
			sawTest = true
		}
	}
	if !sawStatic || !sawBuild || sawTest {
		t.Fatalf("default run executed kinds %v, want the static+build fallback tier", ran)
	}
	if !strings.Contains(result.Text, "test tier unavailable") {
		t.Fatalf("tier fallback was not disclosed:\n%s", result.Text)
	}
}

// A cold full-suite go test ./... run must not inherit the old two-minute
// cliff. The default call uses the raised budget; a timed-out call stays
// recoverable, and an explicit retry timeout is honored.
func TestCheckDefaultTimeoutAndExplicitRetry(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go":      "package pkg\n\nfunc A() {}\n",
		"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { A() }\n",
	})
	if CheckDefaultTimeout != 3*time.Minute {
		t.Fatalf("CheckDefaultTimeout = %s, want 3m above the old two-minute cliff and below a 5m hang window", CheckDefaultTimeout)
	}
	tool := NewCheckTool(NewStructuralSource(root))
	var timeouts []time.Duration
	calls := 0
	tool.run = func(_ context.Context, _ checkCommand, timeout time.Duration) checkExecution {
		calls++
		timeouts = append(timeouts, timeout)
		if calls == 1 {
			return checkExecution{exitCode: -1, err: context.DeadlineExceeded}
		}
		return checkExecution{
			exitCode: 0,
			output:   "=== RUN   TestA\n--- PASS: TestA (0.00s)\nPASS\nok  \texample.com/app/pkg\t0.01s\n",
		}
	}
	first := tool.Execute(testContext(), map[string]any{"mode": "run", "checks": []any{"test"}})
	if !first.IsError || !strings.Contains(first.Text, "timed out") ||
		!strings.Contains(first.Text, "retry with timeout_ms up to 300000") {
		t.Fatalf("first run = error:%v text:%s, want a timeout with retry guidance", first.IsError, first.Text)
	}
	if len(timeouts) != 1 || timeouts[0] != CheckDefaultTimeout {
		t.Fatalf("default timeout = %v, want %s", timeouts, CheckDefaultTimeout)
	}
	retry := tool.Execute(testContext(), map[string]any{
		"mode": "run", "checks": []any{"test"}, "timeout_ms": float64(240000),
	})
	if retry.IsError || !retry.Verifies {
		t.Fatalf("explicit retry did not verify: error=%v text=%s", retry.IsError, retry.Text)
	}
	if len(timeouts) != 2 || timeouts[1] != 240*time.Second {
		t.Fatalf("retry timeout = %v, want 240s", timeouts)
	}
}
