// Package agenttx integrates OHGO's shell execution with the external
// `agent-tx` (`tx`) CLI.
//
// It invokes `tx run --json`, parses the schema_version 1 receipt, and reads
// the captured stdout/stderr logs from the transaction directory. The receipt
// is the only source of truth for the command exit status, timeout, and the
// files the transaction changed. A receipt that cannot be decoded or has an
// unknown schema is an error, never a successful empty result.
package agenttx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// ReceiptSchemaVersion is the only receipt contract this adapter accepts.
const ReceiptSchemaVersion = 1

// Config is the opt-in agent-tx settings resolved by the CLI. Disabled means
// the shell tool keeps its historical direct execution path.
type Config struct {
	Enabled bool
	Binary  string
	Policy  string
	Backend string
}

// Spec describes one shell command to run through `tx run --json`.
type Spec struct {
	// Root is the workspace root; it becomes the tx transaction root and the
	// process working directory.
	Root string
	// Dir is the command's requested working directory inside Root. The tx
	// shadow root is Root, so a subdirectory is entered with `cd`.
	Dir string
	// Command is the shell command passed to `sh -c`.
	Command string
	// Env, when non-empty, is the complete child environment for tx itself.
	Env []string
	// Timeout is the OHGO per-command bound. It is passed to tx as whole
	// seconds; the caller's context still bounds the waiting process.
	Timeout time.Duration
	// ReadOnly runs the transaction ephemerally: writes stay in the shadow and
	// are discarded on exit, so the host workspace is unchanged.
	ReadOnly bool
}

// FileChange is one changed file from a receipt.
type FileChange struct {
	Path         string `json:"path"`
	Op           string `json:"op"`
	SHA256Before string `json:"sha256_before,omitempty"`
	SHA256After  string `json:"sha256_after,omitempty"`
}

// Receipt is the agent-tx receipt.json contract (schema_version 1).
type Receipt struct {
	SchemaVersion int          `json:"schema_version"`
	TxID          string       `json:"tx_id"`
	Seq           int          `json:"seq"`
	Backend       string       `json:"backend"`
	Command       []string     `json:"command"`
	CwdRel        string       `json:"cwd_rel"`
	RiskTier      string       `json:"risk_tier"`
	Decision      string       `json:"decision"`
	ExitCode      int          `json:"exit_code"`
	TimedOut      bool         `json:"timed_out"`
	DurationMS    int64        `json:"duration_ms"`
	ChangedFiles  []FileChange `json:"changed_files"`
	StdoutPath    string       `json:"stdout_path"`
	StderrPath    string       `json:"stderr_path"`
	Truncated     bool         `json:"truncated"`
}

// Result is the decoded transaction outcome plus the child output logs.
type Result struct {
	Receipt     Receipt
	Stdout      []byte
	Stderr      []byte
	CliExitCode int
	Duration    time.Duration
}

// Run executes spec through `tx run --json` and returns its receipt and logs.
//
// A non-zero tx exit is not a Go error when a receipt was emitted: the receipt
// carries the child exit code and decision, and the caller decides how to
// report it. A missing or malformed receipt is always an error.
func Run(ctx context.Context, cfg Config, spec Spec) (Result, error) {
	result := Result{CliExitCode: -1}
	if !cfg.Enabled {
		return result, errors.New("agent-tx: integration is not enabled")
	}
	if strings.TrimSpace(spec.Root) == "" {
		return result, errors.New("agent-tx: workspace root is required")
	}
	if strings.TrimSpace(spec.Command) == "" {
		return result, errors.New("agent-tx: command is required")
	}

	command, err := commandInDir(spec.Root, spec.Dir, spec.Command)
	if err != nil {
		return result, err
	}
	binary := strings.TrimSpace(cfg.Binary)
	if binary == "" {
		binary = "tx"
	}
	args := []string{"run", "--json"}
	if spec.ReadOnly {
		args = append(args, "--ephemeral")
	} else {
		args = append(args, "--auto-commit")
	}
	if policy := strings.TrimSpace(cfg.Policy); policy != "" {
		args = append(args, "--policy", policy)
	}
	if backend := strings.TrimSpace(cfg.Backend); backend != "" {
		args = append(args, "--backend", backend)
	}
	if spec.Timeout > 0 {
		args = append(args, "--timeout-sec", strconv.FormatUint(timeoutSeconds(spec.Timeout), 10))
	}
	args = append(args, "--", "sh", "-c", command)

	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = spec.Root
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	sandbox.Configure(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	started := time.Now()
	runErr := cmd.Run()
	result.Duration = time.Since(started)

	if err := ctx.Err(); err != nil {
		return result, fmt.Errorf("agent-tx: %w", err)
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return result, fmt.Errorf("agent-tx: run %s: %w", binary, runErr)
		}
		result.CliExitCode = exitErr.ExitCode()
	} else {
		result.CliExitCode = 0
	}

	var receipt Receipt
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return result, fmt.Errorf("agent-tx: decode receipt (exit %d): %s", result.CliExitCode, bound(detail, 500))
	}
	if receipt.SchemaVersion != ReceiptSchemaVersion {
		return result, fmt.Errorf("agent-tx: unsupported receipt schema_version %d (want %d)",
			receipt.SchemaVersion, ReceiptSchemaVersion)
	}
	if err := validTxID(receipt.TxID); err != nil {
		return result, err
	}
	result.Receipt = receipt

	txDir := filepath.Join(spec.Root, ".agent-tx", receipt.TxID)
	if receipt.StdoutPath != "" {
		data, err := readLog(txDir, receipt.StdoutPath)
		if err != nil {
			return result, err
		}
		result.Stdout = data
	}
	if receipt.StderrPath != "" {
		data, err := readLog(txDir, receipt.StderrPath)
		if err != nil {
			return result, err
		}
		result.Stderr = data
	}
	return result, nil
}

func timeoutSeconds(timeout time.Duration) uint64 {
	seconds := uint64((timeout + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return seconds
}

// commandInDir makes a subdirectory request explicit because `tx run` starts
// the shell at the shadow root.
func commandInDir(root, dir, command string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return command, nil
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("agent-tx: resolve root: %w", err)
	}
	dirAbs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("agent-tx: resolve dir: %w", err)
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		rootReal = rootAbs
	}
	dirReal, err := filepath.EvalSymlinks(dirAbs)
	if err != nil {
		dirReal = dirAbs
	}
	rel, err := filepath.Rel(rootReal, dirReal)
	if err != nil {
		return "", fmt.Errorf("agent-tx: relative dir: %w", err)
	}
	if rel == "." {
		return command, nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("agent-tx: working directory %q is outside workspace", dir)
	}
	if strings.HasPrefix(rel, "-") {
		rel = "." + string(os.PathSeparator) + rel
	}
	return "cd " + shellQuote(rel) + " && " + command, nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func validTxID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return fmt.Errorf("agent-tx: invalid transaction id %q", id)
	}
	return nil
}

func readLog(txDir, rel string) ([]byte, error) {
	if filepath.IsAbs(rel) {
		return nil, fmt.Errorf("agent-tx: log path %q is absolute", rel)
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return nil, fmt.Errorf("agent-tx: log path %q escapes transaction", rel)
	}
	path := filepath.Join(txDir, clean)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("agent-tx: read log %s: %w", path, err)
	}
	return data, nil
}

func bound(value string, max int) string {
	if len(value) <= max {
		return value
	}
	cut := max
	for cut > 0 && (value[cut]&0xc0) == 0x80 {
		cut--
	}
	return value[:cut] + "…"
}
