package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/diff"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// Bash limits, shared with tests.
const (
	// BashDefaultTimeout is the timeout when the model does not pick one.
	BashDefaultTimeout = 2 * time.Minute
	// BackgroundJobDefaultTimeout is the default kill-after for a detached
	// job. It is much longer than a foreground command because a background
	// server is a verification fixture that must stay alive across a resumable
	// review; the task boundary and session shutdown own its lifecycle. The
	// two-minute foreground default killed healthy dev servers mid-verification
	// and forced a restart loop against an inactive port.
	BackgroundJobDefaultTimeout = 30 * time.Minute
	// BashMaxTimeout is the largest timeout a call may request.
	BashMaxTimeout = 60 * time.Minute
	// BashMaxOutput caps the captured output, in bytes.
	BashMaxOutput = 30_000
)

// BashTool runs a shell command.
type BashTool struct {
	Base
	// Root is the working directory for every command.
	Root string
	// Timeout overrides BashDefaultTimeout when non-zero.
	Timeout time.Duration
	// Env carries extra environment variables applied on top of the process
	// environment.
	Env []string
	// DelegationModel is the parent's resolved model reference, passed to a
	// delegated ohgo child so it runs the same model unless its own command
	// line overrides it.
	DelegationModel string
	// SandboxIsolation confines commands that run under writable (BUILD)
	// authority to writes inside Root plus the documented temporary and
	// build-cache directories, using the platform's OS sandbox. It is opt-in:
	// false keeps the historical unguarded BUILD shell. Read-only authority
	// keeps the read-only sandbox regardless of this field.
	SandboxIsolation bool
	// AgentTx routes shell execution through `tx run --json` when non-nil and
	// enabled. The tx receipt is authoritative for exit status, output logs
	// and changed files; nil preserves the direct shell path.
	AgentTx *agenttx.Config
	// Transactions tracks the active transaction shared with check, verify,
	// and the file tools so later calls observe one candidate workspace.
	// Nil lazily creates a session bound to Root.
	Transactions *agenttx.Session
	txMu         sync.Mutex
	// jobs is the background job table. It is created with the tool and
	// shared with the wait tool, so both observe the same jobs.
	jobs *BackgroundJobs
	// Leases is the session's runtime-resource registry, shared with the
	// verify service path so an ephemeral port allocated by one capability is
	// visible to the other. Nil lazily creates a private registry.
	Leases *RuntimeLeases
}

// LeasesRegistry returns the lease registry this shell shares with the rest of
// the tool set, creating a private one when the host did not wire one.
func (t *BashTool) LeasesRegistry() *RuntimeLeases {
	if t == nil {
		return nil
	}
	if t.Leases == nil {
		t.Leases = NewRuntimeLeases()
	}
	return t.Leases
}

// RuntimeLeasesSnapshot returns a copy of every held lease, so a checkpoint
// can persist which ports are still actively owned without importing the tool
// internals.
func (t *BashTool) RuntimeLeasesSnapshot() []RuntimeLease {
	if t == nil || t.Leases == nil {
		return nil
	}
	return t.Leases.Snapshot()
}

// ResetRunState forgets the previous run's active transaction pointer so a new
// prompt starts from the host workspace instead of silently continuing an
// obsolete shadow. The transaction remains on disk for explicit recovery by id.
func (t *BashTool) ResetRunState() {
	if t != nil && t.Transactions != nil {
		t.Transactions.Clear()
	}
}

func (t *BashTool) txSession() *agenttx.Session {
	if t == nil {
		return nil
	}
	t.txMu.Lock()
	defer t.txMu.Unlock()
	if t.Transactions == nil {
		t.Transactions = agenttx.NewSession(t.Root)
	}
	return t.Transactions
}

// AgentTxConfig returns the current optional agent-tx configuration. The
// returned pointer must be treated as read-only; SetAgentTxConfig installs a
// private copy so a live /settings toggle and an executing turn do not race.
func (t *BashTool) AgentTxConfig() *agenttx.Config {
	if t == nil {
		return nil
	}
	t.txMu.Lock()
	defer t.txMu.Unlock()
	return t.AgentTx
}

// SetAgentTxConfig replaces the optional agent-tx configuration. Nil disables
// the adapter and restores the native shell path. A non-nil config is copied so
// the caller cannot mutate the active configuration underneath a running turn.
func (t *BashTool) SetAgentTxConfig(cfg *agenttx.Config) {
	if t == nil {
		return
	}
	t.txMu.Lock()
	defer t.txMu.Unlock()
	if cfg == nil {
		t.AgentTx = nil
		return
	}
	copied := *cfg
	t.AgentTx = &copied
}

// NewBashTool returns a bash tool rooted at root.
func NewBashTool(root string) *BashTool {
	tool := &BashTool{Root: root, jobs: NewBackgroundJobs(), Leases: NewRuntimeLeases()}
	tool.jobs.SetLeases(tool.Leases)
	tool.Base = NewBase("bash",
		"Run a shell command and return its combined output. Prefer dedicated "+
			"tools over shell commands when one exists: read/edit/write for "+
			"files, grep for exact or regex content, glob for path discovery, "+
			"ls for a directory listing, and symbols/structure/refs for "+
			"declarations and relationships. Do not run grep, rg, find, or ls "+
			"through this tool; the dedicated tools apply the shared repository "+
			"scope and report excluded paths, while a raw shell command does not.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The command to run.",
				},
				"cwd": map[string]any{
					"type":        "string",
					"minLength":   1,
					"description": "Working directory for the command, relative to the project root. Defaults to the project root.",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": "Timeout in milliseconds.",
					"minimum":     1.0,
					"maximum":     float64(BashMaxTimeout.Milliseconds()),
				},
				"description": map[string]any{
					"type":        "string",
					"description": "A short description of what the command does.",
				},
				"background": map[string]any{
					"type":        "boolean",
					"description": "Start the command as a background job and return its id immediately; collect output with wait and stop it with wait {jobId, stop:true}. In background mode, a {port} placeholder in the command is replaced by a runtime-owned free loopback port, reported in the result; prefer it over hardcoding a port when the user did not request one.",
				},
			},
			"required": []string{"command"},
		},
		agent.Approval{Tier: agent.TierExec, Reason: "runs a shell command"},
	)
	// A shell command can observe, execute, and mutate. Declaring that surface
	// lets a read-only task shape hide it rather than offer an action the
	// authority would refuse.
	tool.SetActionClasses(agent.ActionExecute, agent.ActionMutate)
	tool.SetMutationOperations(contract.ChangeAny)
	return tool
}

// Jobs returns the background job table, so the wait tool can observe the
// same jobs this tool starts.
func (t *BashTool) Jobs() *BackgroundJobs {
	if t.jobs == nil {
		t.jobs = NewBackgroundJobs()
	}
	t.jobs.SetLeases(t.LeasesRegistry())
	return t.jobs
}

// StopJobs terminates every running background job's process group. It is
// called once when the owning session ends; normal turns deliberately leave
// detached jobs alive so `wait` can observe them. Every lease the shell holds
// is released with the processes: a shutdown must not leave a port reserved.
func (t *BashTool) StopJobs() int {
	if t == nil || t.jobs == nil {
		return 0
	}
	stopped := t.jobs.StopAll()
	if t.Leases != nil {
		t.Leases.ReleaseAll()
	}
	return stopped
}

// StopTaskJobs terminates running background jobs owned by taskID and reports
// which jobs were stopped. Task lifecycle transitions call it through
// StopTaskProcesses/StopTaskProcessJobs so a completed, failed, cancelled, or
// detached task cannot leave a server holding a port; a detached task keeps
// the report so its resume names the stopped jobs and inactive ports.
func (t *BashTool) StopTaskJobs(taskID string) []StoppedJob {
	if t == nil || t.jobs == nil {
		return nil
	}
	stopped := t.jobs.StopTaskDetailed(taskID)
	if t.Leases != nil {
		t.Leases.ReleaseTask(taskID)
	}
	return stopped
}

// Exclusive implements agent.Tool: concurrent foreground shell commands
// would interleave their output and compete for the working tree.
//
// A background spawn is the exception: it starts a process and returns
// immediately without producing output, so there is nothing to interleave.
// Resolving this per call is what lets a model launch several jobs at once
// while foreground runs stay serialised.
func (t *BashTool) Exclusive(args map[string]any) bool {
	background, err := boolArg(args, "background", false)
	if err != nil {
		// Malformed input is refused by Execute; until then the safe answer
		// is exclusive, because a call that might run in the foreground must
		// not overlap one that does.
		return true
	}
	return !background
}

// Capability implements agent.CapabilityReporter for the admission layer.
//
// The tool's declared tier is exec, but a shell command can also mutate the
// repository. Classifying the specific command lets the runtime refuse a
// mutation attempted from a workspace that may execute but not change
// (I3, §5.3). Malformed arguments classify as write, so a call that might
// mutate is denied outside BUILD rather than admitted on a parsing failure.
//
// A command classified exec is still not proof of read-only behaviour. The
// authorization decision's ReadOnly bit is what the tool enforces with an OS
// sandbox; this method only improves the risk and mutation evidence.
func (t *BashTool) Capability(args map[string]any) agent.Tier {
	command, err := strArg(args, "command", "")
	if err != nil || strings.TrimSpace(command) == "" {
		return agent.TierWrite
	}
	if _, outside := OutsideWorkspaceMutation(command, t.Root); outside {
		// The call will be refused before execution, but it is still a
		// mutation attempt: the authority layer must see the write risk it
		// would have carried rather than an ordinary execution.
		return agent.TierWrite
	}
	return commandCapabilityInRoot(command, t.Root)
}

// ObservationCall implements agent.ObservationReporter.
//
// A pure read-only inspection command is an observation: an identical
// invocation in the same workspace snapshot is replayed from the runtime
// instead of re-executing. A background job is never an observation because
// it can outlive the call and change state.
func (t *BashTool) ObservationCall(args map[string]any) bool {
	if t == nil {
		return false
	}
	command, err := strArg(args, "command", "")
	if err != nil || strings.TrimSpace(command) == "" {
		return false
	}
	if background, err := boolArg(args, "background", false); err != nil || background {
		return false
	}
	return CommandObservesInRoot(command, t.Root)
}

// VerificationSignature identifies one pure verification command so an
// identical passing check on the same workspace state is replayed instead of
// paying a second execution. Shell commands are arbitrary unless the whole
// command is a recognized check plan, so a mixed command returns false and
// keeps its execution.
func (t *BashTool) VerificationSignature(args map[string]any) (string, bool) {
	if t == nil {
		return "", false
	}
	command, err := strArg(args, "command", "")
	if err != nil || strings.TrimSpace(command) == "" {
		return "", false
	}
	if background, err := boolArg(args, "background", false); err != nil || background {
		return "", false
	}
	root := t.Root
	txID := ""
	if t.Transactions != nil {
		if active, ok := t.Transactions.Active(); ok && active.ShadowRoot != "" {
			root = active.ShadowRoot
			txID = active.TxID
		}
	}
	if CommandMutatesInRoot(command, root) || !PureVerificationPlan(root, command) {
		return "", false
	}
	signature := agent.CallSignature(t.Name(), args)
	if txID != "" {
		signature += "|tx:" + txID
	}
	return signature, true
}

// mergeEnv overrides existing environment keys instead of appending duplicate
// entries. POSIX lookups such as shell PATH resolution read the first matching
// entry; appending a new PATH/PYTHONPATH leaves the inherited value active.
func mergeEnv(base, overrides []string) []string {
	overrideByKey := make(map[string]string, len(overrides))
	order := make([]string, 0, len(overrides))
	for _, entry := range overrides {
		key, _, _ := strings.Cut(entry, "=")
		if _, seen := overrideByKey[key]; !seen {
			order = append(order, key)
		}
		overrideByKey[key] = entry
	}
	out := make([]string, 0, len(base)+len(order))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrideByKey[key]; replaced {
			continue
		}
		out = append(out, entry)
	}
	for _, key := range order {
		out = append(out, overrideByKey[key])
	}
	return out
}

// readDelegatedResult parses the child's structured completion verdict. A
// missing, empty, malformed, or oversized file is no evidence; the parent then
// treats the delegated run as lacking completion evidence instead of guessing
// from stdout.
func readDelegatedResult(path string) (contract.DelegatedResult, bool) {
	if path == "" {
		return contract.DelegatedResult{}, false
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 || info.Size() > 64*1024 {
		return contract.DelegatedResult{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return contract.DelegatedResult{}, false
	}
	var result contract.DelegatedResult
	if err := json.Unmarshal(data, &result); err != nil {
		return contract.DelegatedResult{}, false
	}
	if result.Schema != contract.DelegatedResultSchema || strings.TrimSpace(result.State) == "" {
		return contract.DelegatedResult{}, false
	}
	return result, true
}

// Execute implements agent.Tool.
func (t *BashTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}

	command, err := strArg(args, "command", "")
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	if strings.TrimSpace(command) == "" {
		return agent.ErrorResult("command must not be empty")
	}
	// The workspace boundary is enforced here, below every tool caller and
	// independent of the model's spelling. A target the command names
	// deterministically is refused before the process starts; the OS sandbox
	// still covers the read-only authority and opaque programs.
	if target, outside := OutsideWorkspaceMutation(command, t.Root); outside {
		return agent.Result{
			Text: fmt.Sprintf(
				"command refused: %q is outside the workspace and outside the temporary execution area", target),
			IsError:      true,
			Refused:      true,
			FailureClass: agent.ToolFailureOutsideWorkspace,
		}
	}
	// The same boundary applies to a read. Every dedicated read capability is
	// confined to the workspace root; a shell command that names a sibling,
	// parent, or home path is the bypass this check closes, whatever authority
	// the session runs under.
	if target, outside := OutsideWorkspaceRead(command, t.Root); outside {
		return agent.Result{
			Text: fmt.Sprintf(
				"command refused: %q is outside the workspace and outside the temporary execution area; "+
					"read it from an authorized workspace, or ask the human to open one", target),
			IsError:      true,
			Refused:      true,
			FailureClass: agent.ToolFailureOutsideWorkspace,
		}
	}

	// Discarding uncommitted changes is not a normal mutation. The tree can
	// hold the user's own work or a pending fix from an earlier run, and the
	// runtime cannot restore it. Refusing here keeps a "clean baseline" from
	// silently deleting the thing the task was asked to complete.
	if segment, discards := discardingGitCommand(command); discards {
		return agent.Result{
			Text: fmt.Sprintf(
				"command refused: %q discards uncommitted workspace changes. That work may be the user's "+
					"or a previous run's; edit the files the task asks for directly, or ask the human to revert explicitly.",
				segment),
			IsError:      true,
			Refused:      true,
			FailureClass: agent.ToolFailureAuthorization,
		}
	}
	// Process cleanup belongs to the job table, not a host-wide process
	// search. pkill/killall can terminate another task's server, and a kill of
	// an unowned pid bypasses the same boundary.
	if refusal := processKillRefusal(command, t.Jobs(), ctx.TaskID); refusal != "" {
		return agent.Result{
			Text:         refusal,
			IsError:      true,
			Refused:      true,
			FailureClass: agent.ToolFailureAuthorization,
		}
	}

	// A per-call working directory is how a model scopes a build or test
	// command to a submodule without a shell `cd`. It is resolved through the
	// same containment rule as every other path argument: a command may move
	// down the tree, never out of it.
	dir := t.Root
	if raw, err := strArg(args, "cwd", ""); err != nil {
		return agent.ErrorResult("%v", err)
	} else if strings.TrimSpace(raw) != "" {
		resolved, err := resolvePath(t.Root, raw)
		if err != nil {
			return agent.ErrorResult("cwd: %v", err)
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			return agent.ErrorResult("cwd %q is not a directory", raw)
		}
		dir = resolved
	}

	timeout := t.Timeout
	timeoutExplicit := timeout > 0
	if timeout <= 0 {
		timeout = BashDefaultTimeout
	}
	if rawMs, err := intArg(args, "timeout", 0); err != nil {
		return agent.ErrorResult("%v", err)
	} else if rawMs > 0 {
		requested := time.Duration(rawMs) * time.Millisecond
		if requested > BashMaxTimeout {
			requested = BashMaxTimeout
		}
		timeout = requested
		timeoutExplicit = true
	}
	// A delegated child agent is a full engineering run, not an ordinary
	// shell probe. The two-minute default killed a healthy child mid-run
	// when the caller did not pass an explicit timeout.
	delegated := contract.DelegationCommand(command)
	if delegated && timeout < BashMaxTimeout {
		timeout = BashMaxTimeout
	}

	// The child needs the delegated execution contract and, for a blocking
	// launch, a structured result path. The parent reads that verdict from
	// the tool details after the command returns, so a shell wrapper that
	// appends `; echo DONE` cannot turn a failed child into a success.
	baseEnv := append([]string(nil), t.Env...)
	if delegated {
		baseEnv = append(baseEnv, contract.DelegationEnv+"=1")
		if model := strings.TrimSpace(t.DelegationModel); model != "" {
			baseEnv = append(baseEnv, contract.DelegationModelEnv+"="+model)
		}
	}

	mutates := t.Capability(args) == agent.TierWrite && !ctx.ReadOnly
	mutationAttempt := mutates || CommandMayRewriteWorkspace(command, t.Root)
	affectedPaths := []string(nil)
	if mutates {
		affectedPaths = CommandAffectedPaths(command, t.Root)
	}

	// Foreground work is bounded by the root deadline as well as its own
	// timeout. A command that outlives the tree is a deadline escape even when
	// it would have finished within its per-call allowance.
	if deadline := effectiveDeadline(ctx); !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return agent.ErrorResult("budget exhausted: deadline")
		}
		if remaining < timeout {
			timeout = remaining
		}
	}

	if background, err := boolArg(args, "background", false); err != nil {
		return agent.ErrorResult("%v", err)
	} else if background {
		return t.spawnBackground(ctx, command, dir, timeout, timeoutExplicit, ctx.ReadOnly, mutates, baseEnv)
	}

	// A blocking delegated launch gets a temporary result path. The empty
	// file is created here so the child can overwrite it; an unwritten file
	// means the child produced no completion evidence and the parent does not
	// complete on the shell wrapper's exit status alone.
	resultFile := ""
	if delegated {
		if file, tempErr := os.CreateTemp("", "ohgo-delegated-*.json"); tempErr == nil {
			resultFile = file.Name()
			_ = file.Close()
		}
	}
	if resultFile != "" {
		baseEnv = append(baseEnv, contract.DelegationResultEnv+"="+resultFile)
		defer func() { _ = os.Remove(resultFile) }()
	}

	// Refuse the human-only --force override before tx binary resolution so
	// auto-mode fallback cannot pass it to another executable on PATH.
	if control, ok := parseTxControlCommand(command); ok && control.Force {
		return t.refuseForcedTxControl(control, mutationAttempt, affectedPaths)
	}
	// The request context is the parent so a run-level abort still kills the
	// process, while the per-command timeout stays independent of it. When
	// agent-tx is enabled, give tx's own timeout a grace window to return its
	// exit-4 receipt before this context cancels the adapter process.
	txCfg := t.AgentTxConfig()
	useTx := txCfg != nil && txCfg.Enabled
	if useTx {
		if _, lookupErr := agenttx.LookupBinary(*txCfg); lookupErr != nil {
			if txCfg.Strict() {
				return agent.Result{
					Text:    fmt.Sprintf("command refused: agent-tx strict mode is enabled but tx is unavailable: %v", lookupErr),
					IsError: true, Refused: true, MutationAttempt: mutationAttempt,
					FailureClass: agent.ToolFailureCapabilityUnavailable,
				}
			}
			// Auto mode: fall back silently to the native shell path.
			useTx = false
		}
	}
	timeoutGrace := time.Duration(0)
	if useTx {
		timeoutGrace = 5 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx.Ctx, timeout+timeoutGrace)
	defer cancel()

	timeoutResult := func(details map[string]any) agent.Result {
		result := agent.Result{
			Text: fmt.Sprintf("command timed out after %s", timeout), IsError: true,
			Mutates: mutates, MutationAttempt: mutationAttempt, AffectedPaths: affectedPaths, Executes: true, Finished: true,
			FailureClass: agent.ToolFailureTimeout, FailureRetryable: true,
		}
		if details != nil {
			result.Details = details
		}
		return result
	}

	var (
		stdout, stderr string
		truncated      bool
		exitCode       int
		elapsed        time.Duration
		txDetails      map[string]any
		txChanged      []agenttx.FileChange
		txCommitted    bool
		txStatus       string
		stagedChanges  []agent.StagedChange
		txActiveID     string
		txShadowRoot   string
		txShadowNote   string
		txPreview      *agent.TxPreview
		hostBefore     *hostMutationSnapshot
	)

	if useTx {
		if control, ok := parseTxControlCommand(command); ok {
			return t.executeTxControl(ctx, control, command, dir, timeout, runCtx, baseEnv, mutates, mutationAttempt, affectedPaths)
		}
		if !ctx.ReadOnly && (mutates || mutationAttempt) {
			if refusal := foreignPendingMutationRefusal(ctx.Ctx, t.txSession(), "bash"); refusal != nil {
				return *refusal
			}
		}
		session := t.txSession()
		if !ctx.ReadOnly {
			if active, ok := session.Active(); ok {
				status, statusErr := agenttx.Status(runCtx, *txCfg, t.Root, active.TxID)
				if statusErr == nil && status == "active" {
					txActiveID = active.TxID
					txShadowRoot = active.ShadowRoot
				} else {
					// An externally applied, aborted, or unreadable cached id
					// is no longer the active workspace; fall back to a fresh
					// transaction rather than executing into a closed shadow.
					session.Clear()
				}
			}
		}
		spec := agenttx.Spec{
			Root:     t.Root,
			Dir:      dir,
			Command:  command,
			Env:      mergeEnv(os.Environ(), baseEnv),
			Timeout:  timeout,
			ReadOnly: ctx.ReadOnly,
		}
		var result agenttx.Result
		var runErr error
		if txActiveID != "" {
			result, runErr = agenttx.Exec(runCtx, *txCfg, txActiveID, spec)
		} else {
			result, runErr = agenttx.Run(runCtx, *txCfg, spec)
		}
		elapsed = result.Duration
		if runErr != nil {
			switch {
			case errors.Is(runCtx.Err(), context.DeadlineExceeded):
				r := timeoutResult(nil)
				r.Mutates = false
				return r
			case runCtx.Err() != nil:
				return agent.Result{
					Text: "command cancelled", IsError: true,
					Mutates: false, MutationAttempt: mutationAttempt, AffectedPaths: affectedPaths, Executes: true, Finished: true,
					FailureClass: agent.ToolFailureCancelled,
				}
			default:
				return agent.Result{
					Text: fmt.Sprintf("agent-tx: %v", runErr), IsError: true,
					Mutates: false, MutationAttempt: mutationAttempt, AffectedPaths: affectedPaths, Executes: true, Finished: true,
					FailureClass: agent.ToolFailureRuntime,
				}
			}
		}
		receipt := result.Receipt
		txStatus = result.Status
		txDetails = map[string]any{
			"tx_id":             receipt.TxID,
			"seq":               receipt.Seq,
			"backend":           receipt.Backend,
			"risk_tier":         receipt.RiskTier,
			"decision":          receipt.Decision,
			"status":            result.Status,
			"mode":              txCfg.Mode,
			"auto_apply":        txCfg.AutoApply,
			"changed_files":     len(receipt.ChangedFiles),
			"receipt_exit_code": receipt.ExitCode,
			"timed_out":         receipt.TimedOut,
			"cli_exit_code":     result.CliExitCode,
		}
		if len(receipt.ChangedFiles) > 0 {
			txDetails["changed_paths"] = changePaths(receipt.ChangedFiles)
		}
		if len(result.Conflicts) > 0 {
			txDetails["conflicts"] = result.Conflicts
		}
		txWrapped := func() map[string]any {
			return map[string]any{"command": command, "agent_tx": txDetails}
		}
		txChanged = receipt.ChangedFiles
		shadowRoot := txShadowRoot
		if shadowRoot == "" {
			shadowRoot = agenttx.ShadowRootFor(t.Root, receipt.TxID)
		}
		switch txStatus {
		case "active":
			if txActiveID != "" {
				session.ObserveChanges(receipt.TxID, receipt.ChangedFiles)
			} else if !ctx.ReadOnly && !txCfg.AutoApply && len(receipt.ChangedFiles) > 0 {
				session.SetActive(receipt.TxID, shadowRoot, receipt.ChangedFiles)
			}
		case "committed":
			session.Clear()
		case "conflict":
			if !ctx.ReadOnly {
				session.SetActive(receipt.TxID, shadowRoot, receipt.ChangedFiles)
			}
		}
		if (txStatus == "active" || txStatus == "conflict") && !ctx.ReadOnly && len(txChanged) > 0 {
			for _, change := range txChanged {
				if change.Path == "" {
					continue
				}
				stagedChanges = append(stagedChanges, agent.StagedChange{
					Path:          change.Path,
					Op:            change.Op,
					TransactionID: receipt.TxID,
					ShadowRoot:    shadowRoot,
					TypeChange: agenttx.PathTypeChanged(t.Root, shadowRoot, change.Path,
						change.Op, change.TypeChange),
				})
			}
		}
		if txActiveID != "" {
			// A command run inside an existing transaction keeps that
			// transaction active even when the child exits non-zero; its
			// staged bytes remain the repair starting point.
			txShadowRoot = shadowRoot
		} else if txStatus == "active" || txStatus == "conflict" {
			txShadowRoot = shadowRoot
		}
		if (txStatus == "active" || txStatus == "conflict") && !ctx.ReadOnly && len(txChanged) > 0 {
			txPreview = txShadowPreview(receipt.TxID, t.Root, shadowRoot, txChanged)
			if txPreview != nil {
				txShadowNote = txShadowSummary(txPreview)
				txDetails["preview"] = txPreview
			}
		}
		if receipt.TimedOut || txStatus == "timeout" {
			r := timeoutResult(txWrapped())
			r.Mutates = false
			r.StagedChanges = stagedChanges
			r.TransactionID = receipt.TxID
			if txStatus == "timeout" || txActiveID != "" {
				r.TransactionOutcome = agent.TransactionActive
			}
			return r
		}
		if receipt.Decision == "blocked" || txStatus == "blocked" {
			return agent.Result{
				Text:    fmt.Sprintf("command blocked by agent-tx policy (tier %s): %s", receipt.RiskTier, command),
				IsError: true, Refused: true, FailureClass: agent.ToolFailureAuthorization,
				Executes: false, Finished: true, Details: txWrapped(),
			}
		}
		if txStatus == "conflict" {
			conflictText := ""
			if len(result.Conflicts) > 0 {
				conflictText = " on: " + strings.Join(result.Conflicts, ", ")
			}
			text := fmt.Sprintf(
				"command refused: agent-tx detected concurrent host changes%s. "+
					"Host files were preserved and transaction %s remains active for inspection "+
					"(`tx diff %s`) or explicit discard (`tx abort %s`): %s",
				conflictText, receipt.TxID, receipt.TxID, receipt.TxID, command)
			if txShadowNote != "" {
				text += "\n" + txShadowNote
			}
			return agent.Result{
				Text:    text,
				IsError: true, Mutates: false, MutationAttempt: mutationAttempt,
				Executes: true, Finished: true,
				FailureClass:       agent.ToolFailureRuntime,
				Details:            txWrapped(),
				TransactionID:      receipt.TxID,
				StagedChanges:      stagedChanges,
				TransactionOutcome: agent.TransactionConflict,
			}
		}
		stdout = string(result.Stdout)
		stderr = string(result.Stderr)
		truncated = receipt.Truncated
		exitCode = receipt.ExitCode
		if exitCode < 0 {
			exitCode = result.CliExitCode
		}
		if !ctx.ReadOnly && result.CliExitCode == 0 && result.Status == "committed" && len(receipt.ChangedFiles) > 0 {
			txCommitted = true
		}
	} else {
		if !ctx.ReadOnly && (mutates || mutationAttempt) {
			if _, isControl := parseTxControlCommand(command); !isControl {
				if refusal := foreignPendingMutationRefusal(ctx.Ctx, t.txSession(), "bash"); refusal != nil {
					return *refusal
				}
			}
		}
		cmd, err := sandbox.Command(runCtx, sandbox.Spec{
			Argv:             []string{"sh", "-c", command},
			Dir:              dir,
			Root:             t.Root,
			ReadOnly:         ctx.ReadOnly,
			WriteContainment: t.SandboxIsolation && !ctx.ReadOnly,
		})
		if err != nil {
			// A read-only authority that cannot be enforced is refused, never
			// downgraded to an unguarded run.
			return agent.ErrorResult("command refused: %v", err)
		}
		sandbox.Configure(cmd)
		// A foreground command owns its process group for the whole call.
		// A child left behind by `cmd &` (for example a hand-started web
		// server) must not survive the shell exit and hold a port that a later
		// verify call cannot observe. Background work uses the background
		// job path instead.
		defer func() { _ = sandbox.Kill(cmd) }()
		if len(baseEnv) > 0 {
			cmd.Env = mergeEnv(os.Environ(), baseEnv)
		}

		// Output flows through a sink that reports progress, so a long command
		// streams into a UI instead of showing nothing until it exits. A nil
		// reporter still collects, it just never forwards — which keeps the tool
		// usable by callers with no progress channel.
		sink := &outputSink{onUpdate: ctx.OnProgress, command: command}
		cmd.Stdout = &streamWriter{sink: sink}
		cmd.Stderr = &streamWriter{sink: sink, stderr: true}

		// The native path has no transaction shadow, so snapshot the
		// deterministic write targets to produce a reviewable diff after the
		// command. The structured result stays the authoritative outcome.
		if !ctx.ReadOnly && (mutates || mutationAttempt) && len(affectedPaths) > 0 {
			hostBefore = snapshotHostMutation(t.Root, affectedPaths)
		}

		start := time.Now()
		runErr := cmd.Run()
		elapsed = time.Since(start)
		// Read the buffers only after Run returns: Wait joins the copy
		// goroutines, so no further writes can land once we are here.
		sink.mu.Lock()
		stdout, stderr = sink.stdout.String(), sink.stderr.String()
		sink.mu.Unlock()

		var exitErr *exec.ExitError
		switch {
		case runErr == nil:
			// Success.
		case errors.Is(runErr, exec.ErrWaitDelay):
			// The shell exited successfully; an orphaned child kept an output
			// pipe open until WaitDelay closed it. The deferred group kill
			// removes the child, and the command's own exit status stands.
		case runCtx.Err() != nil:
			// A killed process reports exit -1, so the context state is the only
			// way to tell a timeout from a genuine non-zero exit. A command that
			// was classified as mutating may have changed the workspace before it
			// was killed, so the evidence still requires verification.
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return timeoutResult(nil)
			}
			return agent.Result{
				Text: "command cancelled", IsError: true,
				Mutates: mutates, MutationAttempt: mutationAttempt, AffectedPaths: affectedPaths, Executes: true, Finished: true,
				FailureClass: agent.ToolFailureCancelled,
			}
		case errors.As(runErr, &exitErr):
			exitCode = exitErr.ExitCode()
		default:
			return agent.Result{
				Text: fmt.Sprintf("run command: %v", runErr), IsError: true,
				Mutates: mutates, MutationAttempt: mutationAttempt, AffectedPaths: affectedPaths, Executes: true, Finished: true,
				FailureClass: agent.ToolFailureRuntime,
			}
		}
	}

	delegatedResult, haveDelegatedResult := readDelegatedResult(resultFile)

	combined := stdout
	if stderr != "" {
		if combined != "" && !strings.HasSuffix(combined, "\n") {
			combined += "\n"
		}
		combined += stderr
	}

	if len(combined) > BashMaxOutput {
		combined = combined[:BashMaxOutput]
		truncated = true
	}

	if txDetails != nil {
		// Host mutation is true only when tx actually applied the receipt's
		// changes. An active transaction or an aborted run leaves the host
		// byte-for-byte unchanged, so the result must not claim a mutation.
		mutates = txCommitted
		if len(txChanged) > 0 {
			mutationAttempt = true
		}
		if txCommitted {
			seen := make(map[string]bool, len(txChanged))
			for _, change := range txChanged {
				if change.Path == "" || seen[change.Path] {
					continue
				}
				seen[change.Path] = true
				affectedPaths = append(affectedPaths, change.Path)
			}
		}
	}

	text := fmt.Sprintf("$ %s\n\n%s", command, strings.TrimRight(combined, "\n"))
	if truncated {
		text += fmt.Sprintf("\n\n[output truncated at %d bytes]", BashMaxOutput)
	}
	text += fmt.Sprintf("\n\n[exit code %d, %s]", exitCode, elapsed.Round(time.Millisecond))
	txResultID := ""
	txResultOutcome := agent.TransactionOutcome("")
	if txDetails != nil {
		summary := changePaths(txChanged)
		txID, _ := txDetails["tx_id"].(string)
		txResultID = txID
		switch txStatus {
		case "active":
			txResultOutcome = agent.TransactionActive
			if len(summary) > 0 {
				text += fmt.Sprintf(
					"\n\n[agent-tx] changes held in transaction %s (not applied to host): %s. "+
						"Apply with `tx commit %s` or discard with `tx abort %s`.",
					txID, strings.Join(summary, ", "), txID, txID)
			}
		case "committed":
			txResultOutcome = agent.TransactionApplied
			if len(summary) > 0 {
				text += fmt.Sprintf(
					"\n\n[agent-tx] transaction %s applied to host: %s",
					txID, strings.Join(summary, ", "))
			}
		case "aborted":
			txResultOutcome = agent.TransactionDiscarded
			if len(summary) > 0 {
				text += fmt.Sprintf(
					"\n\n[agent-tx] transaction %s aborted after failure; shadow changes discarded: %s",
					txID, strings.Join(summary, ", "))
			}
		case "ephemeral":
			txResultOutcome = agent.TransactionDiscarded
			if len(summary) > 0 {
				text += fmt.Sprintf(
					"\n\n[agent-tx] ephemeral run discarded shadow changes: %s",
					strings.Join(summary, ", "))
			}
		case "conflict":
			txResultOutcome = agent.TransactionConflict
		}
		if txShadowNote != "" {
			text += "\n" + txShadowNote
		}
	}

	verifyRoot := t.Root
	if txShadowRoot != "" {
		verifyRoot = txShadowRoot
	}

	details := map[string]any{
		"command":  command,
		"exitCode": exitCode,
		"duration": elapsed.String(),
	}
	if txDetails != nil {
		details["agent_tx"] = txDetails
	}
	if hostDiff := hostMutationDiff(t.Root, hostBefore); hostDiff.text != "" {
		details["diff"] = hostDiff.text
		if len(hostDiff.paths) == 1 {
			details["path"] = hostDiff.paths[0]
			details["operation"] = hostDiff.operation
		}
	}
	if CommandNetwork(command) && !mutates {
		// A read-only network command (for example `gh issue view` or
		// `curl`) observes external state. Mark it so the evidence ledger can
		// record external coverage without requiring a separate fetch tool.
		details["external_observation"] = true
	}
	// A complete VCS enumeration, or an output that names an absence outright,
	// is evidence the completion gate can trust. It is published from the
	// observation rather than inferred later from the model's prose.
	gitAbsent := GitAbsenceNamespaces(command, combined, exitCode, t.Root)
	if len(gitAbsent) > 0 {
		details["git_absence"] = gitAbsent
	}
	if GitObservation(command, exitCode, t.Root) {
		details["git_observation"] = true
	}

	if exitCode != 0 {
		absence := CommandAbsence(command, exitCode)
		precondition := missingBuildPrecondition(combined)
		if precondition != "" {
			details["skipped_precondition"] = precondition
			text += "\n\n[skipped_precondition] " + boundPrecondition(precondition) +
				" — a generated build artifact is absent; this is a workspace precondition, not a failing source test."
		}
		if len(stagedChanges) > 0 {
			text += fmt.Sprintf(
				"\n\n[transaction hint] staged changes remain in transaction %s: %s. Repair them, inspect with `tx diff %s`, or discard with `tx abort %s`.",
				txResultID, changePaths(txChanged), txResultID, txResultID)
		} else {
			text += shellRewriteHint(mutationAttempt, exitCode)
		}
		if haveDelegatedResult {
			details["delegated_result"] = delegatedResult
		}
		result := agent.Result{
			Text: text,
			// A command that reported a proven empty namespace established an
			// absence, not a broken capability. The exit status can be non-zero
			// (git exits 128 on an unborn branch) while the observation itself
			// is sound.
			IsError:            true,
			ObservedAbsence:    absence || len(gitAbsent) > 0,
			Mutates:            mutates,
			MutationAttempt:    mutationAttempt,
			AffectedPaths:      affectedPaths,
			StagedChanges:      stagedChanges,
			TransactionID:      txResultID,
			TransactionOutcome: txResultOutcome,
			Executes:           true,
			Finished:           true,
			Details:            details,
		}
		switch {
		case absence || len(gitAbsent) > 0:
			// Exit 1 from a search program, or a git invocation that named an
			// empty namespace ("No commits yet"), is a successful empty result.
		case precondition != "":
			// The recognized check could not compile packages whose generated
			// artifact tree is absent. It is a workspace precondition, not a
			// diagnosis of the source, so it must not enter the diagnosis or
			// verification-failure ledger.
			result.FailureClass = agent.ToolFailureCommand
		case VerificationForIn(verifyRoot, command) != nil:
			// A recognised check that exits non-zero contradicts the final
			// state it was meant to prove, so it stays a hard failure that
			// requires a fix and a later successful check. The same evidence
			// is a diagnosis: it names the command target that failed, so a
			// later pass on that command is a recovery of the same object.
			result.FailureClass = agent.ToolFailureVerification
			result.Diagnosis = VerificationForIn(verifyRoot, command)
			if result.Diagnosis != nil && txResultOutcome == agent.TransactionActive {
				result.Diagnosis.TransactionID = txResultID
			}
		default:
			// The command ran to completion and returned a non-zero status.
			// That is the command's own result, not a broken capability: the
			// model reads the output and the status and regains the ability to
			// use the shell. Classifying it as a runtime failure used to make
			// one benign probe (git on an unborn branch, a missing optional
			// tool) veto completion and refuse every identical retry.
			result.FailureClass = agent.ToolFailureCommand
		}
		return result
	}
	verification := VerificationForIn(verifyRoot, command)
	if verification != nil && txResultOutcome == agent.TransactionActive {
		verification.TransactionID = txResultID
	}
	if haveDelegatedResult {
		details["delegated_result"] = delegatedResult
	}
	return agent.Result{
		Text:               text,
		Mutates:            mutates,
		MutationAttempt:    mutationAttempt,
		AffectedPaths:      affectedPaths,
		StagedChanges:      stagedChanges,
		TransactionID:      txResultID,
		TransactionOutcome: txResultOutcome,
		Executes:           true,
		Finished:           true,
		Verifies:           verification != nil,
		Verification:       verification,
		Details:            details,
	}
}

// duplicateBackgroundRefusal reports why spawning this background command
// would start a redundant server. It checks two independent signals: an
// identical command already running in the same workspace, and a port the
// command names that already accepts connections. Both are refused before a
// process is created, so the model is pointed at the existing target instead
// of leaking another process or fighting over a port.
func duplicateBackgroundRefusal(command string, jobs *BackgroundJobs, root string) *agent.Result {
	port, ok := commandListenPort(command)
	if !ok {
		// The guard targets a second server for the same port. An arbitrary
		// identical command (two test runs, two builds) stays allowed unless
		// it names the port it will bind.
		return nil
	}
	if id, ok := jobs.RunningDuplicate(command, root); ok {
		return &agent.Result{
			Text: fmt.Sprintf(
				"command refused: background job %s is already running the same command in this workspace; "+
					"reuse it (wait jobId=%s to read its output) or stop it with wait {jobId:%q, stop:true} before starting another",
				id, id, id),
			IsError:      true,
			Refused:      true,
			FailureClass: agent.ToolFailureInvocationRejected,
		}
	}
	target := fmt.Sprintf("http://127.0.0.1:%d/", port)
	if probeLiveTarget(context.Background(), target) {
		return &agent.Result{
			Text: fmt.Sprintf(
				"command refused: port %d is already accepting connections at %s; do not start another server. "+
					"Reuse the existing target with browser_live open %s (or the existing background job), "+
					"or start this server with {port} so the runtime assigns a free loopback port; "+
					"stop an owned job with wait {jobId, stop:true} only if you must replace it",
				port, strings.TrimSuffix(target, "/"), target),
			IsError: true,
			Refused: true,
			Details: map[string]any{
				"environmentBlocked": true,
				"blocker":            "port_occupied",
				"port":               port,
			},
			FailureClass: agent.ToolFailureInvocationRejected,
		}
	}
	return nil
}

// commandListenPort extracts an explicit TCP port a command is asked to listen
// on. It recognises the common direct-server spellings instead of guessing
// from arbitrary text, so a probe is attempted only when the command itself
// names a port.
func commandListenPort(command string) (int, bool) {
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		for i := range words {
			lower := strings.ToLower(words[i])
			switch {
			case lower == "--port" || lower == "-p" || lower == "-l" || lower == "--listen":
				if i+1 < len(words) {
					if port, ok := parseListenPort(words[i+1]); ok {
						return port, true
					}
				}
			case strings.HasPrefix(lower, "--port="), strings.HasPrefix(lower, "-p="),
				strings.HasPrefix(lower, "--listen="), strings.HasPrefix(lower, "-l="):
				if idx := strings.IndexByte(lower, '='); idx >= 0 {
					if port, ok := parseListenPort(lower[idx+1:]); ok {
						return port, true
					}
				}
			case strings.HasPrefix(lower, "port="):
				if port, ok := parseListenPort(lower[len("port="):]); ok {
					return port, true
				}
			case strings.Contains(lower, "http.server"):
				for j := i + 1; j < len(words); j++ {
					word := words[j]
					if word == "--bind" || word == "-b" {
						j++
						continue
					}
					if strings.HasPrefix(word, "-") {
						continue
					}
					if port, ok := parseListenPort(word); ok {
						return port, true
					}
				}
			}
		}
	}
	return 0, false
}

// parseListenPort validates one numeric port token.
func parseListenPort(raw string) (int, bool) {
	raw = strings.Trim(raw, `"'.;,)`)
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

// processKillRefusal reports why a shell command's process termination must
// not run. pkill/killall are host-wide and can hit another task's server;
// kill is allowed only for a positive pid owned by the caller's task in this
// job table, so wait stop:true stays the safe per-job control.
func processKillRefusal(command string, jobs *BackgroundJobs, taskID string) string {
	if jobs == nil {
		return ""
	}
	for _, segment := range shellSegments(command) {
		program, args := programAndArgs(shellWords(segment))
		if program == "" {
			continue
		}
		switch path.Base(program) {
		case "pkill", "killall":
			return fmt.Sprintf(
				"command refused: %s can terminate processes owned by another task or session; "+
					"stop a background job with wait jobId=<id> stop:true instead",
				path.Base(program))
		case "kill":
			targets := killCommandTargets(args)
			if len(targets) == 0 {
				return "command refused: kill must name an explicit positive pid owned by this task; " +
					"stop a background job with wait jobId=<id> stop:true instead"
			}
			for _, pid := range targets {
				if !jobs.OwnsProcess(pid, taskID) {
					return fmt.Sprintf(
						"command refused: kill target %d is not a background job owned by this task; "+
							"stop a background job with wait jobId=<id> stop:true instead",
						pid)
				}
			}
		}
	}
	return ""
}

// killCommandTargets extracts positive pids from a kill invocation, skipping
// signal flags. Non-numeric or negative targets are not accepted: a negative
// pid names a process group that the caller may not own, and the job table is
// the only authority for owned groups.
func killCommandTargets(args []string) []int {
	targets := make([]int, 0, len(args))
	skipNext := false
	afterDash := false
	for _, arg := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if !afterDash {
			switch arg {
			case "--":
				afterDash = true
				continue
			case "-s", "-n":
				skipNext = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
		}
		pid, err := strconv.Atoi(arg)
		if err != nil || pid <= 0 {
			return nil
		}
		targets = append(targets, pid)
	}
	return targets
}

// shellRewriteHint tells the model the concrete recovery after a failed
// inline file rewrite. The command output usually names the script's own
// assertion or syntax error, which explains the failure but not the better
// tool; the hint keeps a non-compliant model from retrying another heredoc.
func shellRewriteHint(mutationAttempt bool, exitCode int) string {
	if !mutationAttempt || exitCode == 0 {
		return ""
	}
	return "\n\n[rewrite hint] This shell rewrite failed and no repository change was observed. " +
		"Prefer the edit tool for a targeted change: re-read the file and use a unique, exact old_string; " +
		"do not rerun the same script."
}

// effectiveDeadline is the stricter of the context's deadline and the root
// budget's deadline. Consulting both keeps a host that threads only the grant
// from accidentally omitting the wall-clock bound.
func effectiveDeadline(ctx agent.Context) time.Time {
	deadline := ctx.Deadline
	if root := ctx.Budget.Deadline(); !root.IsZero() && (deadline.IsZero() || root.Before(deadline)) {
		deadline = root
	}
	return deadline
}

// spawnBackground starts a command as a detached job and returns its id.
//
// The timeout bounds the job, not the call: a job still running when it
// elapses is killed, which is what keeps a forgotten background build from
// running until the session ends. The process is detached from the request
// context on purpose — binding it would kill the job when the turn ends,
// which is exactly when background work must survive — so jobs live until
// they exit, are killed by their timeout, or the ohgo process ends.
func (t *BashTool) spawnBackground(ctx agent.Context, command, dir string, timeout time.Duration, timeoutExplicit, readOnly, mutates bool, env []string) agent.Result {
	// A detached job defaults to the long background bound instead of the
	// foreground command default: a server started for verification must stay
	// alive across a resumable review, and the task/session lifecycle owns its
	// cleanup. An explicit timeout (or a configured tool timeout) still wins.
	if !timeoutExplicit && timeout == BashDefaultTimeout {
		timeout = BackgroundJobDefaultTimeout
	}
	// A detached job is still part of the root execution tree. Its wall-clock
	// bound is the stricter of the per-job timeout and the root deadline, so a
	// child cannot outlive the tree by asking for a long timeout. The budget's
	// deadline is consulted as well as the context field, so a host that only
	// threads the grant cannot accidentally omit the bound.
	if deadline := effectiveDeadline(ctx); !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return agent.ErrorResult("budget exhausted: deadline")
		}
		if timeout <= 0 || remaining < timeout {
			timeout = remaining
		}
	}

	txCfg := t.AgentTxConfig()
	useTx := txCfg != nil && txCfg.Enabled
	if useTx {
		if _, lookupErr := agenttx.LookupBinary(*txCfg); lookupErr != nil {
			if txCfg.Strict() {
				return agent.Result{
					Text:    fmt.Sprintf("command refused: agent-tx strict mode is enabled but tx is unavailable: %v", lookupErr),
					IsError: true, Refused: true,
					FailureClass: agent.ToolFailureCapabilityUnavailable,
				}
			}
			useTx = false
		}
	}
	// AutoApply=false leaves changes in an active transaction; the host is
	// unchanged, so the job must not be recorded as a host mutation.
	hostMutates := mutates
	if readOnly || (useTx && !txCfg.AutoApply) {
		hostMutates = false
	}
	session := t.txSession()
	if !readOnly && mutates {
		if _, isControl := parseTxControlCommand(command); !isControl {
			if refusal := foreignPendingMutationRefusal(ctx.Ctx, session, "bash"); refusal != nil {
				return *refusal
			}
		}
	}
	activeTx, hasActiveTx := agenttx.ActiveTransaction{}, false
	if useTx && !readOnly {
		activeTx, hasActiveTx = session.Active()
	}
	verifyRoot := t.Root
	if hasActiveTx && activeTx.ShadowRoot != "" {
		verifyRoot = activeTx.ShadowRoot
	}

	jobs := t.Jobs()
	taskID := strings.TrimSpace(ctx.TaskID)
	leases := t.LeasesRegistry()
	var leaseIDs []string
	assignedPort := 0
	releaseLeases := func() {
		for _, leaseID := range leaseIDs {
			leases.Release(leaseID)
		}
		leaseIDs = nil
	}
	// An explicit {port} asks the runtime to pick a free loopback port and
	// lease it to this job. Hardcoding a port invites a collision with a stale
	// server or another project; a lease lets the spawn succeed and reports the
	// port the caller should open.
	if strings.Contains(command, "{port}") {
		lease, err := leases.AllocatePort(taskID, "background job", "")
		if err != nil {
			return agent.Result{
				Text:         fmt.Sprintf("command refused: %v", err),
				IsError:      true,
				FailureClass: agent.ToolFailureEnvironmentUnavailable,
			}
		}
		assignedPort = lease.Port
		leaseIDs = append(leaseIDs, lease.ID)
		command = strings.ReplaceAll(command, "{port}", strconv.Itoa(lease.Port))
	}
	// A second server for the same target is not progress: an identical live
	// job or a port already accepting connections means the model should reuse
	// the running target instead of consuming a turn and a process slot on a
	// spawn that will fail or fight for the same port.
	if refusal := duplicateBackgroundRefusal(command, jobs, verifyRoot); refusal != nil {
		releaseLeases()
		return *refusal
	}
	id, err := jobs.reserve(command, hostMutates, verifyRoot, taskID)
	if err != nil {
		releaseLeases()
		return agent.ErrorResult("%v", err)
	}
	// A fixed port (with no {port} placeholder) is leased too, so two tasks
	// cannot both claim it even before either server binds the socket.
	if assignedPort == 0 {
		if port, ok := commandListenPort(command); ok {
			lease, leaseErr := leases.ReservePort(taskID, port, "background job", id)
			if leaseErr != nil {
				jobs.discard(id)
				return agent.Result{
					Text:    fmt.Sprintf("command refused: %v", leaseErr),
					IsError: true,
					Refused: true,
					Details: map[string]any{
						"environmentBlocked": true,
						"blocker":            "port_occupied",
						"port":               port,
					},
					FailureClass: agent.ToolFailureInvocationRejected,
				}
			}
			leaseIDs = append(leaseIDs, lease.ID)
		}
	}
	// Attach the leases before any path that can discard the job, so every
	// failure and cleanup path releases exactly the same set.
	jobs.attachLeases(id, leaseIDs...)
	// Charge the root exactly once, before the process exists. A refused
	// admission discards the reservation, so a child cannot start work the
	// tree could not afford.
	if err := ctx.Budget.Admit(budget.DimensionBackgroundJobs); err != nil {
		jobs.discard(id)
		result := agent.ErrorResult("%v", err)
		var exhausted *budget.ExhaustedError
		if errors.As(err, &exhausted) {
			result.Exhausted = exhausted
		}
		return result
	}

	if useTx {
		if err := checkCancelled(ctx.Ctx); err != nil {
			jobs.discard(id)
			return agent.ErrorResult("%v", err)
		}
		cfg := *txCfg
		jobCtx, cancel := context.WithCancel(context.Background())
		jobs.attachStop(id, cancel)
		spec := agenttx.Spec{
			Root:     t.Root,
			Dir:      dir,
			Command:  command,
			Env:      mergeEnv(os.Environ(), env),
			Timeout:  timeout,
			ReadOnly: readOnly,
		}
		go func() {
			defer cancel()
			var result agenttx.Result
			var runErr error
			if hasActiveTx {
				result, runErr = agenttx.Exec(jobCtx, cfg, activeTx.TxID, spec)
			} else {
				result, runErr = agenttx.Run(jobCtx, cfg, spec)
			}
			if runErr != nil {
				if jobCtx.Err() == nil {
					jobs.append(id, []byte(fmt.Sprintf("agent-tx: %v\n", runErr)))
				}
				jobs.recordTransaction(id, "", "", nil, nil, false)
				jobs.finish(id, -1, false)
				return
			}
			if len(result.Stdout) > 0 {
				jobs.append(id, result.Stdout)
			}
			if len(result.Stderr) > 0 {
				jobs.append(id, result.Stderr)
			}
			receipt := result.Receipt
			summary := strings.Join(changePaths(receipt.ChangedFiles), ", ")
			shadowRoot := agenttx.ShadowRootFor(t.Root, receipt.TxID)
			if hasActiveTx && activeTx.ShadowRoot != "" {
				shadowRoot = activeTx.ShadowRoot
			}
			if result.Receipt.Decision == "blocked" || result.Status == "blocked" {
				jobs.append(id, []byte("agent-tx: command blocked by policy\n"))
				jobs.recordTransaction(id, "", "", nil, nil, false)
				jobs.finish(id, agenttx.ExitBlocked, false)
				return
			}
			txOutcome := agent.TransactionOutcome("")
			hostMutated := false
			var stagedChanges []agent.StagedChange
			var affectedPaths []string
			switch result.Status {
			case "conflict":
				txOutcome = agent.TransactionConflict
				paths := ""
				if len(result.Conflicts) > 0 {
					paths = " on: " + strings.Join(result.Conflicts, ", ")
				}
				jobs.append(id, []byte(fmt.Sprintf(
					"agent-tx: concurrent host changes prevented commit%s; host preserved, transaction %s left active\n",
					paths, receipt.TxID)))
				if !readOnly && len(receipt.ChangedFiles) > 0 {
					session.SetActive(receipt.TxID, shadowRoot, receipt.ChangedFiles)
					stagedChanges = stagedChangesFor(t.Root, receipt.TxID, shadowRoot, receipt.ChangedFiles)
				}
				jobs.recordTransaction(id, receipt.TxID, txOutcome, stagedChanges, nil, false)
				jobs.finish(id, agenttx.ExitConflict, false)
				return
			case "active":
				txOutcome = agent.TransactionActive
				if !readOnly && len(receipt.ChangedFiles) > 0 {
					if hasActiveTx && activeTx.TxID == receipt.TxID {
						session.ObserveChanges(receipt.TxID, receipt.ChangedFiles)
					} else if !cfg.AutoApply {
						session.SetActive(receipt.TxID, shadowRoot, receipt.ChangedFiles)
					}
					stagedChanges = stagedChangesFor(t.Root, receipt.TxID, shadowRoot, receipt.ChangedFiles)
				}
				jobs.append(id, []byte(fmt.Sprintf(
					"[agent-tx] changes held in transaction %s (not applied to host): %s; run `tx commit %s` to apply\n",
					receipt.TxID, summary, receipt.TxID)))
			case "committed":
				txOutcome = agent.TransactionApplied
				hostMutated = true
				affectedPaths = rawChangePaths(receipt.ChangedFiles)
				jobs.append(id, []byte(fmt.Sprintf(
					"[agent-tx] transaction %s applied to host: %s\n",
					receipt.TxID, strings.Join(affectedPaths, ", "))))
			case "aborted":
				txOutcome = agent.TransactionDiscarded
				if summary != "" {
					jobs.append(id, []byte(fmt.Sprintf(
						"[agent-tx] transaction %s aborted after failure; shadow changes discarded: %s\n",
						receipt.TxID, summary)))
				}
			case "ephemeral":
				txOutcome = agent.TransactionDiscarded
				if summary != "" {
					jobs.append(id, []byte(fmt.Sprintf(
						"[agent-tx] ephemeral run discarded shadow changes: %s\n", summary)))
				}
			}
			exitCode := receipt.ExitCode
			if exitCode < 0 {
				exitCode = result.CliExitCode
			}
			jobs.recordTransaction(id, receipt.TxID, txOutcome, stagedChanges, affectedPaths, hostMutated)
			jobs.finish(id, exitCode, receipt.TimedOut)
		}()
		txDetails := map[string]any{
			"job":      id,
			"command":  command,
			"agent_tx": true,
		}
		if assignedPort > 0 {
			txDetails["port"] = assignedPort
		}
		return agent.Result{
			Text: fmt.Sprintf("$ %s\n\n[background job %s started under agent-tx%s — killed after %s if still running; use wait to collect output]",
				command, id, leasePortLabel(assignedPort), timeout),
			Executes: true,
			Details:  txDetails,
		}
	}

	// Background work is detached from the request context on purpose, but it
	// must not escape the read-only boundary the turn was authorized under.
	cmd, err := sandbox.Command(context.Background(), sandbox.Spec{
		Argv:             []string{"sh", "-c", command},
		Dir:              dir,
		Root:             t.Root,
		ReadOnly:         readOnly,
		WriteContainment: t.SandboxIsolation && !readOnly,
	})
	if err != nil {
		jobs.discard(id)
		return agent.ErrorResult("command refused: %v", err)
	}
	sandbox.Configure(cmd)
	if len(env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), env)
	}
	cmd.Stdout = &jobWriter{jobs: jobs, id: id}
	cmd.Stderr = &jobWriter{jobs: jobs, id: id}
	jobs.attach(id, cmd)

	// A cancellation that landed while the process was being prepared must
	// not start detached work. The job table entry is discarded; the charge
	// stays because the admission happened, but no process exists.
	if err := checkCancelled(ctx.Ctx); err != nil {
		jobs.discard(id)
		return agent.ErrorResult("%v", err)
	}
	if err := cmd.Start(); err != nil {
		jobs.discard(id)
		return agent.Result{
			Text:         fmt.Sprintf("start background command: %v", err),
			IsError:      true,
			FailureClass: agent.ToolFailureStart,
		}
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}

	// The reaper records the exit; first finish wins, so a timeout kill and
	// a natural exit racing each other cannot record twice.
	go func() {
		runErr := cmd.Wait()
		exitCode := 0
		var exitErr *exec.ExitError
		if runErr != nil && errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
		jobs.finish(id, exitCode, false)
	}()

	// The timeout is a kill-after, not a wait bound: the call already
	// returned, so there is nothing to stop waiting on.
	time.AfterFunc(timeout, func() {
		if jobs.killForTimeout(id) {
			jobs.finish(id, -1, true)
		}
	})

	details := map[string]any{
		"job":     id,
		"command": command,
		"pid":     pid,
		"task":    taskID,
	}
	if assignedPort > 0 {
		details["port"] = assignedPort
		details["lease"] = leaseIDs[0]
	}
	return agent.Result{
		Text: fmt.Sprintf("$ %s\n\n[background job %s started, pid %d%s — killed after %s if still running; use wait to collect output]",
			command, id, pid, leasePortLabel(assignedPort), timeout),
		// A started job is not a finished execution and not a mutation: it may
		// still fail, time out, or never finish. Only wait can turn the job's
		// observed terminal state into evidence.
		Executes: true,
		Details:  details,
	}
}

// leasePortLabel renders the owned port in a background job header.
func leasePortLabel(port int) string {
	if port <= 0 {
		return ""
	}
	return fmt.Sprintf(" on leased port %d", port)
}

// jobWriter appends one stream of a background job to the shared table.
//
// The two streams share one writer type because background output is kept
// interleaved in arrival order: unlike the foreground path there is no final
// render to reconcile separate buffers against, so keeping one chronological
// buffer is both simpler and what incremental reads want.
type jobWriter struct {
	jobs *BackgroundJobs
	id   string
}

// Write implements io.Writer.
func (w *jobWriter) Write(p []byte) (int, error) {
	w.jobs.append(w.id, p)
	return len(p), nil
}

// It exists so a slow command is visible while it runs. Reports are throttled
// because a build can emit thousands of lines a second, and forwarding each
// one would spend more time in the UI than in the build.
type outputSink struct {
	// mu guards every field. The exec package copies each stream on its
	// own goroutine, so the two writers run concurrently with each other.
	mu     sync.Mutex
	stdout bytes.Buffer
	stderr bytes.Buffer
	// onUpdate receives each throttled report. It may be nil.
	onUpdate func(agent.Result)
	// command is the command being run, for the report prefix.
	command string
	// lastReport bounds how often a report is emitted.
	lastReport time.Time
	// total counts bytes written, for the report summary.
	total int
}

// progressInterval bounds how often output is reported.
const progressInterval = 150 * time.Millisecond

// progressPreviewLines bounds how many trailing lines a report carries.
const progressPreviewLines = 5

// report forwards a throttled preview of the output so far.
//
// Both streams are previewed together because that is how the final output is
// rendered, so a preview that showed only stdout would not match what arrives
// at the end.
func (s *outputSink) report() {
	s.mu.Lock()
	if s.onUpdate == nil {
		s.mu.Unlock()
		return
	}
	if !s.lastReport.IsZero() && time.Since(s.lastReport) < progressInterval {
		s.mu.Unlock()
		return
	}
	s.lastReport = time.Now()
	report := agent.Result{
		Text: tailLines(s.stdout.String()+s.stderr.String(), progressPreviewLines),
		Details: map[string]any{
			"command": s.command,
			"bytes":   s.total,
			"running": true,
		},
	}
	s.mu.Unlock()

	// The callback runs outside the lock: it may be slow, and holding the
	// mutex across it would serialise the two stream copiers for its duration.
	s.onUpdate(report)
}

// streamWriter adapts one of the command's streams to the shared sink.
//
// exec.Cmd assigns a writer per stream and cannot otherwise say which is which,
// so the direction is carried on the writer.
type streamWriter struct {
	sink   *outputSink
	stderr bool
}

// Write implements io.Writer.
func (w *streamWriter) Write(p []byte) (int, error) {
	w.sink.mu.Lock()
	if w.stderr {
		w.sink.stderr.Write(p)
	} else {
		w.sink.stdout.Write(p)
	}
	w.sink.total += len(p)
	w.sink.mu.Unlock()

	w.sink.report()
	return len(p), nil
}

// changePaths renders receipt changes in stable path order for the tool
// result and structured details.
func changePaths(changes []agenttx.FileChange) []string {
	out := make([]string, 0, len(changes))
	for _, change := range changes {
		if change.Path == "" {
			continue
		}
		op := change.Op
		if op == "" {
			op = "modify"
		}
		out = append(out, op+" "+change.Path)
	}
	sort.Strings(out)
	return out
}

// Bounds for the [tx-shadow] diffstat and structured preview. A summary is
// telemetry, not a full diff: it reads bounded host/shadow snapshots and keeps
// each file's hunks within a small per-file budget so one bulk file cannot
// truncate every later path.
const (
	txShadowStatMaxBytes = 1 << 20
	txShadowMarkerLines  = 8
	txShadowHunkLines    = 24
	txShadowSummaryLimit = 4
	// txShadowBulkLines is the changed-line count above which a file is
	// treated as large bulk content rather than an ordinary reviewable diff.
	txShadowBulkLines = 80
	// txShadowGeneratedLines keeps generated changelog data compact while a
	// human-facing CHANGELOG.md still expands like ordinary text.
	txShadowGeneratedLines = 24
	// txPreviewDiffComputeLines bounds the unified diff computation for the
	// structured preview. Larger files remain a compact stat line.
	txPreviewDiffComputeLines = 240
)

// txShadowFileStat is the bounded line delta for one staged path.
type txShadowFileStat struct {
	Path    string
	Op      string
	Added   int
	Removed int
	Bulk    bool
	// TypeChange marks a host/shadow filesystem kind change (symlink <->
	// regular file).
	TypeChange bool
	// Note names why counts are unavailable (binary or unreadable); empty for
	// a computed text diff.
	Note string
	// Diff holds bounded unified hunks for reviewable text. A bulk generated
	// file keeps only its stat line unless the change is small enough to
	// disclose on demand.
	Diff string
}

// txShadowPreview builds the structured preview of staged shadow files.
func txShadowPreview(txID, hostRoot, shadowRoot string, changes []agenttx.FileChange) *agent.TxPreview {
	if strings.TrimSpace(shadowRoot) == "" || len(changes) == 0 {
		return nil
	}
	stats := txShadowFileStats(hostRoot, shadowRoot, changes)
	if len(stats) == 0 {
		return nil
	}
	preview := &agent.TxPreview{TxID: txID, Files: make([]agent.TxPreviewFile, 0, len(stats))}
	for _, stat := range stats {
		preview.Files = append(preview.Files, agent.TxPreviewFile{
			Path:       stat.Path,
			Op:         stat.Op,
			Added:      stat.Added,
			Removed:    stat.Removed,
			Note:       stat.Note,
			Diff:       stat.Diff,
			Bulk:       stat.Bulk,
			TypeChange: stat.TypeChange,
		})
	}
	return preview
}

// txShadowSummary renders a concise per-file diffstat for shell mutations
// held in a transaction shadow. Small marker edits stay separate from bulk
// files, and each reviewable file gets its own bounded hunks.
func txShadowSummary(preview *agent.TxPreview) string {
	if preview == nil || len(preview.Files) == 0 {
		return ""
	}
	totalAdded, totalRemoved := 0, 0
	var markers, bulk []string
	for _, file := range preview.Files {
		if file.Note == "" {
			totalAdded += file.Added
			totalRemoved += file.Removed
		}
		entry := file.Path
		switch {
		case file.TypeChange && file.Note != "":
			entry += " (typechange: " + file.Note + ")"
		case file.TypeChange:
			entry += fmt.Sprintf(" (typechange) +%d/-%d", file.Added, file.Removed)
		case file.Note != "":
			entry += " (" + file.Note + ")"
		default:
			entry += fmt.Sprintf(" +%d/-%d", file.Added, file.Removed)
		}
		if file.Bulk {
			bulk = append(bulk, entry)
		} else if file.Note == "" && file.Added+file.Removed <= txShadowMarkerLines {
			markers = append(markers, entry)
		}
	}
	lines := []string{fmt.Sprintf("[tx-shadow] %d file(s) staged: +%d/-%d",
		len(preview.Files), totalAdded, totalRemoved)}
	if len(markers) > 0 {
		lines = append(lines, "[tx-shadow] markers: "+boundedShadowEntries(markers))
	}
	if len(bulk) > 0 {
		lines = append(lines, "[tx-shadow] bulk: "+boundedShadowEntries(bulk))
	}
	for _, file := range preview.Files {
		if file.Bulk || file.Diff == "" {
			continue
		}
		diffLines := strings.Split(strings.TrimRight(file.Diff, "\n"), "\n")
		if len(diffLines) > txShadowHunkLines {
			diffLines = append(diffLines[:txShadowHunkLines], "... (truncated)")
		}
		lines = append(lines, "[tx-shadow] diff "+file.Path+":")
		for _, line := range diffLines {
			lines = append(lines, "[tx-shadow]   "+line)
		}
	}
	return strings.Join(lines, "\n")
}

// txShadowFileStats computes deterministic per-path counts from the host and
// shadow trees. Receipt order is ignored; paths are sorted.
func txShadowFileStats(hostRoot, shadowRoot string, changes []agenttx.FileChange) []txShadowFileStat {
	byPath := make(map[string]agenttx.FileChange, len(changes))
	for _, change := range changes {
		if path := strings.TrimSpace(change.Path); path != "" {
			byPath[path] = change
		}
	}
	paths := make([]string, 0, len(byPath))
	for path := range byPath {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	stats := make([]txShadowFileStat, 0, len(paths))
	for _, rel := range paths {
		change := byPath[rel]
		stat := txShadowFileStat{Path: rel, Op: txShadowNormalizeOp(change.Op)}
		stat.TypeChange = agenttx.PathTypeChanged(hostRoot, shadowRoot, rel, change.Op, change.TypeChange)
		before, beforeOK := txShadowStatText(hostRoot, rel)
		after, afterOK := txShadowStatText(shadowRoot, rel)
		switch strings.ToLower(strings.TrimSpace(change.Op)) {
		case "add", "create":
			before, beforeOK = "", true
		case "delete", "remove":
			after, afterOK = "", true
		}
		if !beforeOK || !afterOK {
			stat.Note = "unreadable"
			stats = append(stats, stat)
			continue
		}
		if !isTextContent(before) || !isTextContent(after) {
			stat.Note = "binary"
			stats = append(stats, stat)
			continue
		}
		for _, run := range diff.LineRuns(before, after) {
			if run.Added {
				stat.Added += run.Count
			}
			if run.Removed {
				stat.Removed += run.Count
			}
		}
		stat.Bulk = txShadowBulk(rel, stat.Added+stat.Removed)
		if stat.Added+stat.Removed <= txPreviewDiffComputeLines {
			stat.Diff = diff.Unified(before, after, diff.DefaultContextLines)
		}
		stats = append(stats, stat)
	}
	return stats
}

// txShadowNormalizeOp canonicalizes the receipt operation for rendering.
func txShadowNormalizeOp(op string) string {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "add", "create":
		return "add"
	case "delete", "remove":
		return "delete"
	case "typechange", "type_change", "type-change", "symlink":
		return "typechange"
	default:
		return "modify"
	}
}

// txShadowBulk classifies lockfiles and large generated files whose full diff
// should stay compact by default.
func txShadowBulk(path string, changed int) bool {
	base := strings.ToLower(path)
	if i := strings.LastIndexAny(base, `/\\`); i >= 0 {
		base = base[i+1:]
	}
	switch base {
	case "cargo.lock", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock",
		"pnpm-lock.yaml", "go.sum", "poetry.lock", "uv.lock", "pipfile.lock",
		"composer.lock", "gemfile.lock", "podfile.lock", "package.resolved",
		"flake.lock", "mix.lock", "pubspec.lock", "bun.lockb", "gradle.lockfile",
		"packages.lock.json", "paket.lock":
		return true
	}
	if strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, ".lockb") {
		return true
	}
	if base == "changelog.json" && changed > txShadowGeneratedLines {
		return true
	}
	return changed > txShadowBulkLines
}

// txShadowStatText reads one bounded file from a workspace or shadow root.
// A missing file is an empty side, not an unreadable one.
func txShadowStatText(root, rel string) (string, bool) {
	resolved, err := resolvePath(root, rel)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return "", true
		}
		return "", false
	}
	if info.IsDir() || info.Size() > txShadowStatMaxBytes {
		return "", false
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// boundedShadowEntries keeps one summary row short without hiding the count.
func boundedShadowEntries(entries []string) string {
	if len(entries) <= txShadowSummaryLimit {
		return strings.Join(entries, ", ")
	}
	return strings.Join(entries[:txShadowSummaryLimit], ", ") +
		fmt.Sprintf(" (+%d more)", len(entries)-txShadowSummaryLimit)
}

// stagedChangesFor converts receipt changes into staged transition evidence
// bound to one transaction shadow, deriving symlink/file type changes from the
// host and shadow trees.
func stagedChangesFor(hostRoot, txID, shadowRoot string, changes []agenttx.FileChange) []agent.StagedChange {
	out := make([]agent.StagedChange, 0, len(changes))
	for _, change := range changes {
		if change.Path == "" {
			continue
		}
		out = append(out, agent.StagedChange{
			Path: change.Path, Op: change.Op,
			TransactionID: txID, ShadowRoot: shadowRoot,
			TypeChange: agenttx.PathTypeChanged(hostRoot, shadowRoot, change.Path,
				change.Op, change.TypeChange),
		})
	}
	return out
}

// rawChangePaths returns the repository-relative paths a receipt changed.
func rawChangePaths(changes []agenttx.FileChange) []string {
	out := make([]string, 0, len(changes))
	seen := make(map[string]bool, len(changes))
	for _, change := range changes {
		if change.Path == "" || seen[change.Path] {
			continue
		}
		seen[change.Path] = true
		out = append(out, change.Path)
	}
	sort.Strings(out)
	return out
}

// tailLines returns the last n lines of text.
func tailLines(text string, n int) string {
	if n <= 0 || text == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}
