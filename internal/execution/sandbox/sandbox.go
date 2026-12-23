// Package sandbox launches child processes behind an enforceable filesystem
// boundary.
//
// It exists because the runtime cannot decide whether an arbitrary command
// mutates the workspace by reading its text: a shell can write through a
// redirect, an interpreter, a build tool, or a program the classifier has never
// seen. The authority decision therefore carries a read-only bit, and this
// package turns that bit into an OS boundary instead of a guess.
//
// The boundary is deliberately small. On darwin it is sandbox-exec; on Linux it
// is bubblewrap; on every other platform a sandboxed command is refused rather
// than run unguarded. A missing sandbox is a closed door, not a warning.
//
// ReadOnly denies writes under the workspace root. WriteContainment is the
// opt-in counterpart for writable build commands: it allows writes only inside
// the workspace root and the minimal temporary/build-cache directories a build
// needs, while leaving reads and network access unrestricted.
package sandbox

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

// ErrUnsupported means the platform has no enforceable execution boundary
// (read-only or write containment). Callers must refuse the command rather
// than running it unguarded.
var ErrUnsupported = errors.New("sandbox: read-only execution is unavailable on this platform")

// ErrNoRoot means a sandboxed command was requested without a workspace root to
// protect.
var ErrNoRoot = errors.New("sandbox: read-only execution requires a workspace root")

// cancelGrace bounds how long a killed process may keep its output pipes open.
// It matches the shell escape's own grace period so both execution paths bound
// cancellation the same way.
const cancelGrace = time.Second

// Spec describes one child process.
type Spec struct {
	// Argv is the program and its arguments.
	Argv []string
	// Dir is the child's working directory.
	Dir string
	// Root is the workspace a ReadOnly or WriteContainment boundary
	// protects. It is ignored when neither is set.
	Root string
	// ReadOnly requires that the child cannot write anywhere under Root.
	ReadOnly bool
	// WriteContainment requires that a writable child cannot write outside
	// Root and the documented temporary and build-cache directories. Reads
	// and network access stay unrestricted. It is ignored when ReadOnly is
	// true, because the read-only boundary is stronger.
	WriteContainment bool
}

// Command builds a child process, wrapped in the platform's read-only boundary
// when ReadOnly is set, or in write containment when WriteContainment is set.
//
// A sandboxed request never falls back to an unguarded command. When the
// platform has no usable boundary, Command returns ErrUnsupported and the
// caller must surface a refusal.
func Command(ctx context.Context, spec Spec) (*exec.Cmd, error) {
	if len(spec.Argv) == 0 {
		return nil, errors.New("sandbox: empty argv")
	}
	argv := spec.Argv
	switch {
	case spec.ReadOnly:
		root, err := canonicalRoot(spec.Root)
		if err != nil {
			return nil, err
		}
		argv, err = readOnlyArgv(root, spec.Dir, argv)
		if err != nil {
			return nil, err
		}
	case spec.WriteContainment:
		root, err := canonicalRoot(spec.Root)
		if err != nil {
			return nil, err
		}
		argv, err = containmentArgv(root, spec.Dir, argv)
		if err != nil {
			return nil, err
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = spec.Dir
	return cmd, nil
}

// Configure puts a command in its own process group and installs a cancellation
// that kills the whole tree.
//
// Without this, a cancelled shell can leave its descendants running and holding
// the output pipes open, so the call outlives the cancellation that was meant to
// stop it.
func Configure(cmd *exec.Cmd) {
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return Kill(cmd) }
	cmd.WaitDelay = cancelGrace
}

// Kill terminates a command's process group. It is safe when the process has
// already exited.
func Kill(cmd *exec.Cmd) error {
	return killProcessGroup(cmd)
}

// ReadOnlySupported reports whether this platform can enforce a read-only
// workspace boundary.
func ReadOnlySupported() bool {
	return readOnlySupported()
}

// ContainmentSupported reports whether this platform can enforce write
// containment for a writable command.
func ContainmentSupported() bool {
	return containmentSupported()
}

// canonicalRoot resolves a workspace root to the path the OS will compare
// against. A root-level symlink would otherwise let the profile protect one
// spelling while the command writes through another.
func canonicalRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", ErrNoRoot
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve root %q: %w", root, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve root %q: %w", root, err)
	}
	return resolved, nil
}

// containmentWritableDirs lists the directories a write-contained command may
// still modify: the workspace root plus the minimal temporary and build-cache
// locations a build needs. Every path is resolved to the physical spelling the
// OS compares against, because a symlinked temp directory would otherwise be
// allowed under one spelling and denied under another.
func containmentWritableDirs(root string) []string {
	candidates := []string{root, "/tmp", os.TempDir()}
	if cache, err := os.UserCacheDir(); err == nil {
		candidates = append(candidates, cache)
	}
	for _, env := range []string{"GOCACHE", "GOMODCACHE"} {
		if value := os.Getenv(env); filepath.IsAbs(value) {
			candidates = append(candidates, value)
		}
	}

	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		resolved := candidate
		if eval, err := filepath.EvalSymlinks(candidate); err == nil {
			resolved = eval
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() || seen[resolved] {
			continue
		}
		seen[resolved] = true
		out = append(out, resolved)
	}
	return out
}
