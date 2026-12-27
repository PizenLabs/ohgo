package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// TestStructureUtilityLive is the opt-in end-to-end benchmark for the
// `structure` capability.
//
// It runs the same real-repository structural-reasoning tasks in three arms:
//
//   - baseline:        `structure` is not offered; every other read capability is identical
//   - structure:       `structure` is offered; no instruction mentions it
//   - structure-first: `structure` is offered and the prompt encourages using it first
//
// Every run uses a disposable copy of the repository and an isolated HOME so
// analysis caches, ledgers, and prior tool state cannot leak between arms.
// The benchmark records the full call sequence, per-call result text, token
// usage, wall time, answer grading, and evidence grounding for every run.
//
// Environment:
//
//	OHGO_STRUCTURE_UTILITY=1
//	OHGO_STRUCTURE_UTILITY_MODELS=opencode-go/deepseek-v4.1-flash
//	OHGO_STRUCTURE_UTILITY_REPOS=esbuild=/path/to/esbuild,ohgo=/path/to/ohgo,fzf=/path/to/fzf
//	OHGO_STRUCTURE_UTILITY_TASKS=esbuild-build-flow,ohgo-structure-analysis-flow (empty = all)
//	OHGO_STRUCTURE_UTILITY_ARMS=baseline,structure,structure-first (empty = all)
//	OHGO_STRUCTURE_UTILITY_OUT=/tmp/ohgo_structure_utility.json
func TestStructureUtilityLive(t *testing.T) {
	if liveMatrixEnv(structureUtilityOptInEnv, "") != "1" {
		t.Skipf("set %s=1, %s, and %s to run the structure utility benchmark",
			structureUtilityOptInEnv, structureUtilityModelsEnv, structureUtilityReposEnv)
	}
	modelRefs := cardLiveEnvCSV(structureUtilityModelsEnv)
	if len(modelRefs) == 0 {
		t.Fatalf("%s must list at least one provider/model reference", structureUtilityModelsEnv)
	}
	repoRoots := structureUtilityRepoRoots(t)
	outputPath := structureUtilityOutputPath(t, liveMatrixEnv(structureUtilityOutEnv, structureUtilityDefaultOutput))
	taskFilter := structureUtilityCSVSet(os.Getenv(structureUtilityTasksEnv))
	armFilter := structureUtilityCSVSet(os.Getenv(structureUtilityArmsEnv))
	if len(armFilter) == 0 {
		armFilter = map[string]bool{
			structureArmBaseline:       true,
			structureArmStructure:      true,
			structureArmStructureFirst: true,
		}
	}

	// Isolate machine-level state: structural analysis cache, retrieval cache,
	// and any ledger/session writes go under this HOME. Preserve only the
	// provider credential file so model resolution still works.
	originalHome, _ := os.UserHomeDir()
	isolatedHome := t.TempDir()
	if creds, err := os.ReadFile(filepath.Join(originalHome, ".ohgo", "credentials.json")); err == nil {
		dir := filepath.Join(isolatedHome, ".ohgo")
		if err := os.MkdirAll(dir, 0o700); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "credentials.json"), creds, 0o600)
		}
	}
	t.Setenv("HOME", isolatedHome)

	tasks := structureUtilityTasks()
	report := structureUtilityReport{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Harness:       "cmd/ohgo TestStructureUtilityLive",
		Authority:     "ask",
		MaxTurns:      structureUtilityMaxTurns(),
		MaxTokens:     structureUtilityMaxTokens(),
		TimeoutMS:     structureUtilityTimeout().Milliseconds(),
		Models:        modelRefs,
		Tasks:         structureUtilityTaskList(tasks),
		Runs:          []structureUtilityRun{},
	}
	report.Tools = sortedStructureUtilityTools()

	for _, ref := range modelRefs {
		model := liveMatrixModelForRef(t, ref)
		for _, repoName := range sortedStructureUtilityKeys(repoRoots) {
			repoRoot := repoRoots[repoName]
			for _, task := range tasks {
				if task.Repo != repoName {
					continue
				}
				if len(taskFilter) > 0 && !taskFilter[task.ID] {
					continue
				}
				for _, arm := range structureUtilityArms() {
					if !armFilter[arm] {
						continue
					}
					run := structureUtilityRunOne(t, model, ref, repoName, repoRoot, task, arm)
					report.Runs = append(report.Runs, run)
					t.Logf("%s %s %s %s state=%s turns=%d calls=%d structure=%d correct=%v grounded=%d/%d source=%d tokens=%d/%d cache=%d wall=%dms",
						ref, repoName, task.ID, arm, run.State, run.Turns, run.ToolCalls,
						run.StructureCalls, run.AnswerCorrect, run.UsefulEvidence, run.FactsTotal,
						run.SourceEvidence, run.InputTokens, run.OutputTokens, run.CacheReadTokens, run.WallMS)
					structureUtilityWriteReport(t, outputPath, report)
				}
			}
		}
	}
	structureUtilityWriteReport(t, outputPath, report)
	t.Logf("wrote %s", outputPath)
}

const (
	structureUtilityOptInEnv      = "OHGO_STRUCTURE_UTILITY"
	structureUtilityModelsEnv     = "OHGO_STRUCTURE_UTILITY_MODELS"
	structureUtilityReposEnv      = "OHGO_STRUCTURE_UTILITY_REPOS"
	structureUtilityTasksEnv      = "OHGO_STRUCTURE_UTILITY_TASKS"
	structureUtilityArmsEnv       = "OHGO_STRUCTURE_UTILITY_ARMS"
	structureUtilityOutEnv        = "OHGO_STRUCTURE_UTILITY_OUT"
	structureUtilityMaxTurnsEnv   = "OHGO_STRUCTURE_UTILITY_MAX_TURNS"
	structureUtilityMaxTokensEnv  = "OHGO_STRUCTURE_UTILITY_MAX_TOKENS"
	structureUtilityTimeoutEnv    = "OHGO_STRUCTURE_UTILITY_TIMEOUT"
	structureUtilityDefaultOutput = "/tmp/ohgo_structure_utility.json"

	structureArmBaseline       = "baseline"
	structureArmStructure      = "structure"
	structureArmStructureFirst = "structure-first"
)

// structureUtilityVariant is one acceptable answer/evidence form for a fact.
type structureUtilityVariant struct {
	// AnswerGroups requires one alternative from every group.
	AnswerGroups [][]string `json:"answer_groups,omitempty"`
	// EvidencePath and EvidenceSymbol must appear in the same successful tool
	// result for the fact to count as grounded.
	EvidencePath   string `json:"evidence_path,omitempty"`
	EvidenceSymbol string `json:"evidence_symbol,omitempty"`
}

// structureUtilityFact is one externally checkable fact the task asks for.
type structureUtilityFact struct {
	ID       string                    `json:"id"`
	Variants []structureUtilityVariant `json:"variants"`
}

// structureUtilityTask is one real-repository structural reasoning task.
type structureUtilityTask struct {
	ID     string                 `json:"id"`
	Repo   string                 `json:"repo"`
	Prompt string                 `json:"prompt"`
	Facts  []structureUtilityFact `json:"facts"`
}

type structureUtilityTaskView struct {
	ID     string                 `json:"id"`
	Repo   string                 `json:"repo"`
	Prompt string                 `json:"prompt"`
	Facts  []structureUtilityFact `json:"facts"`
}

type structureUtilityFactResult struct {
	ID               string   `json:"id"`
	AnswerMatched    bool     `json:"answer_matched"`
	EvidenceMatched  bool     `json:"evidence_matched"`
	EvidenceTools    []string `json:"evidence_tools,omitempty"`
	StructureGround  bool     `json:"structure_grounded,omitempty"`
	StructuralGround bool     `json:"structural_grounded,omitempty"`
	SourceGround     bool     `json:"source_grounded,omitempty"`
}

type structureUtilityStep struct {
	Turn              int            `json:"turn"`
	Step              int            `json:"step"`
	AssistantText     string         `json:"assistant_text,omitempty"`
	Tool              string         `json:"tool,omitempty"`
	Args              map[string]any `json:"args,omitempty"`
	IsError           bool           `json:"is_error,omitempty"`
	Refused           bool           `json:"refused,omitempty"`
	Useless           bool           `json:"useless,omitempty"`
	TextLen           int            `json:"text_len,omitempty"`
	Text              string         `json:"text,omitempty"`
	View              string         `json:"view,omitempty"`
	Details           map[string]any `json:"details,omitempty"`
	NextTool          string         `json:"next_tool,omitempty"`
	NextArgs          map[string]any `json:"next_args,omitempty"`
	NextAssistantText string         `json:"next_assistant_text,omitempty"`
}

type structureUtilityRun struct {
	ModelRef           string                       `json:"model_ref"`
	Provider           string                       `json:"provider"`
	ModelID            string                       `json:"model_id"`
	Repo               string                       `json:"repo"`
	TaskID             string                       `json:"task_id"`
	Arm                string                       `json:"arm"`
	Prompt             string                       `json:"prompt"`
	OfferedTools       []string                     `json:"offered_tools"`
	State              string                       `json:"state"`
	Reason             string                       `json:"reason,omitempty"`
	AnswerDisposition  string                       `json:"answer_disposition,omitempty"`
	AnswerPublished    bool                         `json:"answer_published"`
	AnswerCorrect      bool                         `json:"answer_correct"`
	FactsTotal         int                          `json:"facts_total"`
	FactsMatched       int                          `json:"facts_matched"`
	UsefulEvidence     int                          `json:"useful_evidence"`
	SourceEvidence     int                          `json:"source_evidence"`
	StructuralEvidence int                          `json:"structural_evidence"`
	StructureEvidence  int                          `json:"structure_evidence"`
	Facts              []structureUtilityFactResult `json:"facts,omitempty"`
	SourceMutated      bool                         `json:"source_mutated"`
	InfraExcluded      bool                         `json:"infra_excluded,omitempty"`
	Turns              int                          `json:"turns"`
	ToolCalls          int                          `json:"tool_calls"`
	StructureCalls     int                          `json:"structure_calls"`
	ToolCounts         map[string]int               `json:"tool_counts,omitempty"`
	FailedCalls        int                          `json:"failed_calls"`
	RefusedCalls       int                          `json:"refused_calls"`
	DuplicateCalls     int                          `json:"duplicate_calls"`
	RepeatedReads      int                          `json:"repeated_reads"`
	ReadCalls          int                          `json:"read_calls"`
	FilesRead          int                          `json:"files_read"`
	ReadPaths          []string                     `json:"read_paths,omitempty"`
	SymbolQueries      []string                     `json:"symbol_queries,omitempty"`
	StructureViews     []string                     `json:"structure_views,omitempty"`
	ToolOutputBytes    int                          `json:"tool_output_bytes"`
	InputTokens        int                          `json:"input_tokens"`
	OutputTokens       int                          `json:"output_tokens"`
	CacheReadTokens    int                          `json:"cache_read_tokens"`
	CacheWriteTokens   int                          `json:"cache_write_tokens"`
	UncachedTokens     int                          `json:"uncached_tokens"`
	WallMS             int64                        `json:"wall_ms"`
	Answer             string                       `json:"answer,omitempty"`
	Steps              []structureUtilityStep       `json:"steps,omitempty"`
}

type structureUtilityReport struct {
	SchemaVersion int                        `json:"schema_version"`
	GeneratedAt   string                     `json:"generated_at"`
	Harness       string                     `json:"harness"`
	Authority     string                     `json:"authority"`
	MaxTurns      int                        `json:"max_turns"`
	MaxTokens     int                        `json:"max_tokens"`
	TimeoutMS     int64                      `json:"timeout_ms"`
	Models        []string                   `json:"models"`
	Tools         []string                   `json:"tools"`
	Tasks         []structureUtilityTaskView `json:"tasks"`
	Runs          []structureUtilityRun      `json:"runs"`
}

func structureUtilityMaxTurns() int {
	if raw := strings.TrimSpace(os.Getenv(structureUtilityMaxTurnsEnv)); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 {
			return value
		}
	}
	return 12
}

func structureUtilityMaxTokens() int {
	if raw := strings.TrimSpace(os.Getenv(structureUtilityMaxTokensEnv)); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 {
			return value
		}
	}
	return 2048
}

func structureUtilityTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv(structureUtilityTimeoutEnv)); raw != "" {
		if value, err := time.ParseDuration(raw); err == nil && value > 0 {
			return value
		}
	}
	return 120 * time.Second
}

func structureUtilityCSVSet(raw string) map[string]bool {
	out := map[string]bool{}
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out[item] = true
		}
	}
	return out
}

func structureUtilityArms() []string {
	return []string{structureArmBaseline, structureArmStructure, structureArmStructureFirst}
}

func structureUtilityRepoRoots(t *testing.T) map[string]string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(structureUtilityReposEnv))
	if raw == "" {
		t.Fatalf("%s must name at least one repository as name=/path", structureUtilityReposEnv)
	}
	out := map[string]string{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, path, ok := strings.Cut(item, "=")
		name, path = strings.TrimSpace(name), strings.TrimSpace(path)
		if !ok || name == "" || path == "" {
			t.Fatalf("repository entry %q must be name=/path", item)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			t.Fatalf("resolve repository %q: %v", name, err)
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			t.Fatalf("repository %q path %q is not a directory", name, abs)
		}
		out[name] = abs
	}
	return out
}

func structureUtilityOutputPath(t *testing.T, raw string) string {
	t.Helper()
	abs, err := filepath.Abs(raw)
	if err != nil {
		t.Fatalf("resolve output path %q: %v", raw, err)
	}
	return abs
}

func sortedStructureUtilityKeys(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func structureUtilityTools() []string {
	return []string{
		"read", "write", "edit", "delete", "bash", "wait", "verify", "targets",
		"check", "glob", "grep", "ls", "symbols", "graph", "refs", "retrieve",
		"investigate", "conclude", "prepare_answer", "web_fetch", "todo", "recall",
	}
}

func sortedStructureUtilityTools() []string {
	return append([]string(nil), structureUtilityTools()...)
}

// structureUtilityToolSet returns the read-only investigation surface for one
// arm. Baseline omits only `structure`; every other capability is identical.
func structureUtilityToolSet(arm string) map[string]bool {
	out := map[string]bool{}
	for _, name := range structureUtilityTools() {
		out[name] = true
	}
	if arm != structureArmBaseline {
		out["structure"] = true
	}
	out["recall"] = true
	return out
}

func structureUtilityArmTools(arm string) []string {
	set := structureUtilityToolSet(arm)
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func structureUtilityCopyRepo(src string) (string, error) {
	dst, err := os.MkdirTemp("", "ohgo-structure-utility-*")
	if err != nil {
		return "", err
	}
	cmd := exec.Command("rsync", "-a",
		"--exclude", "/.git",
		"--exclude", "/.ohgo",
		"--exclude", "/.agent-tx",
		"--exclude", "/.debug",
		"--exclude", "node_modules",
		"--exclude", "/coverage.out",
		"--exclude", "/security.test",
		"--exclude", "/ohgo",
		"--exclude", "/dist",
		src+"/", dst+"/")
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("rsync: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return dst, nil
}

func structureUtilityRunOne(t *testing.T, model ai.Model, ref, repoName, repoRoot string, task structureUtilityTask, arm string) structureUtilityRun {
	t.Helper()
	run := structureUtilityRun{
		ModelRef:     ref,
		Provider:     model.Provider,
		ModelID:      model.ID,
		Repo:         repoName,
		TaskID:       task.ID,
		Arm:          arm,
		Prompt:       task.Prompt,
		FactsTotal:   len(task.Facts),
		Facts:        make([]structureUtilityFactResult, len(task.Facts)),
		OfferedTools: structureUtilityArmTools(arm),
	}
	for i, fact := range task.Facts {
		run.Facts[i] = structureUtilityFactResult{ID: fact.ID}
	}
	if arm == structureArmStructureFirst {
		run.Prompt += "\n\n" + structureUtilityFirstDirective
	}

	root, err := structureUtilityCopyRepo(repoRoot)
	if err != nil {
		t.Fatalf("copy repository %s: %v", repoName, err)
	}
	defer func() { _ = os.RemoveAll(root) }()

	beforeDigest, err := cardLiveTreeDigest(root)
	if err != nil {
		t.Fatalf("digest %s before run: %v", repoName, err)
	}

	timeout := structureUtilityTimeout()
	opts := options{
		root:                   root,
		model:                  model,
		settings:               config.Default(),
		autoApprove:            true,
		maxDepth:               1,
		maxTurns:               structureUtilityMaxTurns(),
		maxTokens:              structureUtilityMaxTokens(),
		deadline:               time.Now().Add(timeout),
		benchmarkTools:         structureUtilityToolSet(arm),
		benchmarkNoProjectCard: true,
	}
	opts.setAuthority(workspace.Ask)
	usage := &agent.UsageLog{}
	opts.usage = usage
	loop, err := buildLoop(opts, ai.NewRegistry(), io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop %s/%s/%s/%s: %v", ref, repoName, task.ID, arm, err)
	}
	defer tools.StopToolProcesses(loop.Tools())
	loop.SetUsageLog(usage)
	loop.SetSessionID(fmt.Sprintf("structure-utility-%s-%s-%s-%s", shortDigest(ref), repoName, task.ID, arm))

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	started := time.Now()
	outcome, turns := runHeadlessTurnAs(ctx, loop, root, io.Discard, run.Prompt, nil, "ask")
	run.WallMS = time.Since(started).Milliseconds()
	run.State = string(outcome.State)
	run.Reason = outcome.Reason

	afterDigest, err := cardLiveTreeDigest(root)
	if err != nil {
		t.Fatalf("digest %s after run: %v", repoName, err)
	}
	run.SourceMutated = beforeDigest != afterDigest

	structureUtilityCollectRun(&run, root, turns, task)
	run.InfraExcluded = structureUtilityInfraExcluded(run)
	return run
}

// structureUtilityFirstDirective is deliberately free of facet nouns, request
// verbs, and code-shaped tokens so it cannot create an answer or target
// obligation the task did not ask for. It only names the intended first step.
const structureUtilityFirstDirective = "Strategy note: begin with the structural inventory tool if it is offered, then open the coordinates it returns."

func shortDigest(value string) string {
	if len(value) <= 12 {
		return value
	}
	return value[:12]
}

func structureUtilityInfraExcluded(run structureUtilityRun) bool {
	if run.State == string(runFailedInfrastructure) {
		return true
	}
	if run.State == string(runPaused) && run.Turns == 0 &&
		run.InputTokens == 0 && run.OutputTokens == 0 {
		return true
	}
	return false
}

func structureUtilityCollectRun(run *structureUtilityRun, root string, turns []agent.Turn, task structureUtilityTask) {
	toolCounts := map[string]int{}
	seenCalls := map[string]int{}
	readPaths := map[string]int{}
	symbolQueries := map[string]bool{}
	structureViews := map[string]bool{}
	var published, rawLast, disposition string
	var steps []structureUtilityStep
	type observedText struct {
		tool string
		text string
	}
	var observations []observedText

	for turnIndex, turn := range turns {
		usage := turn.Assistant.Usage
		run.InputTokens += usage.Input
		run.OutputTokens += usage.Output
		run.CacheReadTokens += usage.CacheRead
		run.CacheWriteTokens += usage.CacheWrite
		uncachedInput := usage.Input
		if usage.CacheRead > 0 && usage.CacheRead <= usage.Input {
			uncachedInput -= usage.CacheRead
		}
		run.UncachedTokens += uncachedInput + usage.Output

		if text := strings.TrimSpace(turn.AnswerText()); text != "" {
			published = text
		}
		if text := strings.TrimSpace(turn.Assistant.Text()); text != "" {
			rawLast = text
			disposition = turn.Answer.String()
		}

		for _, outcome := range turn.Results {
			run.ToolCalls++
			toolCounts[outcome.ToolName]++
			run.ToolOutputBytes += len(outcome.Result.Text)
			if outcome.Result.IsError {
				run.FailedCalls++
			}
			if outcome.Refused() {
				run.RefusedCalls++
			}

			argsJSON, _ := json.Marshal(outcome.Args)
			callKey := outcome.ToolName + "|" + string(argsJSON)
			seenCalls[callKey]++
			if seenCalls[callKey] > 1 {
				run.DuplicateCalls++
			}

			if outcome.ToolName == "read" {
				run.ReadCalls++
				if raw, ok := outcome.Args["path"].(string); ok {
					path := cardLiveRelativePath(root, raw)
					if path != "" {
						readPaths[path]++
						if readPaths[path] > 1 {
							run.RepeatedReads++
						}
					}
				}
			}
			if outcome.ToolName == "structure" {
				run.StructureCalls++
				if view, ok := outcome.Args["view"].(string); ok && view != "" {
					structureViews[view] = true
				} else {
					structureViews["overview"] = true
				}
			}
			if symbol := structureUtilitySymbolQuery(outcome); symbol != "" {
				symbolQueries[outcome.ToolName+":"+symbol] = true
			}

			step := structureUtilityStep{
				Turn:          turnIndex,
				Step:          len(steps),
				AssistantText: cardLiveTruncate(strings.TrimSpace(turn.Assistant.Text()), 1200),
				Tool:          outcome.ToolName,
				Args:          cloneArgs(outcome.Args),
				IsError:       outcome.Result.IsError,
				Refused:       outcome.Refused(),
				Useless:       outcome.Result.Useless,
				TextLen:       len(outcome.Result.Text),
				View:          structureUtilityDetailsString(resultDetails(outcome.Result), "view"),
			}
			limit := 1200
			if outcome.ToolName == "structure" {
				limit = 8000
				step.Details = structureUtilityDetailsSummary(resultDetails(outcome.Result))
			}
			step.Text = cardLiveTruncate(outcome.Result.Text, limit)
			steps = append(steps, step)
			if !outcome.Result.IsError && !outcome.Refused() && !structureUtilityControlTool(outcome.ToolName) {
				observations = append(observations, observedText{
					tool: outcome.ToolName,
					text: structureUtilityObservationText(outcome),
				})
			}
		}
	}

	// Link each call to the next action in the trajectory, or to the final
	// answer when no call follows.
	for i := range steps {
		if i+1 < len(steps) {
			steps[i].NextTool = steps[i+1].Tool
			steps[i].NextArgs = steps[i+1].Args
			steps[i].NextAssistantText = steps[i+1].AssistantText
		} else {
			steps[i].NextAssistantText = cardLiveTruncate(rawLast, 1200)
		}
	}

	run.Turns = len(turns)
	run.ToolCounts = toolCounts
	run.FilesRead = len(readPaths)
	run.ReadPaths = make([]string, 0, len(readPaths))
	for path := range readPaths {
		run.ReadPaths = append(run.ReadPaths, path)
	}
	sort.Strings(run.ReadPaths)
	run.SymbolQueries = make([]string, 0, len(symbolQueries))
	for query := range symbolQueries {
		run.SymbolQueries = append(run.SymbolQueries, query)
	}
	sort.Strings(run.SymbolQueries)
	run.StructureViews = make([]string, 0, len(structureViews))
	for view := range structureViews {
		run.StructureViews = append(run.StructureViews, view)
	}
	sort.Strings(run.StructureViews)
	run.AnswerDisposition = disposition
	run.AnswerPublished = published != ""
	answer := published
	if answer == "" {
		answer = rawLast
	}
	run.Answer = cardLiveTruncate(answer, 6000)

	// Grade each expected fact against the published answer and the observed
	// tool results. A fact can be grounded by a structural result or by source
	// observation; both are recorded separately.
	if published != "" {
		for i, fact := range task.Facts {
			for _, variant := range fact.Variants {
				if structureUtilityAnswerMatches(published, variant) {
					run.Facts[i].AnswerMatched = true
					break
				}
			}
		}
	}
	for i, fact := range task.Facts {
		for _, variant := range fact.Variants {
			var toolsForVariant []string
			structureTool := false
			structural := false
			source := false
			for _, observation := range observations {
				text := strings.ToLower(observation.text)
				path := strings.ToLower(variant.EvidencePath)
				symbol := strings.ToLower(variant.EvidenceSymbol)
				if path != "" && !strings.Contains(text, path) {
					continue
				}
				if symbol != "" && !strings.Contains(text, symbol) {
					continue
				}
				if path == "" && symbol == "" {
					continue
				}
				toolsForVariant = append(toolsForVariant, observation.tool)
				if observation.tool == "structure" {
					structureTool = true
				}
				if structuralToolName(observation.tool) {
					structural = true
				}
				if sourceToolName(observation.tool) {
					source = true
				}
			}
			if len(toolsForVariant) > 0 {
				run.Facts[i].EvidenceMatched = true
				run.Facts[i].EvidenceTools = sortedUniqueStrings(toolsForVariant)
				run.Facts[i].StructureGround = structureTool
				run.Facts[i].StructuralGround = structural
				run.Facts[i].SourceGround = source
				break
			}
		}
	}
	for _, fact := range run.Facts {
		if fact.AnswerMatched {
			run.FactsMatched++
		}
		if fact.EvidenceMatched {
			run.UsefulEvidence++
		}
		if fact.SourceGround {
			run.SourceEvidence++
		}
		if fact.StructuralGround {
			run.StructuralEvidence++
		}
		if fact.StructureGround {
			run.StructureEvidence++
		}
	}
	run.AnswerCorrect = run.AnswerPublished && run.FactsTotal > 0 && run.FactsMatched == run.FactsTotal
	run.Steps = steps
}

func structureUtilityAnswerMatches(answer string, variant structureUtilityVariant) bool {
	if len(variant.AnswerGroups) == 0 {
		return false
	}
	for _, group := range variant.AnswerGroups {
		matched := false
		for _, alternative := range group {
			if structureUtilityContainsToken(answer, alternative) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// structureUtilityContainsToken matches an exact case-sensitive token, so a
// wrong symbol spelling (Matcher.Scan) or a longer word (scanner) cannot satisfy
// a fact that asks for scan. Paths keep their punctuation and must appear
// verbatim.
func structureUtilityContainsToken(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	for start := 0; start <= len(haystack)-len(needle); {
		index := strings.Index(haystack[start:], needle)
		if index < 0 {
			return false
		}
		index += start
		end := index + len(needle)
		beforeOK := index == 0 || !structureUtilityWordByte(haystack[index-1])
		afterOK := end == len(haystack) || !structureUtilityWordByte(haystack[end])
		if beforeOK && afterOK {
			return true
		}
		start = index + 1
	}
	return false
}

func structureUtilityWordByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func structuralToolName(name string) bool {
	switch name {
	case "structure", "symbols", "graph", "refs", "investigate":
		return true
	}
	return false
}

// structureUtilityControlTool reports a capability whose result echoes the
// model's own text or replays an earlier observation. It cannot ground a fact.
func structureUtilityControlTool(name string) bool {
	switch name {
	case "prepare_answer", "conclude", "todo", "artifact", "task", "recall":
		return true
	}
	return false
}

func sourceToolName(name string) bool {
	switch name {
	case "read", "grep", "bash", "ls", "glob", "targets":
		return true
	}
	return false
}

func structureUtilitySymbolQuery(outcome agent.ToolOutcome) string {
	if symbol, ok := outcome.Args["symbol"].(string); ok && strings.TrimSpace(symbol) != "" {
		return strings.TrimSpace(symbol)
	}
	if query, ok := outcome.Args["query"].(string); ok && strings.TrimSpace(query) != "" {
		return strings.TrimSpace(query)
	}
	if outcome.ToolName == "structure" {
		if view, ok := outcome.Args["view"].(string); ok && (view == "relations" || view == "impact") {
			if raw, ok := outcome.Args["path"].(string); ok && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	return ""
}

func resultDetails(result agent.Result) map[string]any {
	details, _ := result.Details.(map[string]any)
	return details
}

// structureUtilityObservationText includes the call's own path/package context
// for source tools whose text payload is only numbered lines. The model knows
// which file it asked to read; the observation is the text plus that coordinate.
func structureUtilityObservationText(outcome agent.ToolOutcome) string {
	var prefix strings.Builder
	switch outcome.ToolName {
	case "read", "grep", "glob", "ls", "targets":
		for _, key := range []string{"path", "package", "pattern"} {
			if value, ok := outcome.Args[key].(string); ok && strings.TrimSpace(value) != "" {
				prefix.WriteString(strings.TrimSpace(value))
				prefix.WriteByte('\n')
			}
		}
		if details := resultDetails(outcome.Result); details != nil {
			if value, ok := details["path"].(string); ok && strings.TrimSpace(value) != "" {
				prefix.WriteString(strings.TrimSpace(value))
				prefix.WriteByte('\n')
			}
		}
	}
	return prefix.String() + outcome.Result.Text
}

func structureUtilityDetailsString(details map[string]any, key string) string {
	if details == nil {
		return ""
	}
	value, _ := details[key].(string)
	return value
}

func cloneArgs(args map[string]any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any, len(args))
	for key, value := range args {
		out[key] = value
	}
	return out
}

func structureUtilityDetailsSummary(details map[string]any) map[string]any {
	if details == nil {
		return nil
	}
	out := map[string]any{}
	for _, key := range []string{
		"status", "view", "intent", "focus", "complete", "truncated", "reason",
		"structural_complete", "inventory_complete", "scope_complete",
		"parsed_files", "pending_files", "failed_files", "stale_files",
	} {
		if value, ok := details[key]; ok {
			out[key] = value
		}
	}
	for _, key := range []string{"total", "returned", "files", "packages", "symbols", "entrypoints"} {
		if value, ok := details[key]; ok {
			out[key] = value
		}
	}
	if focus, ok := details["focus_report"].(map[string]any); ok {
		summary := map[string]any{}
		for _, key := range []string{
			"selector", "selector_kind", "found", "targets", "references",
			"callers", "callees", "importers", "tests", "truncated", "reason",
		} {
			if value, ok := focus[key]; ok {
				summary[key] = value
			}
		}
		if calls, ok := focus["calls"].([]map[string]any); ok {
			summary["calls"] = len(calls)
		}
		if importers, ok := focus["importer_paths"].([]string); ok {
			summary["importer_paths"] = append([]string(nil), importers...)
		}
		out["focus_report"] = summary
	}
	if coords, ok := details["coordinates"].([]map[string]any); ok {
		out["coordinates"] = len(coords)
	}
	return out
}

func sortedUniqueStrings(values []string) []string {
	set := map[string]bool{}
	for _, value := range values {
		set[value] = true
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func structureUtilityWriteReport(t *testing.T, path string, report structureUtilityReport) {
	t.Helper()
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("encode benchmark report: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create output directory: %v", err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func structureUtilityTasks() []structureUtilityTask {
	return []structureUtilityTask{
		{
			ID:     "esbuild-build-flow",
			Repo:   "esbuild",
			Prompt: "In this repository, trace the public `Build` API: where is it defined, what internal function does it call to construct the build context, and which CLI and service callers invoke it? Give exact file paths and function names. Do not modify files.",
			Facts: []structureUtilityFact{
				{
					ID: "build_definition",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"pkg/api/api.go"}},
						EvidencePath:   "pkg/api/api.go",
						EvidenceSymbol: "Build",
					}},
				},
				{
					ID: "build_calls_context_impl",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"contextImpl"}},
						EvidencePath:   "pkg/api/api_impl.go",
						EvidenceSymbol: "contextImpl",
					}},
				},
				{
					ID: "cli_caller",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"pkg/cli/cli_impl.go"}, {"runImpl"}},
						EvidencePath:   "pkg/cli/cli_impl.go",
						EvidenceSymbol: "runImpl",
					}},
				},
				{
					ID: "service_caller",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"cmd/esbuild/service.go"}, {"handleBuildRequest"}},
						EvidencePath:   "cmd/esbuild/service.go",
						EvidenceSymbol: "handleBuildRequest",
					}},
				},
			},
		},
		{
			ID:     "ohgo-structure-analysis-flow",
			Repo:   "ohgo",
			Prompt: "Trace how a structure tool call with `view=analysis` reaches the adaptive structural analyzer: identify the tool constructor file, the analysis view function, the analyzer entry function, and the focus-neighborhood strategy or resolver it uses. Give exact file paths and function names. Do not modify files.",
			Facts: []structureUtilityFact{
				{
					ID: "tool_constructor",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"internal/execution/tools/structure.go"}, {"NewStructureTool"}},
						EvidencePath:   "internal/execution/tools/structure.go",
						EvidenceSymbol: "NewStructureTool",
					}},
				},
				{
					ID: "analysis_view",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"internal/execution/tools/structure_analysis.go"}, {"analysisView"}},
						EvidencePath:   "internal/execution/tools/structure_analysis.go",
						EvidenceSymbol: "analysisView",
					}},
				},
				{
					ID: "analyzer_entry",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"internal/intelligence/structural/analyze.go"}, {"Analyze"}},
						EvidencePath:   "internal/intelligence/structural/analyze.go",
						EvidenceSymbol: "Analyze",
					}},
				},
				{
					ID: "focus_neighborhood",
					Variants: []structureUtilityVariant{
						{
							AnswerGroups:   [][]string{{"internal/intelligence/structural/strategies.go"}, {"runSymbolNeighborhood"}},
							EvidencePath:   "internal/intelligence/structural/strategies.go",
							EvidenceSymbol: "runSymbolNeighborhood",
						},
						{
							AnswerGroups:   [][]string{{"internal/intelligence/ast/query.go"}, {"Impact"}},
							EvidencePath:   "internal/intelligence/ast/query.go",
							EvidenceSymbol: "Impact",
						},
					},
				},
			},
		},
		{
			ID:     "ohgo-structural-architecture",
			Repo:   "ohgo",
			Prompt: "Map the source layout of Ohgo's structural-intelligence feature: name the package/file that implements the structure tool views, the package/file that owns the adaptive structural analysis engine, the package/file that owns the AST index, and where the tool is registered in CLI composition. Give exact paths. Do not modify files.",
			Facts: []structureUtilityFact{
				{
					ID: "structure_tool_implementation",
					Variants: []structureUtilityVariant{
						{
							AnswerGroups: [][]string{{"internal/execution/tools/structure.go"}},
							EvidencePath: "internal/execution/tools/structure.go",
						},
						{
							AnswerGroups: [][]string{{"internal/execution/tools/structure_analysis.go"}},
							EvidencePath: "internal/execution/tools/structure_analysis.go",
						},
					},
				},
				{
					ID: "structural_engine",
					Variants: []structureUtilityVariant{{
						AnswerGroups: [][]string{{"internal/intelligence/structural"}},
						EvidencePath: "internal/intelligence/structural",
					}},
				},
				{
					ID: "ast_index",
					Variants: []structureUtilityVariant{{
						AnswerGroups: [][]string{{"internal/intelligence/ast"}},
						EvidencePath: "internal/intelligence/ast",
					}},
				},
				{
					ID: "cli_registration",
					Variants: []structureUtilityVariant{{
						AnswerGroups: [][]string{{"cmd/ohgo/build.go"}},
						EvidencePath: "cmd/ohgo/build.go",
					}},
				},
			},
		},
		{
			ID:     "fzf-matcher-flow",
			Repo:   "fzf",
			Prompt: "Trace the fuzzy matcher lifecycle in fzf: identify the top-level `Run` function in `src/core.go`, the matcher constructor, the loop that consumes match requests, and the function that scans chunks for a request. Give exact file paths and function names. Do not modify files.",
			Facts: []structureUtilityFact{
				{
					ID: "run_entry",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"src/core.go"}, {"Run"}},
						EvidencePath:   "src/core.go",
						EvidenceSymbol: "Run",
					}},
				},
				{
					ID: "matcher_constructor",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"src/matcher.go"}, {"NewMatcher"}},
						EvidencePath:   "src/matcher.go",
						EvidenceSymbol: "NewMatcher",
					}},
				},
				{
					ID: "matcher_loop",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"src/matcher.go"}, {"Loop"}},
						EvidencePath:   "src/matcher.go",
						EvidenceSymbol: "Loop",
					}},
				},
				{
					ID: "matcher_scan",
					Variants: []structureUtilityVariant{{
						AnswerGroups:   [][]string{{"src/matcher.go"}, {"scan"}},
						EvidencePath:   "src/matcher.go",
						EvidenceSymbol: "scan",
					}},
				},
			},
		},
	}
}

func structureUtilityTaskList(tasks []structureUtilityTask) []structureUtilityTaskView {
	out := make([]structureUtilityTaskView, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, structureUtilityTaskView(task))
	}
	return out
}
