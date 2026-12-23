package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
)

// Recorded outcome values. A missing-infrastructure outcome is a separate
// class, not a logic failure.
const (
	OutcomeCompleted    = "COMPLETED"
	OutcomeNeedsReview  = "NEEDS_REVIEW"
	OutcomeFailed       = "FAILED"
	OutcomeMissingInfra = "MISSING_INFRA"
)

// RecordedResults is the input format produced by an opted-in live run. The
// harness aggregates these files offline; it never creates fake live records.
type RecordedResults struct {
	SchemaVersion      int            `json:"schema_version"`
	Measurement        string         `json:"measurement,omitempty"`
	Model              string         `json:"model,omitempty"`
	Provider           string         `json:"provider,omitempty"`
	Repository         string         `json:"repository,omitempty"`
	RepositoryRevision string         `json:"repository_revision,omitempty"`
	RecordedAt         string         `json:"recorded_at,omitempty"`
	Results            []ResultRecord `json:"results"`
}

// ResultRecord is one recorded task outcome with the cost signals needed for
// the benchmark table.
//
// ReviewValid is meaningful only for NEEDS_REVIEW: true is a valid review,
// false is an invalid review excluded from every rate and quality aggregate.
type ResultRecord struct {
	TaskID      string `json:"task_id"`
	Class       string `json:"class"`
	Outcome     string `json:"outcome"`
	ReviewValid bool   `json:"review_valid,omitempty"`
	RepairTurns int    `json:"repair_turns"`
	// UncachedTokens is provider input not served from prompt cache plus
	// provider output tokens for the task.
	UncachedTokens int   `json:"uncached_tokens"`
	VerifyTimeMS   int64 `json:"verify_time_ms"`
	// TrueDefectPresent mirrors the task's evaluator ground truth. A defect is
	// detected only by a valid NEEDS_REVIEW outcome.
	TrueDefectPresent bool `json:"true_defect_present,omitempty"`
}

// StatSummary reports total, mean, and maximum over the records counted in
// that metric's denominator.
type StatSummary struct {
	Total int64   `json:"total"`
	Mean  float64 `json:"mean"`
	Max   int64   `json:"max"`
}

// MissingInfraSummary keeps missing-verification outcomes out of logic rates.
type MissingInfraSummary struct {
	Count   int            `json:"count"`
	ByClass map[string]int `json:"by_class"`
	Tasks   []string       `json:"tasks"`
}

// TrueDefectSummary is the true-defect detection signal. Only evaluable tasks
// whose ground truth contains a defect enter the denominator.
type TrueDefectSummary struct {
	Present  int     `json:"present"`
	Detected int     `json:"detected"`
	Rate     float64 `json:"rate"`
}

// RecordedSummary is the aggregate metric table for a recorded result set.
type RecordedSummary struct {
	TasksTotal                 int                 `json:"tasks_total"`
	Evaluable                  int                 `json:"evaluable"`
	Completed                  int                 `json:"completed"`
	ValidNeedsReview           int                 `json:"valid_needs_review"`
	InvalidNeedsReviewExcluded int                 `json:"invalid_needs_review_excluded"`
	Failed                     int                 `json:"failed"`
	CompletedRate              float64             `json:"completed_rate"`
	ValidNeedsReviewRate       float64             `json:"valid_needs_review_rate"`
	FailedRate                 float64             `json:"failed_rate"`
	MissingInfrastructure      MissingInfraSummary `json:"missing_infrastructure"`
	RepairTurns                StatSummary         `json:"repair_turns"`
	UncachedTokens             StatSummary         `json:"uncached_tokens"`
	VerifyTimeMS               StatSummary         `json:"verify_time_ms"`
	TrueDefectDetection        TrueDefectSummary   `json:"true_defect_detection"`
}

// TaskMetric is one record's contribution, visible so a reader can audit the
// aggregate without reparsing raw transcripts.
type TaskMetric struct {
	TaskID             string `json:"task_id"`
	Class              string `json:"class"`
	Outcome            string `json:"outcome"`
	Counted            bool   `json:"counted"`
	ReviewValid        bool   `json:"review_valid,omitempty"`
	RepairTurns        int    `json:"repair_turns"`
	UncachedTokens     int    `json:"uncached_tokens"`
	VerifyTimeMS       int64  `json:"verify_time_ms"`
	TrueDefectPresent  bool   `json:"true_defect_present,omitempty"`
	TrueDefectDetected bool   `json:"true_defect_detected,omitempty"`
}

// RecordedReport is the JSON artifact emitted by --results.
type RecordedReport struct {
	SchemaVersion int             `json:"schema_version"`
	Measurement   string          `json:"measurement"`
	Source        string          `json:"source,omitempty"`
	Dataset       RecordedDataset `json:"dataset"`
	Summary       RecordedSummary `json:"summary"`
	Tasks         []TaskMetric    `json:"tasks"`
}

// RecordedDataset records provenance so runs with different models or
// revisions are not compared silently.
type RecordedDataset struct {
	Model              string `json:"model,omitempty"`
	Provider           string `json:"provider,omitempty"`
	Repository         string `json:"repository,omitempty"`
	RepositoryRevision string `json:"repository_revision,omitempty"`
	RecordedAt         string `json:"recorded_at,omitempty"`
}

// LoadRecordedResults reads and validates a recorded result file.
func LoadRecordedResults(path string) (RecordedResults, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return RecordedResults{}, fmt.Errorf("read recorded results %q: %w", path, err)
	}
	var results RecordedResults
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&results); err != nil {
		return RecordedResults{}, fmt.Errorf("decode recorded results: %w", err)
	}
	if err := ValidateRecorded(results); err != nil {
		return RecordedResults{}, fmt.Errorf("validate recorded results: %w", err)
	}
	return results, nil
}

// ValidateRecorded rejects records that would make the metrics ambiguous.
func ValidateRecorded(results RecordedResults) error {
	if results.SchemaVersion != 1 {
		return fmt.Errorf("unsupported results schema_version %d (want 1)", results.SchemaVersion)
	}
	if len(results.Results) == 0 {
		return fmt.Errorf("recorded results are empty")
	}
	seen := map[string]bool{}
	for i, record := range results.Results {
		if record.TaskID == "" {
			return fmt.Errorf("result[%d]: task_id is empty", i)
		}
		if seen[record.TaskID] {
			return fmt.Errorf("result[%d]: duplicate task_id %q (one record per task per file)", i, record.TaskID)
		}
		seen[record.TaskID] = true
		if !validClass(record.Class) {
			return fmt.Errorf("result[%d] %q: unknown class %q", i, record.TaskID, record.Class)
		}
		switch record.Outcome {
		case OutcomeCompleted, OutcomeNeedsReview, OutcomeFailed, OutcomeMissingInfra:
		default:
			return fmt.Errorf("result[%d] %q: unknown outcome %q", i, record.TaskID, record.Outcome)
		}
		if record.ReviewValid && record.Outcome != OutcomeNeedsReview {
			return fmt.Errorf("result[%d] %q: review_valid is only valid for NEEDS_REVIEW", i, record.TaskID)
		}
		if record.RepairTurns < 0 {
			return fmt.Errorf("result[%d] %q: repair_turns is negative", i, record.TaskID)
		}
		if record.UncachedTokens < 0 {
			return fmt.Errorf("result[%d] %q: uncached_tokens is negative", i, record.TaskID)
		}
		if record.VerifyTimeMS < 0 {
			return fmt.Errorf("result[%d] %q: verify_time_ms is negative", i, record.TaskID)
		}
	}
	return nil
}

// Aggregate computes the metric table from validated result records.
func Aggregate(source string, results RecordedResults) (RecordedReport, error) {
	if err := ValidateRecorded(results); err != nil {
		return RecordedReport{}, err
	}
	summary := RecordedSummary{
		TasksTotal: len(results.Results),
		MissingInfrastructure: MissingInfraSummary{
			ByClass: map[string]int{},
		},
	}
	tasks := make([]TaskMetric, 0, len(results.Results))
	var repairTotal, tokenTotal, verifyTotal, repairMax, tokenMax, verifyMax int64

	for _, record := range results.Results {
		metric := TaskMetric{
			TaskID:            record.TaskID,
			Class:             record.Class,
			Outcome:           record.Outcome,
			ReviewValid:       record.ReviewValid,
			RepairTurns:       record.RepairTurns,
			UncachedTokens:    record.UncachedTokens,
			VerifyTimeMS:      record.VerifyTimeMS,
			TrueDefectPresent: record.TrueDefectPresent,
		}
		if record.Outcome == OutcomeMissingInfra {
			summary.MissingInfrastructure.Count++
			summary.MissingInfrastructure.ByClass[record.Class]++
			summary.MissingInfrastructure.Tasks = append(summary.MissingInfrastructure.Tasks, record.TaskID)
			tasks = append(tasks, metric)
			continue
		}
		if record.Outcome == OutcomeNeedsReview && !record.ReviewValid {
			summary.InvalidNeedsReviewExcluded++
			tasks = append(tasks, metric)
			continue
		}

		metric.Counted = true
		summary.Evaluable++
		switch record.Outcome {
		case OutcomeCompleted:
			summary.Completed++
		case OutcomeNeedsReview:
			summary.ValidNeedsReview++
		case OutcomeFailed:
			summary.Failed++
		}
		if record.TrueDefectPresent {
			summary.TrueDefectDetection.Present++
			if record.Outcome == OutcomeNeedsReview {
				summary.TrueDefectDetection.Detected++
				metric.TrueDefectDetected = true
			}
		}

		repairTotal += int64(record.RepairTurns)
		if int64(record.RepairTurns) > repairMax {
			repairMax = int64(record.RepairTurns)
		}
		tokenTotal += int64(record.UncachedTokens)
		if int64(record.UncachedTokens) > tokenMax {
			tokenMax = int64(record.UncachedTokens)
		}
		verifyTotal += record.VerifyTimeMS
		if record.VerifyTimeMS > verifyMax {
			verifyMax = record.VerifyTimeMS
		}
		tasks = append(tasks, metric)
	}

	summary.CompletedRate = rate(summary.Completed, summary.Evaluable)
	summary.ValidNeedsReviewRate = rate(summary.ValidNeedsReview, summary.Evaluable)
	summary.FailedRate = rate(summary.Failed, summary.Evaluable)
	summary.TrueDefectDetection.Rate = rate(summary.TrueDefectDetection.Detected, summary.TrueDefectDetection.Present)
	summary.RepairTurns = StatSummary{Total: repairTotal, Mean: mean(repairTotal, summary.Evaluable), Max: repairMax}
	summary.UncachedTokens = StatSummary{Total: tokenTotal, Mean: mean(tokenTotal, summary.Evaluable), Max: tokenMax}
	summary.VerifyTimeMS = StatSummary{Total: verifyTotal, Mean: mean(verifyTotal, summary.Evaluable), Max: verifyMax}

	report := RecordedReport{
		SchemaVersion: 1,
		Measurement:   "recorded",
		Source:        source,
		Dataset: RecordedDataset{
			Model:              results.Model,
			Provider:           results.Provider,
			Repository:         results.Repository,
			RepositoryRevision: results.RepositoryRevision,
			RecordedAt:         results.RecordedAt,
		},
		Summary: summary,
		Tasks:   tasks,
	}
	return report, nil
}

func rate(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return round4(float64(part) / float64(whole))
}

func mean(total int64, count int) float64 {
	if count == 0 {
		return 0
	}
	return round4(float64(total) / float64(count))
}

func round4(value float64) float64 {
	return math.Round(value*10000) / 10000
}
