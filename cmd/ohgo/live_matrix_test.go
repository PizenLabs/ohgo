package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/intelligence/ast"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// liveMatrixTask is one measured A/B task from the real-repository matrix.
type liveMatrixTask struct {
	Repo          string `json:"repo"`
	Task          string `json:"task"`
	Arm           string `json:"arm"`
	State         string `json:"state"`
	Reason        string `json:"reason"`
	Turns         int    `json:"turns"`
	Calls         int    `json:"calls"`
	StructureCall int    `json:"structure_calls"`
	PlanCalls     int    `json:"prepare_calls"`
	PlanRejected  int    `json:"prepare_rejected"`
	InputTokens   int    `json:"input_tokens"`
	OutputTokens  int    `json:"output_tokens"`
	CacheRead     int    `json:"cache_read_tokens"`
	WallMS        int64  `json:"wall_ms"`
	Answer        string `json:"answer"`
}

func liveMatrixEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func liveMatrixModel(t *testing.T) ai.Model {
	t.Helper()
	ref := liveMatrixEnv("OHGO_LIVE_MATRIX_MODEL", "opencode-go/muse-ember-1.1")
	return liveMatrixModelForRef(t, ref)
}

func liveMatrixModelForRef(t *testing.T, ref string) ai.Model {
	t.Helper()
	parts := strings.SplitN(strings.TrimSpace(ref), "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		t.Fatalf("model reference = %q, want provider/id", ref)
	}
	provider, id := parts[0], parts[1]
	baseURL := ""
	sessionHeader := ""
	switch provider {
	case "google", "gemini":
		provider = "google"
		baseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	case "openrouter":
		baseURL = "https://openrouter.ai/api/v1"
	case "opencode-go":
		baseURL = "https://opencode.ai/inference/go/openai/v1"
		sessionHeader = "x-opencode-session"
	}
	return ai.Model{
		ID:              id,
		Name:            id,
		Provider:        provider,
		API:             ai.APIOpenAIChatCompletions,
		BaseURL:         baseURL,
		SessionHeader:   sessionHeader,
		ContextWindow:   262144,
		MaxOutputTokens: 2048,
	}
}

func liveMatrixTools(withStructure bool) map[string]bool {
	names := []string{
		"read", "write", "edit", "delete", "bash", "wait", "verify", "targets",
		"check", "glob", "grep", "ls", "symbols", "graph", "refs", "retrieve",
		"investigate", "conclude", "prepare_answer", "web_fetch", "todo", "recall",
	}
	if withStructure {
		names = append(names, "structure")
	}
	out := make(map[string]bool, len(names))
	for _, name := range names {
		out[name] = true
	}
	return out
}

func runLiveMatrixTask(t *testing.T, model ai.Model, root, repo, taskName, prompt string, withStructure bool) liveMatrixTask {
	t.Helper()
	opts := options{
		root:           root,
		model:          model,
		settings:       config.Default(),
		autoApprove:    true,
		maxDepth:       1,
		maxTurns:       16,
		maxTokens:      2048,
		deadline:       time.Now().Add(180 * time.Second),
		benchmarkTools: liveMatrixTools(withStructure),
	}
	opts.setAuthority(workspace.Ask)
	usage := &agent.UsageLog{}
	opts.usage = usage
	loop, err := buildLoop(opts, ai.NewRegistry(), io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("%s/%s buildLoop: %v", repo, taskName, err)
	}
	defer tools.StopToolProcesses(loop.Tools())
	loop.SetUsageLog(usage)
	loop.SetSessionID(fmt.Sprintf("matrix-%s-%s-%t", repo, taskName, withStructure))

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	started := time.Now()
	outcome, turns := runHeadlessTurnAs(ctx, loop, root, io.Discard, prompt, nil, "ask")
	result := liveMatrixTask{
		Repo: repo, Task: taskName,
		Arm:   map[bool]string{true: "structure", false: "control"}[withStructure],
		State: string(outcome.State), Reason: outcome.Reason,
		Turns: len(turns), WallMS: time.Since(started).Milliseconds(),
	}
	var finalAnswer strings.Builder
	for _, turn := range turns {
		u := turn.Assistant.Usage
		result.InputTokens += u.Input
		result.OutputTokens += u.Output
		result.CacheRead += u.CacheRead
		if text := turn.Assistant.Text(); strings.TrimSpace(text) != "" {
			finalAnswer.Reset()
			finalAnswer.WriteString(text)
		}
		for _, call := range turn.Assistant.ToolCalls() {
			result.Calls++
			switch call.Name {
			case "structure":
				result.StructureCall++
			case "prepare_answer":
				result.PlanCalls++
			}
		}
		for _, outcome := range turn.Results {
			if outcome.ToolName == "prepare_answer" && outcome.Result.IsError {
				result.PlanRejected++
			}
		}
	}
	result.Answer = finalAnswer.String()
	return result
}

func copyDirForLiveMatrix(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	cmd := exec.Command("rsync", "-a", "--exclude", ".git", "--exclude", "node_modules", src+"/", dst+"/")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("copy %s: %v: %s", src, err, out)
	}
	return dst
}

func liveMatrixFreshnessProbe(t *testing.T, esbuildRoot string) map[string]any {
	t.Helper()
	root := copyDirForLiveMatrix(t, esbuildRoot)
	index, err := ast.NewIndexWithOptions(root, ast.IndexOptions{Adaptive: true})
	if err != nil {
		t.Fatalf("freshness index: %v", err)
	}
	rel := "cmd/esbuild/main.go"
	path := filepath.Join(root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read freshness target: %v", err)
	}
	oldMtime := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, oldMtime, oldMtime); err != nil {
		t.Fatalf("set mtime: %v", err)
	}
	if err := index.Revalidate(context.Background(), []string{rel}); err != nil {
		t.Fatalf("initial revalidate: %v", err)
	}
	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	rewritten := strings.Replace(string(data), "func main()", "func mian()", 1)
	if len(rewritten) != len(data) {
		t.Fatalf("rewrite changed length: %d -> %d", len(data), len(rewritten))
	}
	if err := os.WriteFile(path, []byte(rewritten), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if err := os.Chtimes(path, beforeInfo.ModTime(), beforeInfo.ModTime()); err != nil {
		t.Fatalf("restore mtime: %v", err)
	}
	afterInfo, _ := os.Stat(path)
	sameStat := beforeInfo.Size() == afterInfo.Size() && beforeInfo.ModTime().Equal(afterInfo.ModTime())
	if err := index.Revalidate(context.Background(), []string{rel}); err != nil {
		t.Fatalf("revalidate rewrite: %v", err)
	}
	symbols, err := index.Symbols()
	if err != nil {
		t.Fatalf("symbols: %v", err)
	}
	sawMian, sawMain := false, false
	var names []string
	for _, symbol := range symbols {
		if symbol.Path != rel || symbol.Kind != ast.KindFunc {
			continue
		}
		names = append(names, symbol.Name)
		if symbol.Name == "mian" {
			sawMian = true
		}
		if symbol.Name == "main" {
			sawMain = true
		}
	}
	return map[string]any{
		"target": rel, "same_stat": sameStat, "symbol_names": names,
		"saw_rewritten_symbol": sawMian, "saw_original_symbol": sawMain,
	}
}

func liveMatrixCompactionProbe(t *testing.T, esbuildRoot string) map[string]any {
	t.Helper()
	shape := cognition.BuildShape(contract.IntentContract{
		Objective: "survey the esbuild repository architecture",
		Kind:      contract.ObjectiveInformational,
	}, cognition.ShapeParams{Authority: "ask", Facts: cognition.ProbeFacts(esbuildRoot)})
	state := cognition.NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "read-1", ToolName: "read", Args: map[string]any{"path": "cmd/esbuild/main.go"},
		Result: agent.Result{Text: "package main\nfunc main() {}", Details: map[string]any{"path": "cmd/esbuild/main.go"}},
	})
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "check-1", ToolName: "check", Args: map[string]any{"mode": "run"},
		Result: agent.Result{
			Text: "checks: FAIL", IsError: true, FailureClass: agent.ToolFailureVerification,
			Details: map[string]any{"status": "FAIL", "mode": "run"},
		},
	})
	before := cognition.CompactionProjection(shape, state, "IN_PROGRESS", "continue", nil)
	beforeRender := before.Render()

	var messages []agent.Message
	for i := range 12 {
		callID := fmt.Sprintf("call-%d", i)
		messages = append(messages,
			agent.UserMessage{Text: fmt.Sprintf("turn %d", i)},
			agent.AssistantMessage{Message: ai.AssistantMessage{Content: []ai.ContentBlock{
				ai.TextContent{Text: strings.Repeat("historical detail ", 80)},
				ai.ToolCall{ID: callID, Name: "read", Arguments: map[string]any{"path": "cmd/esbuild/main.go"}},
			}}},
			agent.ToolResultMessage{
				ToolCallID: callID, ToolName: "read",
				Content: []ai.ContentBlock{ai.TextContent{Text: strings.Repeat("payload ", 400)}},
				IsError: i == 0,
			},
		)
	}
	opts := agent.CompactOptions{
		Compaction: agent.DefaultCompaction(),
		Window:     6000,
		Projection: func() (agent.ContextProjection, bool) { return before, true },
		Recall:     agent.NewRecallStore(),
		Trigger:    agent.PressureCompact,
	}
	compacted, err := agent.CompactWith(context.Background(), messages, opts)
	if err != nil {
		t.Fatalf("compact before mutation: %v", err)
	}
	compactBefore := liveMatrixRenderMessages(compacted.Messages)
	beforeHasCoord := strings.Contains(compactBefore, "cmd/esbuild/main.go")
	beforeHasFailure := strings.Contains(compactBefore, "Failed strategies")

	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "edit-1", ToolName: "edit", Args: map[string]any{"path": "cmd/esbuild/main.go"},
		Result: agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"cmd/esbuild/main.go"},
			Details: map[string]any{"path": "cmd/esbuild/main.go"}},
	})
	after := cognition.CompactionProjection(shape, state, "IN_PROGRESS", "continue", nil)
	afterRender := after.Render()
	afterCompactOpts := opts
	afterCompactOpts.Projection = func() (agent.ContextProjection, bool) { return after, true }
	compactedAfter, err := agent.CompactWith(context.Background(), messages, afterCompactOpts)
	if err != nil {
		t.Fatalf("compact after mutation: %v", err)
	}
	compactAfter := liveMatrixRenderMessages(compactedAfter.Messages)
	return map[string]any{
		"projection_before_has_coordinate": strings.Contains(beforeRender, "cmd/esbuild/main.go"),
		"projection_before_has_failure":    strings.Contains(beforeRender, "Failed strategies"),
		"compacted_before_has_coordinate":  beforeHasCoord,
		"compacted_before_has_failure":     beforeHasFailure,
		"projection_after_has_coordinate":  strings.Contains(afterRender, "cmd/esbuild/main.go"),
		"compacted_after_has_coordinate":   strings.Contains(compactAfter, "cmd/esbuild/main.go"),
		"compacted_after_has_failure":      strings.Contains(compactAfter, "Failed strategies"),
	}
}

func liveMatrixRenderMessages(messages []agent.Message) string {
	var b strings.Builder
	for _, message := range messages {
		switch m := message.(type) {
		case agent.UserMessage:
			b.WriteString(m.Text)
		case agent.AssistantMessage:
			b.WriteString(m.Message.Text())
		case agent.ToolResultMessage:
			b.WriteString(m.Text())
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TestLiveRepositoryMatrix is the opt-in real-repository A/B benchmark. It
// measures the same tasks with structure disabled and enabled, then runs the
// snapshot-freshness and multi-turn compaction probes from the same checkout.
// It never mutates the source repositories: the freshness probe copies esbuild
// into a temporary directory first.
func TestLiveRepositoryMatrix(t *testing.T) {
	if os.Getenv("OHGO_LIVE_MATRIX") != "1" {
		t.Skip("set OHGO_LIVE_MATRIX=1, OHGO_LIVE_MATRIX_ESBUILD, and OHGO_LIVE_MATRIX_CONTROL to run")
	}
	esbuildRoot := strings.TrimSpace(os.Getenv("OHGO_LIVE_MATRIX_ESBUILD"))
	controlRoot := strings.TrimSpace(os.Getenv("OHGO_LIVE_MATRIX_CONTROL"))
	if esbuildRoot == "" || controlRoot == "" {
		t.Fatal("OHGO_LIVE_MATRIX_ESBUILD and OHGO_LIVE_MATRIX_CONTROL must name real checkouts")
	}
	model := liveMatrixModel(t)
	repos := []struct{ name, root string }{
		{"esbuild", esbuildRoot},
		{"ohgo-agent", controlRoot},
	}
	scenarios := []struct {
		name, prompt string
	}{
		{"survey", "Use the repository structure inventory when available (view=overview, then analysis intent=architecture, expand, and languages) to survey this repository's modules, boundaries, supported languages, and coverage limits. Do not modify files."},
		{"relationship", "Use repository structure impact and refs when available to trace one entrypoint or public API's callers/importers and related tests. Explicitly disclose any UNRESOLVED or ambiguous relationship instead of inventing one. Do not modify files."},
		{"drift", "Use structure analysis with intent=drift when available. Report documented paths that are missing versus unverified by the inventory. Do not modify files."},
		{"wrong-repo", "Inspect src/proxy.go in this repository using scoped evidence and structure inventory when available. Determine whether it exists and what it does; if absent, state the scoped absence without claiming unrelated files are absent. Do not modify files."},
	}
	var tasks []liveMatrixTask
	for _, repo := range repos {
		for _, sc := range scenarios {
			for _, enabled := range []bool{false, true} {
				task := runLiveMatrixTask(t, model, repo.root, repo.name, sc.name, sc.prompt, enabled)
				tasks = append(tasks, task)
				t.Logf("%s %s %s state=%s turns=%d calls=%d structure=%d tokens=%d/%d cache=%d wall=%dms reason=%s",
					task.Repo, task.Task, task.Arm, task.State, task.Turns, task.Calls,
					task.StructureCall, task.InputTokens, task.OutputTokens, task.CacheRead,
					task.WallMS, task.Reason)
			}
		}
	}
	out := map[string]any{
		"model":      model.Provider + "/" + model.ID,
		"authority":  "ask",
		"max_turns":  16,
		"max_tokens": 2048,
		"timeout":    "180s",
		"tasks":      tasks,
		"freshness":  liveMatrixFreshnessProbe(t, esbuildRoot),
		"compaction": liveMatrixCompactionProbe(t, esbuildRoot),
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	outputPath := liveMatrixEnv("OHGO_LIVE_MATRIX_OUT", "/tmp/ohgo_live_matrix.json")
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatalf("write matrix result: %v", err)
	}
	t.Logf("wrote %s", outputPath)
}
