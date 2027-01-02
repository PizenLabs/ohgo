package tools

import "github.com/PizenLabs/ohgo/internal/agent"

// processStopper is the session-shutdown seam for a capability that owns
// detached OS processes. It is intentionally narrow: a tool that implements it
// promises StopProcesses is safe after the turn and idempotent.
type processStopper interface {
	StopJobs() int
}

// taskProcessStopper is the task-boundary seam for detached processes. It
// stops only processes owned by the task, so ending one task cannot kill a
// concurrent task's server, and reports what it stopped.
type taskProcessStopper interface {
	StopTaskJobs(taskID string) []StoppedJob
}

// sessionCloser is the session-shutdown seam for capabilities that own a
// long-lived external session (for example a persistent browser process and
// its temporary profile directory). Closing it is idempotent and safe after
// no session was ever started.
type sessionCloser interface {
	CloseSessions()
}

// leaseSource is the checkpoint seam for capabilities that report the runtime
// leases they currently hold. The snapshot is a copy, never the live registry.
type leaseSource interface {
	RuntimeLeasesSnapshot() []RuntimeLease
}

// ActiveLeases returns copies of every runtime lease currently held by the
// tool set, deduplicated by lease id because bash and verify share one
// registry. It is a point-in-time snapshot for a durable task checkpoint.
func ActiveLeases(toolSet []agent.Tool) []RuntimeLease {
	seen := map[string]struct{}{}
	var out []RuntimeLease
	for _, tool := range toolSet {
		source, ok := tool.(leaseSource)
		if !ok {
			continue
		}
		for _, lease := range source.RuntimeLeasesSnapshot() {
			if _, duplicate := seen[lease.ID]; duplicate {
				continue
			}
			seen[lease.ID] = struct{}{}
			out = append(out, lease)
		}
	}
	return out
}

// StopToolProcesses terminates detached processes and closes long-lived
// external sessions owned by a tool set.
//
// It is called at session shutdown, not at a turn boundary: an explicit
// background job survives the turn so `wait` can observe it, but no process
// group or temporary profile may outlive the runtime that owns it. The
// verification capability's service is call-scoped and already stopped on
// every path; this covers the bash job table's intentional detachment and the
// live browser tool's persistent Chromium session (closing it removes the
// `ohgo-livebrowser-*` profile directory instead of leaking one per session).
func StopToolProcesses(toolSet []agent.Tool) int {
	stopped := 0
	for _, tool := range toolSet {
		if closer, ok := tool.(sessionCloser); ok {
			closer.CloseSessions()
		}
		if stopper, ok := tool.(processStopper); ok {
			stopped += stopper.StopJobs()
		}
	}
	return stopped
}

// StopTaskProcesses terminates detached processes owned by one durable task
// and returns how many were stopped.
//
// It is called when the task becomes terminal (complete, fail, cancel, undo)
// or detaches at a session boundary; a resumable pause or review keeps the
// task's verification target alive. A job from another task or an unattached
// run is left alone; session shutdown still stops every remaining process.
func StopTaskProcesses(toolSet []agent.Tool, taskID string) int {
	return len(StopTaskProcessJobs(toolSet, taskID))
}

// StopTaskProcessJobs terminates detached processes owned by one durable task
// and reports each stopped job with its command and explicit listen port. The
// detach boundary records the report on the task so a later session can tell
// the model which servers are gone instead of sending it to a dead port.
func StopTaskProcessJobs(toolSet []agent.Tool, taskID string) []StoppedJob {
	if taskID == "" {
		return nil
	}
	var stopped []StoppedJob
	for _, tool := range toolSet {
		if stopper, ok := tool.(taskProcessStopper); ok {
			stopped = append(stopped, stopper.StopTaskJobs(taskID)...)
		}
	}
	return stopped
}
