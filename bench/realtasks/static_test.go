package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStaticRunnerMeasuresAndSeparatesMissingInfrastructure(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set := TaskSet{SchemaVersion: 1, Tasks: []Task{
		{
			ID: "pass", Class: ClassGoLibrary, Kind: KindVerification, Prompt: "p",
			Targets: []string{"a.go"}, VerifyCommand: []string{"verify-pass"},
		},
		{
			ID: "fail", Class: ClassGoLibrary, Kind: KindFix, Prompt: "f",
			Targets: []string{"a.go"}, VerifyCommand: []string{"verify-fail"},
		},
		{
			ID: "missing-env", Class: ClassMissingVerificationInfrastructure, Kind: KindVerification, Prompt: "m",
			Targets: []string{"b.go"}, VerifyCommand: []string{"verify-pass"},
			Infra: []InfraRequirement{{Kind: InfraEnv, Name: "OHGO_LIVE", Equals: "1"}},
		},
		{
			ID: "missing-command", Class: ClassMultiLanguage, Kind: KindVerification, Prompt: "m",
			Targets: []string{"b.go"}, VerifyCommand: []string{"verify-pass"},
			Infra: []InfraRequirement{{Kind: InfraCommand, Name: "absent-runtime"}},
		},
		{
			ID: "missing-executable", Class: ClassGoLibrary, Kind: KindVerification, Prompt: "m",
			Targets: []string{"b.go"}, VerifyCommand: []string{"absent-binary"},
		},
	}}
	executed := map[string]int{}
	deps := staticDeps{
		run: func(_ context.Context, dir string, args []string) commandResult {
			executed[args[0]]++
			switch args[0] {
			case "verify-pass":
				return commandResult{ExitCode: 0, Duration: 42 * time.Millisecond}
			case "verify-fail":
				return commandResult{ExitCode: 1, Output: "test failed", Duration: 17 * time.Millisecond}
			case "absent-binary":
				return commandResult{ExitCode: -1, StartErr: errors.New("executable not found")}
			}
			t.Fatalf("unexpected command %q", args[0])
			return commandResult{}
		},
		lookPath: func(name string) (string, error) {
			if name == "absent-runtime" {
				return "", errors.New("not found")
			}
			return "/bin/" + name, nil
		},
		getenv: func(key string) string { return "" },
		exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
	}

	baseline, err := RunStatic(context.Background(), root, set, deps)
	if err != nil {
		t.Fatalf("RunStatic: %v", err)
	}
	want := []string{StaticPass, StaticFail, StaticMissingInfra, StaticMissingInfra, StaticMissingInfra}
	for i, outcome := range want {
		if baseline.Tasks[i].Outcome != outcome {
			t.Fatalf("task %s outcome = %q, want %q (%+v)", baseline.Tasks[i].TaskID, baseline.Tasks[i].Outcome, outcome, baseline.Tasks[i])
		}
	}
	if baseline.Tasks[0].VerifyTimeMS != 42 || baseline.Tasks[1].VerifyTimeMS != 17 {
		t.Fatalf("verify times = %d, %d", baseline.Tasks[0].VerifyTimeMS, baseline.Tasks[1].VerifyTimeMS)
	}
	if baseline.Tasks[3].Class != ClassMultiLanguage {
		t.Fatalf("class = %q", baseline.Tasks[3].Class)
	}
	if baseline.Tasks[2].VerifyTimeMS != 0 || baseline.Tasks[4].VerifyTimeMS != 0 {
		t.Fatal("missing-infrastructure tasks must not record verification time")
	}
	if executed["verify-pass"] != 1 {
		t.Fatalf("verify-pass executions = %d, want 1 (infra-gated tasks must not execute)", executed["verify-pass"])
	}
	summary := baseline.Summary
	if summary.TasksTotal != 5 || summary.Passed != 1 || summary.Failed != 1 || summary.MissingInfrastructure != 3 {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.VerifyTimeMS.Total != 59 || summary.VerifyTimeMS.Max != 42 {
		t.Fatalf("verify summary = %+v", summary.VerifyTimeMS)
	}
	if got := summary.VerifyTimeMS.Mean; got < 29.49 || got > 29.51 {
		t.Fatalf("verify mean = %v, want 29.5", got)
	}
}

func TestStaticPathInfraRequirement(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := TaskSet{SchemaVersion: 1, Tasks: []Task{{
		ID: "needs-path", Class: ClassMissingVerificationInfrastructure, Kind: KindVerification, Prompt: "p",
		Targets: []string{"a.go"}, VerifyCommand: []string{"run"},
		Infra: []InfraRequirement{{Kind: InfraPath, Name: "missing/harness"}},
	}}}
	ran := false
	deps := staticDeps{
		run:      func(context.Context, string, []string) commandResult { ran = true; return commandResult{} },
		lookPath: func(string) (string, error) { return "", nil },
		getenv:   func(string) string { return "" },
		exists:   func(path string) bool { _, err := os.Stat(path); return err == nil },
	}
	baseline, err := RunStatic(context.Background(), root, set, deps)
	if err != nil {
		t.Fatalf("RunStatic: %v", err)
	}
	if ran {
		t.Fatal("task with missing path infrastructure must not execute")
	}
	if baseline.Tasks[0].Outcome != StaticMissingInfra {
		t.Fatalf("outcome = %q, want %q", baseline.Tasks[0].Outcome, StaticMissingInfra)
	}
}
