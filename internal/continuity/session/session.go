// Package session persists and replays agent conversations.
//
// Storage is SQLite through modernc.org/sqlite, a pure-Go driver: the port's
// standing rule is no cgo, which rules out the mattn/go-sqlite3 binding. The
// alternative — a JSONL transcript — has no dependency but cannot answer the
// queries a session manager needs (list sessions, count messages, resume at a
// specific turn) without loading everything into memory.
package session

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/state"
	"github.com/PizenLabs/ohgo/internal/tokens"
	_ "modernc.org/sqlite"
)

// Schema is applied on open. It is idempotent so re-opening an existing
// database is safe.
//
// The workspace and project columns are part of the durable authority and
// identity record (§35): a resumed session must restore the workspace it ran
// under and the project it belonged to, not infer either from process state.
// Existing databases predate these columns; migrate adds them.
const schema = `
CREATE TABLE IF NOT EXISTS sessions (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    cwd        TEXT NOT NULL,
    model      TEXT NOT NULL,
    workspace  TEXT NOT NULL DEFAULT 'build',
    project    TEXT NOT NULL DEFAULT '',
    title      TEXT NOT NULL DEFAULT '',
    archived   INTEGER NOT NULL DEFAULT 0,
    protected  INTEGER NOT NULL DEFAULT 0,
    usage_turns        INTEGER NOT NULL DEFAULT 0,
    input_tokens       INTEGER NOT NULL DEFAULT 0,
    output_tokens      INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
    cache_write_tokens INTEGER NOT NULL DEFAULT 0,
    fact_seq   INTEGER NOT NULL DEFAULT 0,
    fact_hash  TEXT NOT NULL DEFAULT '',
    task_id    TEXT NOT NULL DEFAULT '',
    task_epoch INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS messages (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    seq        INTEGER NOT NULL,
    role       TEXT NOT NULL,
    payload    TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE(session_id, seq)
);

CREATE INDEX IF NOT EXISTS messages_by_session ON messages(session_id, seq);

CREATE TABLE IF NOT EXISTS artifacts (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id  INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    artifact_id TEXT NOT NULL,
    kind        TEXT NOT NULL,
    origin      TEXT NOT NULL,
    payload     TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    UNIQUE(session_id, artifact_id)
);

CREATE INDEX IF NOT EXISTS artifacts_by_session ON artifacts(session_id, id);

-- session_facts is the append-only event log for one session. A fact is never
-- updated or deleted while the session exists; the sessions row is a
-- materialized view derived from these facts and is rebuilt from them when it
-- diverges. session_id is part of the chain key, so one conversation's prefix
-- can never be merged into another.
CREATE TABLE IF NOT EXISTS session_facts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    seq        INTEGER NOT NULL,
    kind       TEXT NOT NULL,
    payload    TEXT NOT NULL,
    created_at TEXT NOT NULL,
    prev       TEXT NOT NULL DEFAULT '',
    hash       TEXT NOT NULL,
    UNIQUE(session_id, seq)
);

CREATE INDEX IF NOT EXISTS session_facts_by_session ON session_facts(session_id, seq);
`

// DefaultWorkspace is the authority a session runs under when none is
// recorded. It preserves the pre-workspace behavior: existing ohgo sessions
// could mutate, so an unlabelled session is assumed to be BUILD rather than
// silently downgraded to a read-only authority.
const DefaultWorkspace = "build"

// Store persists sessions and their transcripts.
type Store struct {
	// db is the connection pool. It is held directly rather than behind an
	// interface because nothing substitutes for it in tests: the suite runs
	// against a real database file in a temp directory.
	db *sql.DB
	// path is the database file.
	path string
}

// Errors, matched with errors.Is.
var (
	// ErrSessionNotFound means the requested session does not exist.
	ErrSessionNotFound = errors.New("session: not found")
	// ErrEmptyPayload means a stored message could not be decoded.
	ErrEmptyPayload = errors.New("session: empty message payload")
	// ErrUnknownRole means a stored message has an unrecognised role.
	ErrUnknownRole = errors.New("session: unknown message role")
	// ErrDisplayOnlyMessage means a stored row has no provider-sendable
	// content: reasoning with no text and no tool call. It is presentation for
	// the transcript that produced it, not conversation the next request can
	// replay. Replay skips it; the provider boundary would reject it.
	ErrDisplayOnlyMessage = errors.New("session: display-only message")
)

// Open opens or creates the database at path.
//
// A parent directory that does not exist is created, because the store is
// usually opened from a fresh install where ~/.ohgo has not been written yet.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("session: database path is required")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		// SQLite reports an opaque "unable to open database file" when the
		// parent directory is missing, so create it up front.
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("session: create %s: %w", dir, err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("session: open %s: %w", path, err)
	}
	// A single writer connection serialises writes within this process. A
	// second process can still hold SQLite's write lock, so a busy timeout is
	// required: without it the driver fails immediately with SQLITE_BUSY and
	// the host disables session persistence for the rest of the run. Set it
	// before the schema so concurrent startup is covered too.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("session: enable busy timeout: %w", err)
	}

	// Writes must survive a crash mid-session, otherwise a resumed
	// conversation silently loses turns. Enable WAL before the schema so
	// concurrent startup is covered by the same journal mode.
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("session: enable WAL: %w", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("session: enable foreign keys: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("session: apply schema: %w", err)
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Store{db: db, path: path}, nil
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// DefaultPath is the database location under the user's home directory.
func DefaultPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions.db"), nil
}

// Session is one conversation.
type Session struct {
	// ID is the database identifier.
	ID int64
	// CreatedAt is when the session was opened.
	CreatedAt time.Time
	// UpdatedAt is when the last message was appended.
	UpdatedAt time.Time
	// Cwd is the working directory the session ran in.
	Cwd string
	// Model is the effective model id the session resolved, "provider/id".
	// It is the session's own snapshot: a later config change must not
	// silently alter what a resumed session calls (§13, I8).
	Model string
	// Workspace is the authority the session ran under ("ask", "fuzz",
	// "build"). Empty in a database row read before migration defaults to
	// DefaultWorkspace.
	Workspace string
	// Project is the stable project identity the session belongs to. Empty
	// when the session predates project identity.
	Project string
	// Title is a human-readable label derived deterministically from the first
	// submitted prompt. It never requires a model call.
	Title string
	// Archived hides the session from the default roster without deleting it.
	Archived bool
	// Protected exempts the session from automatic pruning. Explicit deletion
	// remains available: protection constrains retention policy, not human
	// authority.
	Protected bool
	// Usage is the measured provider usage recorded for this session.
	// Known distinguishes a measured zero from no measurement: a provider
	// that reported no usage must not be rendered as a zero-token run.
	Usage Usage
	// FactSeq and FactHash identify the fact-log prefix this session row was
	// materialized from. They are the view version, not authority: a stale or
	// divergent row is rebuilt from the append-only fact log on reconcile.
	FactSeq  int64
	FactHash string
	// TaskID is the durable task currently bound to this session, materialized
	// from task.bound/task.detached facts. Empty means no task is attached.
	// A resumed session never inherits the prior session's binding.
	TaskID string
	// TaskEpoch increments on every task binding transition, so a resumed
	// session can tell a reopened binding from the one it left behind.
	TaskEpoch int64
}

// Usage is the measured token ledger for one session.
//
// It is additive across runs and resumes. A missing provider measurement does
// not increment Turns; the zero value means "no measured usage", not "zero
// tokens spent".
type Usage struct {
	// Turns is the number of model responses with a reported usage record.
	Turns int
	// Input and Output are the provider-reported token totals.
	Input  int
	Output int
	// CacheRead and CacheWrite are additive cache telemetry, not part of the
	// billed input total.
	CacheRead  int
	CacheWrite int
}

// Known reports whether at least one provider response supplied usage.
func (u Usage) Known() bool { return u.Turns > 0 }

// Total is the displayed token total. It is only meaningful when Known.
func (u Usage) Total() int { return u.Input + u.Output }

// Add folds one run's measured usage into the session ledger.
func (u *Usage) Add(other Usage) {
	if u == nil || (!other.Known() && other.Input == 0 && other.Output == 0 &&
		other.CacheRead == 0 && other.CacheWrite == 0) {
		return
	}
	u.Turns += other.Turns
	u.Input += other.Input
	u.Output += other.Output
	u.CacheRead += other.CacheRead
	u.CacheWrite += other.CacheWrite
}

// TitleAssigned reports whether title is a real label rather than a default
// filler. Blank, "(untitled)", and a title equal to the session's own model id
// all mean the session has not been titled yet, so a local derivation may
// replace them without erasing a human choice.
func TitleAssigned(title, model string) bool {
	title = strings.TrimSpace(title)
	if title == "" || strings.EqualFold(title, "(untitled)") {
		return false
	}
	if model = strings.TrimSpace(model); model != "" && title == model {
		return false
	}
	return true
}

// CreateOptions describes a new session.
type CreateOptions struct {
	// Cwd is the working directory.
	Cwd string
	// Model is the resolved effective model, "provider/id".
	Model string
	// Workspace is the authority the session runs under. Empty means
	// DefaultWorkspace.
	Workspace string
	// Project is the stable project identity. Empty means "unidentified".
	Project string
}

// Create opens a new session under the default authority.
func (s *Store) Create(cwd, model string) (Session, error) {
	return s.CreateWith(CreateOptions{Cwd: cwd, Model: model})
}

// CreateWith opens a new session recording its workspace and project.
//
// The row insert and its session.created fact commit in one transaction: a
// session never exists without an origin fact, and the row starts as the
// materialized view of that fact.
func (s *Store) CreateWith(opts CreateOptions) (Session, error) {
	workspace := opts.Workspace
	if workspace == "" {
		workspace = DefaultWorkspace
	}
	now := time.Now().UTC()
	nowText := now.Format(time.RFC3339Nano)
	tx, err := s.db.Begin()
	if err != nil {
		return Session{}, fmt.Errorf("session: create: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.Exec(
		`INSERT INTO sessions (created_at, updated_at, cwd, model, workspace, project, title)
		 VALUES (?, ?, ?, ?, ?, ?, '')`,
		nowText, nowText, opts.Cwd, opts.Model, workspace, opts.Project,
	)
	if err != nil {
		return Session{}, fmt.Errorf("session: create: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Session{}, fmt.Errorf("session: read new id: %w", err)
	}
	if _, err := appendFactTx(tx, id, FactSessionCreated, sessionCreatedPayload{
		Cwd: opts.Cwd, Model: opts.Model, Workspace: workspace, Project: opts.Project,
	}, "", now); err != nil {
		return Session{}, fmt.Errorf("session: create fact: %w", err)
	}
	sess, err := loadSessionTx(tx, id)
	if err != nil {
		return Session{}, fmt.Errorf("session: read created session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Session{}, fmt.Errorf("session: create: %w", err)
	}
	return sess, nil
}

// SetAuthority records the effective workspace and model for a session.
//
// It is used at resolution time so the stored snapshot matches what actually
// executes, which is what makes a later restart truthful (§13, §31). The
// change is appended as a session.authority fact; the row is its materialized
// view.
func (s *Store) SetAuthority(id int64, workspace, model string) error {
	if workspace == "" {
		workspace = DefaultWorkspace
	}
	if err := s.appendStateFact(id, FactSessionAuthority, sessionAuthorityPayload{
		Workspace: workspace, Model: model,
	}); err != nil {
		return fmt.Errorf("session: set authority: %w", err)
	}
	return nil
}

// AddUsage folds one run's measured provider usage into the session ledger.
//
// It is additive, so two runs resuming the same session cannot lose an update
// between a read and a write. A run that measured nothing is a no-op: the
// ledger must not turn "provider returned no usage" into a measured zero. The
// delta is appended as a session.usage fact and folded into the view.
func (s *Store) AddUsage(id int64, usage Usage) error {
	if !usage.Known() && usage.Input == 0 && usage.Output == 0 &&
		usage.CacheRead == 0 && usage.CacheWrite == 0 {
		return nil
	}
	if err := s.appendStateFact(id, FactSessionUsage, usageFact(usage)); err != nil {
		return fmt.Errorf("session: add usage: %w", err)
	}
	return nil
}

// Get returns one session by id.
func (s *Store) Get(id int64) (Session, error) {
	row := s.db.QueryRow(
		`SELECT id, created_at, updated_at, cwd, model, workspace, project, title, archived, protected, usage_turns, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, fact_seq, fact_hash, task_id, task_epoch FROM sessions WHERE id = ?`, id)
	return scanSession(row)
}

// List returns non-archived sessions newest first.
func (s *Store) List(limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id, created_at, updated_at, cwd, model, workspace, project, title, archived, protected, usage_turns, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, fact_seq, fact_hash, task_id, task_epoch
		 FROM sessions WHERE archived = 0 ORDER BY updated_at DESC LIMIT ?`,
		limit)
	if err != nil {
		return nil, fmt.Errorf("session: list: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanSessions(rows)
}

// ListByProject returns the non-archived sessions belonging to one project,
// newest first.
//
// Sessions are stored in one machine-global database, so project association is
// logical: this query is what makes "list this project's sessions" possible
// without a second database. Sessions recorded before project identity existed
// (project = ”) are included, because hiding an unidentified session from
// every project would read as lost history; a session that names another
// project is deliberately excluded and remains reachable by id.
func (s *Store) ListByProject(project string, limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id, created_at, updated_at, cwd, model, workspace, project, title, archived, protected, usage_turns, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, fact_seq, fact_hash, task_id, task_epoch
		 FROM sessions WHERE (project = ? OR project = '') AND archived = 0
		 ORDER BY updated_at DESC LIMIT ?`,
		project, limit)
	if err != nil {
		return nil, fmt.Errorf("session: list by project: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanSessions(rows)
}

// scanSessions drains session rows into values.
func scanSessions(rows *sql.Rows) ([]Session, error) {
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// Append stores one message at the end of a session's transcript.
//
// The sequence number is assigned inside the INSERT statement, not by a
// separate SELECT. Two processes appending to the same session therefore
// serialise at SQLite's write lock and the second sees the first's row; with a
// separate MAX query both could read the same value and one would fail the
// UNIQUE(session_id, seq) constraint after waiting for the lock.
func (s *Store) Append(sessionID int64, msg StoredMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("session: encode message: %w", err)
	}

	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339Nano)
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("session: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`INSERT INTO messages (session_id, seq, role, payload, created_at)
		 SELECT ?, COALESCE(MAX(seq), -1) + 1, ?, ?, ?
		 FROM messages WHERE session_id = ?`,
		sessionID, msg.Role, payload, now, sessionID,
	); err != nil {
		return fmt.Errorf("session: insert message: %w", err)
	}
	var seq int64
	if err := tx.QueryRow(
		`SELECT seq FROM messages WHERE session_id = ? ORDER BY seq DESC LIMIT 1`, sessionID,
	).Scan(&seq); err != nil {
		return fmt.Errorf("session: read message seq: %w", err)
	}
	if _, err := appendFactTx(tx, sessionID, FactMessageAppended, messageFactPayload{
		Seq: seq, Role: msg.Role, Digest: messageDigest(payload),
	}, "", nowTime); err != nil {
		return fmt.Errorf("session: append message fact: %w", err)
	}
	return tx.Commit()
}

// Messages returns the transcript, optionally limited to the last n.
func (s *Store) Messages(sessionID int64, limit int) ([]StoredMessage, error) {
	// A positive limit returns the newest messages, which is what a resumed
	// session wants. That is fetched in reverse and flipped, because a bare
	// SQL LIMIT keeps the *earliest* rows.
	query := `SELECT payload FROM messages WHERE session_id = ? ORDER BY seq `
	args := []any{sessionID}
	if limit > 0 {
		query += `DESC LIMIT ?`
		args = append(args, limit)
	} else {
		query += `ASC`
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("session: read messages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []StoredMessage
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("session: scan message: %w", err)
		}
		var msg StoredMessage
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			return nil, fmt.Errorf("session: decode message: %w", err)
		}
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Restore chronological order: the caller expects oldest-to-newest
	// regardless of how the query fetched it.
	if limit > 0 {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, nil
}

// SetTitle labels a session for listing.
func (s *Store) SetTitle(sessionID int64, title string) error {
	if err := s.appendStateFact(sessionID, FactSessionTitle, sessionTitlePayload{Title: title}); err != nil {
		return fmt.Errorf("session: set title: %w", err)
	}
	return nil
}

// SetArchived hides a session from the default roster (archived = true) or
// restores it. It never deletes the transcript, so an archived conversation
// stays resumable by id.
func (s *Store) SetArchived(sessionID int64, archived bool) error {
	if err := s.appendStateFact(sessionID, FactSessionArchived, sessionFlagPayload{Value: archived}); err != nil {
		return fmt.Errorf("session: set archived: %w", err)
	}
	return nil
}

// SetProtected marks a session as exempt from automatic pruning.
//
// Protection is a retention policy, not an access control: an explicit Delete
// still removes the session because the human retains authority over their own
// history.
func (s *Store) SetProtected(sessionID int64, protected bool) error {
	if err := s.appendStateFact(sessionID, FactSessionProtected, sessionFlagPayload{Value: protected}); err != nil {
		return fmt.Errorf("session: set protected: %w", err)
	}
	return nil
}

// Stat is a lightweight per-session summary for the Session Manager roster.
//
// It is deliberately partial: the stored transcript carries no usage record,
// so Tokens is reconstructed from stored text, not a measured bill.
type Stat struct {
	// Messages is the stored message count.
	Messages int
	// Tokens is the estimated token count reconstructed from stored text.
	Tokens int
	// Usage is the measured provider ledger for the session, when one exists.
	// Callers prefer it over Tokens: an estimate is not a bill, and a measured
	// zero is different from no measurement.
	Usage Usage
	// Prompt is the latest user prompt, or empty when none was recorded.
	Prompt string
	// InitialPrompt is the first user prompt, or empty when none was
	// recorded. Backfill uses it so a later follow-up cannot define the
	// session's title.
	InitialPrompt string
}

// Stats returns per-session summaries for the given ids in one pass. Sessions
// with no stored messages are omitted from the result; the caller keeps its
// own zero value for them.
func (s *Store) Stats(ids []int64) (map[int64]Stat, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT session_id, payload FROM messages WHERE session_id IN (` +
		strings.Join(placeholders, ",") + `) ORDER BY session_id, seq`

	out := make(map[int64]Stat, len(ids))
	usageRows, err := s.db.Query(
		`SELECT id, usage_turns, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
		 FROM sessions WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("session: stats usage: %w", err)
	}
	for usageRows.Next() {
		var (
			id    int64
			usage Usage
		)
		if err := usageRows.Scan(&id, &usage.Turns, &usage.Input, &usage.Output,
			&usage.CacheRead, &usage.CacheWrite); err != nil {
			_ = usageRows.Close()
			return nil, fmt.Errorf("session: scan usage: %w", err)
		}
		stat := out[id]
		stat.Usage = usage
		out[id] = stat
	}
	if err := usageRows.Err(); err != nil {
		_ = usageRows.Close()
		return nil, err
	}
	_ = usageRows.Close()

	// The store holds a single connection, so the message query must open only
	// after the usage query is fully drained and closed. Interleaving two open
	// rows sets deadlocks on the pool.
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("session: stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id      int64
			payload string
		)
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, fmt.Errorf("session: scan stat: %w", err)
		}
		var msg StoredMessage
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			return nil, fmt.Errorf("session: decode stat: %w", err)
		}
		stat := out[id]
		stat.Messages++
		stat.Tokens += tokens.Count(msg.Text, tokens.ModeEstimate)
		if msg.Role == "user" && strings.TrimSpace(msg.Text) != "" {
			if stat.InitialPrompt == "" {
				stat.InitialPrompt = msg.Text
			}
			stat.Prompt = msg.Text
		}
		out[id] = stat
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes a session and its transcript.
func (s *Store) Delete(sessionID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("session: begin delete: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Explicit message deletion first: the driver honours ON DELETE CASCADE,
	// but only when foreign keys are enabled, and a partially-applied cascade
	// would leave an unreplayable transcript.
	if _, err := tx.Exec(`DELETE FROM messages WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("session: delete messages: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM artifacts WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("session: delete artifacts: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM session_facts WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("session: delete facts: %w", err)
	}
	result, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, sessionID)
	if err != nil {
		return fmt.Errorf("session: delete session: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("session: confirm delete: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: session %d", ErrSessionNotFound, sessionID)
	}
	return tx.Commit()
}

// DefaultKeepRecent is the retention count used when a caller supplies no
// positive value. Ten recent conversations is enough to resume normal work
// without treating every old session as permanent state.
const DefaultKeepRecent = 10

// PruneResult reports one retention pass.
type PruneResult struct {
	// Deleted lists the removed session ids, newest-first among the pruned.
	Deleted []int64
	// Kept is the number of unprotected sessions retained.
	Kept int
	// Protected is the number of tagged sessions that were never candidates.
	Protected int
}

// DeletedCount is the number of sessions removed by the pass.
func (r PruneResult) DeletedCount() int { return len(r.Deleted) }

// PruneSessions deletes old unprotected sessions beyond keep.
//
// Protected sessions are excluded before ranking and are never deleted.
// Archived sessions are still candidates: archiving hides a row from the
// roster, it does not make the transcript permanent. keep <= 0 selects
// DefaultKeepRecent.
func (s *Store) PruneSessions(keep int) (PruneResult, error) {
	return s.PruneSessionsExcept(keep, 0)
}

// PruneSessionsExcept is PruneSessions with one session exempted from the
// retention count. It exists for startup pruning while a session is live: the
// conversation the process is about to resume must never be deleted by the
// housekeeping that runs just before it loads.
func (s *Store) PruneSessionsExcept(keep int, excludeID int64) (PruneResult, error) {
	if keep <= 0 {
		keep = DefaultKeepRecent
	}
	rows, err := s.db.Query(
		`SELECT id, created_at, updated_at, cwd, model, workspace, project, title, archived, protected, usage_turns, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, fact_seq, fact_hash, task_id, task_epoch FROM sessions`)
	if err != nil {
		return PruneResult{}, fmt.Errorf("session: list for prune: %w", err)
	}
	all, err := scanSessions(rows)
	_ = rows.Close()
	if err != nil {
		return PruneResult{}, err
	}

	type candidate struct {
		id        int64
		updatedAt time.Time
	}
	candidates := make([]candidate, 0, len(all))
	result := PruneResult{}
	for _, sess := range all {
		if sess.Protected {
			result.Protected++
			continue
		}
		candidates = append(candidates, candidate{id: sess.ID, updatedAt: sess.UpdatedAt})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].updatedAt.Equal(candidates[j].updatedAt) {
			return candidates[i].id > candidates[j].id
		}
		return candidates[i].updatedAt.After(candidates[j].updatedAt)
	})

	retained := 0
	for _, candidate := range candidates {
		if candidate.id == excludeID {
			// The live session is exempt from the count as well as from
			// deletion, so resuming an old conversation cannot also evict the
			// configured number of recent sessions.
			result.Kept++
			continue
		}
		if retained < keep {
			retained++
			result.Kept++
			continue
		}
		result.Deleted = append(result.Deleted, candidate.id)
	}
	if len(result.Deleted) == 0 {
		return result, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return PruneResult{}, fmt.Errorf("session: begin prune: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range result.Deleted {
		if _, err := tx.Exec(`DELETE FROM messages WHERE session_id = ?`, id); err != nil {
			return PruneResult{}, fmt.Errorf("session: prune messages for %d: %w", id, err)
		}
		if _, err := tx.Exec(`DELETE FROM artifacts WHERE session_id = ?`, id); err != nil {
			return PruneResult{}, fmt.Errorf("session: prune artifacts for %d: %w", id, err)
		}
		if _, err := tx.Exec(`DELETE FROM session_facts WHERE session_id = ?`, id); err != nil {
			return PruneResult{}, fmt.Errorf("session: prune facts for %d: %w", id, err)
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, id); err != nil {
			return PruneResult{}, fmt.Errorf("session: prune session %d: %w", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return PruneResult{}, fmt.Errorf("session: commit prune: %w", err)
	}
	return result, nil
}

// SaveArtifact records a structured handoff artifact for a session.
//
// Artifacts are runtime state worth persisting (§35): a Finding that BUILD has
// not yet acted on must survive a restart. The artifact is validated first, so
// an incomplete handoff is refused at the boundary rather than stored as a
// claim.
func (s *Store) SaveArtifact(sessionID int64, artifact workspace.Artifact) error {
	if err := artifact.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(artifact)
	if err != nil {
		return fmt.Errorf("session: encode artifact: %w", err)
	}
	createdAt := artifact.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if _, err := s.db.Exec(
		`INSERT INTO artifacts (session_id, artifact_id, kind, origin, payload, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, artifact_id) DO UPDATE SET payload = excluded.payload`,
		sessionID, artifact.ID, string(artifact.Kind), string(artifact.Origin), payload,
		createdAt.UTC().Format(time.RFC3339Nano),
	); err != nil {
		return fmt.Errorf("session: save artifact: %w", err)
	}
	return nil
}

// Artifacts returns a session's artifacts, oldest first.
func (s *Store) Artifacts(sessionID int64) ([]workspace.Artifact, error) {
	rows, err := s.db.Query(
		`SELECT payload FROM artifacts WHERE session_id = ? ORDER BY id ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session: read artifacts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []workspace.Artifact
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("session: scan artifact: %w", err)
		}
		var artifact workspace.Artifact
		if err := json.Unmarshal([]byte(payload), &artifact); err != nil {
			return nil, fmt.Errorf("session: decode artifact: %w", err)
		}
		out = append(out, artifact)
	}
	return out, rows.Err()
}

// StoredMessage is one persisted turn, in a form that survives a round trip.
//
// It records the agent role plus the decoded fields the loop needs, rather
// than the provider wire shape: replay must rebuild what the *agent* saw, and
// a provider message may carry host-specific extensions that a later run of a
// different model cannot consume.
type StoredMessage struct {
	// Role is user, assistant, or toolResult.
	Role string `json:"role"`
	// Text is the message content.
	Text string `json:"text,omitempty"`
	// ToolCallID links a tool result to its call.
	ToolCallID string `json:"toolCallId,omitempty"`
	// ToolName is the tool a result belongs to.
	ToolName string `json:"toolName,omitempty"`
	// IsError marks a failed tool result.
	IsError bool `json:"isError,omitempty"`
	// Model is the model that produced an assistant turn.
	Model string `json:"model,omitempty"`
	// StopReason is why an assistant turn ended.
	StopReason string `json:"stopReason,omitempty"`
	// Calls holds the tool calls an assistant turn requested. It remains the
	// legacy projection for rows written before ordered blocks were stored.
	Calls []StoredToolCall `json:"calls,omitempty"`
	// Blocks preserves the assistant turn's content order. Text, reasoning,
	// and tool calls are different presentation blocks and different model
	// context; flattening them into Text plus Calls made a resumed transcript
	// reorder the conversation and lose reasoning entirely.
	Blocks []StoredBlock `json:"blocks,omitempty"`
	// Usage is the provider's measured usage for an assistant turn. It is
	// audit data, not replay content: keeping it lets a benchmark separate the
	// initial investigation from the answer correction instead of reading only
	// an aggregate session total.
	Usage *ai.Usage `json:"usage,omitempty"`
}

// Stored block kinds.
const (
	StoredBlockText     = "text"
	StoredBlockThinking = "thinking"
	StoredBlockToolCall = "toolCall"
)

// StoredBlock is one ordered content block of an assistant turn.
//
// It is a durable projection of the canonical ai.ContentBlock, not a provider
// wire shape: a resumed session can rebuild exactly what the model saw and
// what the transcript showed, while still being transport-neutral.
type StoredBlock struct {
	// Kind is text, thinking, or toolCall.
	Kind string `json:"kind"`
	// Text is the content for text and thinking blocks.
	Text string `json:"text,omitempty"`
	// Signature is the provider proof attached to a thinking block.
	Signature string `json:"signature,omitempty"`
	// ID, Name, and Arguments identify a tool call.
	ID        string         `json:"id,omitempty"`
	Name      string         `json:"name,omitempty"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// StoredToolCall is one persisted tool call.
type StoredToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// FromAgentMessage converts an agent message into its stored form.
func FromAgentMessage(msg agent.Message) (StoredMessage, error) {
	switch m := msg.(type) {
	case agent.UserMessage:
		return StoredMessage{Role: "user", Text: m.Text}, nil
	case agent.AssistantMessage:
		out := StoredMessage{
			Role:       "assistant",
			Text:       m.Message.Text(),
			Model:      m.Message.Model.ID,
			StopReason: string(m.Message.StopReason),
		}
		if used := m.Message.Usage; used.Input > 0 || used.Output > 0 ||
			used.CacheRead > 0 || used.CacheWrite > 0 || used.Total > 0 {
			out.Usage = &used
		}
		for _, block := range m.Message.Content {
			switch b := block.(type) {
			case ai.TextContent:
				if b.Text == "" {
					continue
				}
				out.Blocks = append(out.Blocks, StoredBlock{Kind: StoredBlockText, Text: b.Text})
			case ai.ThinkingContent:
				if b.Thinking == "" && b.Signature == "" {
					continue
				}
				out.Blocks = append(out.Blocks, StoredBlock{
					Kind: StoredBlockThinking, Text: b.Thinking, Signature: b.Signature,
				})
			case ai.ToolCall:
				out.Calls = append(out.Calls, StoredToolCall{
					ID: b.ID, Name: b.Name, Arguments: b.Arguments,
				})
				out.Blocks = append(out.Blocks, StoredBlock{
					Kind: StoredBlockToolCall, ID: b.ID, Name: b.Name, Arguments: b.Arguments,
				})
			}
		}
		return out, nil
	case agent.ToolResultMessage:
		return StoredMessage{
			Role:       "toolResult",
			Text:       m.Text(),
			ToolCallID: m.ToolCallID,
			ToolName:   m.ToolName,
			IsError:    m.IsError,
		}, nil
	case agent.Notification:
		// UI-only messages never reach the model, so persisting them would
		// bloat the transcript with content a replay cannot use.
		return StoredMessage{}, nil
	default:
		return StoredMessage{}, fmt.Errorf("session: cannot store %T", msg)
	}
}

// ToAgentMessage rebuilds the agent message a stored turn came from.
func ToAgentMessage(stored StoredMessage) (agent.Message, error) {
	switch stored.Role {
	case "user":
		return agent.UserMessage{Text: stored.Text}, nil
	case "assistant":
		var content []ai.ContentBlock
		if len(stored.Blocks) > 0 {
			for _, block := range stored.Blocks {
				switch block.Kind {
				case StoredBlockText:
					if block.Text != "" {
						content = append(content, ai.TextContent{Text: block.Text})
					}
				case StoredBlockThinking:
					content = append(content, ai.ThinkingContent{
						Thinking: block.Text, Signature: block.Signature,
					})
				case StoredBlockToolCall:
					args := block.Arguments
					if args == nil {
						args = map[string]any{}
					}
					content = append(content, ai.ToolCall{ID: block.ID, Name: block.Name, Arguments: args})
				}
			}
		} else {
			// Rows written before ordered blocks: rebuild the historical
			// projection exactly as it was stored.
			if stored.Text != "" {
				content = append(content, ai.TextContent{Text: stored.Text})
			}
			for _, call := range stored.Calls {
				args := call.Arguments
				if args == nil {
					args = map[string]any{}
				}
				content = append(content, ai.ToolCall{ID: call.ID, Name: call.Name, Arguments: args})
			}
		}
		message := agent.AssistantMessage{Message: ai.AssistantMessage{
			Content:    content,
			Model:      ai.Model{ID: stored.Model},
			StopReason: ai.StopReason(stored.StopReason),
		}}
		if !ai.HasSendableContent(message.Message) {
			// A reasoning-only row is a display record from a retried empty
			// turn, never a conversation turn: it cannot be sent back. Older
			// sessions persisted these next to the real answer.
			return nil, ErrDisplayOnlyMessage
		}
		return message, nil
	case "toolResult":
		var content []ai.ContentBlock
		if stored.Text != "" {
			content = append(content, ai.TextContent{Text: stored.Text})
		}
		return agent.ToolResultMessage{
			ToolCallID: stored.ToolCallID,
			ToolName:   stored.ToolName,
			Content:    content,
			IsError:    stored.IsError,
		}, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownRole, stored.Role)
	}
}

// Replay rebuilds a stored transcript in message order.
//
// A message that cannot be converted is reported by name rather than skipped:
// silently dropping a turn would replay a conversation the model never had.
func Replay(stored []StoredMessage) ([]agent.Message, error) {
	out := make([]agent.Message, 0, len(stored))
	for i, msg := range stored {
		converted, err := ToAgentMessage(msg)
		if errors.Is(err, ErrDisplayOnlyMessage) {
			// The row carries only reasoning. It has no replayable form, and
			// fabricating text for it would put words in the model's history
			// it never sent.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("session: message %d: %w", i, err)
		}
		out = append(out, converted)
	}
	// A restored transcript may predate the secret boundary. Sanitize every
	// replayed message so an older raw observation cannot become model-visible
	// again on resume. User-authored turns are preserved by the boundary.
	return agent.SanitizeHistory(out), nil
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanSession(row rowScanner) (Session, error) {
	var (
		sess      Session
		createdAt string
		updatedAt string
		archived  int
		protected int
	)
	if err := row.Scan(&sess.ID, &createdAt, &updatedAt, &sess.Cwd, &sess.Model, &sess.Workspace, &sess.Project, &sess.Title, &archived, &protected,
		&sess.Usage.Turns, &sess.Usage.Input, &sess.Usage.Output, &sess.Usage.CacheRead, &sess.Usage.CacheWrite,
		&sess.FactSeq, &sess.FactHash, &sess.TaskID, &sess.TaskEpoch); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, ErrSessionNotFound
		}
		return Session{}, fmt.Errorf("session: scan: %w", err)
	}
	sess.Archived = archived != 0
	sess.Protected = protected != 0
	created, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return Session{}, fmt.Errorf("session: parse created_at %q: %w", createdAt, err)
	}
	updated, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return Session{}, fmt.Errorf("session: parse updated_at %q: %w", updatedAt, err)
	}
	sess.CreatedAt = created
	sess.UpdatedAt = updated
	if sess.Workspace == "" {
		sess.Workspace = DefaultWorkspace
	}
	return sess, nil
}

// migrate adds columns that predate this build, so an existing database keeps
// working rather than failing on the first query.
//
// It is additive and idempotent: a column already present is left alone, and
// no existing row is rewritten. The workspace default preserves the previous
// behavior (a session could mutate), and an empty project means "unidentified"
// rather than inventing an identity.
func migrate(db *sql.DB) error {
	columns, err := tableColumns(db, "sessions")
	if err != nil {
		return err
	}
	additions := []struct {
		name string
		ddl  string
	}{
		{"workspace", `ALTER TABLE sessions ADD COLUMN workspace TEXT NOT NULL DEFAULT '` + DefaultWorkspace + `'`},
		{"project", `ALTER TABLE sessions ADD COLUMN project TEXT NOT NULL DEFAULT ''`},
		{"archived", `ALTER TABLE sessions ADD COLUMN archived INTEGER NOT NULL DEFAULT 0`},
		{"protected", `ALTER TABLE sessions ADD COLUMN protected INTEGER NOT NULL DEFAULT 0`},
		{"usage_turns", `ALTER TABLE sessions ADD COLUMN usage_turns INTEGER NOT NULL DEFAULT 0`},
		{"input_tokens", `ALTER TABLE sessions ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`},
		{"output_tokens", `ALTER TABLE sessions ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`},
		{"cache_read_tokens", `ALTER TABLE sessions ADD COLUMN cache_read_tokens INTEGER NOT NULL DEFAULT 0`},
		{"cache_write_tokens", `ALTER TABLE sessions ADD COLUMN cache_write_tokens INTEGER NOT NULL DEFAULT 0`},
		{"fact_seq", `ALTER TABLE sessions ADD COLUMN fact_seq INTEGER NOT NULL DEFAULT 0`},
		{"fact_hash", `ALTER TABLE sessions ADD COLUMN fact_hash TEXT NOT NULL DEFAULT ''`},
		{"task_id", `ALTER TABLE sessions ADD COLUMN task_id TEXT NOT NULL DEFAULT ''`},
		{"task_epoch", `ALTER TABLE sessions ADD COLUMN task_epoch INTEGER NOT NULL DEFAULT 0`},
	}
	for _, add := range additions {
		if columns[add.name] {
			continue
		}
		if _, err := db.Exec(add.ddl); err != nil {
			return fmt.Errorf("session: migrate add %s: %w", add.name, err)
		}
	}
	return nil
}

// tableColumns reports the columns of a table by name.
func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, fmt.Errorf("session: inspect %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]bool{}
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue any
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return nil, fmt.Errorf("session: scan %s columns: %w", table, err)
		}
		out[name] = true
	}
	return out, rows.Err()
}

// configDir locates the machine-level directory holding ohgo state.
//
// It delegates to state so the session database lives in exactly one place on
// the machine; sessions are global across projects and outlive any project's
// .ohgo directory.
func configDir() (string, error) {
	return state.Dir()
}
