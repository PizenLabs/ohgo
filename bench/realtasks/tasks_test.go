package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above test directory")
		}
		dir = parent
	}
}

func TestValidateEmbeddedTaskSet(t *testing.T) {
	set, err := LoadTaskSet("")
	if err != nil {
		t.Fatalf("LoadTaskSet: %v", err)
	}
	if err := set.Validate(repoRoot(t)); err != nil {
		t.Fatalf("embedded task set invalid: %v", err)
	}
	classes := map[string]bool{}
	defects := 0
	for _, task := range set.Tasks {
		classes[task.Class] = true
		if task.DefectPresent {
			defects++
		}
	}
	if !classes[ClassGoLibrary] || !classes[ClassMultiLanguage] || !classes[ClassMissingVerificationInfrastructure] {
		t.Fatalf("task set classes = %v, want go-library, multi-language, and missing-infrastructure coverage", classes)
	}
	if defects == 0 {
		t.Fatal("task set needs at least one real ground-truth defect for true-defect detection")
	}
}

func TestValidateRejectsMissingTarget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "exists.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := TaskSet{SchemaVersion: 1, Tasks: []Task{{
		ID: "stale", Class: ClassGoLibrary, Kind: KindVerification, Prompt: "check",
		Targets: []string{"missing.go"}, VerifyCommand: []string{"true"},
	}}}
	err := set.Validate(root)
	if err == nil || !strings.Contains(err.Error(), "missing.go") {
		t.Fatalf("Validate error = %v, want missing target path", err)
	}
}

func TestValidateRejectsMissingInfraClassWithoutRequirements(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "exists.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := TaskSet{SchemaVersion: 1, Tasks: []Task{{
		ID: "infra", Class: ClassMissingVerificationInfrastructure, Kind: KindVerification, Prompt: "check",
		Targets: []string{"exists.go"}, VerifyCommand: []string{"true"},
	}}}
	if err := set.Validate(root); err == nil {
		t.Fatal("missing-verification-infrastructure task without infra requirement must fail validation")
	}
}

func TestValidateRecordedRejectsUnknownOutcomeAndDuplicateTask(t *testing.T) {
	base := ResultRecord{TaskID: "t1", Class: ClassGoLibrary, Outcome: OutcomeCompleted}
	err := ValidateRecorded(RecordedResults{SchemaVersion: 1, Results: []ResultRecord{{
		TaskID: "t1", Class: ClassGoLibrary, Outcome: "DONE",
	}}})
	if err == nil {
		t.Fatal("unknown outcome must be rejected")
	}
	err = ValidateRecorded(RecordedResults{SchemaVersion: 1, Results: []ResultRecord{base, base}})
	if err == nil {
		t.Fatal("duplicate task_id must be rejected")
	}
	review := base
	review.Outcome = OutcomeNeedsReview
	review.ReviewValid = true
	if err := ValidateRecorded(RecordedResults{SchemaVersion: 1, Results: []ResultRecord{review}}); err != nil {
		t.Fatalf("valid NEEDS_REVIEW rejected: %v", err)
	}
	completedWithReview := base
	completedWithReview.ReviewValid = true
	if err := ValidateRecorded(RecordedResults{SchemaVersion: 1, Results: []ResultRecord{completedWithReview}}); err == nil {
		t.Fatal("review_valid on COMPLETED must be rejected")
	}
}
