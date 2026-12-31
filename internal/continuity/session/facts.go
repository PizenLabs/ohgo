package session

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// FactKind identifies one durable session fact.
//
// Facts are the append-only event log for a conversation. The sessions table
// row is a materialized view derived from them: a fact is never updated or
// deleted while the session exists, and a stale or divergent row is rebuilt
// from the log instead of trusting its cached state.
type FactKind string

// Session fact kinds.
const (
	// FactSessionCreated records a new session's immutable origin.
	FactSessionCreated FactKind = "session.created"
	// FactSessionSnapshot baselines a session row created before the fact log
	// existed, so its pre-existing state is preserved in the log rather than
	// silently dropped or rewritten.
	FactSessionSnapshot FactKind = "session.snapshot"
	// FactSessionResumed records an explicit resume boundary.
	FactSessionResumed FactKind = "session.resumed"
	// FactSessionAuthority records the effective workspace and model.
	FactSessionAuthority FactKind = "session.authority"
	// FactSessionTitle records a title change.
	FactSessionTitle FactKind = "session.title"
	// FactSessionArchived records an archive transition.
	FactSessionArchived FactKind = "session.archived"
	// FactSessionProtected records a protection transition.
	FactSessionProtected FactKind = "session.protected"
	// FactSessionUsage records a measured provider usage delta.
	FactSessionUsage FactKind = "session.usage"
	// FactMessageAppended records that a transcript row was appended at a
	// sequence. The transcript table holds the payload; the fact records the
	// prefix position without duplicating the message.
	FactMessageAppended FactKind = "message.appended"
	// FactTaskBound records that a durable task was attached to this session.
	FactTaskBound FactKind = "task.bound"
	// FactTaskDetached records that the session's task binding was cleared.
	FactTaskDetached FactKind = "task.detached"
	// FactToolCall records one executed tool call's outcome metadata.
	FactToolCall FactKind = "tool.call"
	// FactProbe records one verification, diagnosis, or probe observation.
	FactProbe FactKind = "probe.result"
	// FactDiff records one observed workspace diff (paths and transaction
	// metadata, never file contents).
	FactDiff FactKind = "diff.observed"
)

// Valid reports whether the kind is one this build defines.
func (k FactKind) Valid() bool {
	switch k {
	case FactSessionCreated, FactSessionSnapshot, FactSessionResumed,
		FactSessionAuthority, FactSessionTitle, FactSessionArchived,
		FactSessionProtected, FactSessionUsage, FactMessageAppended,
		FactTaskBound, FactTaskDetached, FactToolCall, FactProbe, FactDiff:
		return true
	default:
		return false
	}
}

// public reports whether callers outside this package may append the kind.
// State-bearing kinds are emitted only by the store methods that keep the
// materialized view consistent with them.
func (k FactKind) public() bool {
	switch k {
	case FactSessionResumed, FactToolCall, FactProbe, FactDiff:
		return true
	default:
		return false
	}
}

// Fact is one immutable entry in a session's append-only fact log.
//
// Hash is the chain digest over Prev, Seq, Kind, At, and Payload. The chain
// binds a session's prefix: a writer holding an older prefix cannot append to
// a log that has moved, and a corrupt or truncated chain is reported rather
// than silently folded into state.
type Fact struct {
	// Seq is the 1-based position in the session's chain.
	Seq int64 `json:"seq"`
	// Kind is the fact type.
	Kind FactKind `json:"kind"`
	// At is when the runtime recorded the fact.
	At time.Time `json:"at"`
	// Payload is the kind-specific JSON body. It never carries a full tool
	// argument or result payload; those live in the transcript/evidence store.
	Payload json.RawMessage `json:"payload,omitempty"`
	// Prev is the previous fact's Hash, empty for Seq 1.
	Prev string `json:"prev"`
	// Hash is this fact's chain digest.
	Hash string `json:"hash"`
}

// ReconcileReport describes what materializing a session view from its fact
// log found.
type ReconcileReport struct {
	// Facts is the number of facts in the log after reconciliation.
	Facts int
	// Baseline reports that a legacy session row with no facts was baselined
	// into a session.snapshot fact rather than losing its existing state.
	Baseline bool
	// Repaired reports that the cached sessions row disagreed with the fact
	// log and was rebuilt from it.
	Repaired bool
	// Reason explains a baseline or repair in human-readable terms. Empty when
	// the cached view already matched the log.
	Reason string
}

// Fact log errors, matched with errors.Is.
var (
	// ErrStalePrefix means a writer tried to append against a fact prefix that
	// is no longer the session's current head. The append did not happen.
	ErrStalePrefix = errors.New("session: fact prefix conflict")
	// ErrFactLogCorrupt means the stored fact chain failed its integrity check.
	ErrFactLogCorrupt = errors.New("session: corrupt session fact log")
	// ErrUnknownFactKind means a fact kind is not defined by this build or is
	// not appendable through the public API.
	ErrUnknownFactKind = errors.New("session: unknown fact kind")
	// ErrTaskBindingConflict means a task bind was attempted while the session
	// already had a different task bound. The existing binding must be
	// detached explicitly first, so a stale resume cannot overwrite it.
	ErrTaskBindingConflict = errors.New("session: task binding conflict")
)

// Typed fact payloads. Lower-case JSON keys keep the log readable and stable.
type sessionCreatedPayload struct {
	Cwd       string `json:"cwd"`
	Model     string `json:"model"`
	Workspace string `json:"workspace"`
	Project   string `json:"project"`
}

type usageFactPayload struct {
	Turns      int `json:"turns,omitempty"`
	Input      int `json:"input,omitempty"`
	Output     int `json:"output,omitempty"`
	CacheRead  int `json:"cacheRead,omitempty"`
	CacheWrite int `json:"cacheWrite,omitempty"`
}

type sessionSnapshotPayload struct {
	Cwd       string           `json:"cwd"`
	Model     string           `json:"model"`
	Workspace string           `json:"workspace"`
	Project   string           `json:"project"`
	Title     string           `json:"title,omitempty"`
	Archived  bool             `json:"archived,omitempty"`
	Protected bool             `json:"protected,omitempty"`
	Usage     usageFactPayload `json:"usage,omitempty"`
	TaskID    string           `json:"taskId,omitempty"`
	TaskEpoch int64            `json:"taskEpoch,omitempty"`
	CreatedAt time.Time        `json:"createdAt"`
	UpdatedAt time.Time        `json:"updatedAt"`
}

type sessionAuthorityPayload struct {
	Workspace string `json:"workspace"`
	Model     string `json:"model"`
}

type sessionTitlePayload struct {
	Title string `json:"title"`
}

type sessionFlagPayload struct {
	Value bool `json:"value"`
}

type messageFactPayload struct {
	Seq    int64  `json:"seq"`
	Role   string `json:"role"`
	Digest string `json:"digest"`
}

type taskBindingPayload struct {
	TaskID string `json:"taskId"`
}

// ToolCallFactPayload is the metadata recorded for one tool call outcome.
type ToolCallFactPayload struct {
	CallID      string `json:"callId,omitempty"`
	Tool        string `json:"tool"`
	IsError     bool   `json:"isError,omitempty"`
	Refused     bool   `json:"refused,omitempty"`
	Mutates     bool   `json:"mutates,omitempty"`
	Failure     string `json:"failure,omitempty"`
	Transaction string `json:"transaction,omitempty"`
}

// ProbeFactPayload is the metadata recorded for one verification, diagnosis,
// or probe observation.
type ProbeFactPayload struct {
	CallID    string `json:"callId,omitempty"`
	Tool      string `json:"tool"`
	Verified  bool   `json:"verified,omitempty"`
	Diagnosed bool   `json:"diagnosed,omitempty"`
	Failure   string `json:"failure,omitempty"`
}

// DiffFactPayload is the metadata recorded for one observed workspace diff:
// paths and transaction identity only, never file contents.
type DiffFactPayload struct {
	CallID      string   `json:"callId,omitempty"`
	Tool        string   `json:"tool"`
	Paths       []string `json:"paths,omitempty"`
	Staged      bool     `json:"staged,omitempty"`
	Mutates     bool     `json:"mutates,omitempty"`
	Transaction string   `json:"transaction,omitempty"`
	Outcome     string   `json:"outcome,omitempty"`
}

// sessionView is the materialized state derived by folding a session's facts.
type sessionView struct {
	Cwd       string
	Model     string
	Workspace string
	Project   string
	Title     string
	Archived  bool
	Protected bool
	Usage     Usage
	TaskID    string
	TaskEpoch int64
	CreatedAt time.Time
	UpdatedAt time.Time
	FactSeq   int64
	FactHash  string
}

func viewFromSession(sess Session) sessionView {
	return sessionView{
		Cwd:       sess.Cwd,
		Model:     sess.Model,
		Workspace: sess.Workspace,
		Project:   sess.Project,
		Title:     sess.Title,
		Archived:  sess.Archived,
		Protected: sess.Protected,
		Usage:     sess.Usage,
		TaskID:    sess.TaskID,
		TaskEpoch: sess.TaskEpoch,
		CreatedAt: sess.CreatedAt,
		UpdatedAt: sess.UpdatedAt,
		FactSeq:   sess.FactSeq,
		FactHash:  sess.FactHash,
	}
}

func sessionFromView(id int64, view sessionView) Session {
	return Session{
		ID:        id,
		CreatedAt: view.CreatedAt,
		UpdatedAt: view.UpdatedAt,
		Cwd:       view.Cwd,
		Model:     view.Model,
		Workspace: view.Workspace,
		Project:   view.Project,
		Title:     view.Title,
		Archived:  view.Archived,
		Protected: view.Protected,
		Usage:     view.Usage,
		TaskID:    view.TaskID,
		TaskEpoch: view.TaskEpoch,
		FactSeq:   view.FactSeq,
		FactHash:  view.FactHash,
	}
}

func usageFact(u Usage) usageFactPayload {
	return usageFactPayload(u)
}

func (p usageFactPayload) usage() Usage {
	return Usage(p)
}

func snapshotPayload(view sessionView) sessionSnapshotPayload {
	return sessionSnapshotPayload{
		Cwd: view.Cwd, Model: view.Model, Workspace: view.Workspace,
		Project: view.Project, Title: view.Title,
		Archived: view.Archived, Protected: view.Protected,
		Usage: usageFact(view.Usage), TaskID: view.TaskID, TaskEpoch: view.TaskEpoch,
		CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt,
	}
}

// factHash is the chain digest for one fact. JSON payloads are already
// canonicalized by encoding/json's map key ordering; struct payloads are
// marshaled by their declared field order, so the log is deterministic for the
// same fact.
func factHash(prev string, seq int64, kind FactKind, at time.Time, payload []byte) string {
	h := sha256.New()
	h.Write([]byte(prev))
	h.Write([]byte{'\n'})
	h.Write([]byte(strconv.FormatInt(seq, 10)))
	h.Write([]byte{'\n'})
	h.Write([]byte(kind))
	h.Write([]byte{'\n'})
	h.Write([]byte(at.UTC().Format(time.RFC3339Nano)))
	h.Write([]byte{'\n'})
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func marshalPayload(payload any) ([]byte, error) {
	if payload == nil {
		return []byte("{}"), nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// applyFact folds one fact into view. Unknown kinds and malformed payloads are
// refused: a state projection must never guess at a fact it cannot interpret.
func applyFact(view *sessionView, fact Fact) error {
	if !json.Valid(fact.Payload) {
		return fmt.Errorf("%w: fact %d has invalid JSON payload", ErrFactLogCorrupt, fact.Seq)
	}
	switch fact.Kind {
	case FactSessionCreated:
		var payload sessionCreatedPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.Cwd = payload.Cwd
		view.Model = payload.Model
		view.Workspace = payload.Workspace
		if view.Workspace == "" {
			view.Workspace = DefaultWorkspace
		}
		view.Project = payload.Project
		view.CreatedAt = fact.At
		view.UpdatedAt = fact.At
	case FactSessionSnapshot:
		var payload sessionSnapshotPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.Cwd = payload.Cwd
		view.Model = payload.Model
		view.Workspace = payload.Workspace
		if view.Workspace == "" {
			view.Workspace = DefaultWorkspace
		}
		view.Project = payload.Project
		view.Title = payload.Title
		view.Archived = payload.Archived
		view.Protected = payload.Protected
		view.Usage = payload.Usage.usage()
		view.TaskID = payload.TaskID
		view.TaskEpoch = payload.TaskEpoch
		view.CreatedAt = payload.CreatedAt
		view.UpdatedAt = payload.UpdatedAt
	case FactSessionResumed:
		// A resume boundary is recorded for provenance; it does not change the
		// session's identity or state, and it must not rewrite prior facts.
	case FactSessionAuthority:
		var payload sessionAuthorityPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.Workspace = payload.Workspace
		if view.Workspace == "" {
			view.Workspace = DefaultWorkspace
		}
		view.Model = payload.Model
		view.UpdatedAt = fact.At
	case FactSessionTitle:
		var payload sessionTitlePayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.Title = payload.Title
	case FactSessionArchived:
		var payload sessionFlagPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.Archived = payload.Value
	case FactSessionProtected:
		var payload sessionFlagPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.Protected = payload.Value
	case FactSessionUsage:
		var payload usageFactPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.Usage.Add(payload.usage())
	case FactMessageAppended:
		// The transcript table holds the message. The fact records only the
		// prefix position and timestamp; message append touches updated_at.
		var payload messageFactPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.UpdatedAt = fact.At
	case FactTaskBound:
		var payload taskBindingPayload
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			return fmt.Errorf("%w: fact %d: %v", ErrFactLogCorrupt, fact.Seq, err)
		}
		view.TaskID = payload.TaskID
		view.TaskEpoch++
	case FactTaskDetached:
		view.TaskID = ""
		view.TaskEpoch++
	case FactToolCall, FactProbe, FactDiff:
		// Operational event facts: the log records them, and the materialized
		// session state intentionally has no column for them. Keeping them
		// separate is the point: the event log is auditable without rewriting
		// session cache on every call.
	default:
		return fmt.Errorf("%w: %q", ErrUnknownFactKind, fact.Kind)
	}
	view.FactSeq = fact.Seq
	view.FactHash = fact.Hash
	return nil
}

func viewsEqual(a, b sessionView) bool {
	if a.Cwd != b.Cwd || a.Model != b.Model || a.Workspace != b.Workspace || a.Project != b.Project ||
		a.Title != b.Title || a.Archived != b.Archived || a.Protected != b.Protected ||
		a.Usage != b.Usage || a.TaskID != b.TaskID || a.TaskEpoch != b.TaskEpoch ||
		a.FactSeq != b.FactSeq || a.FactHash != b.FactHash {
		return false
	}
	return a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

func foldFacts(facts []Fact) (sessionView, error) {
	var view sessionView
	prev := ""
	for i, fact := range facts {
		if fact.Seq != int64(i+1) {
			return sessionView{}, fmt.Errorf("%w: sequence gap at fact %d (expected %d)", ErrFactLogCorrupt, fact.Seq, i+1)
		}
		if fact.Prev != prev {
			return sessionView{}, fmt.Errorf("%w: fact %d prev hash %q does not match %q", ErrFactLogCorrupt, fact.Seq, fact.Prev, prev)
		}
		if fact.Seq == 1 && fact.Kind != FactSessionCreated && fact.Kind != FactSessionSnapshot {
			return sessionView{}, fmt.Errorf("%w: first fact is %q, not a session origin", ErrFactLogCorrupt, fact.Kind)
		}
		expected := factHash(fact.Prev, fact.Seq, fact.Kind, fact.At, fact.Payload)
		if fact.Hash != expected {
			return sessionView{}, fmt.Errorf("%w: fact %d hash does not match its content", ErrFactLogCorrupt, fact.Seq)
		}
		if err := applyFact(&view, fact); err != nil {
			return sessionView{}, err
		}
		prev = fact.Hash
	}
	return view, nil
}

const sessionColumns = `id, created_at, updated_at, cwd, model, workspace, project, title, archived, protected, usage_turns, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, fact_seq, fact_hash, task_id, task_epoch`

func loadSessionTx(tx *sql.Tx, sessionID int64) (Session, error) {
	row := tx.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE id = ?`, sessionID)
	return scanSession(row)
}

func loadFactsTx(tx *sql.Tx, sessionID int64) ([]Fact, error) {
	rows, err := tx.Query(`SELECT seq, kind, payload, created_at, prev, hash FROM session_facts WHERE session_id = ? ORDER BY seq ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session: read facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var facts []Fact
	for rows.Next() {
		var (
			fact    Fact
			kind    string
			payload string
			created string
		)
		if err := rows.Scan(&fact.Seq, &kind, &payload, &created, &fact.Prev, &fact.Hash); err != nil {
			return nil, fmt.Errorf("session: scan fact: %w", err)
		}
		fact.Kind = FactKind(kind)
		fact.Payload = json.RawMessage(payload)
		at, err := time.Parse(time.RFC3339Nano, created)
		if err != nil {
			return nil, fmt.Errorf("%w: fact %d created_at %q: %v", ErrFactLogCorrupt, fact.Seq, created, err)
		}
		fact.At = at
		facts = append(facts, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return facts, nil
}

func writeSessionViewTx(tx *sql.Tx, sessionID int64, view sessionView) error {
	_, err := tx.Exec(
		`UPDATE sessions SET updated_at = ?, cwd = ?, model = ?, workspace = ?, project = ?,
		 title = ?, archived = ?, protected = ?, usage_turns = ?, input_tokens = ?,
		 output_tokens = ?, cache_read_tokens = ?, cache_write_tokens = ?,
		 fact_seq = ?, fact_hash = ?, task_id = ?, task_epoch = ? WHERE id = ?`,
		view.UpdatedAt.UTC().Format(time.RFC3339Nano),
		view.Cwd, view.Model, view.Workspace, view.Project, view.Title,
		boolInt(view.Archived), boolInt(view.Protected),
		view.Usage.Turns, view.Usage.Input, view.Usage.Output,
		view.Usage.CacheRead, view.Usage.CacheWrite,
		view.FactSeq, view.FactHash, view.TaskID, view.TaskEpoch, sessionID,
	)
	if err != nil {
		return fmt.Errorf("session: update materialized view: %w", err)
	}
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// appendRawFactTx writes one fact onto the chain and folds it into the
// materialized view. The caller owns view's consistency with the facts before
// the append; seq and prev are taken from view, never supplied by a model.
func appendRawFactTx(tx *sql.Tx, sessionID int64, view *sessionView, kind FactKind, payload []byte, at time.Time) (Fact, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	at = at.UTC().Truncate(time.Nanosecond)
	seq := view.FactSeq + 1
	prev := view.FactHash
	fact := Fact{
		Seq:     seq,
		Kind:    kind,
		At:      at,
		Payload: append(json.RawMessage(nil), payload...),
		Prev:    prev,
		Hash:    factHash(prev, seq, kind, at, payload),
	}
	if _, err := tx.Exec(
		`INSERT INTO session_facts (session_id, seq, kind, payload, created_at, prev, hash) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		sessionID, fact.Seq, string(fact.Kind), string(fact.Payload),
		at.Format(time.RFC3339Nano), fact.Prev, fact.Hash,
	); err != nil {
		return Fact{}, fmt.Errorf("session: append fact: %w", err)
	}
	if err := applyFact(view, fact); err != nil {
		return Fact{}, err
	}
	if err := writeSessionViewTx(tx, sessionID, *view); err != nil {
		return Fact{}, err
	}
	return fact, nil
}

// reconcileTx folds the session's fact log, validates its chain, and repairs a
// divergent materialized row. A legacy row with no facts is baselined into a
// session.snapshot fact so its pre-existing state remains derivable.
func reconcileTx(tx *sql.Tx, sessionID int64) (Session, ReconcileReport, error) {
	row, err := loadSessionTx(tx, sessionID)
	if err != nil {
		return Session{}, ReconcileReport{}, err
	}
	facts, err := loadFactsTx(tx, sessionID)
	if err != nil {
		return Session{}, ReconcileReport{}, err
	}
	report := ReconcileReport{Facts: len(facts)}
	if len(facts) == 0 {
		view := viewFromSession(row)
		payload, err := marshalPayload(snapshotPayload(view))
		if err != nil {
			return Session{}, report, fmt.Errorf("session: encode snapshot fact: %w", err)
		}
		now := time.Now().UTC()
		if _, err := appendRawFactTx(tx, sessionID, &view, FactSessionSnapshot, payload, now); err != nil {
			return Session{}, report, err
		}
		report.Facts = 1
		report.Baseline = true
		report.Reason = "materialized view baselined from existing session row"
		return sessionFromView(sessionID, view), report, nil
	}

	view, err := foldFacts(facts)
	if err != nil {
		return Session{}, report, err
	}
	rowView := viewFromSession(row)
	if viewsEqual(rowView, view) {
		return sessionFromView(sessionID, view), report, nil
	}

	reason := "materialized view state differed from the fact log"
	switch {
	case row.FactSeq > view.FactSeq:
		reason = "materialized view was ahead of the fact log"
	case row.FactSeq == view.FactSeq && row.FactHash != view.FactHash:
		reason = "materialized view prefix hash did not match the fact log"
	}
	if err := writeSessionViewTx(tx, sessionID, view); err != nil {
		return Session{}, report, err
	}
	report.Repaired = true
	report.Reason = fmt.Sprintf("%s; rebuilt from log prefix %d (%s)", reason, view.FactSeq, view.FactHash)
	return sessionFromView(sessionID, view), report, nil
}

// appendFactTx appends one fact, keeping the materialized row in sync. If the
// cached row head disagrees with the actual fact head, the row is reconciled
// from the log before the append so stale cache state can never become the
// base of a new fact.
func appendFactTx(tx *sql.Tx, sessionID int64, kind FactKind, payload any, expectedPrefix string, at time.Time) (Fact, error) {
	if !kind.Valid() {
		return Fact{}, fmt.Errorf("%w: %q", ErrUnknownFactKind, kind)
	}
	row, err := loadSessionTx(tx, sessionID)
	if err != nil {
		return Fact{}, err
	}
	var lastSeq int64
	var lastHash string
	err = tx.QueryRow(`SELECT seq, hash FROM session_facts WHERE session_id = ? ORDER BY seq DESC LIMIT 1`, sessionID).Scan(&lastSeq, &lastHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Fact{}, fmt.Errorf("session: read fact head: %w", err)
	}
	view := viewFromSession(row)
	needsReconcile := kind != FactSessionCreated &&
		(row.FactSeq != lastSeq || row.FactHash != lastHash || row.FactSeq == 0)
	if needsReconcile {
		if _, _, err := reconcileTx(tx, sessionID); err != nil {
			return Fact{}, err
		}
		row, err = loadSessionTx(tx, sessionID)
		if err != nil {
			return Fact{}, err
		}
		view = viewFromSession(row)
	}
	if expectedPrefix != "" && view.FactHash != expectedPrefix {
		return Fact{}, fmt.Errorf("%w: session %d is at prefix %s, caller expected %s", ErrStalePrefix, sessionID, view.FactHash, expectedPrefix)
	}
	if kind == FactTaskBound {
		body, err := marshalPayload(payload)
		if err != nil {
			return Fact{}, err
		}
		var binding taskBindingPayload
		if err := json.Unmarshal(body, &binding); err != nil {
			return Fact{}, fmt.Errorf("session: encode task binding: %w", err)
		}
		if strings.TrimSpace(binding.TaskID) == "" {
			return Fact{}, errors.New("session: task binding requires a task id")
		}
		if view.TaskID != "" && view.TaskID != binding.TaskID {
			return Fact{}, fmt.Errorf("%w: session %d already has task %q bound; detach it before binding %q", ErrTaskBindingConflict, sessionID, view.TaskID, binding.TaskID)
		}
	}
	body, err := marshalPayload(payload)
	if err != nil {
		return Fact{}, fmt.Errorf("session: encode fact: %w", err)
	}
	return appendRawFactTx(tx, sessionID, &view, kind, body, at)
}

// appendStateFact appends one state-bearing fact for a session inside its own
// transaction. It is the one path state mutators use, so the fact log and the
// materialized view can never be updated independently.
func (s *Store) appendStateFact(sessionID int64, kind FactKind, payload any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("session: begin %s: %w", kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := appendFactTx(tx, sessionID, kind, payload, "", time.Time{}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("session: commit %s: %w", kind, err)
	}
	return nil
}

// messageDigest fingerprints a stored message payload for the append fact.
// The transcript row already holds the payload; the fact only needs to prove
// which bytes the prefix position covered.
func messageDigest(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// AppendFact appends one public event fact to a session's fact log.
//
// expectedPrefix is optional: when non-empty, the append applies only if the
// session's current prefix hash equals it, otherwise ErrStalePrefix is
// returned and the log is unchanged.
func (s *Store) appendFactAt(sessionID int64, kind FactKind, payload any, expectedPrefix string) (Fact, error) {
	if !kind.public() {
		return Fact{}, fmt.Errorf("%w: %q is not appendable through AppendFact", ErrUnknownFactKind, kind)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Fact{}, fmt.Errorf("session: begin fact: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	fact, err := appendFactTx(tx, sessionID, kind, payload, expectedPrefix, time.Time{})
	if err != nil {
		return Fact{}, err
	}
	if err := tx.Commit(); err != nil {
		return Fact{}, fmt.Errorf("session: commit fact: %w", err)
	}
	return fact, nil
}

// AppendFact appends one event fact without a prefix check.
func (s *Store) AppendFact(sessionID int64, kind FactKind, payload any) (Fact, error) {
	return s.appendFactAt(sessionID, kind, payload, "")
}

// AppendFactAt appends one event fact only if the session is still at
// expectedPrefix. A stale writer gets ErrStalePrefix instead of appending to a
// prefix it never observed.
func (s *Store) AppendFactAt(sessionID int64, kind FactKind, payload any, expectedPrefix string) (Fact, error) {
	return s.appendFactAt(sessionID, kind, payload, expectedPrefix)
}

func (s *Store) bindTaskAt(sessionID int64, taskID, expectedPrefix string) (Fact, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Fact{}, fmt.Errorf("session: begin task bind: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	fact, err := appendFactTx(tx, sessionID, FactTaskBound, taskBindingPayload{TaskID: strings.TrimSpace(taskID)}, expectedPrefix, time.Time{})
	if err != nil {
		return Fact{}, err
	}
	if err := tx.Commit(); err != nil {
		return Fact{}, fmt.Errorf("session: commit task bind: %w", err)
	}
	return fact, nil
}

// BindTask records that a durable task is attached to the session. A session
// already bound to a different task refuses with ErrTaskBindingConflict until
// the binding is explicitly detached.
func (s *Store) BindTask(sessionID int64, taskID string) (Fact, error) {
	return s.bindTaskAt(sessionID, taskID, "")
}

// BindTaskAt is BindTask with an expected session prefix check.
func (s *Store) BindTaskAt(sessionID int64, taskID, expectedPrefix string) (Fact, error) {
	return s.bindTaskAt(sessionID, taskID, expectedPrefix)
}

func (s *Store) detachTaskAt(sessionID int64, expectedPrefix string) (Fact, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Fact{}, fmt.Errorf("session: begin task detach: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	fact, err := appendFactTx(tx, sessionID, FactTaskDetached, taskBindingPayload{}, expectedPrefix, time.Time{})
	if err != nil {
		return Fact{}, err
	}
	if err := tx.Commit(); err != nil {
		return Fact{}, fmt.Errorf("session: commit task detach: %w", err)
	}
	return fact, nil
}

// DetachTask clears the session's task binding in the fact log.
func (s *Store) DetachTask(sessionID int64) (Fact, error) {
	return s.detachTaskAt(sessionID, "")
}

// DetachTaskAt is DetachTask with an expected session prefix check.
func (s *Store) DetachTaskAt(sessionID int64, expectedPrefix string) (Fact, error) {
	return s.detachTaskAt(sessionID, expectedPrefix)
}

// Facts returns the append-only fact log for one session, oldest first.
func (s *Store) Facts(sessionID int64) ([]Fact, error) {
	if _, err := s.Get(sessionID); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("session: begin fact read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return loadFactsTx(tx, sessionID)
}

// Reconcile verifies a session's materialized view against its append-only
// fact log and rebuilds the view from the log when they disagree.
//
// A legacy session with no facts is baselined into a session.snapshot fact so
// its existing state is preserved rather than discarded. A corrupt fact chain
// returns ErrFactLogCorrupt and does not trust or rewrite the cached row. On
// success it returns the reconciled session, including its current FactSeq and
// FactHash prefix identity.
func (s *Store) Reconcile(sessionID int64) (Session, ReconcileReport, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Session{}, ReconcileReport{}, fmt.Errorf("session: begin reconcile: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	sess, report, err := reconcileTx(tx, sessionID)
	if err != nil {
		return Session{}, report, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, report, fmt.Errorf("session: commit reconcile: %w", err)
	}
	return sess, report, nil
}

// AppendTurnFacts records one completed turn's tool calls, probe observations,
// and diffs in the append-only session log.
//
// The log stores metadata only: tool name and call id, error/refusal/mutation
// flags, probe outcome flags, and affected paths. Tool arguments and result
// text remain in the transcript/evidence stores, so the event log is an audit
// trail and prefix record, not a second transcript. The append is best-effort
// from the caller's perspective and all facts for one turn land in one
// transaction.
func (s *Store) AppendTurnFacts(sessionID int64, turn agent.Turn) error {
	var events []struct {
		kind    FactKind
		payload any
	}
	for _, outcome := range turn.Results {
		if outcome.Result.EnvelopeFragment != nil {
			// A staged fragment has not executed; the logical call records its
			// tool/probe/diff facts when it actually runs.
			continue
		}
		result := outcome.Result
		events = append(events, struct {
			kind    FactKind
			payload any
		}{
			kind: FactToolCall,
			payload: ToolCallFactPayload{
				CallID:      outcome.CallID,
				Tool:        outcome.ToolName,
				IsError:     result.IsError,
				Refused:     outcome.Refused(),
				Mutates:     result.Mutates,
				Failure:     result.FailureClass,
				Transaction: result.TransactionID,
			},
		})
		if result.Verifies || result.Diagnosis != nil || result.Verification != nil ||
			result.FailureClass == agent.ToolFailureVerification {
			events = append(events, struct {
				kind    FactKind
				payload any
			}{
				kind: FactProbe,
				payload: ProbeFactPayload{
					CallID:    outcome.CallID,
					Tool:      outcome.ToolName,
					Verified:  result.Verifies,
					Diagnosed: result.Diagnosis != nil,
					Failure:   result.FailureClass,
				},
			})
		}
		if result.Mutates || len(result.AffectedPaths) > 0 || len(result.StagedChanges) > 0 ||
			result.TransactionOutcome != "" {
			paths := make([]string, 0, len(result.AffectedPaths)+len(result.StagedChanges))
			paths = append(paths, result.AffectedPaths...)
			for _, change := range result.StagedChanges {
				if change.Path != "" {
					paths = append(paths, change.Path)
				}
			}
			sort.Strings(paths)
			unique := paths[:0]
			for _, path := range paths {
				if len(unique) == 0 || unique[len(unique)-1] != path {
					unique = append(unique, path)
				}
			}
			events = append(events, struct {
				kind    FactKind
				payload any
			}{
				kind: FactDiff,
				payload: DiffFactPayload{
					CallID:      outcome.CallID,
					Tool:        outcome.ToolName,
					Paths:       unique,
					Staged:      len(result.StagedChanges) > 0,
					Mutates:     result.Mutates,
					Transaction: result.TransactionID,
					Outcome:     string(result.TransactionOutcome),
				},
			})
		}
	}
	if len(events) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("session: begin turn facts: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, event := range events {
		if _, err := appendFactTx(tx, sessionID, event.kind, event.payload, "", time.Time{}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("session: commit turn facts: %w", err)
	}
	return nil
}
