package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/security"
)

// TestWaitReportsCompletionWhenOutputPrecedesExit reproduces the ordering that
// caused a fast job to be reported as still running: os/exec flushes the final
// bytes before Wait returns, and the reaper records the exit only after, so a
// waiter can see output while the job is not yet marked finished. The wait must
// still report the exit code in that result rather than "still running".
func TestWaitReportsCompletionWhenOutputPrecedesExit(t *testing.T) {
	jobs := NewBackgroundJobs()
	wait := NewWaitTool(jobs)

	id, err := jobs.reserve("echo hi", false, "", "")
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	jobs.append(id, []byte("hi\n"))
	// Record the exit only after the output is already visible, mimicking a
	// loaded machine where the reaper goroutine is slow to run.
	go func() {
		time.Sleep(20 * time.Millisecond)
		jobs.finish(id, 0, false)
	}()

	result := wait.Execute(bgCtx(), map[string]any{"jobId": id, "timeout": float64(5000)})
	if result.IsError {
		t.Fatalf("wait: %s", result.Text)
	}
	if !strings.Contains(result.Text, "hi") {
		t.Errorf("result = %q, want the job's output", result.Text)
	}
	if !strings.Contains(result.Text, "finished") || !strings.Contains(result.Text, "exit code 0") {
		t.Errorf("result = %q, want the exit reported with the output", result.Text)
	}
}

// bgCtx is a context with no deadline, for jobs that must outlive the call.
func bgCtx() agent.Context {
	return agent.Context{Ctx: context.Background()}
}

// spawnBackground starts a command as a background job and returns the tool
// pair sharing one table, so tests exercise the production wiring.
func spawnPair(root string) (*BashTool, *WaitTool) {
	bash := NewBashTool(root)
	return bash, NewWaitTool(bash.Jobs())
}

func bgArgs(command string) map[string]any {
	return map[string]any{"command": command, "background": true}
}

// Starting a mutating command is not observing a mutation. The spawn result is
// execution evidence only; the job's terminal state is what wait reports.
func TestBackgroundSpawnReportsExecutesNotMutates(t *testing.T) {
	bash, _ := spawnPair(t.TempDir())
	result := bash.Execute(bgCtx(), bgArgs("echo changed > note.txt"))
	if result.IsError {
		t.Fatalf("spawn: %s", result.Text)
	}
	if result.Mutates {
		t.Fatal("a spawn claimed a mutation before the process ran")
	}
	if !result.Executes {
		t.Fatal("a spawned process was not reported as started")
	}
	if result.Finished {
		t.Fatal("a spawn claimed the process reached a terminal state")
	}
}

// A failed background command is an error, not a successful observation.
func TestWaitReportsFailedJobAsError(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())
	if spawned := bash.Execute(bgCtx(), bgArgs("exit 7")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(10000)})
	if !result.IsError {
		t.Fatalf("a non-zero job was reported as success: %q", result.Text)
	}
	if result.Executes != true || result.Finished != true {
		t.Fatalf("finished failed job evidence = %+v", result)
	}
	if !strings.Contains(result.Text, "exit code 7") {
		t.Errorf("result = %q, want the exit code", result.Text)
	}
}

// A successful background check is verification evidence only after wait
// observes the exit; the same Phase 4 command classifier decides.
func TestWaitReportsSuccessfulVerification(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/bgcheck\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bash, wait := spawnPair(root)
	if spawned := bash.Execute(bgCtx(), bgArgs("go build ./...")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(60000)})
	if result.IsError {
		t.Fatalf("wait: %s", result.Text)
	}
	if !result.Verifies || result.Verification == nil {
		t.Fatalf("successful background check carried no verification: %+v", result)
	}
}

// A running job contributes no mutation or verification evidence, even when it
// was classified as mutating or its command looks like a check.
func TestWaitOnRunningJobIsNotCompletionEvidence(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())
	if spawned := bash.Execute(bgCtx(), bgArgs("echo started; sleep 30")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(100)})
	if result.IsError {
		t.Fatalf("wait on a running job: %s", result.Text)
	}
	if result.Mutates || result.Verifies || result.Finished {
		t.Fatalf("a running job carried terminal evidence: %+v", result)
	}
}

// TestBashBackgroundReturnsImmediately is the capability this increment buys:
// a slow command must not occupy the turn that started it.
func TestBashBackgroundReturnsImmediately(t *testing.T) {
	bash, _ := spawnPair(t.TempDir())

	start := time.Now()
	result := bash.Execute(bgCtx(), bgArgs("sleep 30"))
	elapsed := time.Since(start)

	if result.IsError {
		t.Fatalf("spawn: %s", result.Text)
	}
	if elapsed > 10*time.Second {
		t.Errorf("spawn took %v, want it to return at once", elapsed)
	}
	if !strings.Contains(result.Text, "job-1") {
		t.Errorf("result = %q, want the job id", result.Text)
	}
	if !strings.Contains(result.Text, "wait") {
		t.Errorf("result = %q, want it to point at wait", result.Text)
	}
}

// TestBackgroundOutputCollectedViaWait proves the round trip: spawn, wait,
// and the output arrives with an explicit completion.
func TestBackgroundOutputCollectedViaWait(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	spawned := bash.Execute(bgCtx(), bgArgs("echo hello-background"))
	if spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}

	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(10000)})
	if result.IsError {
		t.Fatalf("wait: %s", result.Text)
	}
	if !strings.Contains(result.Text, "hello-background") {
		t.Errorf("result = %q, want the job's output", result.Text)
	}
	if !strings.Contains(result.Text, "finished") || !strings.Contains(result.Text, "exit code 0") {
		t.Errorf("result = %q, want an explicit completion", result.Text)
	}
}

// TestWaitIsIncremental keeps repeated waits from refilling the context with
// the same build log. The two echo lines are separate writes, so a wait may
// legitimately see only the first before the second exists; each line must be
// delivered once, never twice, and once the job is drained a further wait
// adds nothing and is marked elidable.
func TestWaitIsIncremental(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	if spawned := bash.Execute(bgCtx(), bgArgs("echo one && echo two")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}

	seen := map[string]bool{}
	finished := false
	for attempt := 1; attempt <= 10 && !finished; attempt++ {
		result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(10000)})
		if result.IsError {
			t.Fatalf("wait %d: %s", attempt, result.Text)
		}
		for _, line := range []string{"one", "two"} {
			if !strings.Contains(result.Text, line) {
				continue
			}
			if seen[line] {
				t.Fatalf("wait %d repeated %q: %q", attempt, line, result.Text)
			}
			seen[line] = true
		}
		finished = result.Finished
	}
	if !finished {
		t.Fatalf("job did not finish within %d waits", 10)
	}
	if !seen["one"] || !seen["two"] {
		t.Fatalf("delivered output = %v, want both lines", seen)
	}

	final := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(2000)})
	if final.IsError {
		t.Fatalf("final wait: %s", final.Text)
	}
	if strings.Contains(final.Text, "one") || strings.Contains(final.Text, "two") {
		t.Errorf("final wait = %q, want no repeated output", final.Text)
	}
	if !final.Useless {
		t.Errorf("final wait = %q, want it marked elidable: it adds nothing to context", final.Text)
	}
}

// TestWaitDeliversOutputWhileRunning proves output does not wait for exit:
// a job that prints early and sleeps on must have its first line collectable
// while still running.
func TestWaitDeliversOutputWhileRunning(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	if spawned := bash.Execute(bgCtx(), bgArgs("echo first-line; sleep 5; echo second-line")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}

	first := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(10000)})
	if first.IsError {
		t.Fatalf("first wait: %s", first.Text)
	}
	if !strings.Contains(first.Text, "first-line") {
		t.Errorf("first wait = %q, want the early line", first.Text)
	}
	if strings.Contains(first.Text, "second-line") {
		t.Errorf("first wait = %q, want only what had arrived", first.Text)
	}
	if !strings.Contains(first.Text, "still running") {
		t.Errorf("first wait = %q, want the running state stated", first.Text)
	}

	second := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(15000)})
	if second.IsError {
		t.Fatalf("second wait: %s", second.Text)
	}
	if !strings.Contains(second.Text, "second-line") || !strings.Contains(second.Text, "finished") {
		t.Errorf("second wait = %q, want the late line plus completion", second.Text)
	}
}

// TestWaitWithNoJobsReturnsImmediately is the hang guard: blocking until
// timeout when no job can ever produce output would be a hang with a delay.
func TestWaitWithNoJobsReturnsImmediately(t *testing.T) {
	_, wait := spawnPair(t.TempDir())

	start := time.Now()
	result := wait.Execute(bgCtx(), map[string]any{"timeout": float64(60000)})
	elapsed := time.Since(start)

	if !result.IsError {
		t.Fatalf("wait with no jobs succeeded: %q", result.Text)
	}
	if elapsed > 5*time.Second {
		t.Errorf("wait took %v with nothing to wait for, want an immediate return", elapsed)
	}
	if !strings.Contains(result.Text, "no background jobs") {
		t.Errorf("result = %q, want it to state the situation", result.Text)
	}
}

// TestWaitOnAnUnknownJob names the id, so a model that mistyped it can fix
// the call rather than retry blindly.
func TestWaitOnAnUnknownJob(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	if spawned := bash.Execute(bgCtx(), bgArgs("echo hi")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-99"})
	if !result.IsError {
		t.Fatalf("wait on job-99 succeeded: %q", result.Text)
	}
	if !strings.Contains(result.Text, "job-99") {
		t.Errorf("result = %q, want it to name the unknown id", result.Text)
	}
}

// TestBackgroundTimeoutKillsARunaway bounds what a forgotten job can cost:
// the timeout is a kill-after, not a wait bound.
func TestBackgroundTimeoutKillsARunaway(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	spawned := bash.Execute(bgCtx(), map[string]any{
		"command": "sleep 60", "background": true, "timeout": float64(300),
	})
	if spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}

	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "timeout": float64(10000)})
	if !result.IsError {
		t.Fatalf("a timed-out job was reported as success: %q", result.Text)
	}
	if !strings.Contains(result.Text, "killed after its timeout") {
		t.Errorf("result = %q, want the kill stated", result.Text)
	}
}

// TestBackgroundSpawnIsShared keeps parallel launches possible: only the
// foreground call serialises the batch.
func TestBackgroundSpawnIsShared(t *testing.T) {
	bash := NewBashTool(t.TempDir())

	if !bash.Exclusive(map[string]any{"command": "make -j"}) {
		t.Error("a foreground call must stay exclusive: concurrent shells interleave output")
	}
	if bash.Exclusive(bgArgs("sleep 60")) {
		t.Error("a background spawn must be shared: it produces no output to interleave")
	}
	// Malformed input stays exclusive: Execute will refuse it, and until then
	// a call that might run in the foreground must not overlap one that does.
	if !bash.Exclusive(map[string]any{"command": "x", "background": "yes"}) {
		t.Error("a malformed background flag must fall back to exclusive")
	}
}

// TestTooManyRunningJobsAreRefused bounds process exhaustion: the refusal
// names the limit so the model waits and retries instead of guessing.
func TestTooManyRunningJobsAreRefused(t *testing.T) {
	bash, _ := spawnPair(t.TempDir())

	for i := 0; i < MaxRunningBackgroundJobs; i++ {
		if result := bash.Execute(bgCtx(), bgArgs("sleep 60")); result.IsError {
			t.Fatalf("spawn %d: %s", i, result.Text)
		}
	}
	result := bash.Execute(bgCtx(), bgArgs("sleep 60"))
	if !result.IsError {
		t.Fatal("a ninth concurrent job was accepted")
	}
	if !strings.Contains(result.Text, "too many running background jobs") {
		t.Errorf("result = %q, want the refusal to name the limit", result.Text)
	}
}

// TestOldestCompletedJobsAreEvicted bounds the table: completed jobs stay for
// late waits, but the table must not grow without bound across a session.
func TestOldestCompletedJobsAreEvicted(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	for wave := 0; wave < 5; wave++ {
		for i := 0; i < MaxRunningBackgroundJobs; i++ {
			if result := bash.Execute(bgCtx(), bgArgs("true")); result.IsError {
				t.Fatalf("wave %d spawn %d: %s", wave, i, result.Text)
			}
		}
		// Instant commands still occupy a running slot between Start and
		// reap, so each wave drains before the next: spawning all 40 at
		// once would correctly trip the running-jobs cap instead.
		deadline := time.Now().Add(10 * time.Second)
		for {
			any := bash.Jobs().consumeAny()
			if any.drained || any.empty || time.Now().After(deadline) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	// Forty completed jobs against a cap of 32: the oldest are gone, and the
	// table still accepts new work.
	if result := bash.Execute(bgCtx(), bgArgs("true")); result.IsError {
		t.Fatalf("final spawn: %s", result.Text)
	}

	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1"})
	if !result.IsError || !strings.Contains(result.Text, "unknown background job") {
		t.Errorf("result = %q, want the evicted job reported unknown", result.Text)
	}
}

// TestWaitHonoursCancellation stops a blocked wait at once: a cancelled run
// must not linger until the wait timeout.
func TestWaitHonoursCancellation(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	if spawned := bash.Execute(bgCtx(), bgArgs("sleep 60")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	result := wait.Execute(agent.Context{Ctx: ctx}, map[string]any{"jobId": "job-1", "timeout": float64(60000)})
	elapsed := time.Since(start)

	if !result.IsError {
		t.Fatalf("a cancelled wait succeeded: %q", result.Text)
	}
	if elapsed > 5*time.Second {
		t.Errorf("a cancelled wait took %v", elapsed)
	}
}

// TestWaitIsReadTier proves observation is classified as observation: a wait
// never starts, stops, or alters a job, so it must not trigger an exec
// approval.
func TestWaitIsReadTier(t *testing.T) {
	tool := NewWaitTool(nil)
	if got := tool.Approval().Tier; got != agent.TierRead {
		t.Errorf("tier = %q, want read", got)
	}
	// The read-only policy already listed "wait" before the tool existed;
	// now the name resolves to something real.
	if !agent.ReadOnlyToolNames[tool.Name()] {
		t.Errorf("%q is read-tier but missing from the read-only set", tool.Name())
	}
}

// TestWaitOnAnyJobPicksUnreadOutput proves the default (no id) waits on the
// oldest job with something to say, not the oldest job outright.
func TestWaitOnAnyJobPicksUnreadOutput(t *testing.T) {
	bash, wait := spawnPair(t.TempDir())

	if spawned := bash.Execute(bgCtx(), bgArgs("echo from-first")); spawned.IsError {
		t.Fatalf("spawn first: %s", spawned.Text)
	}
	if spawned := bash.Execute(bgCtx(), bgArgs("sleep 30")); spawned.IsError {
		t.Fatalf("spawn second: %s", spawned.Text)
	}

	result := wait.Execute(bgCtx(), map[string]any{"timeout": float64(10000)})
	if result.IsError {
		t.Fatalf("wait: %s", result.Text)
	}
	if !strings.Contains(result.Text, "from-first") {
		t.Errorf("result = %q, want the finished job's output, not the sleeper", result.Text)
	}
}

// Session shutdown owns detached jobs: a running job must not outlive the
// process tree that started it, even though normal turns leave it available to
// wait.
func TestBackgroundJobsStopAllKillsRunningProcessGroups(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(root, "job.pid")
	bash, _ := spawnPair(root)
	spawned := bash.Execute(bgCtx(), bgArgs("echo $$ > "+pidFile+"; sleep 30"))
	if spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	deadline := time.Now().Add(2 * time.Second)
	var pid string
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil && strings.TrimSpace(string(data)) != "" {
			pid = strings.TrimSpace(string(data))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == "" {
		t.Fatal("job pid was not recorded")
	}
	if stopped := bash.StopJobs(); stopped != 1 {
		t.Fatalf("StopJobs = %d, want 1 running job", stopped)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := exec.Command("kill", "-0", pid).Run(); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("background job pid %s survived session cleanup", pid)
}

// Task completion must stop only the jobs that task started. A concurrent
// task's server remains alive until its own boundary or session shutdown.
func TestTaskBoundaryStopsOnlyOwnedTaskJobs(t *testing.T) {
	root := t.TempDir()
	bash, _ := spawnPair(root)
	pidA := filepath.Join(root, "a.pid")
	pidB := filepath.Join(root, "b.pid")
	ctxA := agent.Context{Ctx: context.Background(), TaskID: "task-a"}
	ctxB := agent.Context{Ctx: context.Background(), TaskID: "task-b"}
	if spawned := bash.Execute(ctxA, bgArgs("echo $$ > "+pidA+"; sleep 30")); spawned.IsError {
		t.Fatalf("spawn task-a job: %s", spawned.Text)
	}
	if spawned := bash.Execute(ctxB, bgArgs("echo $$ > "+pidB+"; sleep 30")); spawned.IsError {
		t.Fatalf("spawn task-b job: %s", spawned.Text)
	}
	pidAValue := waitForPIDFile(t, pidA)
	pidBValue := waitForPIDFile(t, pidB)

	stopped := StopTaskProcesses([]agent.Tool{bash}, "task-a")
	if stopped != 1 {
		t.Fatalf("StopTaskProcesses(task-a) = %d, want 1", stopped)
	}
	defer bash.StopJobs()
	waitForProcessGone(t, pidAValue)
	if err := exec.Command("kill", "-0", pidBValue).Run(); err != nil {
		t.Fatalf("task-b job was killed by task-a cleanup: %v", err)
	}
}

// A model stops a server through the owned job handle, not pkill. The stop
// returns the terminal job state and the process group is gone.
func TestWaitStopStopsOwnedJob(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(root, "server.pid")
	bash, wait := spawnPair(root)
	if spawned := bash.Execute(bgCtx(), bgArgs("echo $$ > "+pidFile+"; sleep 30")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	pid := waitForPIDFile(t, pidFile)
	if got := wait.Capability(map[string]any{"stop": true}); got != agent.TierExec {
		t.Fatalf("stop capability = %s, want exec", got)
	}
	if cap := wait.SecurityCapabilityFor(map[string]any{"stop": true}); cap != security.CapabilityExec {
		t.Fatalf("stop security capability = %q, want %q", cap, security.CapabilityExec)
	}
	result := wait.Execute(bgCtx(), map[string]any{"jobId": "job-1", "stop": true})
	if result.IsError {
		t.Fatalf("stop job: %s", result.Text)
	}
	if !result.Executes || !result.Finished || !strings.Contains(result.Text, "stopped") {
		t.Fatalf("stop result = %+v, want finished stopped evidence", result)
	}
	waitForProcessGone(t, pid)
}

// Host-wide process searches are refused: they can kill a concurrent task's
// server. Owned pids remain usable through the task-scoped job table.
func TestBashRefusesForeignProcessKill(t *testing.T) {
	bash, _ := spawnPair(t.TempDir())
	for _, command := range []string{"pkill -f http.server", "killall python3", "kill 999999"} {
		result := bash.Execute(bgCtx(), map[string]any{"command": command})
		if !result.Refused || !result.IsError || !strings.Contains(result.Text, "command refused") {
			t.Fatalf("%q = %+v, want policy refusal", command, result)
		}
	}
}

// Another task may not stop a job through its wait handle.
func TestWaitStopRejectsAnotherTaskJob(t *testing.T) {
	root := t.TempDir()
	bash, wait := spawnPair(root)
	owner := agent.Context{Ctx: context.Background(), TaskID: "task-owner"}
	if spawned := bash.Execute(owner, bgArgs("sleep 30")); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	defer bash.StopJobs()
	foreign := agent.Context{Ctx: context.Background(), TaskID: "task-other"}
	result := wait.Execute(foreign, map[string]any{"jobId": "job-1", "stop": true})
	if !result.IsError || !strings.Contains(result.Text, "different task") {
		t.Fatalf("foreign stop = %+v, want task-ownership refusal", result)
	}
}

func waitForPIDFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return strings.TrimSpace(string(data))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid file %s was not written", path)
	return ""
}

func waitForProcessGone(t *testing.T, pid string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := exec.Command("kill", "-0", pid).Run(); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %s survived stop", pid)
}

// Starting the same background command twice while the first is still running
// is refused before a second process is created; the message names the job to
// reuse or stop.
func TestBackgroundDuplicateCommandRefused(t *testing.T) {
	bash, _ := spawnPair(t.TempDir())
	// The comment names a port for the spawn guard without changing what the
	// shell runs; the second spawn is the same server command.
	command := "sleep 30 # --port 40127"
	if first := bash.Execute(bgCtx(), bgArgs(command)); first.IsError {
		t.Fatalf("spawn first: %s", first.Text)
	}
	defer bash.StopJobs()

	second := bash.Execute(bgCtx(), bgArgs("sleep   30 # --port 40127"))
	if !second.IsError || !second.Refused {
		t.Fatalf("duplicate spawn = %+v, want refusal", second)
	}
	for _, want := range []string{"job-1", "already running", "reuse it"} {
		if !strings.Contains(second.Text, want) {
			t.Fatalf("duplicate refusal = %q, want %q", second.Text, want)
		}
	}
}

// A background command that names a port already accepting connections is
// refused with the existing URL, so a model reuses the running server instead
// of spawning a second one that will fail to bind.
func TestBackgroundServerOnListeningPortRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil || parsed.Port() == "" {
		t.Fatalf("parse test server URL %q: %v", server.URL, err)
	}
	bash, _ := spawnPair(t.TempDir())
	result := bash.Execute(bgCtx(), bgArgs("python3 -m http.server "+parsed.Port()))
	if !result.IsError || !result.Refused {
		t.Fatalf("spawn on listening port = %+v, want refusal", result)
	}
	for _, want := range []string{"already accepting connections", "browser_live open", parsed.Port()} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("port refusal = %q, want %q", result.Text, want)
		}
	}
}

// The port parser recognises the direct-server spellings a model writes and
// does not invent a port from arbitrary commands or a bind address.
func TestCommandListenPortRecognisesServerCommands(t *testing.T) {
	cases := []struct {
		command string
		want    int
		ok      bool
	}{
		{"python3 -m http.server 8765", 8765, true},
		{"python3 -m http.server --bind 127.0.0.1 8799", 8799, true},
		{"python3 -m http.server 8080 --bind 127.0.0.1", 8080, true},
		{"npx http-server -p 3000", 3000, true},
		{"npx serve --listen=3020", 3020, true},
		{"PORT=4173 npm run dev", 4173, true},
		{"echo hello", 0, false},
		{"python3 -m http.server --bind 127.0.0.1", 0, false},
	}
	for _, tc := range cases {
		got, ok := commandListenPort(tc.command)
		if ok != tc.ok || (tc.ok && got != tc.want) {
			t.Errorf("commandListenPort(%q) = (%d, %v), want (%d, %v)", tc.command, got, ok, tc.want, tc.ok)
		}
	}
}

// Task cleanup reports which jobs it stopped, with their command and explicit
// listen port, so a detached task can tell its resumed session which servers
// are gone instead of sending it to a dead port.
func TestStopTaskProcessJobsReportsStoppedCommandAndPort(t *testing.T) {
	root := t.TempDir()
	bash, _ := spawnPair(root)
	ctx := agent.Context{Ctx: context.Background(), TaskID: "task-a"}
	command := "sleep 30 # --port 40127"
	if spawned := bash.Execute(ctx, bgArgs(command)); spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	defer bash.StopJobs()

	stopped := StopTaskProcessJobs([]agent.Tool{bash}, "task-a")
	if len(stopped) != 1 {
		t.Fatalf("StopTaskProcessJobs = %+v, want one stopped job", stopped)
	}
	got := stopped[0]
	if got.JobID != "job-1" || got.Command != command || got.Port != 40127 {
		t.Fatalf("stopped job = %+v, want job-1 %q port 40127", got, command)
	}
	if other := StopTaskProcessJobs([]agent.Tool{bash}, "task-b"); len(other) != 0 {
		t.Fatalf("another task's cleanup reported %+v", other)
	}
}
