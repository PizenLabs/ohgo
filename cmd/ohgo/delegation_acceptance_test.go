package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/spf13/cobra"
)

const conductorAcceptancePrompt = `You are the benchmark conductor. Do NOT solve the task yourself. Use the Ohgo binary as the engineering agent.
Initial task to Ohgo: investigate, fix the bug, and verify the fix.`

// resolveOptions must carry the delegated-process marker into the runtime so
// the child receives the execution contract. The marker is set only by the
// parent bash tool; an ordinary process is not delegated.
func TestResolveOptionsCarriesDelegatedMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(contract.DelegationEnv, "1")
	cmd := &cobra.Command{Use: "ohgo"}
	cmd.Flags().String("workspace", "build", "")
	cmd.Flags().String("dir", t.TempDir(), "")
	opts, _, err := resolveOptions(cmd)
	if err != nil {
		t.Fatalf("resolveOptions: %v", err)
	}
	if !opts.delegated {
		t.Fatal("OHGO_DELEGATED=1 was not carried into options")
	}
}

// A delegated child inherits the parent's resolved model even when the user's
// settings bind a different role model; an explicit --model on the child
// command still wins.
func TestDelegatedChildInheritsParentModelOverSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	settings := config.Default()
	settings.Roles["build"] = config.Profile{Model: "anthropic/claude-haiku-4-5"}
	if err := config.Save(settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	t.Setenv(contract.DelegationEnv, "1")
	t.Setenv(contract.DelegationModelEnv, "anthropic/claude-sonnet-4-5")
	cmd := &cobra.Command{Use: "ohgo"}
	cmd.Flags().String("workspace", "build", "")
	cmd.Flags().String("dir", t.TempDir(), "")
	opts, _, err := resolveOptions(cmd)
	if err != nil {
		t.Fatalf("resolveOptions: %v", err)
	}
	if got := opts.model.Ref(); got != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("delegated child model = %q, want the parent's inherited model", got)
	}

	explicit := &cobra.Command{Use: "ohgo"}
	explicit.Flags().String("workspace", "build", "")
	explicit.Flags().String("dir", t.TempDir(), "")
	explicit.Flags().String("model", "anthropic/claude-haiku-4-5", "")
	optsExplicit, _, err := resolveOptions(explicit)
	if err != nil {
		t.Fatalf("resolveOptions explicit: %v", err)
	}
	if got := optsExplicit.model.Ref(); got != "anthropic/claude-haiku-4-5" {
		t.Fatalf("explicit child model = %q, want the --model override", got)
	}
}

// The child bash environment carries the parent model reference alongside the
// delegated marker.
func TestBashToolCarriesParentModelForDelegation(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	opts := options{root: t.TempDir(), model: model, settings: config.Default(), autoApprove: true}
	toolSet := buildTools(opts, ai.NewRegistry())
	for _, tool := range toolSet {
		if bash, ok := tool.(*tools.BashTool); ok {
			if bash.DelegationModel != model.Ref() {
				t.Fatalf("bash delegation model = %q, want %q", bash.DelegationModel, model.Ref())
			}
			return
		}
	}
	t.Fatal("buildTools did not include bash")
}

// The child's composed system prompt contains the delegated executor
// contract when it is launched as delegated work.
func TestDelegatedChildSystemPromptCarriesExecutorContract(t *testing.T) {
	server := newRecordingServer(t, ackStreamWire)
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)

	root := t.TempDir()
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	opts := options{
		root: root, model: model, settings: config.Default(), autoApprove: true, delegated: true,
	}
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	if _, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "Investigate and fix the repository bug."},
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(server.last(), "You are a delegated engineering executor.") {
		t.Fatalf("delegated child request lacks the executor contract:\n%s", server.last())
	}
	if !strings.Contains(server.last(), "Do not stop after investigation when implementation is required.") {
		t.Fatalf("delegated child request lacks the implementation requirement:\n%s", server.last())
	}
}

// A delegated provider failure wrapped in a successful shell command maps to
// NEEDS_REVIEW, never COMPLETED, at the CLI outcome seam.
func TestProjectRunWrappedDelegationProviderFailureIsNeedsReview(t *testing.T) {
	intent := workspace.BuildIntentContract(conductorAcceptancePrompt)
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "bash",
			Args:     map[string]any{"command": "ohgo run --plain 'task'; echo DONE"},
			Result: agent.Result{
				Executes: true, Finished: true,
				Text: "FAILED: agent: PROVIDER_REQUEST_FAILED: ai: provider returned HTTP 429: rate_limit_error\nDONE",
			},
		}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The delegated run was blocked by the provider."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	outcome := projectRun("", nil, nil, turns, intent, nil, nil, false, "", agent.EvidenceProvenance{}, agent.MutationProvenance{}, nil, nil, "")
	if outcome.State != runNeedsReview || outcome.exitCode() != exitNeedsReview {
		t.Fatalf("outcome = %s/%d, want NEEDS_REVIEW/%d: %s", outcome.State, outcome.exitCode(), exitNeedsReview, outcome.line())
	}
	if strings.Contains(outcome.line(), "COMPLETED") {
		t.Fatalf("provider failure was reported completed: %s", outcome.line())
	}
	if !strings.Contains(strings.ToLower(outcome.Reason), "provider") {
		t.Fatalf("reason = %q, want provider blocker", outcome.Reason)
	}
}

// A parent provider rate limit before any delegation is an infrastructure
// failure: FAILED_INFRASTRUCTURE with the provider cause, never COMPLETED.
func TestConductorParentProviderRateLimitBeforeDelegation(t *testing.T) {
	stream := func(context.Context, ai.Request) (*ai.Stream, error) {
		return nil, fmt.Errorf("%w: ai: provider returned HTTP 429: rate_limit_error", agent.ErrProviderRequest)
	}
	outcome, text := runOnceHeadless(t, t.TempDir(), stream, conductorAcceptancePrompt)
	if outcome.State != runFailedInfrastructure {
		t.Fatalf("outcome = %s, want FAILED_INFRASTRUCTURE: %s", outcome.State, text)
	}
	if !strings.Contains(outcome.Reason, "429") {
		t.Fatalf("reason = %q, want the HTTP 429 cause preserved", outcome.Reason)
	}
	if strings.Contains(text, "COMPLETED") {
		t.Fatalf("provider outage was reported completed: %s", text)
	}
}

// TestDelegatedChildHelperProcess is not a normal test: the parent bash tool's
// `ohgo` shim invokes the test binary with this test name and the real CLI
// arguments after `--`, then executeCLI runs the production command path and
// exits with the production status.
func TestDelegatedChildHelperProcess(t *testing.T) {
	if os.Getenv("OHGO_TEST_DELEGATED_CHILD") != "1" {
		t.Skip("delegated child helper process only")
	}
	sep := -1
	for i, arg := range os.Args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(os.Args) {
		t.Fatal("missing delegated child CLI arguments after --")
	}
	os.Args = append([]string{"ohgo"}, os.Args[sep+1:]...)
	os.Exit(executeCLI())
}

// openAIToolCallStream builds one OpenAI chat-completions SSE response that
// calls a tool with the given JSON arguments.
func openAIToolCallStream(id, name, args string) string {
	return fmt.Sprintf(`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":""}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":%s}}]}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`, id, name, jsonString(args))
}

func openAITextStream(text string) string {
	return `data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}

data: {"choices":[{"index":0,"delta":{"content":` + jsonString(text) + `}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// This is the end-to-end delegated execution acceptance test: the parent runs
// the real loop, projection, control/evidence, bash tool, and structured result
// channel; the child is a real ohgo process with its own real loop, tools,
// projection, completion gate, and scripted provider; the child performs a
// real repository mutation and real verification.
func TestDelegatedEngineeringEndToEndSuccess(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/delegatione2e\n\ngo 1.21\n",
		"calc/calc.go": `package calc

func Add(a, b int) int { return a - b }
`,
		"calc/calc_test.go": `package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 2) != 4 {
		t.Fatalf("Add(2, 2) = %d, want 4", Add(2, 2))
	}
}
`,
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Child provider: a real HTTP OpenAI-compatible endpoint implementing a
	// deterministic engineering trajectory (read, reproduce, fix, verify,
	// report). Every request body is captured to prove the delegated contract
	// reached the child.
	var childMu sync.Mutex
	childRequests := 0
	childBodies := []string{}
	childScript := []string{
		openAIToolCallStream("child-read", "read", `{"path":"calc/calc.go"}`),
		openAIToolCallStream("child-repro", "bash", `{"command":"go test ./...","timeout":60000}`),
		openAIToolCallStream("child-fix", "write", `{"path":"calc/calc.go","content":"package calc\n\nfunc Add(a, b int) int { return a + b }\n"}`),
		openAIToolCallStream("child-verify", "bash", `{"command":"go test ./...","timeout":60000}`),
		openAITextStream("Fixed the calculator bug in calc/calc.go. go test ./... passes after the fix."),
	}
	childServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		childMu.Lock()
		childBodies = append(childBodies, string(body))
		index := childRequests
		childRequests++
		childMu.Unlock()
		stream := openAITextStream("done")
		if index < len(childScript) {
			stream = childScript[index]
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, stream)
	}))
	defer childServer.Close()

	childHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(childHome, ".ohgo"), 0o700); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{
		"model": "testscript/child-model",
		"endpoints": map[string]any{
			"testscript": map[string]any{
				"baseUrl":        childServer.URL + "/v1",
				"models":         []string{"child-model"},
				"contextWindow":  131072,
				"maxTokens":      8192,
				"factsAutomatic": true,
			},
		},
	}
	settingsData, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childHome, ".ohgo", "settings.json"), settingsData, 0o600); err != nil {
		t.Fatal(err)
	}

	// Parent provider: scripted to issue exactly one blocking delegation
	// command and then report the child's result.
	task := "Investigate this repository as a real software-engineering task. First understand the project structure and constraints. Then identify an appropriate open bug/issue, inspect the relevant implementation, reproduce the problem, diagnose the root cause, implement a minimal idiomatic fix, add or update regression coverage as appropriate, and verify the result thoroughly. At the end, provide a concise summary of the issue, changes, tests, verification evidence, and any remaining uncertainty."
	delegationCommand := "ohgo run --init --plain --workspace build --yes --model testscript/child-model " + shellQuote(task) + " 2>&1 | tee /tmp/ohgo-delegation-e2e.log"
	var parentMu sync.Mutex
	parentRequests := 0
	var parentBodies []string
	parentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		parentMu.Lock()
		index := parentRequests
		parentRequests++
		parentBodies = append(parentBodies, string(body))
		parentMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if index == 0 {
			args, _ := json.Marshal(map[string]any{"command": delegationCommand, "timeout": float64(600000)})
			_, _ = io.WriteString(w, anthropicToolCallStream("parent-delegate", "bash", string(args)))
			return
		}
		_, _ = io.WriteString(w, anthropicTextStream("The delegated child fixed calc/calc.go and verified with go test ./...; the repository test suite passes."))
	}))
	defer parentServer.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", parentServer.URL)

	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	opts := options{
		root: root, model: model, settings: config.Default(), autoApprove: true, maxTurns: 20,
	}
	opts.setAuthority(workspace.Build)
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}

	// Replace the production shim with a wrapper that turns the test binary
	// into the `ohgo` command, preserving the real CLI argument path.
	testExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(root, ".ohgo", "bin", "ohgo")
	_ = os.Remove(shim)
	wrapper := "#!/bin/sh\n" +
		"export HOME=" + shellQuote(childHome) + "\n" +
		"export OHGO_TEST_DELEGATED_CHILD=1\n" +
		"exec " + shellQuote(testExe) + " -test.run='^TestDelegatedChildHelperProcess$' -- \"$@\"\n"
	if err := os.WriteFile(shim, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	outcome, turns := runHeadlessTurnAs(context.Background(), loop, root, &out, conductorAcceptancePrompt, nil, "build")
	if outcome.State != runCompleted || outcome.exitCode() != exitCompleted {
		t.Fatalf("parent outcome = %s/%d, want COMPLETED: %s\n%s", outcome.State, outcome.exitCode(), out.String(), outcome.line())
	}

	// The parent delegated exactly once and observed the child's structured
	// completion without triggering its progress breaker.
	parentMu.Lock()
	gotParentRequests := parentRequests
	bodiesForFailure := append([]string(nil), parentBodies...)
	parentMu.Unlock()
	if gotParentRequests != 2 {
		for i, body := range bodiesForFailure {
			var decoded struct {
				Messages []struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
				} `json:"messages"`
			}
			_ = json.Unmarshal([]byte(body), &decoded)
			for j, msg := range decoded.Messages {
				content := string(msg.Content)
				limit := 600
				if i == 2 && j == len(decoded.Messages)-1 {
					limit = 4000
				}
				if len(content) > limit {
					content = content[:limit] + "..."
				}
				t.Logf("request %d message %d role=%s content=%s", i, j, msg.Role, content)
			}
		}
		t.Fatalf("parent provider requests = %d, want 2 (delegate then report)", gotParentRequests)
	}
	var childResult contract.DelegatedResult
	foundChild := false
	for _, turn := range turns {
		for _, result := range turn.Results {
			if result.ToolName != "bash" {
				continue
			}
			if parsed, ok := contract.DelegatedResultFromDetails(result.Result.Details); ok {
				childResult = parsed
				foundChild = true
			}
		}
	}
	if !foundChild {
		t.Fatalf("parent did not receive a structured child result; turns=%+v", turns)
	}
	if childResult.State != "COMPLETED" || !childResult.OK || childResult.ProviderFailure {
		t.Fatalf("child result = %+v, want structured COMPLETED without provider failure", childResult)
	}
	if !childResult.Mutated || !childResult.Verified {
		t.Fatalf("child result = %+v, want observed mutation and verification", childResult)
	}

	// The child received the delegated execution contract and the assignment.
	childMu.Lock()
	gotChildRequests := childRequests
	bodies := append([]string(nil), childBodies...)
	childMu.Unlock()
	if gotChildRequests < 5 {
		t.Fatalf("child provider requests = %d, want the scripted read/reproduce/fix/verify/report trajectory", gotChildRequests)
	}
	sawContract := false
	for _, body := range bodies {
		if strings.Contains(body, "You are a delegated engineering executor.") {
			sawContract = true
		}
	}
	if !sawContract {
		t.Fatal("child process did not receive the delegated executor contract in its system prompt")
	}

	// The repository mutation and verification are real, not modeled prose.
	fixed, err := os.ReadFile(filepath.Join(root, "calc", "calc.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fixed), "return a + b") {
		t.Fatalf("calc.go was not fixed by the child:\n%s", fixed)
	}
	if !strings.Contains(out.String(), "COMPLETED") {
		t.Fatalf("parent output did not publish COMPLETED:\n%s", out.String())
	}
}
