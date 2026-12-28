package agenttx

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ActiveTransaction is the one unapplied transaction a workspace session is
// currently working in.
//
// It is derived runtime state, never authority: the transaction directory
// under .agent-tx remains the source of truth for the changed bytes and the
// optional backend. A session only caches the id, shadow root, and paths so
// later shell commands, checks, and file tools observe the same candidate
// workspace instead of splitting across host and shadow.
type ActiveTransaction struct {
	// TxID is the agent-tx transaction identity.
	TxID string
	// ShadowRoot is the absolute shadow workspace root holding staged bytes.
	ShadowRoot string
	// Changes are the cumulative changed paths, keyed by repository-relative
	// slash path and ordered by path when rendered.
	Changes map[string]FileChange
}

// Paths returns the active changed paths in deterministic order.
func (a ActiveTransaction) Paths() []string {
	out := make([]string, 0, len(a.Changes))
	for path := range a.Changes {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// Session tracks the active optional transaction shared by the execution
// tools of one workspace.
//
// The zero value is not usable; construct with NewSession. A nil session means
// the native execution path and no transaction awareness.
type Session struct {
	mu     sync.Mutex
	root   string
	active *ActiveTransaction
	// boundary is the effective agent-tx configuration for this run when the
	// shadow boundary is selected. Direct file tools use it to begin the same
	// transaction a shell command would create, so a run cannot split edits
	// between host and shadow. Nil means the native host path.
	boundary *Config
	// pendingProbe discovers active transactions on disk without mutating
	// them. The host supplies it with its resolved probe config; nil disables
	// the foreign-transaction guard for embedders that own no tx binary.
	pendingProbe func(context.Context) ([]PendingTransaction, error)
}

// NewSession returns a transaction session bound to workspace root.
func NewSession(root string) *Session {
	return &Session{root: root}
}

// Root returns the workspace root the session is bound to.
func (s *Session) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

// ShadowRootFor returns the conventional shadow directory for txID. The
// transaction id was validated against path separators by the receipt parser
// before this is called.
func ShadowRootFor(root, txID string) string {
	path := filepath.Join(root, ".agent-tx", txID, "shadow")
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// Active returns a copy of the currently active transaction, or false when no
// transaction is open.
func (s *Session) Active() (ActiveTransaction, bool) {
	if s == nil {
		return ActiveTransaction{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return ActiveTransaction{}, false
	}
	return s.active.clone(), true
}

// SetActive records txID as the workspace's open transaction. Later tools
// continue in its shadow until a commit, abort, or stale-status reset.
func (s *Session) SetActive(txID, shadowRoot string, changes []FileChange) {
	if s == nil {
		return
	}
	txID = strings.TrimSpace(txID)
	if txID == "" {
		return
	}
	if strings.TrimSpace(shadowRoot) == "" {
		shadowRoot = ShadowRootFor(s.root, txID)
	}
	active := &ActiveTransaction{
		TxID:       txID,
		ShadowRoot: shadowRoot,
		Changes:    map[string]FileChange{},
	}
	active.merge(changes)
	s.mu.Lock()
	s.active = active
	s.mu.Unlock()
}

// ObserveChanges merges one command's changed files into the active
// transaction. It ignores a txID that is not the session's active transaction.
func (s *Session) ObserveChanges(txID string, changes []FileChange) {
	if s == nil || len(changes) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil || s.active.TxID != txID {
		return
	}
	s.active.merge(changes)
}

// ObservePath records one file tool mutation in the active transaction shadow.
func (s *Session) ObservePath(txID, path, op string) {
	if s == nil || strings.TrimSpace(path) == "" {
		return
	}
	s.ObserveChanges(txID, []FileChange{{
		Path: filepath.ToSlash(strings.TrimSpace(path)),
		Op:   strings.ToLower(strings.TrimSpace(op)),
	}})
}

// Clear forgets the active transaction. It does not commit or abort the
// transaction on disk; callers clear after a confirmed apply/discard or after
// a status probe reports the transaction is no longer active.
func (s *Session) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.active = nil
	s.mu.Unlock()
}

// SetBoundaryConfig records the effective agent-tx configuration for this
// run. Nil (or a disabled config) restores the native host path. Direct file
// tools use an enabled, non-auto-apply boundary to begin the candidate
// transaction before their first edit; auto-apply runs commit through the
// shell tool and keep direct edits on the host.
func (s *Session) SetBoundaryConfig(cfg *Config) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg == nil || !cfg.Enabled {
		s.boundary = nil
		return
	}
	copied := *cfg
	s.boundary = &copied
}

// BoundaryConfig returns the configured boundary for this run, when one is
// selected.
func (s *Session) BoundaryConfig() (Config, bool) {
	if s == nil {
		return Config{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.boundary == nil || !s.boundary.Enabled {
		return Config{}, false
	}
	return *s.boundary, true
}

// SetPendingProbe installs the host's read-only discovery of active
// transactions on disk. It never grants authority and is optional: nil keeps
// the native non-tx path exactly as before.
func (s *Session) SetPendingProbe(probe func(context.Context) ([]PendingTransaction, error)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.pendingProbe = probe
	s.mu.Unlock()
}

// PendingTransactions lists active transactions with staged changes on disk.
// The result is the session's foreign/pending view: callers compare each id
// with Active to distinguish the owned candidate workspace from a transaction
// left pending in another session or an earlier run.
func (s *Session) PendingTransactions(ctx context.Context) ([]PendingTransaction, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	probe := s.pendingProbe
	s.mu.Unlock()
	if probe == nil {
		return nil, nil
	}
	return probe(ctx)
}

func (a *ActiveTransaction) clone() ActiveTransaction {
	out := ActiveTransaction{
		TxID:       a.TxID,
		ShadowRoot: a.ShadowRoot,
		Changes:    make(map[string]FileChange, len(a.Changes)),
	}
	for key, change := range a.Changes {
		out.Changes[key] = change
	}
	return out
}

func (a *ActiveTransaction) merge(changes []FileChange) {
	if a.Changes == nil {
		a.Changes = map[string]FileChange{}
	}
	for _, change := range changes {
		path := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(change.Path)), "./")
		if path == "" || path == "." || path == ".." || strings.HasPrefix(path, "../") {
			continue
		}
		change.Path = path
		change.Op = strings.ToLower(strings.TrimSpace(change.Op))
		if change.Op == "" {
			change.Op = "modify"
		}
		a.Changes[path] = change
	}
}
