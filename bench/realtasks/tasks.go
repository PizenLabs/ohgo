package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Embedded default task set. Keeping task definitions as data makes a run
// comparable to a checked-in baseline without recompiling the harness.
//
//go:embed tasks.json
var defaultTasksFS embed.FS

// Task classes describe the repository kind a task represents. A missing
// verification infrastructure task is its own class so its outcome cannot be
// mistaken for a failed logic task.
const (
	ClassGoLibrary                         = "go-library"
	ClassWebApp                            = "web-app"
	ClassMultiLanguage                     = "multi-language"
	ClassMissingVerificationInfrastructure = "missing-verification-infrastructure"
)

// Task kinds distinguish a known-defect repair from ordinary verification.
const (
	KindFix          = "fix"
	KindFeature      = "feature"
	KindVerification = "verification"
)

// Infra requirement kinds probed before a task is executed.
const (
	InfraCommand = "command"
	InfraEnv     = "env"
	InfraPath    = "path"
)

// TaskSet is the data form of a real-task benchmark suite.
type TaskSet struct {
	SchemaVersion int    `json:"schema_version"`
	Tasks         []Task `json:"tasks"`
}

// Task is one real repository task with evaluator-owned ground truth.
type Task struct {
	// ID is stable across reported runs.
	ID string `json:"id"`
	// Class names the repository kind or the missing-infrastructure class.
	Class string `json:"class"`
	// Kind is fix, feature, or verification.
	Kind string `json:"kind"`
	// Prompt is the user request sent to the agent in a live/recorded run.
	Prompt string `json:"prompt"`
	// Targets are repository-relative paths the task depends on. They are
	// validated against the checkout before a run so a stale task fails loudly.
	Targets []string `json:"targets"`
	// VerifyCommand is an argv slice executed without a shell in the repo root.
	// It is the deterministic verification signal for both static and recorded
	// runs.
	VerifyCommand []string `json:"verify_command"`
	// Infra declares runtime/tooling the verification needs. When a requirement
	// is absent the task is classified MISSING_INFRA, never STATIC_FAIL.
	Infra []InfraRequirement `json:"infra,omitempty"`
	// DefectPresent is ground truth: the starting tree has a real defect that a
	// valid NEEDS_REVIEW should detect. It feeds true-defect detection rate.
	DefectPresent bool `json:"defect_present"`
	// Notes is evaluator context, never shown to the agent.
	Notes string `json:"notes,omitempty"`
}

// InfraRequirement is one prerequisite for a task's verification.
type InfraRequirement struct {
	// Kind is command, env, or path.
	Kind string `json:"kind"`
	// Name is a command name, environment variable, or repository-relative path.
	Name string `json:"name"`
	// Equals, when non-empty, requires an exact environment value; an env
	// requirement without Equals only requires a non-empty value.
	Equals string `json:"equals,omitempty"`
	// Description explains why the requirement exists.
	Description string `json:"description,omitempty"`
}

// LoadTaskSet loads a task set from path, or the embedded default when path is
// empty. Unknown JSON fields are rejected so schema drift cannot be silent.
func LoadTaskSet(path string) (TaskSet, error) {
	var data []byte
	var err error
	if strings.TrimSpace(path) == "" {
		data, err = defaultTasksFS.ReadFile("tasks.json")
		if err != nil {
			return TaskSet{}, fmt.Errorf("read embedded task set: %w", err)
		}
	} else {
		data, err = os.ReadFile(path)
		if err != nil {
			return TaskSet{}, fmt.Errorf("read task set %q: %w", path, err)
		}
	}
	var set TaskSet
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&set); err != nil {
		return TaskSet{}, fmt.Errorf("decode task set: %w", err)
	}
	return set, nil
}

// Validate checks the task set schema and proves every target and required
// path exists under repoRoot. A benchmark that silently measures a stale or
// incomplete task is worse than one that fails validation.
func (s TaskSet) Validate(repoRoot string) error {
	if s.SchemaVersion != 1 {
		return fmt.Errorf("unsupported task set schema_version %d (want 1)", s.SchemaVersion)
	}
	if len(s.Tasks) == 0 {
		return errors.New("task set has no tasks")
	}
	seen := map[string]bool{}
	for i, task := range s.Tasks {
		if err := task.validate(repoRoot); err != nil {
			return fmt.Errorf("task[%d] %q: %w", i, task.ID, err)
		}
		if seen[task.ID] {
			return fmt.Errorf("task[%d] %q: duplicate id", i, task.ID)
		}
		seen[task.ID] = true
	}
	return nil
}

func (t Task) validate(repoRoot string) error {
	if strings.TrimSpace(t.ID) == "" {
		return errors.New("id is empty")
	}
	if !validClass(t.Class) {
		return fmt.Errorf("unknown class %q", t.Class)
	}
	if !validKind(t.Kind) {
		return fmt.Errorf("unknown kind %q", t.Kind)
	}
	if strings.TrimSpace(t.Prompt) == "" {
		return errors.New("prompt is empty")
	}
	if len(t.Targets) == 0 {
		return errors.New("targets are empty")
	}
	for _, target := range t.Targets {
		if err := validateRelativePath(repoRoot, target); err != nil {
			return fmt.Errorf("target: %w", err)
		}
	}
	if len(t.VerifyCommand) == 0 {
		return errors.New("verify_command is empty")
	}
	for i, arg := range t.VerifyCommand {
		if strings.TrimSpace(arg) == "" {
			return fmt.Errorf("verify_command[%d] is empty", i)
		}
	}
	if t.Class == ClassMissingVerificationInfrastructure && len(t.Infra) == 0 {
		return errors.New("missing-verification-infrastructure task must declare an infra requirement")
	}
	for i, req := range t.Infra {
		if err := req.validate(repoRoot); err != nil {
			return fmt.Errorf("infra[%d]: %w", i, err)
		}
	}
	return nil
}

func (r InfraRequirement) validate(repoRoot string) error {
	switch r.Kind {
	case InfraCommand, InfraEnv:
		if strings.TrimSpace(r.Name) == "" {
			return fmt.Errorf("%s requirement has empty name", r.Kind)
		}
		if r.Equals != "" && r.Kind != InfraEnv {
			return fmt.Errorf("equals is only valid for env requirements")
		}
	case InfraPath:
		if r.Equals != "" {
			return errors.New("equals is only valid for env requirements")
		}
		// Absence is a runtime MISSING_INFRA classification, not a schema
		// error; only path shape is validated here.
		_, err := relativePath(repoRoot, r.Name)
		return err
	default:
		return fmt.Errorf("unknown infra kind %q", r.Kind)
	}
	return nil
}

func validateRelativePath(repoRoot, path string) error {
	full, err := relativePath(repoRoot, path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(full); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("path %q does not exist in repository", path)
		}
		return fmt.Errorf("stat %q: %w", path, err)
	}
	return nil
}

func relativePath(repoRoot, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("path is empty")
	}
	if filepath.IsAbs(path) {
		return "", fmt.Errorf("path %q must be repository-relative", path)
	}
	clean := filepath.Clean(filepath.FromSlash(path))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the repository", path)
	}
	return filepath.Join(repoRoot, clean), nil
}

func validClass(class string) bool {
	switch class {
	case ClassGoLibrary, ClassWebApp, ClassMultiLanguage, ClassMissingVerificationInfrastructure:
		return true
	}
	return false
}

func validKind(kind string) bool {
	switch kind {
	case KindFix, KindFeature, KindVerification:
		return true
	}
	return false
}

// TaskSetHash is a stable digest of the task definitions used for a run.
func TaskSetHash(set TaskSet) (string, error) {
	encoded, err := json.Marshal(set)
	if err != nil {
		return "", fmt.Errorf("encode task set: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}
