// Command realtasks is the offline-first harness for real repository tasks.
//
// It owns the task-set schema, deterministic local verification (--static),
// recorded live-result aggregation (--results), and baseline JSON output.
// Tests and default runs make no network calls and need no provider keys.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultStaticOut = "docs/benchmarks/results/realtasks-static.json"

func main() {
	repo := flag.String("repo", ".", "repository root used to validate target paths and run verification")
	tasksPath := flag.String("tasks", "", "task set JSON path (default: embedded tasks.json)")
	dryRun := flag.Bool("dry-run", false, "validate the task set and target paths without executing anything")
	static := flag.Bool("static", false, "run deterministic local verification and emit a measured static baseline")
	resultsPath := flag.String("results", "", "recorded live result JSON to aggregate offline")
	out := flag.String("out", "", "output JSON path (static default: "+defaultStaticOut+"; results: optional)")
	timeout := flag.Duration("timeout", 5*time.Minute, "per-task verification timeout")
	flag.Parse()

	modes := 0
	if *dryRun {
		modes++
	}
	if *static {
		modes++
	}
	if *resultsPath != "" {
		modes++
	}
	if modes == 0 {
		fmt.Fprintln(os.Stderr, "realtasks: choose one of --dry-run, --static, or --results")
		os.Exit(2)
	}
	if modes > 1 {
		fmt.Fprintln(os.Stderr, "realtasks: --dry-run, --static, and --results are mutually exclusive")
		os.Exit(2)
	}

	switch {
	case *dryRun:
		if err := dryRunTasks(*repo, *tasksPath); err != nil {
			fatal("%v", err)
		}
	case *static:
		if err := runStaticCLI(*repo, *tasksPath, *out, *timeout); err != nil {
			fatal("%v", err)
		}
	case *resultsPath != "":
		if err := runResultsCLI(*repo, *tasksPath, *resultsPath, *out); err != nil {
			fatal("%v", err)
		}
	}
}

func dryRunTasks(repoRoot, tasksPath string) error {
	set, err := LoadTaskSet(tasksPath)
	if err != nil {
		return err
	}
	if err := set.Validate(repoRoot); err != nil {
		return err
	}
	for _, task := range set.Tasks {
		fmt.Printf("%-34s %-38s %-12s targets=%d\n", task.ID, task.Class, task.Kind, len(task.Targets))
	}
	fmt.Fprintf(os.Stderr, "dry run: validated %d tasks; no commands executed\n", len(set.Tasks))
	return nil
}

func runStaticCLI(repoRoot, tasksPath, out string, timeout time.Duration) error {
	set, err := LoadTaskSet(tasksPath)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	baseline, err := RunStatic(ctx, repoRoot, set, defaultStaticDeps())
	if err != nil {
		return err
	}
	target := out
	if target == "" {
		target = defaultStaticOut
	}
	if err := writeJSON(target, baseline); err != nil {
		return err
	}
	printStaticTable(baseline)
	fmt.Printf("wrote %s (measurement=measured source=local-static)\n", target)
	return nil
}

func runResultsCLI(repoRoot, tasksPath, resultsPath, out string) error {
	// The recorded file carries class per record, but validating the task set
	// catches a mistaken --tasks/--repo pairing before reading outcomes.
	if tasksPath != "" || repoRoot != "." {
		set, err := LoadTaskSet(tasksPath)
		if err != nil {
			return err
		}
		if err := set.Validate(repoRoot); err != nil {
			return err
		}
	}
	results, err := LoadRecordedResults(resultsPath)
	if err != nil {
		return err
	}
	report, err := Aggregate(resultsPath, results)
	if err != nil {
		return err
	}
	if out == "" {
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fmt.Errorf("encode report: %w", err)
		}
		fmt.Println(string(encoded))
		return nil
	}
	if err := writeJSON(out, report); err != nil {
		return err
	}
	printRecordedSummary(report.Summary)
	fmt.Printf("wrote %s (measurement=recorded)\n", out)
	return nil
}

func printStaticTable(baseline StaticBaseline) {
	fmt.Printf("%-34s %-38s %-12s %8s\n", "TASK", "CLASS", "OUTCOME", "VERIFY_MS")
	for _, task := range baseline.Tasks {
		fmt.Printf("%-34s %-38s %-12s %8d\n", task.TaskID, task.Class, task.Outcome, task.VerifyTimeMS)
		if len(task.MissingInfra) > 0 {
			fmt.Printf("    missing infra: %s\n", strings.Join(task.MissingInfra, "; "))
		}
	}
	summary := baseline.Summary
	fmt.Printf("tasks=%d passed=%d failed=%d missing_infra=%d verify_total_ms=%d verify_mean_ms=%.2f\n",
		summary.TasksTotal, summary.Passed, summary.Failed, summary.MissingInfrastructure,
		summary.VerifyTimeMS.Total, summary.VerifyTimeMS.Mean)
}

func printRecordedSummary(summary RecordedSummary) {
	fmt.Printf("tasks=%d evaluable=%d completed=%d valid_needs_review=%d invalid_reviews_excluded=%d failed=%d missing_infra=%d\n",
		summary.TasksTotal, summary.Evaluable, summary.Completed, summary.ValidNeedsReview,
		summary.InvalidNeedsReviewExcluded, summary.Failed, summary.MissingInfrastructure.Count)
	fmt.Printf("completed_rate=%.4f valid_needs_review_rate=%.4f failed_rate=%.4f true_defect_detection_rate=%.4f\n",
		summary.CompletedRate, summary.ValidNeedsReviewRate, summary.FailedRate, summary.TrueDefectDetection.Rate)
	fmt.Printf("repair_turns_total=%d uncached_tokens_mean=%.2f verify_time_ms_mean=%.2f\n",
		summary.RepairTurns.Total, summary.UncachedTokens.Mean, summary.VerifyTimeMS.Mean)
}

func writeJSON(path string, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	encoded = append(encoded, '\n')
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create output directory %q: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "realtasks: "+format+"\n", args...)
	os.Exit(1)
}
