package tools

import (
	"fmt"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/security"
)

// WaitTool collects the output of background shell jobs.
//
// It is the read half of background execution: `bash` with `background: true`
// starts work and returns immediately, and this tool blocks until that work
// produces output or finishes. Splitting the two is what lets the agent start
// a build and keep reading code while it runs, instead of sitting idle
// through every long command.
//
// The contract, in order of importance:
//
//  1. A wait with nothing to wait for returns immediately. Blocking until
//     timeout when no job can ever produce output is a hang with a delay,
//     which is the termination violation the testing rules forbid.
//  2. Output is incremental. Each wait returns only what arrived since the
//     last one, so repeated waits do not refill the context with the same
//     build log.
//  3. Completion is explicit. A finished job says so with its exit code;
//     a job that is still going says so with its elapsed time.
type WaitTool struct {
	Base
	// jobs is the table shared with the bash tool. It is injected rather
	// than constructed so both tools observe the same jobs.
	jobs *BackgroundJobs
}

// NewWaitTool returns a wait tool over a shared job table.
func NewWaitTool(jobs *BackgroundJobs) *WaitTool {
	if jobs == nil {
		jobs = NewBackgroundJobs()
	}
	tool := &WaitTool{jobs: jobs}
	tool.Base = NewBase("wait",
		"Wait for a background shell job to produce output or finish, and return "+
			"what arrived since the last wait. Pass a job id from bash, or nothing "+
			"to wait on the oldest job with unread output. Set stop to terminate one "+
			"running job's process group; never use pkill or killall.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"jobId": map[string]any{
					"type":        "string",
					"description": "Background job id, e.g. job-1. Required when stop is true; omit to wait on the oldest job with unread output.",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": "How long to wait in milliseconds before reporting what has arrived so far.",
					"minimum":     1.0,
					"maximum":     float64(WaitMaxTimeout.Milliseconds()),
				},
				"stop": map[string]any{
					"type":        "boolean",
					"description": "Stop the named background job's process group instead of waiting. Requires jobId.",
				},
			},
		},
		// Observing a job never starts, stops, or alters one: it only reads
		// bytes the process already wrote. Read-tier is honest.
		agent.Approval{Tier: agent.TierRead},
	)
	tool.SetActionClasses(agent.ActionExecute, agent.ActionBackground)
	return tool
}

// Capability implements agent.CapabilityReporter.
//
// A wait reads process output and is read-tier; a stop signals a process group
// and is execute-tier. The distinction keeps read-only authority from killing
// a process while still allowing wait to observe output.
func (t *WaitTool) Capability(args map[string]any) agent.Tier {
	stop, err := boolArg(args, "stop", false)
	if err == nil && stop {
		return agent.TierExec
	}
	return agent.TierRead
}

// SecurityCapabilityFor refines the process-control operation for the security
// boundary: a plain wait is read, while stop terminates a process group.
func (t *WaitTool) SecurityCapabilityFor(args map[string]any) security.Capability {
	stop, err := boolArg(args, "stop", false)
	if err == nil && stop {
		return security.CapabilityExec
	}
	return security.CapabilityRead
}

// Execute implements agent.Tool.
func (t *WaitTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}

	jobID, err := strArg(args, "jobId", "")
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	jobID = strings.TrimSpace(jobID)
	stop, err := boolArg(args, "stop", false)
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	if stop {
		return t.stopJob(jobID, ctx.TaskID)
	}

	timeout := WaitDefaultTimeout
	if rawMs, err := intArg(args, "timeout", 0); err != nil {
		return agent.ErrorResult("%v", err)
	} else if rawMs > 0 {
		timeout = time.Duration(rawMs) * time.Millisecond
		if timeout > WaitMaxTimeout {
			timeout = WaitMaxTimeout
		}
	}

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(waitPollInterval)
	defer ticker.Stop()

	for {
		if err := checkCancelled(ctx.Ctx); err != nil {
			return agent.ErrorResult("%v", err)
		}

		if jobID != "" {
			if result, done := t.pollOne(jobID); done {
				return result
			}
		} else if result, done := t.pollAny(); done {
			return result
		}

		if time.Now().After(deadline) {
			return t.onTimeout(jobID)
		}

		select {
		case <-ctx.Ctx.Done():
			return agent.ErrorResult("wait cancelled")
		case <-ticker.C:
		}
	}
}

// stopJob stops one owned background job and waits briefly for its reaper so
// the caller sees the terminal state in the same result. It only ever signals
// the process group recorded in this tool's table for the caller's task.
func (t *WaitTool) stopJob(jobID, taskID string) agent.Result {
	if jobID == "" {
		return agent.ErrorResult("stop requires jobId; pass the id from bash")
	}
	exists, owned, stopped := t.jobs.StopJob(jobID, taskID)
	if !exists {
		return agent.ErrorResult("unknown background job %q", jobID)
	}
	if !owned {
		return agent.Result{
			Text: fmt.Sprintf(
				"job %s belongs to a different task; only the task that started it may stop it", jobID),
			IsError: true,
		}
	}
	if !stopped {
		// It may have finished between the capability check and this call.
		if snap := t.jobs.consume(jobID); snap.ok && snap.done {
			return renderFinished(jobID, snap)
		}
		return agent.Result{
			Text: fmt.Sprintf("job %s is not running; nothing was stopped", jobID),
			Details: map[string]any{
				"job":     jobID,
				"stopped": false,
			},
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if snap := t.jobs.consume(jobID); snap.ok && snap.done {
			return renderFinished(jobID, snap)
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(exitSettleStep)
	}
	return agent.Result{
		Text: fmt.Sprintf("job %s stop requested; the process group was signalled", jobID),
		Details: map[string]any{
			"job":     jobID,
			"stopped": true,
			"done":    false,
		},
	}
}

// pollOne checks a named job. done reports the wait is over either way.
func (t *WaitTool) pollOne(jobID string) (agent.Result, bool) {
	snap := t.jobs.consume(jobID)
	if !snap.ok {
		return agent.ErrorResult("unknown background job %q", jobID), true
	}
	return t.renderWait(jobID, snap)
}

// pollAny checks the whole table. done reports the wait is over either way.
func (t *WaitTool) pollAny() (agent.Result, bool) {
	any := t.jobs.consumeAny()
	switch {
	case any.empty:
		// Nothing can ever arrive: returning now is what keeps this from
		// being a hang with a delay.
		return agent.ErrorResult("no background jobs: start one with bash first"), true
	case any.drained:
		return agent.Result{
			Text:    "All background jobs finished, no new output.",
			Useless: true,
		}, true
	case any.id == "":
		return agent.ErrorResult("no background jobs: start one with bash first"), true
	}
	return t.renderWait(any.id, any.jobSnapshot)
}

// onTimeout reports what arrived before the deadline.
//
// A timeout is not an error: the job is still running and the model should
// wait again, not treat the build as failed. Erroring here would turn every
// slow build into a false failure.
func (t *WaitTool) onTimeout(jobID string) agent.Result {
	if jobID != "" {
		snap := t.jobs.consume(jobID)
		if !snap.ok {
			return agent.ErrorResult("unknown background job %q", jobID)
		}
		if snap.text != "" || snap.done {
			return renderFinished(jobID, snap)
		}
		return agent.Result{
			Text: fmt.Sprintf("Job %s still running, no new output yet — wait again to keep waiting.", jobID),
			Details: map[string]any{
				"job":     jobID,
				"done":    false,
				"command": snap.command,
			},
		}
	}
	entry := t.jobs.consumeAny()
	if entry.empty || (entry.drained && entry.text == "") {
		return agent.Result{
			Text:    "All background jobs finished, no new output.",
			Useless: true,
		}
	}
	if entry.id == "" {
		return agent.Result{
			Text:    "All background jobs finished, no new output.",
			Useless: true,
		}
	}
	if entry.text != "" || entry.done {
		return renderFinished(entry.id, entry.jobSnapshot)
	}
	return agent.Result{
		Text: fmt.Sprintf("Job %s still running, no new output yet — wait again to keep waiting.", entry.id),
		Details: map[string]any{
			"job":     entry.id,
			"done":    false,
			"command": entry.command,
		},
	}
}

// renderWait shapes one poll into a result.
//
// When output arrives from a job not yet marked finished, the exit may be
// recorded moments later: os/exec copies the final bytes before Wait returns,
// and the reaper records the exit after. The settle gives the reaper a bounded
// window so a completed job reports its exit code in the same result, while a
// genuinely running job still reports "still running" with its output.
func (t *WaitTool) renderWait(id string, snap jobSnapshot) (agent.Result, bool) {
	if snap.text == "" && !snap.done {
		// Still running with nothing new: keep blocking.
		return agent.Result{}, false
	}
	if !snap.done && snap.text != "" {
		deadline := time.Now().Add(exitSettleWindow)
		for {
			if done, ok := t.jobs.settle(id); ok {
				snap.done = true
				snap.exitCode = done.exitCode
				snap.timedOut = done.timedOut
				snap.stopped = done.stopped
				snap.elapsed = done.elapsed
				// The settle consumes; output written between the original
				// consume and the exit belongs to this result, or the caller
				// ends the wait on a finished job that still had unread text.
				snap.text += done.text
				snap.truncationNotice = snap.truncationNotice || done.truncationNotice
				break
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(exitSettleStep)
		}
	}
	return renderFinished(id, snap), true
}

// renderFinished formats output already in hand, whether it arrived just now
// or was waiting when the call began.
func renderFinished(id string, snap jobSnapshot) agent.Result {
	var sb strings.Builder
	if snap.truncationNotice {
		fmt.Fprintf(&sb, "[earlier output of %s truncated at %d bytes]\n", id, BashMaxOutput)
	}
	sb.WriteString(strings.TrimRight(snap.text, "\n"))
	if snap.done {
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		switch {
		case snap.timedOut:
			fmt.Fprintf(&sb, "[job %s killed after its timeout, partial output above]", id)
		case snap.stopped:
			fmt.Fprintf(&sb, "[job %s stopped by request, %s]", id, snap.elapsed.Round(time.Millisecond))
		default:
			fmt.Fprintf(&sb, "[job %s finished, exit code %d, %s]", id, snap.exitCode, snap.elapsed.Round(time.Millisecond))
		}
		// A finished job is execution evidence even when it failed; only a
		// successful terminal state is completion evidence. A timed-out or
		// non-zero exit must be an error, never a successful observation. An
		// explicit stop is an intentional end, not a command failure.
		failed := snap.timedOut || (!snap.stopped && snap.exitCode != 0)
		result := agent.Result{
			Text:     sb.String(),
			IsError:  failed,
			Executes: true,
			Finished: true,
			// The process ran to a terminal state. A mutating command may
			// have changed the workspace even when it then failed; a
			// successful one certainly requires later verification.
			Mutates:            snap.mutates,
			AffectedPaths:      snap.affectedPaths,
			StagedChanges:      snap.stagedChanges,
			TransactionID:      snap.transactionID,
			TransactionOutcome: snap.transactionOutcome,
			Details: map[string]any{
				"job":      id,
				"done":     true,
				"exitCode": snap.exitCode,
				"timedOut": snap.timedOut,
				"stopped":  snap.stopped,
				"command":  snap.command,
			},
		}
		if snap.transactionID != "" {
			if details, ok := result.Details.(map[string]any); ok {
				details["transaction_id"] = snap.transactionID
			}
		}
		if !failed && !snap.stopped {
			// Verification is the same Phase 4 evidence a foreground check
			// produces: only a recognised, successful command counts, never a
			// name or a bare zero exit.
			if verification := VerificationForIn(snap.root, snap.command); verification != nil {
				if snap.transactionOutcome == agent.TransactionActive {
					verification.TransactionID = snap.transactionID
				}
				result.Verifies = true
				result.Verification = verification
			}
		}
		if strings.TrimSpace(snap.text) == "" && !failed && !snap.stopped {
			result.Useless = true
		}
		return result
	}
	if sb.Len() > 0 {
		sb.WriteString("\n\n")
	}
	fmt.Fprintf(&sb, "[job %s still running, %s elapsed — wait again for more]", id, snap.elapsed.Round(time.Millisecond))
	return agent.Result{
		Text: sb.String(),
		Details: map[string]any{
			"job":     id,
			"done":    false,
			"command": snap.command,
		},
	}
}
