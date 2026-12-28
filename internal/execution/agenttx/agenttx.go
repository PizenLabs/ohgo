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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// ReceiptSchemaVersion is the only receipt contract this adapter accepts.
const ReceiptSchemaVersion = 1

// Exit codes from the agent-tx contract.
const (
	// ExitBlocked is the policy gate refusal (tier2 without approval token).
	ExitBlocked = 2
	// ExitConflict is a commit conflict with concurrent host changes.
	ExitConflict = 3
	// ExitTimeout is the supervisor timeout.
	ExitTimeout = 4
)

// ErrBinaryUnavailable means the configured tx binary cannot be resolved or
// started. Auto mode falls back to the native shell; strict mode fails closed.
var ErrBinaryUnavailable = errors.New("agent-tx: tx binary unavailable")

// Config is the opt-in agent-tx settings resolved by the CLI. Disabled means
// the shell tool keeps its historical direct execution path.
type Config struct {
	Enabled bool
	Binary  string
	Policy  string
	Backend string
	// Mode is "auto" (default; fall back when tx is missing) or "strict"
	// (fail closed when tx cannot be resolved).
	Mode string
	// AutoApply runs `tx commit` for successful BUILD changes. False (the
	// default) leaves changes in an active transaction for explicit gating.
	AutoApply bool
}

// Strict reports whether a missing or broken tx binary must fail closed.
func (c Config) Strict() bool {
	return strings.EqualFold(strings.TrimSpace(c.Mode), "strict")
}

// LookupBinary resolves the configured binary without running it. A bare name
// is resolved on PATH; a path is checked for existence and executability.
func LookupBinary(cfg Config) (string, error) {
	binary := strings.TrimSpace(cfg.Binary)
	if binary == "" {
		binary = "tx"
	}
	if strings.ContainsRune(binary, os.PathSeparator) {
		info, err := os.Stat(binary)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %v", ErrBinaryUnavailable, binary, err)
		}
		if info.IsDir() || info.Mode()&0o111 == 0 {
			return "", fmt.Errorf("%w: %s is not executable", ErrBinaryUnavailable, binary)
		}
		return binary, nil
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return "", fmt.Errorf("%w: %s not found on PATH", ErrBinaryUnavailable, binary)
	}
	return path, nil
}

// ProbeBinary resolves the binary and verifies it runs `--version`. Config
// resolution uses this so strict mode fails closed on a broken executable and
// auto mode falls back to the native shell instead of erroring per command.
func ProbeBinary(cfg Config) (string, error) {
	path, err := LookupBinary(cfg)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	sandbox.Configure(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return "", fmt.Errorf("%w: %s --version failed: %s", ErrBinaryUnavailable, path, detail)
	}
	return path, nil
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

// FileChange is one changed file from a receipt or shadow diff.
type FileChange struct {
	Path         string `json:"path"`
	Op           string `json:"op"`
	SHA256Before string `json:"sha256_before,omitempty"`
	SHA256After  string `json:"sha256_after,omitempty"`
	// TypeChange marks a path whose filesystem kind changed between the host
	// and the shadow (for example a symlink materialized as a regular file).
	// It is derived by the adapter when comparing both trees, and may also be
	// reported by a newer tx receipt operation.
	TypeChange bool `json:"type_change,omitempty"`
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
	// Status summarizes the transaction lifecycle from the caller's view:
	// committed, active, clean, aborted, ephemeral, conflict, blocked, timeout.
	Status string
	// Conflicts are the exact host paths that prevented a commit (exit 3).
	Conflicts []string
}

// Run executes spec through `tx run --json` and returns its receipt and logs.
//
// A non-zero tx exit is not a Go error when a receipt was emitted: the receipt
// carries the child exit code and decision, and the caller decides how to
// report it. A missing or malformed receipt is always an error.
func Run(ctx context.Context, cfg Config, spec Spec) (Result, error) {
	return invoke(ctx, cfg, spec, "")
}

// Exec runs one command in an existing active transaction shadow through
// `tx exec --json`. Unlike Run, a non-zero child exit keeps the transaction
// active: its staged bytes are the repair starting point, not discarded work.
func Exec(ctx context.Context, cfg Config, txID string, spec Spec) (Result, error) {
	if err := validTxID(txID); err != nil {
		return Result{CliExitCode: -1}, err
	}
	if spec.ReadOnly {
		return Result{CliExitCode: -1}, errors.New("agent-tx: read-only execution cannot continue an active transaction")
	}
	return invoke(ctx, cfg, spec, txID)
}

// BeginInfo is the decoded `tx begin --json` document. Direct file tools use
// it to create the same candidate workspace as a shell command before their
// first write, so a run's edits do not split between the host and a later
// transaction shadow.
type BeginInfo struct {
	TxID      string `json:"tx_id"`
	Status    string `json:"status,omitempty"`
	Backend   string `json:"backend"`
	FileCount int    `json:"file_count,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

// Begin creates an empty active transaction in root through `tx begin --json`.
// It is the direct-file-tool counterpart of Run's implicit begin: the caller
// receives the transaction id and shadow root, stages its writes there, and
// later commands continue the same transaction through Exec.
func Begin(ctx context.Context, cfg Config, root string) (BeginInfo, error) {
	if !cfg.Enabled {
		return BeginInfo{}, errors.New("agent-tx: integration is not enabled")
	}
	if strings.TrimSpace(root) == "" {
		return BeginInfo{}, errors.New("agent-tx: workspace root is required")
	}
	binary, err := LookupBinary(cfg)
	if err != nil {
		return BeginInfo{}, err
	}
	args := []string{"begin", "--json"}
	if policy := strings.TrimSpace(cfg.Policy); policy != "" {
		args = append(args, "--policy", policy)
	}
	if backend := strings.TrimSpace(cfg.Backend); backend != "" {
		args = append(args, "--backend", backend)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = root
	sandbox.Configure(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail == "" {
			detail = err.Error()
		}
		return BeginInfo{}, fmt.Errorf("agent-tx: begin: %s", bound(detail, 500))
	}
	var info BeginInfo
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil {
		return BeginInfo{}, fmt.Errorf("agent-tx: decode begin result: %w", err)
	}
	if err := validTxID(strings.TrimSpace(info.TxID)); err != nil {
		return BeginInfo{}, err
	}
	info.TxID = strings.TrimSpace(info.TxID)
	info.Status = strings.TrimSpace(info.Status)
	return info, nil
}

func invoke(ctx context.Context, cfg Config, spec Spec, activeTxID string) (Result, error) {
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

	shellCommand := spec.Command
	shadowRoot := ""
	if activeTxID != "" {
		shadowRoot = ShadowRootFor(spec.Root, activeTxID)
	}
	if rewritten, prelude, changed := RebaseWorkspaceCommand(shellCommand, spec.Root, spec.Dir, shadowRoot); changed {
		shellCommand = prelude + rewritten
	}
	command, err := commandInDir(spec.Root, spec.Dir, shellCommand)
	if err != nil {
		return result, err
	}
	binary, err := LookupBinary(cfg)
	if err != nil {
		return result, err
	}
	var args []string
	if activeTxID != "" {
		args = []string{"exec", activeTxID, "--json"}
	} else {
		args = []string{"run", "--json"}
		if spec.ReadOnly {
			args = append(args, "--ephemeral")
		} else if cfg.AutoApply {
			// Workspace apply is explicit and opt-in. Without it, `tx run` leaves
			// changes in an active transaction and never touches the host.
			args = append(args, "--auto-commit")
		}
	}
	if policy := strings.TrimSpace(cfg.Policy); policy != "" {
		args = append(args, "--policy", policy)
	}
	if activeTxID == "" {
		if backend := strings.TrimSpace(cfg.Backend); backend != "" {
			args = append(args, "--backend", backend)
		}
		if spec.Timeout > 0 {
			args = append(args, "--timeout-sec", strconv.FormatUint(timeoutSeconds(spec.Timeout), 10))
		}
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
	if activeTxID != "" {
		// `tx exec` never applies or discards the transaction; a blocked or
		// timed-out command still leaves the shadow and its prior changes in
		// place, so the lifecycle status stays active unless commit conflict
		// was detected.
		result.Status = execStatus(result)
	} else {
		result.Status = resultStatus(result, cfg, spec)
	}
	if result.Status == "conflict" {
		// `tx run --json` keeps the stdout contract to the receipt object.
		// The transaction stays active on conflict, so read the exact
		// conflicting paths through the dry-run commit contract.
		if conflicts, conflictErr := fetchConflicts(ctx, binary, spec.Root, receipt.TxID); conflictErr == nil {
			result.Conflicts = conflicts
		}
	}
	return result, nil
}

// execStatus names the lifecycle outcome of one command in an existing
// transaction. The transaction remains active regardless of the child exit;
// only the documented supervisor outcomes are distinct. A child that happens
// to exit with 2, 3, or 4 is not mistaken for a policy block, commit conflict,
// or supervisor timeout: those decisions live in the receipt, not the child's
// exit status.
func execStatus(result Result) string {
	receipt := result.Receipt
	switch {
	case receipt.TimedOut:
		return "timeout"
	case receipt.Decision == "blocked":
		return "blocked"
	default:
		return "active"
	}
}

// StatusInfo is the decoded `tx status --json` document. ChangedFiles counts
// the staged files still present in the transaction shadow, so an active
// transaction with a non-zero count is uncommitted work that a new task
// boundary must not silently forget.
type StatusInfo struct {
	TxID         string `json:"tx_id"`
	Status       string `json:"status"`
	Backend      string `json:"backend"`
	ChangedFiles int    `json:"changed_files"`
	// TypeChanges is the optional type-change count a newer tx status may
	// report. The adapter also derives it from the shadow diff when absent.
	TypeChanges int `json:"typechanges,omitempty"`
}

// ReadStatus reports the full lifecycle status of one transaction id without
// changing it.
func ReadStatus(ctx context.Context, cfg Config, root, txID string) (StatusInfo, error) {
	if err := validTxID(txID); err != nil {
		return StatusInfo{}, err
	}
	binary, err := LookupBinary(cfg)
	if err != nil {
		return StatusInfo{}, err
	}
	return readStatusWithBinary(ctx, binary, root, txID)
}

// Status reports the lifecycle status of one transaction id (active,
// committed, aborted, …) without changing it. Callers use it to reject a
// cached active id that a human or another process already applied or
// discarded.
func Status(ctx context.Context, cfg Config, root, txID string) (string, error) {
	info, err := ReadStatus(ctx, cfg, root, txID)
	if err != nil {
		return "", err
	}
	return info.Status, nil
}

func readStatusWithBinary(ctx context.Context, binary, root, txID string) (StatusInfo, error) {
	cmd := exec.CommandContext(ctx, binary, "status", txID, "--json")
	cmd.Dir = root
	sandbox.Configure(cmd)
	out, err := cmd.Output()
	if err != nil {
		return StatusInfo{}, fmt.Errorf("agent-tx: status %s: %w", txID, err)
	}
	var doc StatusInfo
	if err := json.Unmarshal(out, &doc); err != nil {
		return StatusInfo{}, fmt.Errorf("agent-tx: decode status: %w", err)
	}
	doc.Status = strings.TrimSpace(doc.Status)
	return doc, nil
}

// PendingTransaction is one active agent-tx transaction with staged changes.
type PendingTransaction struct {
	TxID         string
	ChangedFiles int
	// TypeChanges counts staged paths whose filesystem kind differs from the
	// host (symlink <-> regular file) or whose receipt reports a typechange.
	TypeChanges int
	// TypeChangePaths names those staged paths in deterministic order.
	TypeChangePaths []string
	ShadowRoot      string
	// Foreign marks a pending transaction that is not the session's active
	// pointer. It is host-projection metadata, set by the guard that compares
	// the pointer with the on-disk pending set; PendingActive leaves it false.
	Foreign bool
	// OtherTxIDs names the other active pending transactions when more than
	// one shadow exists. A single pending transaction leaves this empty.
	OtherTxIDs []string
}

// IsTypeChangeOp reports whether a receipt or diff operation names a
// filesystem type change rather than an add/modify/delete.
func IsTypeChangeOp(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "typechange", "type_change", "type-change", "typechange_replace", "symlink":
		return true
	default:
		return false
	}
}

// PathKind classifies one filesystem path without following a symlink.
type PathKind string

// Filesystem path kinds relevant to transaction type-change detection.
const (
	PathMissing PathKind = "missing"
	PathSymlink PathKind = "symlink"
	PathRegular PathKind = "regular"
	PathDir     PathKind = "directory"
	PathOther   PathKind = "other"
)

// LstatKind reports the filesystem kind at base/rel without following the
// final symlink. A missing path is PathMissing, not an error.
func LstatKind(base, rel string) PathKind {
	rel = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./")
	if rel == "" || base == "" {
		return PathMissing
	}
	info, err := os.Lstat(filepath.Join(base, filepath.FromSlash(rel)))
	if err != nil {
		return PathMissing
	}
	mode := info.Mode()
	switch {
	case mode&os.ModeSymlink != 0:
		return PathSymlink
	case mode.IsRegular():
		return PathRegular
	case mode.IsDir():
		return PathDir
	default:
		return PathOther
	}
}

// PathTypeChanged reports whether one staged path changed filesystem kind
// between the host and the shadow, or its receipt operation names a type
// change. A symlink materialized as a regular file (or the reverse) is the
// side-effect hazard this boundary exists to detect.
func PathTypeChanged(hostRoot, shadowRoot, rel, op string, flagged bool) bool {
	rel = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./")
	if rel == "" {
		return false
	}
	if flagged || IsTypeChangeOp(op) {
		return true
	}
	hostKind := LstatKind(hostRoot, rel)
	shadowKind := LstatKind(shadowRoot, rel)
	if hostKind == shadowKind {
		return false
	}
	return (hostKind == PathSymlink && shadowKind != PathSymlink && shadowKind != PathMissing) ||
		(shadowKind == PathSymlink && hostKind != PathSymlink && hostKind != PathMissing)
}

// TypeChangePaths returns the changed paths whose host and shadow kinds differ
// in a way that materializes or removes a symlink. A receipt op that already
// names a typechange is included even when one side is absent.
func TypeChangePaths(hostRoot, shadowRoot string, changes []FileChange) []string {
	seen := map[string]bool{}
	var out []string
	for _, change := range changes {
		path := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(change.Path)), "./")
		if path == "" || seen[path] {
			continue
		}
		if !PathTypeChanged(hostRoot, shadowRoot, path, change.Op, change.TypeChange) {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// ReadDiff reads the shadow diff for one transaction and returns its changed
// files. It is read-only and tolerates an older tx binary that does not
// support `diff --json` by returning an error the caller may ignore.
func ReadDiff(ctx context.Context, cfg Config, root, txID string) ([]FileChange, error) {
	if err := validTxID(txID); err != nil {
		return nil, err
	}
	binary, err := LookupBinary(cfg)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, binary, "diff", txID, "--json")
	cmd.Dir = root
	sandbox.Configure(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agent-tx: diff %s: %w", txID, err)
	}
	var doc struct {
		ChangedFiles []FileChange `json:"changed_files"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("agent-tx: decode diff: %w", err)
	}
	return doc.ChangedFiles, nil
}

// ReadPending reports one transaction's pending projection when it is active
// with staged changes. The status document is authoritative for liveness and
// file count; the shadow diff supplies per-path type-change risk when the tx
// binary supports it.
func ReadPending(ctx context.Context, cfg Config, root, txID string) (PendingTransaction, bool, error) {
	if err := validTxID(txID); err != nil {
		return PendingTransaction{}, false, err
	}
	binary, err := LookupBinary(cfg)
	if err != nil {
		return PendingTransaction{}, false, err
	}
	info, err := readStatusWithBinary(ctx, binary, root, txID)
	if err != nil {
		return PendingTransaction{}, false, err
	}
	if info.Status != "active" || info.ChangedFiles <= 0 {
		return PendingTransaction{}, false, nil
	}
	shadowRoot := ShadowRootFor(root, txID)
	paths := []string(nil)
	if changes, diffErr := ReadDiff(ctx, cfg, root, txID); diffErr == nil {
		paths = TypeChangePaths(root, shadowRoot, changes)
	}
	typeChanges := len(paths)
	if typeChanges == 0 && info.TypeChanges > 0 {
		typeChanges = info.TypeChanges
	}
	return PendingTransaction{
		TxID:            txID,
		ChangedFiles:    info.ChangedFiles,
		TypeChanges:     typeChanges,
		TypeChangePaths: paths,
		ShadowRoot:      shadowRoot,
	}, true, nil
}

// PendingActive discovers active transactions with staged changes
// (`changed_files > 0`) under root/.agent-tx without mutating them.
//
// Only transaction directories that still carry a shadow workspace are
// candidates; committed and aborted transactions leave their metadata behind
// but remove the shadow. The documented `tx status --json` contract remains
// the source of truth for lifecycle status and the staged file count.
func PendingActive(ctx context.Context, cfg Config, root string) ([]PendingTransaction, error) {
	txRoot := filepath.Join(root, ".agent-tx")
	entries, err := os.ReadDir(txRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("agent-tx: read transactions: %w", err)
	}
	binary, err := LookupBinary(cfg)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if err := validTxID(name); err != nil {
			continue
		}
		if info, err := os.Stat(filepath.Join(txRoot, name, "shadow")); err != nil || !info.IsDir() {
			continue
		}
		names = append(names, name)
	}
	// Transaction ids are time-ordered; newest first keeps the primary
	// pending transaction deterministic when several shadows remain.
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	var pending []PendingTransaction
	for _, name := range names {
		info, err := readStatusWithBinary(ctx, binary, root, name)
		if err != nil {
			continue
		}
		if info.Status != "active" || info.ChangedFiles <= 0 {
			continue
		}
		item := PendingTransaction{
			TxID:         name,
			ChangedFiles: info.ChangedFiles,
			ShadowRoot:   ShadowRootFor(root, name),
		}
		if changes, diffErr := ReadDiff(ctx, cfg, root, name); diffErr == nil {
			item.TypeChangePaths = TypeChangePaths(root, item.ShadowRoot, changes)
			item.TypeChanges = len(item.TypeChangePaths)
		}
		if item.TypeChanges == 0 && info.TypeChanges > 0 {
			item.TypeChanges = info.TypeChanges
		}
		pending = append(pending, item)
	}
	return pending, nil
}

// Commit applies one transaction to the host through `tx commit --json`.
// The status document must confirm `committed`; a conflict or wrapper exit
// that did not apply is returned as an error rather than reported as success.
func Commit(ctx context.Context, cfg Config, root, txID string) error {
	return controlVerb(ctx, cfg, root, txID, "commit", "committed")
}

// Abort discards one transaction through `tx abort --json`. The status
// document must confirm `aborted`.
func Abort(ctx context.Context, cfg Config, root, txID string) error {
	return controlVerb(ctx, cfg, root, txID, "abort", "aborted")
}

func controlVerb(ctx context.Context, cfg Config, root, txID, subcommand, wantStatus string) error {
	if err := validTxID(txID); err != nil {
		return err
	}
	binary, err := LookupBinary(cfg)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, binary, subcommand, txID, "--json")
	cmd.Dir = root
	sandbox.Configure(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("agent-tx: %s %s: %s", subcommand, txID, bound(detail, 500))
	}
	var doc struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		return fmt.Errorf("agent-tx: decode %s result: %w", subcommand, err)
	}
	status := strings.TrimSpace(doc.Status)
	if status != wantStatus {
		return fmt.Errorf("agent-tx: %s %s ended with status %q, want %q", subcommand, txID, status, wantStatus)
	}
	return nil
}

// resultStatus names the lifecycle outcome visible to the caller.
func resultStatus(result Result, cfg Config, spec Spec) string {
	receipt := result.Receipt
	switch {
	case receipt.TimedOut:
		return "timeout"
	case receipt.Decision == "blocked":
		return "blocked"
	case !spec.ReadOnly && result.CliExitCode == ExitConflict && receipt.ExitCode == 0:
		// An auto-commit conflict exits 3 with a zero child exit code; a
		// child that itself exited 3 has receipt.ExitCode == 3 and is an
		// aborted transaction, not a commit conflict.
		return "conflict"
	case receipt.ExitCode != 0:
		return "aborted"
	case spec.ReadOnly:
		return "ephemeral"
	case len(receipt.ChangedFiles) == 0:
		return "clean"
	case cfg.AutoApply:
		return "committed"
	default:
		return "active"
	}
}

// fetchConflicts reads the exact host paths blocking a commit using the
// documented `tx commit --dry-run --json` contract. It never mutates the host.
func fetchConflicts(ctx context.Context, binary, root, txID string) ([]string, error) {
	cmd := exec.CommandContext(ctx, binary, "commit", txID, "--dry-run", "--json")
	cmd.Dir = root
	sandbox.Configure(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agent-tx: read conflict paths: %w", err)
	}
	var doc struct {
		Conflicts []string `json:"conflicts"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("agent-tx: decode conflict paths: %w", err)
	}
	return doc.Conflicts, nil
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
