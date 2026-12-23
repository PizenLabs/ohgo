package main

import (
	"math"
	"testing"
)

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.0001 {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func TestAggregateExcludesInvalidNeedsReviewFromRates(t *testing.T) {
	results := RecordedResults{SchemaVersion: 1, Results: []ResultRecord{
		{TaskID: "complete", Class: ClassGoLibrary, Outcome: OutcomeCompleted},
		{TaskID: "valid-review", Class: ClassGoLibrary, Outcome: OutcomeNeedsReview, ReviewValid: true},
		{TaskID: "invalid-review", Class: ClassGoLibrary, Outcome: OutcomeNeedsReview, ReviewValid: false},
		{TaskID: "failed", Class: ClassGoLibrary, Outcome: OutcomeFailed},
	}}
	report, err := Aggregate("test.json", results)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	s := report.Summary
	if s.Evaluable != 3 || s.Completed != 1 || s.ValidNeedsReview != 1 || s.Failed != 1 {
		t.Fatalf("counts = %+v, want evaluable=3 completed=1 valid-review=1 failed=1", s)
	}
	if s.InvalidNeedsReviewExcluded != 1 {
		t.Fatalf("invalid_reviews_excluded = %d, want 1", s.InvalidNeedsReviewExcluded)
	}
	near(t, "completed_rate", s.CompletedRate, 1.0/3.0)
	near(t, "valid_needs_review_rate", s.ValidNeedsReviewRate, 1.0/3.0)
	near(t, "failed_rate", s.FailedRate, 1.0/3.0)
	invalid := report.Tasks[2]
	if invalid.Counted {
		t.Fatal("invalid NEEDS_REVIEW record must not be counted")
	}
}

func TestAggregateRepairTurnsAndUncachedTokensExcludeUncounted(t *testing.T) {
	results := RecordedResults{SchemaVersion: 1, Results: []ResultRecord{
		{TaskID: "a", Class: ClassGoLibrary, Outcome: OutcomeCompleted, RepairTurns: 2, UncachedTokens: 1000},
		{TaskID: "b", Class: ClassGoLibrary, Outcome: OutcomeFailed, RepairTurns: 4, UncachedTokens: 3000},
		{TaskID: "invalid", Class: ClassGoLibrary, Outcome: OutcomeNeedsReview, ReviewValid: false, RepairTurns: 9, UncachedTokens: 9999},
		{TaskID: "infra", Class: ClassMissingVerificationInfrastructure, Outcome: OutcomeMissingInfra, RepairTurns: 7, UncachedTokens: 7777},
	}}
	report, err := Aggregate("test.json", results)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	s := report.Summary
	if s.RepairTurns.Total != 6 || s.RepairTurns.Max != 4 {
		t.Fatalf("repair turns = %+v, want total=6 max=4", s.RepairTurns)
	}
	near(t, "repair_turns.mean", s.RepairTurns.Mean, 3)
	if s.UncachedTokens.Total != 4000 || s.UncachedTokens.Max != 3000 {
		t.Fatalf("uncached tokens = %+v, want total=4000 max=3000", s.UncachedTokens)
	}
	near(t, "uncached_tokens.mean", s.UncachedTokens.Mean, 2000)
}

func TestAggregateVerifyTime(t *testing.T) {
	results := RecordedResults{SchemaVersion: 1, Results: []ResultRecord{
		{TaskID: "a", Class: ClassGoLibrary, Outcome: OutcomeCompleted, VerifyTimeMS: 100},
		{TaskID: "b", Class: ClassGoLibrary, Outcome: OutcomeNeedsReview, ReviewValid: true, VerifyTimeMS: 340},
	}}
	report, err := Aggregate("test.json", results)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	s := report.Summary.VerifyTimeMS
	if s.Total != 440 || s.Max != 340 {
		t.Fatalf("verify time = %+v, want total=440 max=340", s)
	}
	near(t, "verify_time.mean", s.Mean, 220)
}

func TestAggregateTrueDefectDetectionUsesValidNeedsReviewOnly(t *testing.T) {
	results := RecordedResults{SchemaVersion: 1, Results: []ResultRecord{
		{TaskID: "detected", Class: ClassGoLibrary, Outcome: OutcomeNeedsReview, ReviewValid: true, TrueDefectPresent: true},
		{TaskID: "missed", Class: ClassGoLibrary, Outcome: OutcomeCompleted, TrueDefectPresent: true},
		{TaskID: "invalid-review", Class: ClassGoLibrary, Outcome: OutcomeNeedsReview, ReviewValid: false, TrueDefectPresent: true},
		{TaskID: "no-defect", Class: ClassGoLibrary, Outcome: OutcomeNeedsReview, ReviewValid: true, TrueDefectPresent: false},
	}}
	report, err := Aggregate("test.json", results)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	detect := report.Summary.TrueDefectDetection
	if detect.Present != 2 || detect.Detected != 1 {
		t.Fatalf("true defects = %+v, want present=2 detected=1", detect)
	}
	near(t, "true_defect_detection.rate", detect.Rate, 0.5)
	if !report.Tasks[0].TrueDefectDetected || report.Tasks[1].TrueDefectDetected {
		t.Fatalf("task detection flags = %+v", report.Tasks[:2])
	}
}

func TestAggregateSeparatesMissingInfrastructureFromLogicErrors(t *testing.T) {
	results := RecordedResults{SchemaVersion: 1, Results: []ResultRecord{
		{TaskID: "logic-fail", Class: ClassGoLibrary, Outcome: OutcomeFailed},
		{TaskID: "infra", Class: ClassMissingVerificationInfrastructure, Outcome: OutcomeMissingInfra},
		{TaskID: "infra-multi", Class: ClassMultiLanguage, Outcome: OutcomeMissingInfra},
	}}
	report, err := Aggregate("test.json", results)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	s := report.Summary
	if s.Evaluable != 1 || s.Failed != 1 {
		t.Fatalf("logic counts = %+v, want one evaluable failed task", s)
	}
	if s.MissingInfrastructure.Count != 2 || s.MissingInfrastructure.ByClass[ClassMissingVerificationInfrastructure] != 1 || s.MissingInfrastructure.ByClass[ClassMultiLanguage] != 1 {
		t.Fatalf("missing infrastructure = %+v", s.MissingInfrastructure)
	}
	near(t, "failed_rate", s.FailedRate, 1)
	if report.Tasks[1].Counted || report.Tasks[2].Counted {
		t.Fatal("missing-infrastructure records must not be counted as logic outcomes")
	}
}
