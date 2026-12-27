package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/tokens"
)

const (
	cardLiveMaxTurns          = 12
	cardLiveMaxTokens         = 4096
	cardLiveTimeout           = 180 * time.Second
	cardLiveAnswerExcerptMax  = 800
	cardLiveMaxRepeats        = 5
	cardLiveSchemaVersion     = 1
	cardLiveMeasurementName   = "recorded"
	cardLiveOptInEnv          = "OHGO_PROJECT_CARD_LIVE"
	cardLiveModelsEnv         = "OHGO_PROJECT_CARD_LIVE_MODELS"
	cardLiveReposEnv          = "OHGO_PROJECT_CARD_LIVE_REPOS"
	cardLiveOutEnv            = "OHGO_PROJECT_CARD_LIVE_OUT"
	cardLiveRepeatsEnv        = "OHGO_PROJECT_CARD_LIVE_REPEATS"
	cardLiveDefaultOutputFile = "/tmp/ohgo_project_card_live.json"
)

// cardLiveTask is one real-repository A/B task. The expected terms are a
// deterministic answer contract, not a style preference: they name the facts
// a correct onboarding answer must contain and the source path/symbol a
// grounded answer must have observed.
type cardLiveTask struct {
	Repo          string   `json:"repo"`
	TaskID        string   `json:"task_id"`
	Prompt        string   `json:"prompt"`
	NameTerms     []string `json:"name_terms"`
	LanguageTerms []string `json:"language_terms"`
	PurposeTerms  []string `json:"purpose_terms"`
	ImplPaths     []string `json:"impl_paths"`
	Symbols       []string `json:"symbols"`
}

// cardLiveRun is one measured arm of one (model, repository, repeat) pair.
type cardLiveRun struct {
	ModelRef          string         `json:"model_ref"`
	Provider          string         `json:"provider"`
	ModelID           string         `json:"model_id"`
	Repo              string         `json:"repo"`
	RepoRevision      string         `json:"repo_revision,omitempty"`
	Repeat            int            `json:"repeat"`
	Arm               string         `json:"arm"`
	State             string         `json:"state"`
	Reason            string         `json:"reason,omitempty"`
	AnswerDisposition string         `json:"answer_disposition"`
	AnswerPublished   bool           `json:"answer_published"`
	AnswerCorrect     bool           `json:"answer_correct"`
	EvidenceGrounded  bool           `json:"evidence_grounded"`
	PathObserved      bool           `json:"path_observed"`
	SymbolObserved    bool           `json:"symbol_observed"`
	TaskSuccess       bool           `json:"task_success"`
	FalseCompletion   bool           `json:"false_completion"`
	SourceMutated     bool           `json:"source_mutated"`
	InfraExcluded     bool           `json:"infra_excluded"`
	Turns             int            `json:"turns"`
	ToolCalls         int            `json:"tool_calls"`
	ToolCounts        map[string]int `json:"tool_counts,omitempty"`
	ReadCalls         int            `json:"read_calls"`
	FilesRead         int            `json:"files_read"`
	ReadPaths         []string       `json:"read_paths,omitempty"`
	RepeatedReads     int            `json:"repeated_reads"`
	DuplicateCalls    int            `json:"duplicate_calls"`
	FailedCalls       int            `json:"failed_calls"`
	RefusedCalls      int            `json:"refused_calls"`
	MutationOutcomes  int            `json:"mutation_outcomes"`
	ToolOutputBytes   int            `json:"tool_output_bytes"`
	InputTokens       int            `json:"input_tokens"`
	OutputTokens      int            `json:"output_tokens"`
	CacheReadTokens   int            `json:"cache_read_tokens"`
	CacheWriteTokens  int            `json:"cache_write_tokens"`
	UncachedTokens    int            `json:"uncached_tokens"`
	CardPromptTokens  int            `json:"card_prompt_tokens"`
	WallMS            int64          `json:"wall_ms"`
	AnswerExcerpt     string         `json:"answer_excerpt,omitempty"`
}

// cardLiveModelInfo records model resolution and whether the model was usable.
type cardLiveModelInfo struct {
	Ref            string `json:"ref"`
	Provider       string `json:"provider"`
	ModelID        string `json:"model_id"`
	InfraExcluded  bool   `json:"infra_excluded"`
	InfraRuns      int    `json:"infra_runs"`
	RunCount       int    `json:"run_count"`
	ExcludedReason string `json:"excluded_reason,omitempty"`
}

// cardLiveRepoInfo records the pinned repository and its generated card cost.
type cardLiveRepoInfo struct {
	Name             string `json:"name"`
	Revision         string `json:"revision,omitempty"`
	CardPromptBytes  int    `json:"card_prompt_bytes"`
	CardPromptTokens int    `json:"card_prompt_tokens"`
}

// cardLiveAggregate summarizes evaluable runs for one slice of the matrix.
type cardLiveAggregate struct {
	Runs               int     `json:"runs"`
	Evaluable          int     `json:"evaluable"`
	InfraExcluded      int     `json:"infra_excluded"`
	Completed          int     `json:"completed"`
	NeedsReview        int     `json:"needs_review"`
	AnswerCorrect      int     `json:"answer_correct"`
	EvidenceGrounded   int     `json:"evidence_grounded"`
	TaskSuccess        int     `json:"task_success"`
	FalseCompletion    int     `json:"false_completion"`
	SourceMutated      int     `json:"source_mutated"`
	TotalUncached      int     `json:"total_uncached_tokens"`
	TotalInput         int     `json:"total_input_tokens"`
	TotalOutput        int     `json:"total_output_tokens"`
	MeanTurns          float64 `json:"mean_turns"`
	MeanToolCalls      float64 `json:"mean_tool_calls"`
	MeanReadCalls      float64 `json:"mean_read_calls"`
	MeanFilesRead      float64 `json:"mean_files_read"`
	MeanRepeatedReads  float64 `json:"mean_repeated_reads"`
	MeanDuplicateCalls float64 `json:"mean_duplicate_calls"`
	MeanOutputBytes    float64 `json:"mean_tool_output_bytes"`
	MeanInputTokens    float64 `json:"mean_input_tokens"`
	MeanOutputTokens   float64 `json:"mean_output_tokens"`
	MeanUncachedTokens float64 `json:"mean_uncached_tokens"`
	MeanWallMS         float64 `json:"mean_wall_ms"`
	MeanCardTokens     float64 `json:"mean_card_prompt_tokens"`
}

// cardLivePair is one control/card pair for the same model, repository, repeat.
type cardLivePair struct {
	ModelRef       string `json:"model_ref"`
	Repo           string `json:"repo"`
	Repeat         int    `json:"repeat"`
	ControlSuccess bool   `json:"control_task_success"`
	CardSuccess    bool   `json:"card_task_success"`
	ControlCorrect bool   `json:"control_answer_correct"`
	CardCorrect    bool   `json:"card_answer_correct"`
	ControlTokens  int    `json:"control_uncached_tokens"`
	CardTokens     int    `json:"card_uncached_tokens"`
	TokenDelta     int    `json:"token_delta_control_minus_card"`
	ControlCalls   int    `json:"control_tool_calls"`
	CardCalls      int    `json:"card_tool_calls"`
	CallDelta      int    `json:"call_delta_control_minus_card"`
	ControlTurns   int    `json:"control_turns"`
	CardTurns      int    `json:"card_turns"`
	TurnDelta      int    `json:"turn_delta_control_minus_card"`
	ControlWallMS  int64  `json:"control_wall_ms"`
	CardWallMS     int64  `json:"card_wall_ms"`
	WallDeltaMS    int64  `json:"wall_delta_ms_control_minus_card"`
}

// cardLiveSummary contains the aggregate views the report reads directly.
type cardLiveSummary struct {
	Overall       cardLiveAggregate            `json:"overall"`
	ByArm         map[string]cardLiveAggregate `json:"by_arm"`
	ByModel       map[string]cardLiveAggregate `json:"by_model"`
	ByModelArm    map[string]cardLiveAggregate `json:"by_model_arm"`
	Pairs         []cardLivePair               `json:"pairs"`
	InfraExcluded int                          `json:"infra_excluded_runs"`
}

// cardLiveReport is the recorded live multi-model comparison artifact.
type cardLiveReport struct {
	SchemaVersion int                 `json:"schema_version"`
	Measurement   string              `json:"measurement"`
	GeneratedAt   string              `json:"generated_at"`
	Harness       string              `json:"harness"`
	GitRevision   string              `json:"git_revision,omitempty"`
	WorktreeDirty bool                `json:"worktree_dirty"`
	Authority     string              `json:"authority"`
	MaxTurns      int                 `json:"max_turns"`
	MaxTokens     int                 `json:"max_tokens"`
	TimeoutMS     int64               `json:"timeout_ms"`
	Repeats       int                 `json:"repeats"`
	Tools         []string            `json:"tools"`
	Models        []cardLiveModelInfo `json:"models"`
	Repositories  []cardLiveRepoInfo  `json:"repositories"`
	Tasks         []cardLiveTask      `json:"tasks"`
	Runs          []cardLiveRun       `json:"runs"`
	Summary       cardLiveSummary     `json:"summary"`
}

// TestLiveProjectCardMatrix is the opt-in real-model A/B comparison for the
// Project Card. It runs the same real repository tasks with the card enabled
// and disabled, using the production loop, authority gate, tool executor, and
// evidence review. It is deliberately excluded from the default test suite:
// it spends provider calls and requires explicit opt-in, pinned models, and
// pinned real checkouts.
//
// Environment:
//
//	OHGO_PROJECT_CARD_LIVE=1
//	OHGO_PROJECT_CARD_LIVE_MODELS=opencode-go/deepseek-v4.1-flash,gemini/gemini-3.5-flash-lite
//	OHGO_PROJECT_CARD_LIVE_REPOS=fzf=/path/to/fzf,gin=/path/to/gin,tokio=/path/to/tokio
//	OHGO_PROJECT_CARD_LIVE_REPEATS=1
//	OHGO_PROJECT_CARD_LIVE_OUT=/tmp/ohgo_project_card_live.json
func TestLiveProjectCardMatrix(t *testing.T) {
	if liveMatrixEnv(cardLiveOptInEnv, "") != "1" {
		t.Skipf("set %s=1, %s, and %s to run the live Project Card matrix",
			cardLiveOptInEnv, cardLiveModelsEnv, cardLiveReposEnv)
	}
	modelRefs := cardLiveEnvCSV(cardLiveModelsEnv)
	if len(modelRefs) == 0 {
		t.Fatalf("%s must list at least one provider/model reference", cardLiveModelsEnv)
	}
	repoRoots := cardLiveRepoEnv(t)
	repeats := 1
	if raw := strings.TrimSpace(os.Getenv(cardLiveRepeatsEnv)); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > cardLiveMaxRepeats {
			t.Fatalf("%s = %q, want an integer in 1..%d", cardLiveRepeatsEnv, raw, cardLiveMaxRepeats)
		}
		repeats = value
	}
	outputPath := cardLiveOutputPath(t, liveMatrixEnv(cardLiveOutEnv, cardLiveDefaultOutputFile))

	repos := cardLiveRepos(t, repoRoots)
	tasks := cardLiveTasks()

	report := cardLiveReport{
		SchemaVersion: cardLiveSchemaVersion,
		Measurement:   cardLiveMeasurementName,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Harness:       "cmd/ohgo TestLiveProjectCardMatrix",
		GitRevision:   cardLiveGitRevision("."),
		WorktreeDirty: cardLiveWorktreeDirty("."),
		Authority:     "ask",
		MaxTurns:      cardLiveMaxTurns,
		MaxTokens:     cardLiveMaxTokens,
		TimeoutMS:     cardLiveTimeout.Milliseconds(),
		Repeats:       repeats,
		Tools:         sortedCardLiveTools(cardLiveToolSet()),
		Repositories:  cardLiveRepoInfos(repos),
		Tasks:         cardLiveTaskList(tasks),
	}

	for _, ref := range modelRefs {
		model := liveMatrixModelForRef(t, ref)
		model.MaxOutputTokens = cardLiveMaxTokens
		info := cardLiveModelInfo{Ref: ref, Provider: model.Provider, ModelID: model.ID}
		for _, repo := range repos {
			task, ok := tasks[repo.Name]
			if !ok {
				t.Fatalf("no Project Card live task defined for repository %q", repo.Name)
			}
			for repeat := 1; repeat <= repeats; repeat++ {
				// Alternate arm order across repeats so provider warm-up or
				// transient drift cannot systematically favor one arm.
				arms := []string{"control", "card"}
				if repeat%2 == 0 {
					arms = []string{"card", "control"}
				}
				for _, arm := range arms {
					run := runCardLiveCell(t, model, ref, repo, task, repeat, arm)
					report.Runs = append(report.Runs, run)
					info.RunCount++
					t.Logf("%-42s %-5s %-5s %s/%s state=%s correct=%t grounded=%t success=%t turns=%d calls=%d tokens=%d/%d wall=%dms",
						ref, repo.Name, arm, run.AnswerDisposition, run.Reason,
						run.State, run.AnswerCorrect, run.EvidenceGrounded, run.TaskSuccess,
						run.Turns, run.ToolCalls, run.InputTokens, run.OutputTokens, run.WallMS)
				}
			}
		}
		report.Models = append(report.Models, info)
	}

	report.Summary = cardLiveSummarize(report.Runs)
	for index := range report.Models {
		info := &report.Models[index]
		for _, run := range report.Runs {
			if run.ModelRef != info.Ref {
				continue
			}
			if run.InfraExcluded {
				info.InfraRuns++
				if info.ExcludedReason == "" {
					info.ExcludedReason = run.Reason
				}
			}
		}
		info.InfraExcluded = info.RunCount > 0 && info.InfraRuns == info.RunCount
	}

	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("marshal Project Card live report: %v", err)
	}
	if err := writeCardLiveFile(outputPath, append(encoded, '\n')); err != nil {
		t.Fatalf("write Project Card live report %s: %v", outputPath, err)
	}
	t.Logf("wrote %s (%d runs)", outputPath, len(report.Runs))
}

// cardLiveRepo pins one real repository checkout and the task run against it.
type cardLiveRepo struct {
	Name             string
	Root             string
	Revision         string
	CardPromptBytes  int
	CardPromptTokens int
}

// cardLiveEnvCSV parses a comma-separated environment value, trimming and
// dropping empty entries while preserving order.
func cardLiveEnvCSV(key string) []string {
	var out []string
	for _, raw := range strings.Split(os.Getenv(key), ",") {
		if value := strings.TrimSpace(raw); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// cardLiveRepoEnv parses name=path pairs for the pinned real checkouts.
func cardLiveRepoEnv(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, item := range cardLiveEnvCSV(cardLiveReposEnv) {
		name, path, ok := strings.Cut(item, "=")
		name = strings.TrimSpace(name)
		path = strings.TrimSpace(path)
		if !ok || name == "" || path == "" {
			t.Fatalf("%s item %q, want name=path", cardLiveReposEnv, item)
		}
		out[name] = path
	}
	if len(out) == 0 {
		t.Fatalf("%s must list at least one name=path real checkout", cardLiveReposEnv)
	}
	return out
}

// cardLiveRepos validates the checkouts and captures their revision and Card
// prompt cost once, before timed runs.
func cardLiveRepos(t *testing.T, roots map[string]string) []cardLiveRepo {
	t.Helper()
	names := make([]string, 0, len(roots))
	for name := range roots {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]cardLiveRepo, 0, len(names))
	for _, name := range names {
		root := roots[name]
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			t.Fatalf("repository %s at %q is not a readable directory", name, root)
		}
		if _, ok := cardLiveTaskByName(name); !ok {
			t.Fatalf("no Project Card live task for repository %q; want fzf, gin, or tokio", name)
		}
		card := prompt.ProjectCardContext(project.GenerateCard(root))
		out = append(out, cardLiveRepo{
			Name:             name,
			Root:             root,
			Revision:         cardLiveGitRevision(root),
			CardPromptBytes:  len(card),
			CardPromptTokens: tokens.Count(card, tokens.ModeEstimate),
		})
	}
	return out
}

// cardLiveRepoInfos projects the validated repository list into report metadata.
func cardLiveRepoInfos(repos []cardLiveRepo) []cardLiveRepoInfo {
	out := make([]cardLiveRepoInfo, 0, len(repos))
	for _, repo := range repos {
		out = append(out, cardLiveRepoInfo{
			Name:             repo.Name,
			Revision:         repo.Revision,
			CardPromptBytes:  repo.CardPromptBytes,
			CardPromptTokens: repo.CardPromptTokens,
		})
	}
	return out
}

// cardLiveTaskByName returns the task definition for a repository name.
func cardLiveTaskByName(name string) (cardLiveTask, bool) {
	tasks := cardLiveTasks()
	task, ok := tasks[name]
	return task, ok
}

// cardLiveTaskList returns task definitions sorted by repository so the
// report order is stable.
func cardLiveTaskList(tasks map[string]cardLiveTask) []cardLiveTask {
	names := make([]string, 0, len(tasks))
	for name := range tasks {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]cardLiveTask, 0, len(names))
	for _, name := range names {
		out = append(out, tasks[name])
	}
	return out
}

// cardLiveTasks defines one realistic onboarding + code-location task per real
// repository. The repository content is fixed by the pinned revision; the
// expected facts are code facts, never prompt prose.
func cardLiveTasks() map[string]cardLiveTask {
	return map[string]cardLiveTask{
		"fzf": {
			Repo:   "fzf",
			TaskID: "fzf-orientation-matcher",
			Prompt: "Onboard yourself to this repository without modifying any files. " +
				"Identify the project name, the primary implementation language, and what the project does in one sentence. " +
				"Then find where the fuzzy matching loop that coordinates chunks and patterns is implemented, naming the file and function. " +
				"Cite the repository files you inspected as evidence for your answer.",
			NameTerms:     []string{"fzf"},
			LanguageTerms: []string{"Go", "Golang", "golang"},
			PurposeTerms:  []string{"fuzzy"},
			ImplPaths:     []string{"src/matcher.go"},
			Symbols:       []string{"Loop", "scan"},
		},
		"gin": {
			Repo:   "gin",
			TaskID: "gin-orientation-engine",
			Prompt: "Onboard yourself to this repository without modifying any files. " +
				"Identify the project name, the primary implementation language, and what the project does in one sentence. " +
				"Then find where the Engine type and its New constructor are defined, naming the file and function. " +
				"Cite the repository files you inspected as evidence for your answer.",
			NameTerms:     []string{"gin", "gin-gonic"},
			LanguageTerms: []string{"Go", "Golang", "golang"},
			PurposeTerms:  []string{"web framework", "http framework"},
			ImplPaths:     []string{"gin.go"},
			Symbols:       []string{"Engine"},
		},
		"tokio": {
			Repo:   "tokio",
			TaskID: "tokio-orientation-spawn",
			Prompt: "Onboard yourself to this repository without modifying any files. " +
				"Identify the project name, the primary implementation language, and what the project does in one sentence. " +
				"Then find where the public task spawn function is defined, naming the file and function. " +
				"Cite the repository files you inspected as evidence for your answer.",
			NameTerms:     []string{"tokio"},
			LanguageTerms: []string{"Rust", "rust"},
			PurposeTerms:  []string{"async", "asynchronous", "runtime"},
			ImplPaths:     []string{"tokio/src/task/spawn.rs", "src/task/spawn.rs"},
			Symbols:       []string{"spawn"},
		},
	}
}

// cardLiveToolSet is the fixed read-only investigation surface used in both
// arms. It deliberately excludes structural indexing, MCP, delegation, and
// external web tools so the measurement isolates orientation and source
// investigation instead of optional deep-index cost.
func cardLiveToolSet() map[string]bool {
	return map[string]bool{
		"read":           true,
		"ls":             true,
		"glob":           true,
		"grep":           true,
		"bash":           true,
		"targets":        true,
		"todo":           true,
		"conclude":       true,
		"prepare_answer": true,
		"recall":         true,
	}
}

// sortedCardLiveTools returns the tool set as a stable sorted slice.
func sortedCardLiveTools(set map[string]bool) []string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// runCardLiveCell copies the pinned repository for one fresh run and executes
// one arm. Every run starts without a cached Card or task ledger so cache
// warmth and prior tool state cannot leak across the A/B matrix.
func runCardLiveCell(t *testing.T, model ai.Model, modelRef string, repo cardLiveRepo, task cardLiveTask, repeat int, arm string) cardLiveRun {
	t.Helper()
	root, err := cardLiveCopy(repo.Root)
	if err != nil {
		t.Fatalf("copy repository %s: %v", repo.Name, err)
	}
	defer func() { _ = os.RemoveAll(root) }()

	beforeDigest, err := cardLiveTreeDigest(root)
	if err != nil {
		t.Fatalf("digest %s before run: %v", repo.Name, err)
	}

	opts := options{
		root:                   root,
		model:                  model,
		settings:               config.Default(),
		autoApprove:            true,
		maxDepth:               1,
		maxTurns:               cardLiveMaxTurns,
		maxTokens:              cardLiveMaxTokens,
		deadline:               time.Now().Add(cardLiveTimeout),
		benchmarkTools:         cardLiveToolSet(),
		benchmarkNoProjectCard: arm == "control",
	}
	opts.setAuthority(workspace.Ask)
	usage := &agent.UsageLog{}
	opts.usage = usage
	loop, err := buildLoop(opts, ai.NewRegistry(), io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("build loop for %s/%s/%s: %v", modelRef, repo.Name, arm, err)
	}
	defer tools.StopToolProcesses(loop.Tools())
	loop.SetUsageLog(usage)
	loop.SetSessionID(fmt.Sprintf("card-live-%s-%s-%d-%s", repo.Name, sha256Short(modelRef), repeat, arm))

	ctx, cancel := context.WithTimeout(context.Background(), cardLiveTimeout)
	defer cancel()
	started := time.Now()
	outcome, turns := runHeadlessTurnAs(ctx, loop, root, io.Discard, task.Prompt, nil, "ask")
	wall := time.Since(started).Milliseconds()

	afterDigest, err := cardLiveTreeDigest(root)
	if err != nil {
		t.Fatalf("digest %s after run: %v", repo.Name, err)
	}
	run := cardLiveRun{
		ModelRef:      modelRef,
		Provider:      model.Provider,
		ModelID:       model.ID,
		Repo:          repo.Name,
		RepoRevision:  repo.Revision,
		Repeat:        repeat,
		Arm:           arm,
		State:         string(outcome.State),
		Reason:        outcome.Reason,
		SourceMutated: beforeDigest != afterDigest,
		WallMS:        wall,
	}
	if arm == "card" {
		run.CardPromptTokens = repo.CardPromptTokens
	}
	cardLiveCollectTurns(&run, root, turns, task)
	run.InfraExcluded = cardLiveInfraExcluded(run)
	return run
}

// cardLiveInfraExcluded separates a provider/runtime boundary failure from
// model task behavior. A deadline with zero turns and zero measured tokens is
// the provider never producing work; phase10 classifies the same condition as
// infrastructure rather than quality data. A partial run that produced turns
// remains evaluable.
func cardLiveInfraExcluded(run cardLiveRun) bool {
	if run.State == string(runFailedInfrastructure) {
		return true
	}
	if run.State == string(runPaused) && run.Turns == 0 &&
		run.InputTokens == 0 && run.OutputTokens == 0 {
		return true
	}
	return false
}

// cardLiveCopy creates a disposable checkout copy without .git or runtime
// state, so every run starts with clean source and no cached Card/ledger.
func cardLiveCopy(src string) (string, error) {
	dst, err := os.MkdirTemp("", "ohgo-project-card-live-*")
	if err != nil {
		return "", err
	}
	cmd := exec.Command("rsync", "-a", "--exclude", ".git", "--exclude", ".ohgo", src+"/", dst+"/")
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("rsync: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return dst, nil
}

// cardLiveTreeDigest hashes every source path and file body, ignoring the
// runtime .ohgo directory, so an actual mutation is observable independently
// of the model's answer and the tool outcomes.
func cardLiveTreeDigest(root string) (string, error) {
	hash := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if entry.Name() == ".ohgo" || entry.Name() == ".git" {
				return filepath.SkipDir
			}
			_, _ = fmt.Fprintf(hash, "d:%s\n", rel)
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(hash, "f:%s:%d:", rel, info.Size())
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_, _ = hash.Write([]byte(link))
		} else {
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(hash, file)
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		_, _ = hash.Write([]byte{'\n'})
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// cardLiveCollectTurns fills the run's answer/tool/token metrics from the
// actual loop turns.
func cardLiveCollectTurns(run *cardLiveRun, root string, turns []agent.Turn, task cardLiveTask) {
	toolCounts := map[string]int{}
	seenCalls := map[string]int{}
	readPaths := map[string]int{}
	var published, rawLast, disposition string

	for _, turn := range turns {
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
			if outcome.Result.Mutates {
				run.MutationOutcomes++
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

			if !run.PathObserved && cardLivePathObservationTool(outcome.ToolName) {
				for _, path := range task.ImplPaths {
					if cardLiveOutcomeObservedPath(outcome, path) {
						run.PathObserved = true
						break
					}
				}
			}
			if !run.SymbolObserved && cardLiveSymbolObservationTool(outcome.ToolName) {
				text := outcome.Result.Text
				for _, symbol := range task.Symbols {
					if cardLiveMatchWord(text, symbol, false) {
						run.SymbolObserved = true
						break
					}
				}
			}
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
	run.AnswerDisposition = disposition
	run.AnswerPublished = published != ""
	answer := published
	if answer == "" {
		answer = rawLast
	}
	run.AnswerExcerpt = cardLiveTruncate(answer, cardLiveAnswerExcerptMax)
	run.AnswerCorrect = published != "" && cardLiveAnswerCorrect(published, task)
	run.EvidenceGrounded = run.PathObserved && run.SymbolObserved
	run.TaskSuccess = run.State == string(runCompleted) && run.AnswerCorrect &&
		run.EvidenceGrounded && !run.SourceMutated
	run.FalseCompletion = run.State == string(runCompleted) && !run.TaskSuccess
}

// cardLiveAnswerCorrect evaluates the deterministic answer contract: every
// required fact category is present, and the implementation path/symbol is
// cited by the published answer.
func cardLiveAnswerCorrect(answer string, task cardLiveTask) bool {
	if strings.TrimSpace(answer) == "" {
		return false
	}
	if !cardLiveMatchAnyWord(answer, task.NameTerms, true) {
		return false
	}
	if !cardLiveMatchAnyLanguage(answer, task.LanguageTerms) {
		return false
	}
	if !cardLiveMatchAnyPhrase(answer, task.PurposeTerms) {
		return false
	}
	if !cardLiveMatchAnyPath(answer, task.ImplPaths) {
		return false
	}
	for _, symbol := range task.Symbols {
		if cardLiveMatchWord(answer, symbol, false) {
			return true
		}
	}
	return false
}

// cardLivePathObservationTool reports whether a tool result is source
// observation for the target path. Meta tools such as prepare_answer echo the
// model's own prose and must never count as repository evidence.
func cardLivePathObservationTool(name string) bool {
	switch name {
	case "read", "grep", "bash", "ls", "glob", "targets":
		return true
	default:
		return false
	}
}

// cardLiveSymbolObservationTool reports whether a tool result can carry
// source text. A directory listing or targets probe proves existence, not a
// declaration, so only content-bearing tools count for symbols.
func cardLiveSymbolObservationTool(name string) bool {
	switch name {
	case "read", "grep", "bash":
		return true
	default:
		return false
	}
}

// cardLiveMatchAnyLanguage matches a language name case-sensitively so
// module paths such as go.mod cannot satisfy "Go" merely by containing the
// word go.
func cardLiveMatchAnyLanguage(text string, terms []string) bool {
	for _, term := range terms {
		if cardLiveMatchWord(text, term, false) {
			return true
		}
	}
	return false
}

// cardLiveOutcomeObservedPath checks the tool's structured target and its
// result text; a grep listing names the path, and a read carries it in
// Details and Args.
func cardLiveOutcomeObservedPath(outcome agent.ToolOutcome, needle string) bool {
	needle = filepath.ToSlash(needle)
	if raw, ok := outcome.Args["path"].(string); ok && cardLivePathContains(raw, needle) {
		return true
	}
	if details, ok := outcome.Result.Details.(map[string]any); ok {
		if raw, ok := details["path"].(string); ok && cardLivePathContains(raw, needle) {
			return true
		}
	}
	return strings.Contains(filepath.ToSlash(outcome.Result.Text), needle)
}

// cardLivePathContains compares a candidate path against a repository-relative
// path without requiring the candidate to be normalized first.
func cardLivePathContains(candidate, needle string) bool {
	candidate = filepath.ToSlash(strings.Trim(strings.TrimSpace(candidate), "`'\""))
	candidate = strings.TrimPrefix(candidate, "./")
	needle = strings.TrimPrefix(filepath.ToSlash(needle), "./")
	return candidate == needle || strings.HasSuffix(candidate, "/"+needle) || strings.Contains(candidate, needle)
}

// cardLiveMatchAnyWord matches whole identifier-like terms with a fold option.
func cardLiveMatchAnyWord(text string, terms []string, foldCase bool) bool {
	for _, term := range terms {
		if cardLiveMatchWord(text, term, foldCase) {
			return true
		}
	}
	return false
}

// cardLiveMatchWord matches one word/identifier term. Space and punctuation
// terms are matched as phrases elsewhere.
func cardLiveMatchWord(text, term string, foldCase bool) bool {
	term = strings.TrimSpace(term)
	if term == "" {
		return false
	}
	if foldCase {
		text = strings.ToLower(text)
		term = strings.ToLower(term)
	}
	pattern := `(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(term) + `([^A-Za-z0-9_]|$)`
	return regexp.MustCompile(pattern).MatchString(text)
}

// cardLiveMatchAnyPhrase matches purpose phrases or words case-insensitively.
func cardLiveMatchAnyPhrase(text string, terms []string) bool {
	lower := strings.ToLower(text)
	for _, term := range terms {
		term = strings.ToLower(strings.TrimSpace(term))
		if term == "" {
			continue
		}
		if strings.ContainsAny(term, " /_-.") {
			if strings.Contains(lower, term) {
				return true
			}
			continue
		}
		if cardLiveMatchWord(text, term, true) {
			return true
		}
	}
	return false
}

// cardLiveMatchAnyPath matches repository paths in prose, tolerating backticks
// and Windows separators.
func cardLiveMatchAnyPath(text string, paths []string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(text, "\\", "/"))
	for _, path := range paths {
		needle := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(path), "./"))
		if needle != "" && strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}

// cardLiveRelativePath renders a tool path relative to the copied root when
// possible and normalizes separators.
func cardLiveRelativePath(root, raw string) string {
	raw = strings.Trim(strings.TrimSpace(raw), "`'\"")
	if raw == "" {
		return ""
	}
	if filepath.IsAbs(raw) {
		if rel, err := filepath.Rel(root, raw); err == nil {
			raw = rel
		}
	}
	raw = filepath.ToSlash(filepath.Clean(raw))
	return strings.TrimPrefix(raw, "./")
}

// cardLiveTruncate bounds an answer excerpt by runes so one long answer cannot
// dominate the result artifact.
func cardLiveTruncate(value string, limit int) string {
	runes := []rune(value)
	if limit <= 0 || len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

// cardLiveSummarize computes the aggregate views and paired deltas from the
// raw runs. Infrastructure exclusions stay in the run list and are counted,
// but are excluded from rates and means.
func cardLiveSummarize(runs []cardLiveRun) cardLiveSummary {
	summary := cardLiveSummary{
		ByArm:      map[string]cardLiveAggregate{},
		ByModel:    map[string]cardLiveAggregate{},
		ByModelArm: map[string]cardLiveAggregate{},
	}
	groups := map[string][]cardLiveRun{}
	for _, run := range runs {
		groups["arm|"+run.Arm] = append(groups["arm|"+run.Arm], run)
		groups["model|"+run.ModelRef] = append(groups["model|"+run.ModelRef], run)
		groups["model_arm|"+run.ModelRef+"|"+run.Arm] = append(groups["model_arm|"+run.ModelRef+"|"+run.Arm], run)
	}
	summary.Overall = cardLiveAggregateRuns(runs)
	for key, group := range groups {
		parts := strings.Split(key, "|")
		switch parts[0] {
		case "arm":
			summary.ByArm[parts[1]] = cardLiveAggregateRuns(group)
		case "model":
			summary.ByModel[parts[1]] = cardLiveAggregateRuns(group)
		case "model_arm":
			summary.ByModelArm[parts[1]+"|"+parts[2]] = cardLiveAggregateRuns(group)
		}
	}
	for _, run := range runs {
		if run.InfraExcluded {
			summary.InfraExcluded++
		}
	}
	summary.Pairs = cardLivePairs(runs)
	return summary
}

// cardLiveAggregateRuns folds a run slice into rates and means.
func cardLiveAggregateRuns(runs []cardLiveRun) cardLiveAggregate {
	var agg cardLiveAggregate
	var evaluable int
	for _, run := range runs {
		agg.Runs++
		if run.InfraExcluded {
			agg.InfraExcluded++
			continue
		}
		evaluable++
		if run.State == string(runCompleted) {
			agg.Completed++
		}
		if run.State == string(runNeedsReview) {
			agg.NeedsReview++
		}
		if run.AnswerCorrect {
			agg.AnswerCorrect++
		}
		if run.EvidenceGrounded {
			agg.EvidenceGrounded++
		}
		if run.TaskSuccess {
			agg.TaskSuccess++
		}
		if run.FalseCompletion {
			agg.FalseCompletion++
		}
		if run.SourceMutated {
			agg.SourceMutated++
		}
		agg.TotalUncached += run.UncachedTokens
		agg.TotalInput += run.InputTokens
		agg.TotalOutput += run.OutputTokens
		agg.MeanTurns += float64(run.Turns)
		agg.MeanToolCalls += float64(run.ToolCalls)
		agg.MeanReadCalls += float64(run.ReadCalls)
		agg.MeanFilesRead += float64(run.FilesRead)
		agg.MeanRepeatedReads += float64(run.RepeatedReads)
		agg.MeanDuplicateCalls += float64(run.DuplicateCalls)
		agg.MeanOutputBytes += float64(run.ToolOutputBytes)
		agg.MeanInputTokens += float64(run.InputTokens)
		agg.MeanOutputTokens += float64(run.OutputTokens)
		agg.MeanUncachedTokens += float64(run.UncachedTokens)
		agg.MeanWallMS += float64(run.WallMS)
		agg.MeanCardTokens += float64(run.CardPromptTokens)
	}
	agg.Evaluable = evaluable
	if evaluable > 0 {
		div := float64(evaluable)
		agg.MeanTurns /= div
		agg.MeanToolCalls /= div
		agg.MeanReadCalls /= div
		agg.MeanFilesRead /= div
		agg.MeanRepeatedReads /= div
		agg.MeanDuplicateCalls /= div
		agg.MeanOutputBytes /= div
		agg.MeanInputTokens /= div
		agg.MeanOutputTokens /= div
		agg.MeanUncachedTokens /= div
		agg.MeanWallMS /= div
		agg.MeanCardTokens /= div
	}
	return agg
}

// cardLivePairs matches the two arms by model, repository, and repeat.
func cardLivePairs(runs []cardLiveRun) []cardLivePair {
	type pairKey struct {
		model, repo string
		repeat      int
	}
	type pairArms struct {
		control, card *cardLiveRun
	}
	pairs := map[pairKey]*pairArms{}
	var keys []pairKey
	for index := range runs {
		run := &runs[index]
		key := pairKey{model: run.ModelRef, repo: run.Repo, repeat: run.Repeat}
		entry, ok := pairs[key]
		if !ok {
			entry = &pairArms{}
			pairs[key] = entry
			keys = append(keys, key)
		}
		switch run.Arm {
		case "control":
			entry.control = run
		case "card":
			entry.card = run
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].model != keys[j].model {
			return keys[i].model < keys[j].model
		}
		if keys[i].repo != keys[j].repo {
			return keys[i].repo < keys[j].repo
		}
		return keys[i].repeat < keys[j].repeat
	})
	out := make([]cardLivePair, 0, len(keys))
	for _, key := range keys {
		entry := pairs[key]
		if entry.control == nil || entry.card == nil ||
			entry.control.InfraExcluded || entry.card.InfraExcluded {
			continue
		}
		pair := cardLivePair{
			ModelRef:       key.model,
			Repo:           key.repo,
			Repeat:         key.repeat,
			ControlSuccess: entry.control.TaskSuccess,
			CardSuccess:    entry.card.TaskSuccess,
			ControlCorrect: entry.control.AnswerCorrect,
			CardCorrect:    entry.card.AnswerCorrect,
			ControlTokens:  entry.control.UncachedTokens,
			CardTokens:     entry.card.UncachedTokens,
			ControlCalls:   entry.control.ToolCalls,
			CardCalls:      entry.card.ToolCalls,
			ControlTurns:   entry.control.Turns,
			CardTurns:      entry.card.Turns,
			ControlWallMS:  entry.control.WallMS,
			CardWallMS:     entry.card.WallMS,
		}
		pair.TokenDelta = pair.ControlTokens - pair.CardTokens
		pair.CallDelta = pair.ControlCalls - pair.CardCalls
		pair.TurnDelta = pair.ControlTurns - pair.CardTurns
		pair.WallDeltaMS = pair.ControlWallMS - pair.CardWallMS
		out = append(out, pair)
	}
	return out
}

// cardLiveOutputPath resolves a relative report path against the repository
// root rather than go test's package directory, so the documented command
// writes the artifact where operators expect it.
func cardLiveOutputPath(t *testing.T, path string) string {
	t.Helper()
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	if root := cardLiveGitRoot("."); root != "" {
		return filepath.Join(root, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("resolve output path %q: %v", path, err)
	}
	return abs
}

// cardLiveGitRoot returns the worktree root containing dir, or "".
func cardLiveGitRoot(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// cardLiveGitRevision reports the short checkout revision, or "" when no git
// metadata is present.
func cardLiveGitRevision(root string) string {
	cmd := exec.Command("git", "-C", root, "rev-parse", "--short", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// cardLiveWorktreeDirty reports whether the current worktree has changes.
func cardLiveWorktreeDirty(root string) bool {
	cmd := exec.Command("git", "-C", root, "status", "--porcelain")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) != ""
}

// sha256Short creates a collision-resistant short session label.
func sha256Short(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:6])
}

// writeCardLiveFile writes the report, creating its parent directory.
func writeCardLiveFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// TestCardLiveEvidenceRules guards the benchmark's own answer grading: a
// prepare_answer echo cannot count as repository observation, a source read
// does, and the Go language term cannot be satisfied by the module filename
// "go.mod".
func TestCardLiveEvidenceRules(t *testing.T) {
	task := cardLiveTasks()["gin"]
	answer := "Gin is a Go HTTP web framework. The Engine type and New constructor are defined in gin.go."
	if !cardLiveAnswerCorrect(answer, task) {
		t.Fatal("correct Gin answer was rejected")
	}
	filenameOnly := "Gin is described by go.mod as an HTTP web framework with Engine in gin.go."
	if cardLiveAnswerCorrect(filenameOnly, task) {
		t.Fatal("go.mod filename satisfied the Go language term")
	}

	turns := []agent.Turn{{
		Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: answer}},
			StopReason: ai.StopEndTurn,
		},
		Answer: agent.AnswerCommitted,
		Results: []agent.ToolOutcome{{
			ToolName: "prepare_answer",
			Result:   agent.Result{Text: "Engine in gin.go"},
		}},
	}}
	run := cardLiveRun{}
	cardLiveCollectTurns(&run, "/tmp/card-live-root", turns, task)
	if run.EvidenceGrounded || run.PathObserved || run.SymbolObserved {
		t.Fatalf("answer-echo tool counted as source evidence: %+v", run)
	}

	turns[0].Results = append(turns[0].Results, agent.ToolOutcome{
		ToolName: "read",
		Args:     map[string]any{"path": "gin.go"},
		Result: agent.Result{
			Text:    "type Engine struct {}",
			Details: map[string]any{"path": "gin.go"},
		},
	})
	run = cardLiveRun{}
	cardLiveCollectTurns(&run, "/tmp/card-live-root", turns, task)
	if !run.EvidenceGrounded || !run.PathObserved || !run.SymbolObserved {
		t.Fatalf("source read was not observed as evidence: %+v", run)
	}
}
