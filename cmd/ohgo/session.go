package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/tui"
	"github.com/spf13/cobra"
)

// persistTurn appends a completed turn to the session transcript.
//
// The stored conversation is what the model may replay, not everything the
// user saw. TranscriptTurn withholds narration, superseded candidates, and
// terminal refusals; a refused candidate stays available to the completion
// evaluator and its bounded claim issues are persisted with the durable task.
// Storing the refused prose would put words in the model's history that no
// publication transaction accepted.
//
// A write failure is reported but never fails the run: the conversation is
// still correct in memory, and aborting a working turn because a log insert
// failed would be the worse trade.
func persistTurn(store *session.Store, sess session.Session, turn agent.Turn) {
	turn = agent.TranscriptTurn(turn)
	if !turn.Conversational() {
		// A turn that produced no visible text and no tool call was an
		// observation, not conversation: it has no replayable form.
		return
	}
	assistant, err := session.FromAgentMessage(agent.AssistantMessage{Message: turn.Assistant})
	if err == nil && assistant.Role != "" {
		if err := store.Append(sess.ID, assistant); err != nil {
			fmt.Fprintf(os.Stderr, "ohgo: could not save turn: %v\n", err)
		}
	}
	for _, outcome := range turn.Results {
		stored, err := session.FromAgentMessage(agent.ToolResultMessage{
			ToolCallID: outcome.CallID,
			ToolName:   outcome.ToolName,
			Content:    ai.TextBlocks(outcome.Result.Text),
			IsError:    outcome.Result.IsError,
		})
		if err != nil || stored.Role == "" {
			continue
		}
		if err := store.Append(sess.ID, stored); err != nil {
			fmt.Fprintf(os.Stderr, "ohgo: could not save tool result: %v\n", err)
		}
	}
	// Tool calls, probe observations, and diffs live in the append-only fact
	// log, separate from the transcript and the materialized session state.
	// Arguments and result text stay in the transcript; the log records the
	// auditable metadata and prefix position. Failure is reported, never fatal
	// to a working turn.
	if err := store.AppendTurnFacts(sess.ID, turn); err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: could not save turn facts: %v\n", err)
	}
}

// resumeSessionFromStore reconciles a stored session's materialized state
// against its append-only fact log and records the resume boundary.
//
// A cached row that disagrees with the log is rebuilt from the log, so a
// resumed session never runs on a stale prefix or conflicting state. A corrupt
// fact chain fails closed instead of trusting either copy. The returned notice
// is non-empty when reconciliation repaired or baselined the view.
func resumeSessionFromStore(store *session.Store, id int64, source string) (session.Session, string, error) {
	sess, report, err := store.Reconcile(id)
	if err != nil {
		return session.Session{}, "", err
	}
	notice := ""
	switch {
	case report.Repaired:
		notice = "session state rebuilt from its fact log: " + report.Reason
	case report.Baseline:
		notice = "session fact log baselined from the stored session"
	}
	if _, err := store.AppendFact(id, session.FactSessionResumed, map[string]any{"source": source}); err == nil {
		if updated, getErr := store.Get(id); getErr == nil {
			sess = updated
		}
	}
	return sess, notice, nil
}

// openStore opens the session database without creating a session. A store
// that cannot be opened is not fatal: running without persistence is better
// than refusing to run at all, so the failure is reported and a nil store
// is returned. It is the shared seam behind openSession and the onboarding
// wizard, which must open the store before the project identity (and hence
// the session) exists.
func openStore() (*session.Store, func(), error) {
	path, err := session.DefaultPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: sessions disabled: %v\n", err)
		return nil, func() {}, nil
	}
	store, err := session.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: sessions disabled: %v\n", err)
		return nil, func() {}, nil
	}
	return store, func() { _ = store.Close() }, nil
}

// openSession opens the store and either resumes or creates a session.
//
// A resume id that does not exist *is* fatal, because silently
// starting an empty session would look like the history was lost.
func openSession(opts options, resumeID int64) (*session.Store, *session.Session, func(), error) {
	store, closeStore, err := openStore()
	if err != nil {
		return nil, nil, nil, err
	}
	if store == nil {
		return nil, nil, closeStore, nil
	}

	if resumeID > 0 {
		sess, _, err := resumeSessionFromStore(store, resumeID, "open")
		if err != nil {
			_ = store.Close()
			if errors.Is(err, session.ErrSessionNotFound) {
				return nil, nil, nil, fmt.Errorf("%w: %d", session.ErrSessionNotFound, resumeID)
			}
			return nil, nil, nil, err
		}
		return store, &sess, func() { _ = store.Close() }, nil
	}

	sess, err := store.CreateWith(session.CreateOptions{
		Cwd:       opts.root,
		Model:     opts.model.Ref(),
		Workspace: opts.authority().String(),
		Project:   opts.projectID,
	})
	if err != nil {
		_ = store.Close()
		fmt.Fprintf(os.Stderr, "ohgo: sessions disabled: %v\n", err)
		return nil, nil, func() {}, nil
	}
	return store, &sess, func() { _ = store.Close() }, nil
}

// recordRunAuthority persists the authority a one-shot turn actually runs
// under.
//
// The one-shot path decides its workspace before the loop exists and can move
// again at the tool boundary. The in-memory session must carry that move and
// the durable snapshot must agree with it, otherwise `ohgo sessions show`
// reports BUILD for a turn that ran under FUZZ and a later resume restores the
// wrong starting authority. A storage failure is reported but never fails a
// run: execution is already correct in memory.
func recordRunAuthority(store *session.Store, sess *session.Session, ws workspace.Workspace, model ai.Model) {
	if sess == nil {
		return
	}
	sess.Workspace = ws.String()
	sess.Model = model.Ref()
	if store == nil {
		return
	}
	if err := store.SetAuthority(sess.ID, ws.String(), model.Ref()); err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: could not record session authority: %v\n", err)
	}
}

// recordRunUsage persists the measured token ledger for one run.
//
// It reads the run's own turns, not the process-cumulative log, so a REPL that
// runs several turns adds each run exactly once. A provider that reports no
// usage leaves the session ledger unchanged: the runtime must not fabricate a
// measured zero. The in-memory session is updated as well, so a later turn in
// the same process sees the same totals the durable row holds. A storage
// failure is reported but never fails the run.
func recordRunUsage(store *session.Store, sess *session.Session, turns []agent.Turn) {
	if sess == nil {
		return
	}
	measured := session.MeasuredUsage(turns)
	if !measured.Known() && measured.Input == 0 && measured.Output == 0 &&
		measured.CacheRead == 0 && measured.CacheWrite == 0 {
		return
	}
	sess.Usage.Add(measured)
	if store == nil {
		return
	}
	if err := store.AddUsage(sess.ID, measured); err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: could not record session usage: %v\n", err)
	}
}

// installSessionManager wires the /sessions Session Manager: the roster
// listing, the resume opener, and the write actions (new, rename, archive,
// delete). A nil store installs nothing, so the command reports itself
// unavailable rather than panicking.
func installSessionManager(program *tui.Program, store *session.Store, held *harness, opts options) {
	if store == nil {
		return
	}
	program.SetSessionBrowser(
		func() ([]tui.SessionItem, error) {
			// The browser reads the harness's project, not the startup
			// snapshot: onboarding commits the identity after the browser is
			// installed, and the listing must follow it.
			list, err := store.ListByProject(held.projectID, 50)
			if err != nil {
				return nil, err
			}
			ids := make([]int64, 0, len(list))
			for _, sess := range list {
				ids = append(ids, sess.ID)
			}
			stats, err := store.Stats(ids)
			if err != nil {
				return nil, err
			}
			items := make([]tui.SessionItem, 0, len(list))
			for _, sess := range list {
				stat := stats[sess.ID]
				usage := sess.Usage
				if !usage.Known() {
					usage = stat.Usage
				}
				tokens := stat.Tokens
				measured := usage.Known()
				if measured {
					tokens = usage.Total()
				}
				items = append(items, tui.SessionItem{
					ID:             sess.ID,
					Title:          sess.Title,
					Model:          sess.Model,
					Updated:        sess.UpdatedAt.Format("2006-01-02 15:04"),
					Cwd:            sess.Cwd,
					Tokens:         tokens,
					TokensMeasured: measured,
					Messages:       stat.Messages,
					Prompt:         stat.Prompt,
					InitialPrompt:  stat.InitialPrompt,
					Protected:      sess.Protected,
				})
			}
			return items, nil
		},
		func(id int64) (*session.Session, tui.OpenedSession, error) {
			sess, notice, err := resumeSessionFromStore(store, id, "session-manager")
			if err != nil {
				return nil, tui.OpenedSession{}, err
			}
			stored, err := store.Messages(id, 0)
			if err != nil {
				return nil, tui.OpenedSession{}, fmt.Errorf("load session %d: %w", id, err)
			}
			history, err := session.Replay(stored)
			if err != nil {
				return nil, tui.OpenedSession{}, fmt.Errorf("load session %d: %w", id, err)
			}
			held.bindSession(&sess)
			if opts.sessionID != nil {
				opts.sessionID.Store(sess.ID)
			}
			resumeNotice := fmt.Sprintf("resumed session %d (%d messages)", id, len(history))
			if notice != "" {
				resumeNotice += "; " + notice
			}
			return &sess, tui.OpenedSession{
				History: history,
				Entries: tui.EntriesFromMessages(history),
				Notice:  resumeNotice,
			}, nil
		},
	)
	program.SetSessionActions(tui.SessionActions{
		New: func() (*session.Session, tui.OpenedSession, error) {
			sess, err := store.CreateWith(session.CreateOptions{
				Cwd:       opts.root,
				Model:     held.model.Ref(),
				Workspace: opts.authority().String(),
				Project:   held.projectID,
			})
			if err != nil {
				return nil, tui.OpenedSession{}, err
			}
			held.bindSession(&sess)
			if opts.sessionID != nil {
				opts.sessionID.Store(sess.ID)
			}
			return &sess, tui.OpenedSession{
				Notice: fmt.Sprintf("started new session %d", sess.ID),
			}, nil
		},
		Rename:       func(id int64, title string) error { return store.SetTitle(id, title) },
		SetProtected: func(id int64, protected bool) error { return store.SetProtected(id, protected) },
		Archive:      func(id int64) error { return store.SetArchived(id, true) },
		Delete:       func(id int64) error { return store.Delete(id) },
		BindTask: func(id int64, taskID string) error {
			_, err := store.BindTask(id, taskID)
			return err
		},
		DetachTask: func(id int64) error {
			_, err := store.DetachTask(id)
			return err
		},
	})
}

// applySessionAuthority restores a resumed session's effective workspace and
// model, then records the result as the session's snapshot.
//
// A running/resumable session owns its resolved model identity (§13): if the
// global configuration changed since the session was created, the session must
// not silently switch models on restart (I8). An explicit flag or environment
// override still wins, and is then written back so the snapshot stays truthful
// (§31).
//
// resolve is a parameter rather than a registry so a test can drive it with
// catalog.Resolve and stay offline.
func applySessionAuthority(cmd *cobra.Command, opts *options, resolve func(string) (ai.Model, error), store *session.Store, sess *session.Session) error {
	return applySessionAuthorityWithFallback(cmd, opts, resolve, defaultModelFallback(resolve), store, sess)
}

// applySessionAuthorityWithFallback is applySessionAuthority with an explicit
// replacement selector for a session snapshot whose dynamic model has retired.
func applySessionAuthorityWithFallback(cmd *cobra.Command, opts *options, resolve func(string) (ai.Model, error), fallback modelFallback, store *session.Store, sess *session.Session) error {
	if sess == nil {
		return nil
	}
	explicitWorkspace := flagValue(cmd, "workspace") != ""
	explicitModel := flagValue(cmd, "model") != "" || strings.TrimSpace(os.Getenv("OHGO_MODEL")) != ""

	if explicitWorkspace {
		// The CLI already resolved and validated this; re-read it so the
		// function is self-consistent rather than depending on the caller.
		if ws, err := workspace.Parse(flagValue(cmd, "workspace")); err == nil {
			opts.setAuthority(ws)
		}
	} else if ws, err := workspace.Parse(sess.Workspace); err == nil {
		opts.setAuthority(ws)
	}
	if !explicitModel && strings.TrimSpace(sess.Model) != "" {
		resolved, warning, err := resolveConfiguredModel(sess.Model, resolve, fallback)
		if err != nil {
			return fmt.Errorf("resume: session model %q: %w", sess.Model, err)
		}
		if warning != "" {
			opts.addModelNotice(warning)
			reportModelWarning(warning)
		}
		opts.model = resolved
		opts.maxTokens = resolveMaxTokens(opts.settings, resolved)
	}

	// Snapshot the effective authority so a later run restores what actually
	// executed rather than what the configuration happened to say this time.
	effective := opts.model.Ref()
	if store != nil && (sess.Workspace != opts.authority().String() || sess.Model != effective) {
		if err := store.SetAuthority(sess.ID, opts.authority().String(), effective); err != nil {
			fmt.Fprintf(os.Stderr, "ohgo: could not record session authority: %v\n", err)
		}
	}
	return nil
}

// loadHistory replays a stored transcript so a resumed session continues from
// where it left off.
//
// A replay failure is fatal: starting from an empty history would look
// identical to the session having been wiped.
func loadHistory(store *session.Store, sess *session.Session) ([]agent.Message, error) {
	if store == nil || sess == nil {
		return nil, nil
	}
	stored, err := store.Messages(sess.ID, 0)
	if err != nil {
		return nil, fmt.Errorf("load session %d: %w", sess.ID, err)
	}
	return session.Replay(stored)
}
