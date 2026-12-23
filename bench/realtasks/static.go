package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Static outcomes are the deterministic local verification result, distinct
// from recorded agent outcomes. A missing tool or runtime is MISSING_INFRA and
// never STATIC_FAIL.
const (
	StaticPass         = "STATIC_PASS"
	StaticFail         = "STATIC_FAIL"
	StaticMissingInfra = "MISSING_INFRA"
)

// StaticTaskResult is one locally executed verification result.
type StaticTaskResult struct {
	TaskID       string   `json:"task_id"`
	Class        string   `json:"class"`
	Kind         string   `json:"kind"`
	Command      []string `json:"verify_command"`
	Outcome      string   `json:"outcome"`
	ExitCode     int      `json:"exit_code"`
	VerifyTimeMS int64    `json:"verify_time_ms"`
	MissingInfra []string `json:"missing_infra,omitempty"`
	Output       string   `json:"output,omitempty"`
}

// StaticSummary aggregates locally measured static outcomes.
type StaticSummary struct {
	TasksTotal            int         `json:"tasks_total"`
	Passed                int         `json:"passed"`
	Failed                int         `json:"failed"`
	MissingInfrastructure int         `json:"missing_infrastructure"`
	VerifyTimeMS          StatSummary `json:"verify_time_ms"`
}

// StaticBaseline is the JSON artifact written by --static.
type StaticBaseline struct {
	SchemaVersion int                `json:"schema_version"`
	Measurement   string             `json:"measurement"`
	Source        string             `json:"source"`
	TaskSetHash   string             `json:"task_set_hash"`
	Tasks         []StaticTaskResult `json:"tasks"`
	Summary       StaticSummary      `json:"summary"`
}

// commandResult is the injected command seam. StartErr means the process could
// not be started (for example the executable is absent), which is missing
// infrastructure; a non-zero ExitCode is a real verification failure.
type commandResult struct {
	ExitCode int
	Output   string
	Duration time.Duration
	StartErr error
}

type staticDeps struct {
	run      func(ctx context.Context, dir string, args []string) commandResult
	lookPath func(name string) (string, error)
	getenv   func(key string) string
	exists   func(path string) bool
}

func defaultStaticDeps() staticDeps {
	return staticDeps{
		run:      runCommand,
		lookPath: exec.LookPath,
		getenv:   os.Getenv,
		exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
	}
}

// runCommand executes argv without a shell and measures wall time locally.
func runCommand(ctx context.Context, dir string, args []string) commandResult {
	start := time.Now()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	duration := time.Since(start)
	if err == nil {
		return commandResult{ExitCode: 0, Output: string(output), Duration: duration}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return commandResult{ExitCode: exitErr.ExitCode(), Output: string(output), Duration: duration}
	}
	return commandResult{ExitCode: -1, Output: string(output), Duration: duration, StartErr: err}
}

// RunStatic validates and executes every task's verification locally. It makes
// no network calls and requires no provider credentials.
func RunStatic(ctx context.Context, repoRoot string, set TaskSet, deps staticDeps) (StaticBaseline, error) {
	if err := set.Validate(repoRoot); err != nil {
		return StaticBaseline{}, err
	}
	if deps.run == nil || deps.lookPath == nil || deps.getenv == nil || deps.exists == nil {
		return StaticBaseline{}, errors.New("static dependencies are incomplete")
	}
	hash, err := TaskSetHash(set)
	if err != nil {
		return StaticBaseline{}, err
	}
	baseline := StaticBaseline{
		SchemaVersion: 1,
		Measurement:   "measured",
		Source:        "local-static",
		TaskSetHash:   hash,
		Tasks:         make([]StaticTaskResult, 0, len(set.Tasks)),
	}
	var verifyTotal, verifyMax int64
	var executed int
	for _, task := range set.Tasks {
		result := staticTask(ctx, repoRoot, task, deps)
		baseline.Tasks = append(baseline.Tasks, result)
		switch result.Outcome {
		case StaticPass:
			baseline.Summary.Passed++
		case StaticFail:
			baseline.Summary.Failed++
		case StaticMissingInfra:
			baseline.Summary.MissingInfrastructure++
			continue
		}
		executed++
		verifyTotal += result.VerifyTimeMS
		if result.VerifyTimeMS > verifyMax {
			verifyMax = result.VerifyTimeMS
		}
	}
	baseline.Summary.TasksTotal = len(set.Tasks)
	baseline.Summary.VerifyTimeMS = StatSummary{
		Total: verifyTotal,
		Mean:  mean(verifyTotal, executed),
		Max:   verifyMax,
	}
	return baseline, nil
}

func staticTask(ctx context.Context, repoRoot string, task Task, deps staticDeps) StaticTaskResult {
	result := StaticTaskResult{
		TaskID:  task.ID,
		Class:   task.Class,
		Kind:    task.Kind,
		Command: append([]string(nil), task.VerifyCommand...),
	}
	missing := missingInfra(repoRoot, task, deps)
	if len(missing) > 0 {
		result.Outcome = StaticMissingInfra
		result.ExitCode = -1
		result.MissingInfra = missing
		return result
	}
	outcome := deps.run(ctx, repoRoot, task.VerifyCommand)
	result.ExitCode = outcome.ExitCode
	result.Output = boundOutput(outcome.Output, 2000)
	if outcome.StartErr != nil {
		result.Outcome = StaticMissingInfra
		result.ExitCode = -1
		result.VerifyTimeMS = 0
		result.MissingInfra = []string{fmt.Sprintf("verify command unavailable: %v", outcome.StartErr)}
		return result
	}
	result.VerifyTimeMS = outcome.Duration.Milliseconds()
	if outcome.ExitCode == 0 {
		result.Outcome = StaticPass
	} else {
		result.Outcome = StaticFail
	}
	return result
}

func missingInfra(repoRoot string, task Task, deps staticDeps) []string {
	var missing []string
	for _, req := range task.Infra {
		switch req.Kind {
		case InfraCommand:
			if _, err := deps.lookPath(req.Name); err != nil {
				missing = append(missing, fmt.Sprintf("required command %q not found", req.Name))
			}
		case InfraEnv:
			value := deps.getenv(req.Name)
			if req.Equals != "" {
				if value != req.Equals {
					missing = append(missing, fmt.Sprintf("environment %s=%q required", req.Name, req.Equals))
				}
			} else if strings.TrimSpace(value) == "" {
				missing = append(missing, fmt.Sprintf("environment %s is not set", req.Name))
			}
		case InfraPath:
			path := filepath.Join(repoRoot, filepath.FromSlash(req.Name))
			if !deps.exists(path) {
				missing = append(missing, fmt.Sprintf("required path %q not found", req.Name))
			}
		}
	}
	return missing
}

// boundOutput keeps failure diagnostics while bounding artifact size. The tail
// is kept because compiler and test failures end with the failing assertion.
func boundOutput(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return "…" + text[len(text)-limit:]
}
