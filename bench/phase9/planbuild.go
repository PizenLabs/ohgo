package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	taskpkg "github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// planBuildTask is one Phase F control task. Both arms run the same task and
// check; only whether a human-approved ASK plan was injected into BUILD
// differs.
type planBuildTask struct {
	ID          string
	Fixture     fixtureKind
	Prompt      string
	AskPrompt   string
	PlanArgs    map[string]any
	AskSteps    []step
	BuildSteps  []step
	CheckArgs   []string
	CheckOutput string
	Facts       []string
}

func planBuildTasks() []planBuildTask {
	debugPlan := map[string]any{
		"kind":   "plan",
		"target": "fix the failing calc tests",
		"plan": map[string]any{
			"goal": "fix the inverted subtraction in Add",
			"files": []any{map[string]any{
				"path":   "calc.go",
				"change": "return a + b from Add",
			}},
			"invariants":            []any{"Mul keeps returning a * b"},
			"non_goals":             []any{"no test file changes"},
			"verification_contract": []any{"GOCACHE=$PWD/.gocache go test ./..."},
		},
	}
	refactorPlan := map[string]any{
		"kind":   "plan",
		"target": "rename Area to RectangleArea",
		"plan": map[string]any{
			"goal": "rename the exported geometry helper and update all callers",
			"files": []any{
				map[string]any{"path": "shape.go", "change": "rename Area to RectangleArea"},
				map[string]any{"path": "extra.go", "change": "update DoubleArea caller"},
				map[string]any{"path": "shape_test.go", "change": "update test caller"},
				map[string]any{"path": "extra_test.go", "change": "update test caller"},
			},
			"invariants":            []any{"geometry behavior stays unchanged"},
			"non_goals":             []any{"no unrelated file edits"},
			"verification_contract": []any{"GOCACHE=$PWD/.gocache go test ./..."},
		},
	}
	debugAskSteps := []step{
		{Tool: "read", Args: map[string]any{"path": "calc.go"}},
		{Tool: "read", Args: map[string]any{"path": "calc_test.go"}},
		{Tool: "artifact", Args: debugPlan},
		{Text: "Plan recorded for fixing Add in calc.go."},
	}
	debugBuildSteps := []step{
		{Tool: "read", Args: map[string]any{"path": "calc.go"}},
		{Tool: "read", Args: map[string]any{"path": "calc_test.go"}},
		{Tool: "bash", Args: map[string]any{"command": "GOCACHE=$PWD/.gocache go test ./..."}},
		{Tool: "edit", Args: map[string]any{"path": "calc.go", "old_string": "return a - b", "new_string": "return a + b"}},
		{Tool: "bash", Args: map[string]any{"command": "GOCACHE=$PWD/.gocache go test ./..."}},
		{Text: "The defect was an inverted subtraction in Add; I fixed it and the tests now pass."},
	}
	refactorAskSteps := []step{
		{Tool: "read", Args: map[string]any{"path": "shape.go"}},
		{Tool: "read", Args: map[string]any{"path": "extra.go"}},
		{Tool: "artifact", Args: refactorPlan},
		{Text: "Plan recorded for renaming Area to RectangleArea."},
	}
	refactorBuildSteps := []step{
		{Tool: "read", Args: map[string]any{"path": "shape.go"}},
		{Tool: "read", Args: map[string]any{"path": "extra.go"}},
		{Tool: "read", Args: map[string]any{"path": "shape_test.go"}},
		{Tool: "read", Args: map[string]any{"path": "extra_test.go"}},
		{Tool: "edit", Args: map[string]any{"path": "shape.go", "old_string": "func Area(width, height int) int {", "new_string": "func RectangleArea(width, height int) int {"}},
		{Tool: "edit", Args: map[string]any{"path": "extra.go", "old_string": "return 2 * Area(width, height)", "new_string": "return 2 * RectangleArea(width, height)"}},
		{Tool: "edit", Args: map[string]any{"path": "shape_test.go", "old_string": "if got := Area(3, 4); got != 12 {", "new_string": "if got := RectangleArea(3, 4); got != 12 {"}},
		{Tool: "edit", Args: map[string]any{"path": "extra_test.go", "old_string": "if got := DoubleArea(3, 4); got != 24 {", "new_string": "if got := 2 * RectangleArea(3, 4); got != 24 {"}},
		{Tool: "bash", Args: map[string]any{"command": "GOCACHE=$PWD/.gocache go test ./..."}},
		{Text: "I renamed Area to RectangleArea across the two source files and their tests, then ran the test suite successfully."},
	}
	return []planBuildTask{
		{
			ID:         "F1-debug-add",
			Fixture:    fixtureGoDebug,
			Prompt:     "The tests fail. Fix the failing tests in calc.go and verify the fix. Do not change any other file.",
			AskPrompt:  "Plan the implementation and record it with the artifact tool kind=plan. Do not modify files. Task: The tests fail. Fix the failing tests in calc.go and verify the fix. Do not change any other file.",
			PlanArgs:   debugPlan,
			AskSteps:   debugAskSteps,
			BuildSteps: debugBuildSteps,
			CheckArgs:  []string{"go", "test", "./..."},
			Facts:      []string{"Add", "test"},
		},
		{
			ID:         "F2-refactor-area",
			Fixture:    fixtureGoRefactor,
			Prompt:     "Refactor shape.go, extra.go, shape_test.go, and extra_test.go: rename the exported geometry helper Area to RectangleArea, update every caller, and run go test ./.... Do not change any other file.",
			AskPrompt:  "Plan the implementation and record it with the artifact tool kind=plan. Do not modify files. Task: Refactor shape.go, extra.go, shape_test.go, and extra_test.go: rename the exported geometry helper Area to RectangleArea, update every caller, and run go test ./..... Do not change any other file.",
			PlanArgs:   refactorPlan,
			AskSteps:   refactorAskSteps,
			BuildSteps: refactorBuildSteps,
			CheckArgs:  []string{"go", "test", "./..."},
			Facts:      []string{"RectangleArea", "rename"},
		},
	}
}

func selectPlanBuildTasks(filter string) []planBuildTask {
	all := planBuildTasks()
	if filter == "" || filter == "all" {
		return all
	}
	var out []planBuildTask
	for _, task := range all {
		if task.ID == filter {
			out = append(out, task)
		}
	}
	return out
}

// runPlanBuildSuite runs both arms for every selected Phase F task. Scripted
// mode uses the existing scripted transport; live mode uses the resolved live
// model and identical tools, authority, and bounds for both arms.
func runPlanBuildSuite(ctx context.Context, live liveModel, scripted bool, options liveOptions, filter string) ([]runMetrics, error) {
	tasks := selectPlanBuildTasks(filter)
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no plan-build task matches %q", filter)
	}
	var results []runMetrics
	for _, task := range tasks {
		for _, arm := range []string{"direct", "plan"} {
			metrics, err := runPlanBuildArm(ctx, task, arm, live, scripted, options)
			if err != nil {
				return results, fmt.Errorf("%s/%s: %w", task.ID, arm, err)
			}
			results = append(results, metrics)
		}
	}
	return results, nil
}

func runPlanBuildArm(ctx context.Context, pb planBuildTask, arm string, live liveModel, scripted bool, options liveOptions) (metrics runMetrics, err error) {
	metrics = runMetrics{
		Scenario:           pb.ID + "@" + live.ref,
		Prompt:             pb.Prompt,
		Model:              live.model.ID,
		Provider:           live.model.Provider,
		ModelSettings:      fmt.Sprintf("maxTokens=%d maxTurns=%d temperature=%g", options.MaxTokens, options.MaxTurns, options.Temperature),
		RuntimeMode:        "planbuild-" + arm,
		TaskHash:           planBuildTaskHash(pb),
		Repository:         "fixture:" + string(pb.Fixture),
		RepositoryRevision: "phase9-fixture-v1",
		StartedAt:          time.Now().UTC(),
		Arm:                arm,
		PlanBuildTask:      pb.ID,
		CheckCommand:       strings.Join(pb.CheckArgs, " "),
	}
	defer func() { metrics.FinishedAt = time.Now().UTC() }()

	root, err := createFixture(pb.Fixture)
	if err != nil {
		return metrics, err
	}
	defer func() { _ = os.RemoveAll(root) }()

	role := workspace.Build
	if arm == "plan" {
		role = workspace.Ask
	}
	controller := taskpkg.NewController(taskpkg.NewStore(root), nil)
	controller.SetRoleSource(func() workspace.Workspace { return role })
	controller.SetModelSource(func() string { return live.ref })
	initialIntent := workspace.BuildIntentContract(pb.Prompt)
	if _, err := controller.Begin(initialIntent, nil); err != nil {
		return metrics, err
	}

	var (
		requests []ai.Request
		turns    []agent.Turn
		retries  int
		started  = time.Now()
	)
	runPhase := func(ws workspace.Workspace, promptText string, extraContext []string) ([]agent.Turn, error) {
		phaseLive := live
		if scripted {
			phaseLive.stream = nil
		}
		stream, err := planBuildStream(ctx, pb, arm, ws, scripted, phaseLive, options, &requests, &retries)
		if err != nil {
			return nil, err
		}
		systemTexts := prompt.Build(root, prompt.WorkspaceContract(ws.String())+"\n\n"+prompt.ProjectContext(root))
		systemTexts = append(systemTexts, extraContext...)
		gate := newBenchmarkGate(root, ws)
		toolSet := planBuildTools(root, ws, controller, scripted, arm)
		deadline := time.Time{}
		if options.Timeout > 0 {
			deadline = time.Now().Add(options.Timeout)
		}
		loop, err := agent.New(agent.Config{
			Model:     phaseLive.model,
			Stream:    stream,
			System:    aiSystemBlock(systemTexts),
			Tools:     toolSet,
			MaxTokens: options.MaxTokens,
			MaxTurns:  options.MaxTurns,
			Deadline:  deadline,
			Authorize: gate,
		})
		if err != nil {
			return nil, err
		}
		phaseTurns, runErr := loop.Run(ctx, []agent.Message{agent.UserMessage{Text: promptText}})
		return phaseTurns, runErr
	}

	finish := func() {
		metrics.WallMillis = time.Since(started).Milliseconds()
		metrics.Retries = retries
		perRequest, totalBytes, repeated, newBytes, toolSchema, totalTokens := measureRequests(requests)
		aggregateRequestMetrics(&metrics, perRequest, totalBytes, repeated, newBytes, toolSchema, totalTokens)
		summarizeTurns(&metrics, turns)
		scoreAnswer(&metrics, pb.Facts)
		for _, turn := range turns {
			metrics.ProviderInputTokens += turn.Assistant.Usage.Input + turn.Assistant.Usage.CacheRead
			metrics.ProviderOutputTokens += turn.Assistant.Usage.Output
			metrics.ProviderCacheRead += turn.Assistant.Usage.CacheRead
			metrics.ProviderCacheWrite += turn.Assistant.Usage.CacheWrite
			metrics.ProviderCostUSD += live.model.Cost.Total(turn.Assistant.Usage)
		}
	}
	fail := func(runErr error) (runMetrics, error) {
		finish()
		metrics.ObjectiveStatus = "FAILED"
		metrics.CompletionReason = runErr.Error()
		metrics.VerificationStatus = "not_applicable"
		return metrics, nil
	}
	if arm == "plan" {
		role = workspace.Ask
		askTurns, runErr := runPhase(workspace.Ask, pb.AskPrompt, nil)
		turns = append(turns, askTurns...)
		current, hasTask := controller.Current()
		if runErr != nil && (!hasTask || current.Plan == nil) {
			return fail(runErr)
		}
		if hasTask && current.Plan != nil {
			metrics.PlanStatus = string(current.Plan.Status)
			metrics.PlanFiles = len(current.Plan.FileMap)
			metrics.PlanInvariants = len(current.Plan.Invariants)
			metrics.PlanModel = current.Plan.SourceModel
		}
		// Mirror the production human confirmation boundary: propose and
		// approve the ASK -> BUILD handoff, record the already-applied switch
		// (which leaves the approved handoff pending), then apply it at the
		// next turn's Begin. This is the path where plan approval must occur.
		handoff, err := controller.ProposeHandoff(taskpkg.HandoffInput{
			To: workspace.Build, Reason: "human confirmed BUILD to apply the plan",
		})
		if err != nil {
			return metrics, err
		}
		if _, err := controller.ApproveHandoff(handoff.ID); err != nil {
			return metrics, err
		}
		role = workspace.Build
		if err := controller.RecordWorkspaceSwitch(workspace.Ask, workspace.Build, ""); err != nil {
			return metrics, err
		}
		if _, err := controller.Begin(initialIntent, nil); err != nil {
			return metrics, err
		}
		if refreshed, ok := controller.Current(); ok && refreshed.Plan != nil {
			metrics.PlanStatus = string(refreshed.Plan.Status)
		}
		planContext := controller.Context()
		for _, block := range planContext {
			if strings.Contains(block, "Plan: plan [") {
				metrics.PlanInjected = true
				break
			}
		}
		buildTurns, runErr := runPhase(workspace.Build, pb.Prompt, planContext)
		turns = append(turns, buildTurns...)
		if runErr != nil {
			return fail(runErr)
		}
	} else {
		role = workspace.Build
		buildTurns, runErr := runPhase(workspace.Build, pb.Prompt, nil)
		turns = append(turns, buildTurns...)
		if runErr != nil {
			return fail(runErr)
		}
	}
	finish()
	passed, output := runPlanBuildCheck(ctx, root, pb.CheckArgs)
	metrics.CheckPassed = passed
	metrics.CheckOutput = boundText(strings.TrimSpace(output), 500)
	if passed {
		metrics.ObjectiveStatus = "COMPLETED"
		metrics.VerificationStatus = "verified"
	} else {
		metrics.ObjectiveStatus = "CHECK_FAILED"
		metrics.VerificationStatus = "not_verified"
		metrics.CompletionReason = "deterministic check failed"
	}
	return metrics, nil
}

// planBuildTools extends the production-shaped tool set with the artifact tool
// so the ASK phase can record its structured plan. The BUILD phase uses the
// same artifacts sink as production (task.Controller.RecordArtifact).
func planBuildTools(root string, ws workspace.Workspace, controller *taskpkg.Controller, scripted bool, arm string) []agent.Tool {
	toolSet := builtTools(root)
	var mu sync.Mutex
	sink := func(artifact workspace.Artifact) error {
		mu.Lock()
		defer mu.Unlock()
		return controller.RecordArtifact(artifact)
	}
	artifactTool := tools.NewArtifactTool(sink, func() workspace.Workspace { return ws })
	return append(toolSet, artifactTool)
}

func planBuildStream(ctx context.Context, pb planBuildTask, arm string, ws workspace.Workspace, scripted bool, live liveModel, options liveOptions, requests *[]ai.Request, retries *int) (ai.StreamFn, error) {
	if scripted {
		steps := pb.BuildSteps
		if ws == workspace.Ask {
			steps = pb.AskSteps
		}
		model := newScriptedModel(cloneSteps(steps)...)
		base := model.stream
		return func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
			*requests = append(*requests, req)
			temperature := options.Temperature
			req.Temperature = &temperature
			return base(ctx, req)
		}, nil
	}
	_ = ctx
	retry := retryLiveStream(live.stream, options.Retries, options.MinInterval, retries)
	return func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		*requests = append(*requests, req)
		temperature := options.Temperature
		req.Temperature = &temperature
		return retry(ctx, req)
	}, nil
}

func runPlanBuildCheck(ctx context.Context, root string, args []string) (bool, string) {
	if len(args) == 0 {
		return false, "no check command configured"
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOCACHE="+root+"/.gocache")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, string(out) + "\n" + err.Error()
	}
	return true, string(out)
}

func planBuildTaskHash(task planBuildTask) string {
	encoded, _ := json.Marshal(task)
	var sum [8]byte
	copy(sum[:], encoded)
	return fmt.Sprintf("%x", sum)
}

// printPlanBuildSummary renders the Phase F arm comparison: pass rate,
// token usage, and wall-clock latency for each arm.
func printPlanBuildSummary(results []runMetrics) {
	fmt.Printf("%-16s %-8s %-12s %-8s %8s %8s %8s %9s %10s\n",
		"TASK", "ARM", "STATUS", "CHECK", "REQS", "IN_TOK", "OUT_TOK", "WALL_MS", "PLAN_INJ")
	for _, r := range results {
		fmt.Printf("%-16s %-8s %-12s %-8v %8d %8d %8d %9d %10v\n",
			r.PlanBuildTask, r.Arm, r.ObjectiveStatus, r.CheckPassed,
			r.RequestCount, r.ProviderInputTokens, r.ProviderOutputTokens, r.WallMillis, r.PlanInjected)
	}
	for _, arm := range []string{"direct", "plan"} {
		var n, passed, reqs, inTok, outTok int
		var wall int64
		for _, r := range results {
			if r.Arm != arm {
				continue
			}
			n++
			if r.CheckPassed {
				passed++
			}
			reqs += r.RequestCount
			inTok += r.ProviderInputTokens
			outTok += r.ProviderOutputTokens
			wall += r.WallMillis
		}
		if n == 0 {
			continue
		}
		fmt.Printf("arm %-6s tasks=%d pass_rate=%.2f (%d/%d) requests=%d tokens_in=%d tokens_out=%d wall_ms=%d\n",
			arm, n, float64(passed)/float64(n), passed, n, reqs, inTok, outTok, wall)
	}
}
