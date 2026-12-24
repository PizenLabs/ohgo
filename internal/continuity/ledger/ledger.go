// Package ledger owns OHGO's durable, append-only action ledger.
//
// It answers two questions that the task store deliberately does not: "what did
// the runtime actually authorize, and what happened?" and "which actions keep
// costing a human interaction?" A task checkpoint is a resumable summary; the
// ledger is the per-action evidence trail beneath it.
//
// The ledger stores operational facts — capability, risk, scope, policy rule,
// outcome, affected paths — never prompts, transcript text, or model reasoning.
// It is fail-soft: a ledger that cannot be written must never block or change
// an execution decision.
package ledger

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Schema is the only ledger document version this build writes.
//
// A newer schema is ignored rather than misread: an unknown record is not a
// fact the runtime may act on.
const Schema = 1

// FileName is the ledger file inside the project's `.ohgo` directory.
const FileName = "ledger.jsonl"

// Rotation bounds keep the ledger an index of actions, not an unbounded log.
const (
	// MaxBytes is the size above which the file is compacted.
	MaxBytes = 4 << 20
	// MaxRecords is how many recent records compaction keeps.
	MaxRecords = 4000
)

// Stages name where in the action lifecycle a record was written.
const (
	// StageDecision is the authorization decision, written before execution.
	StageDecision = "decision"
	// StageResult is the observed outcome, written at the turn boundary.
	StageResult = "result"
)

// Record is one ledger line.
//
// A decision and its result share ActionID. Fields are omitted when the runtime
// did not observe them, so an absent value is never mistaken for a negative
// one: "no affected paths recorded" is not "no files changed".
type Record struct {
	Schema    int    `json:"schema"`
	Stage     string `json:"stage"`
	ActionID  string `json:"action_id,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// Workspace is the execution authority in force.
	Workspace string `json:"workspace,omitempty"`
	// Autonomy is the policy state that decided whether a prompt was owed.
	Autonomy string `json:"autonomy,omitempty"`
	Tool     string `json:"tool,omitempty"`
	// ActionClass is the eligibility class ("observe", "verify", ...).
	ActionClass   string   `json:"action_class,omitempty"`
	Capability    string   `json:"capability,omitempty"`
	Risk          string   `json:"risk,omitempty"`
	Scope         string   `json:"scope,omitempty"`
	Command       string   `json:"command,omitempty"`
	Network       bool     `json:"network,omitempty"`
	Mutates       bool     `json:"mutates,omitempty"`
	PolicyOutcome string   `json:"policy_outcome,omitempty"`
	PolicyRule    string   `json:"policy_rule,omitempty"`
	PolicyVersion string   `json:"policy_version,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	Files         []string `json:"files_touched,omitempty"`
	// Secret boundary evidence. It records that material was detected and
	// withheld, with classification only — never a secret value, fragment, or
	// reversible encoding.
	SecretDetected   bool      `json:"secret_detected,omitempty"`
	SecretRedacted   bool      `json:"secret_redacted,omitempty"`
	SecretBlocked    bool      `json:"secret_blocked,omitempty"`
	SecretScanFailed bool      `json:"secret_scan_failed,omitempty"`
	SecretStatus     string    `json:"secret_status,omitempty"`
	SecretVisibility string    `json:"secret_visibility,omitempty"`
	SecretKinds      []string  `json:"secret_kinds,omitempty"`
	SecretPaths      []string  `json:"secret_paths,omitempty"`
	SecretSources    []string  `json:"secret_sources,omitempty"`
	Verified         bool      `json:"verified,omitempty"`
	Failed           bool      `json:"failed,omitempty"`
	Executes         bool      `json:"executes,omitempty"`
	Finished         bool      `json:"finished,omitempty"`
	Timestamp        time.Time `json:"timestamp"`
}

// Store is one project's ledger file.
//
// It is safe for concurrent use because the security gate is shared by a
// session and every subagent it spawns.
type Store struct {
	mu         sync.Mutex
	path       string
	maxBytes   int
	maxRecords int
}

// Open opens (or creates) the ledger at path, compacting an oversized file.
//
// An empty path or an unwritable directory returns an error; the caller is
// expected to continue without a ledger rather than fail the session.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("ledger: empty path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("ledger: create directory: %w", err)
	}
	s := &Store{path: path, maxBytes: MaxBytes, maxRecords: MaxRecords}
	s.mu.Lock()
	defer s.mu.Unlock()
	if info, err := os.Stat(path); err == nil && info.Size() > int64(s.maxBytes) {
		if err := s.compactLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Path returns the file the store writes.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Append writes one record.
//
// A malformed record is refused rather than written, because a line a reader
// cannot parse is worse than a missing line.
func (s *Store) Append(r Record) error {
	if s == nil {
		return nil
	}
	if r.Timestamp.IsZero() {
		r.Timestamp = time.Now().UTC()
	}
	r.Schema = Schema
	if r.Stage != StageDecision && r.Stage != StageResult {
		return fmt.Errorf("ledger: unknown stage %q", r.Stage)
	}
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("ledger: encode record: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("ledger: open: %w", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("ledger: write: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("ledger: close: %w", err)
	}
	if info, err := os.Stat(s.path); err == nil && info.Size() > int64(s.maxBytes) {
		// Compaction failure must not fail the append that already succeeded.
		_ = s.compactLocked()
	}
	return nil
}

// Read returns up to limit of the most recent records in chronological order.
//
// Malformed lines and records from a newer schema are skipped: a partially
// written tail is expected after a crash, and one bad line must not hide the
// rest of the history.
func (s *Store) Read(limit int) ([]Record, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked(limit)
}

func (s *Store) readLocked(limit int) ([]Record, error) {
	return s.readLockedMatching(limit, nil)
}

// ReadTask returns up to limit of the most recent records bound to taskID.
//
// The activity surface filters to the current task without loading the whole
// project history; the scan is bounded by the file's own retention limit.
func (s *Store) ReadTask(taskID string, limit int) ([]Record, error) {
	if s == nil {
		return nil, nil
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return s.Read(limit)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLockedMatching(limit, func(r Record) bool { return r.TaskID == taskID })
}

func (s *Store) readLockedMatching(limit int, match func(Record) bool) ([]Record, error) {
	f, err := os.Open(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("ledger: open: %w", err)
	}
	defer func() { _ = f.Close() }()

	var out []Record
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			continue
		}
		if r.Schema != Schema || r.Stage == "" {
			continue
		}
		if match != nil && !match(r) {
			continue
		}
		out = append(out, r)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("ledger: read: %w", err)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// compactLocked rewrites the file with the most recent records.
//
// The rewrite is temp-then-rename in the destination directory, so a crash
// leaves either the old complete file or the new complete file.
func (s *Store) compactLocked() error {
	records, err := s.readLocked(0)
	if err != nil {
		return err
	}
	if len(records) > s.maxRecords {
		records = records[len(records)-s.maxRecords:]
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	for _, r := range records {
		if err := enc.Encode(r); err != nil {
			return fmt.Errorf("ledger: encode record: %w", err)
		}
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("ledger: write temp: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("ledger: replace: %w", err)
	}
	return nil
}
