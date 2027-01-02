package tools

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Repository verifier adapters.
//
// The check tool already discovers commands from ecosystem manifests. Some
// repositories (a static browser game, a CLI, a backend with benchmarks) need
// a suite the manifests cannot express. They declare it in
// <root>/.ohgo/verifiers.json, and the core stays agnostic: it executes the
// declared argv (never a shell string), captures the same status, output, and
// verification evidence as a discovered check, and caps the list.
const (
	// RepoVerifiersDirName and RepoVerifiersFileName locate the project-local
	// verifier definition.
	RepoVerifiersDirName  = ".ohgo"
	RepoVerifiersFileName = "verifiers.json"
	// verifiersMaxFileBytes bounds the definition file.
	verifiersMaxFileBytes = 64 << 10
	// MaxRepoVerifiers bounds the declared adapter count so one project cannot
	// turn a check run into an unbounded sweep.
	MaxRepoVerifiers = 8
	// MaxRepoVerifierArgs bounds one adapter's argv.
	MaxRepoVerifierArgs = 64
)

// RepoVerifier is one repository-defined verification adapter.
type RepoVerifier struct {
	// Name labels the check in results and discovery.
	Name string `json:"name"`
	// Kind selects when the adapter runs: test, static, or build.
	Kind string `json:"kind"`
	// Command is argv, never a shell string.
	Command []string `json:"command"`
	// Dir is the workspace-relative working directory; empty means the root.
	Dir string `json:"dir,omitempty"`
	// TimeoutMS is the per-adapter timeout; zero uses the plan timeout.
	TimeoutMS int `json:"timeoutMs,omitempty"`
}

// repoVerifierFile is the on-disk document shape.
type repoVerifierFile struct {
	Verifiers []RepoVerifier `json:"verifiers"`
}

// RepoVerifiersPath returns the definition path for a workspace root.
func RepoVerifiersPath(root string) string {
	return filepath.Join(root, RepoVerifiersDirName, RepoVerifiersFileName)
}

// LoadRepoVerifiers reads and validates <root>/.ohgo/verifiers.json.
//
// It reports found=false with no error when the file does not exist. A
// malformed or invalid file is an error so check discovery can state that the
// repository's adapters were ignored, rather than silently running an
// ordinary manifest plan.
func LoadRepoVerifiers(root string) ([]RepoVerifier, bool, error) {
	file := RepoVerifiersPath(root)
	raw, err := readCheckFile(file, verifiersMaxFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read %s/%s: %w", RepoVerifiersDirName, RepoVerifiersFileName, err)
	}
	var document repoVerifierFile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return nil, false, fmt.Errorf("parse %s/%s: %w", RepoVerifiersDirName, RepoVerifiersFileName, err)
	}
	if len(document.Verifiers) > MaxRepoVerifiers {
		return nil, false, fmt.Errorf("%s/%s declares %d verifiers; maximum is %d",
			RepoVerifiersDirName, RepoVerifiersFileName, len(document.Verifiers), MaxRepoVerifiers)
	}
	seen := make(map[string]struct{}, len(document.Verifiers))
	out := make([]RepoVerifier, 0, len(document.Verifiers))
	for index, verifier := range document.Verifiers {
		verifier.Name = strings.TrimSpace(verifier.Name)
		if verifier.Name == "" {
			return nil, false, fmt.Errorf("verifier %d has no name", index+1)
		}
		if _, duplicate := seen[verifier.Name]; duplicate {
			return nil, false, fmt.Errorf("verifier name %q is declared twice", verifier.Name)
		}
		seen[verifier.Name] = struct{}{}
		verifier.Kind = strings.ToLower(strings.TrimSpace(verifier.Kind))
		switch checkKind(verifier.Kind) {
		case checkTest, checkStatic, checkBuild:
		default:
			return nil, false, fmt.Errorf("verifier %q has unknown kind %q; use test, static, or build", verifier.Name, verifier.Kind)
		}
		if len(verifier.Command) == 0 {
			return nil, false, fmt.Errorf("verifier %q has no command argv", verifier.Name)
		}
		if len(verifier.Command) > MaxRepoVerifierArgs {
			return nil, false, fmt.Errorf("verifier %q has %d arguments; maximum is %d", verifier.Name, len(verifier.Command), MaxRepoVerifierArgs)
		}
		for _, arg := range verifier.Command {
			if strings.TrimSpace(arg) == "" || strings.ContainsRune(arg, 0) {
				return nil, false, fmt.Errorf("verifier %q has an empty or invalid command argument", verifier.Name)
			}
		}
		verifier.Dir = filepath.ToSlash(filepath.Clean(strings.TrimSpace(verifier.Dir)))
		if verifier.Dir == "." {
			verifier.Dir = ""
		}
		if filepath.IsAbs(verifier.Dir) || verifier.Dir == ".." || strings.HasPrefix(verifier.Dir, "../") {
			return nil, false, fmt.Errorf("verifier %q directory %q must stay inside the workspace", verifier.Name, verifier.Dir)
		}
		if verifier.TimeoutMS != 0 &&
			(verifier.TimeoutMS < 1000 || time.Duration(verifier.TimeoutMS)*time.Millisecond > CheckMaxTimeout) {
			return nil, false, fmt.Errorf("verifier %q timeoutMs must be between 1000 and %d", verifier.Name, CheckMaxTimeout.Milliseconds())
		}
		out = append(out, verifier)
	}
	return out, true, nil
}

// repoVerifierCommands converts the selected adapters into check commands.
// Adapters whose kind was not selected are skipped; an invalid or outside
// directory becomes a plan note rather than an execution.
func repoVerifierCommands(root string, verifiers []RepoVerifier, kinds map[checkKind]bool) ([]checkCommand, []string) {
	var commands []checkCommand
	var notes []string
	for _, verifier := range verifiers {
		kind := checkKind(verifier.Kind)
		if !kinds[kind] {
			continue
		}
		dir := root
		if verifier.Dir != "" {
			dir = filepath.Join(root, filepath.FromSlash(verifier.Dir))
			if !checkDirWithin(root, dir) {
				notes = append(notes, fmt.Sprintf("repository verifier %q was skipped: directory %q is outside the workspace", verifier.Name, verifier.Dir))
				continue
			}
		}
		commands = append(commands, checkCommand{
			kind:    kind,
			name:    "verifier:" + verifier.Name,
			argv:    append([]string(nil), verifier.Command...),
			dir:     dir,
			scope:   "verifier",
			timeout: time.Duration(verifier.TimeoutMS) * time.Millisecond,
		})
	}
	return commands, notes
}

// repoVerifiersSignature returns a short content hash for the verifier
// definition, or empty when the file is absent. It is folded into the check
// VerificationSignature so editing the adapters invalidates a replay.
func repoVerifiersSignature(root string) string {
	raw, err := readCheckFile(RepoVerifiersPath(root), verifiersMaxFileBytes)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum[:8])
}
