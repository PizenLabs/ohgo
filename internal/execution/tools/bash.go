package tools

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
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// Bash limits, shared with tests.
const (
	// BashDefaultTimeout is the timeout when the model does not pick one.
	BashDefaultTimeout = 2 * time.Minute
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
	// jobs is the background job table. It is created with the tool and
	// shared with the wait tool, so both observe the same jobs.
	jobs *BackgroundJobs
}

func (t *BashTool) useAgentTx() bool {
	return t != nil && t.AgentTx != nil && t.AgentTx.Enabled
}

// NewBashTool returns a bash tool rooted at root.
func NewBashTool(root string) *BashTool {
	tool := &BashTool{Root: root, jobs: NewBackgroundJobs()}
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
					"description": "Start the command as a background job and return its id immediately; collect output with wait.",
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
	return t.jobs
}

// StopJobs terminates every running background job's process group. It is
// called once when the owning session ends; normal turns deliberately leave
// detached jobs alive so `wait` can observe them.
func (t *BashTool) StopJobs() int {
	if t == nil || t.jobs == nil {
		return 0
	}
	return t.jobs.StopAll()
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
		return t.spawnBackground(ctx, command, dir, timeout, ctx.ReadOnly, mutates, baseEnv)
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

	// The request context is the parent so a run-level abort still kills the
	// process, while the per-command timeout stays independent of it. When
	// agent-tx is enabled, give tx's own timeout a grace window to return its
	// exit-4 receipt before this context cancels the adapter process.
	useTx := t.useAgentTx()
	if useTx {
		if _, lookupErr := agenttx.LookupBinary(*t.AgentTx); lookupErr != nil {
			if t.AgentTx.Strict() {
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
	)

	if useTx {
		spec := agenttx.Spec{
			Root:     t.Root,
			Dir:      dir,
			Command:  command,
			Env:      mergeEnv(os.Environ(), baseEnv),
			Timeout:  timeout,
			ReadOnly: ctx.ReadOnly,
		}
		result, runErr := agenttx.Run(runCtx, *t.AgentTx, spec)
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
			"mode":              t.AgentTx.Mode,
			"auto_apply":        t.AgentTx.AutoApply,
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
		if txStatus == "active" && !ctx.ReadOnly && len(txChanged) > 0 {
			shadowRoot := filepath.Join(t.Root, ".agent-tx", receipt.TxID, "shadow")
			if absRoot, absErr := filepath.Abs(shadowRoot); absErr == nil {
				shadowRoot = absRoot
			}
			for _, change := range txChanged {
				if change.Path == "" {
					continue
				}
				stagedChanges = append(stagedChanges, agent.StagedChange{
					Path:          change.Path,
					Op:            change.Op,
					TransactionID: receipt.TxID,
					ShadowRoot:    shadowRoot,
				})
			}
		}
		if receipt.TimedOut || result.CliExitCode == agenttx.ExitTimeout {
			r := timeoutResult(txWrapped())
			r.Mutates = false
			return r
		}
		if receipt.Decision == "blocked" || result.CliExitCode == agenttx.ExitBlocked {
			return agent.Result{
				Text:    fmt.Sprintf("command blocked by agent-tx policy (tier %s): %s", receipt.RiskTier, command),
				IsError: true, Refused: true, FailureClass: agent.ToolFailureAuthorization,
				Executes: false, Finished: true, Details: txWrapped(),
			}
		}
		if result.CliExitCode == agenttx.ExitConflict || result.Status == "conflict" {
			conflictText := ""
			if len(result.Conflicts) > 0 {
				conflictText = " on: " + strings.Join(result.Conflicts, ", ")
			}
			return agent.Result{
				Text: fmt.Sprintf(
					"command refused: agent-tx detected concurrent host changes%s. "+
						"Host files were preserved and transaction %s remains active for inspection "+
						"(`tx diff %s`) or explicit discard (`tx abort %s`): %s",
					conflictText, receipt.TxID, receipt.TxID, receipt.TxID, command),
				IsError: true, Mutates: false, MutationAttempt: mutationAttempt,
				Executes: true, Finished: true,
				FailureClass: agent.ToolFailureRuntime, Details: txWrapped(),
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
	if txDetails != nil {
		summary := changePaths(txChanged)
		txID, _ := txDetails["tx_id"].(string)
		switch txStatus {
		case "active":
			text += fmt.Sprintf(
				"\n\n[agent-tx] changes held in transaction %s (not applied to host): %s. "+
					"Apply with `tx commit %s` or discard with `tx abort %s`.",
				txID, strings.Join(summary, ", "), txID, txID)
		case "aborted":
			if len(summary) > 0 {
				text += fmt.Sprintf(
					"\n\n[agent-tx] transaction %s aborted after failure; shadow changes discarded: %s",
					txID, strings.Join(summary, ", "))
			}
		case "ephemeral":
			if len(summary) > 0 {
				text += fmt.Sprintf(
					"\n\n[agent-tx] ephemeral run discarded shadow changes: %s",
					strings.Join(summary, ", "))
			}
		}
	}

	details := map[string]any{
		"command":  command,
		"exitCode": exitCode,
		"duration": elapsed.String(),
	}
	if txDetails != nil {
		details["agent_tx"] = txDetails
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
		text += shellRewriteHint(mutationAttempt, exitCode)
		if haveDelegatedResult {
			details["delegated_result"] = delegatedResult
		}
		result := agent.Result{
			Text: text,
			// A command that reported a proven empty namespace established an
			// absence, not a broken capability. The exit status can be non-zero
			// (git exits 128 on an unborn branch) while the observation itself
			// is sound.
			IsError:         true,
			ObservedAbsence: absence || len(gitAbsent) > 0,
			Mutates:         mutates,
			MutationAttempt: mutationAttempt,
			AffectedPaths:   affectedPaths,
			Executes:        true,
			Finished:        true,
			Details:         details,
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
		case VerificationForIn(t.Root, command) != nil:
			// A recognised check that exits non-zero contradicts the final
			// state it was meant to prove, so it stays a hard failure that
			// requires a fix and a later successful check. The same evidence
			// is a diagnosis: it names the command target that failed, so a
			// later pass on that command is a recovery of the same object.
			result.FailureClass = agent.ToolFailureVerification
			result.Diagnosis = VerificationForIn(t.Root, command)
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
	verification := VerificationForIn(t.Root, command)
	if haveDelegatedResult {
		details["delegated_result"] = delegatedResult
	}
	return agent.Result{
		Text:            text,
		Mutates:         mutates,
		MutationAttempt: mutationAttempt,
		AffectedPaths:   affectedPaths,
		StagedChanges:   stagedChanges,
		Executes:        true,
		Finished:        true,
		Verifies:        verification != nil,
		Verification:    verification,
		Details:         details,
	}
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
func (t *BashTool) spawnBackground(ctx agent.Context, command, dir string, timeout time.Duration, readOnly, mutates bool, env []string) agent.Result {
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

	useTx := t.useAgentTx()
	if useTx {
		if _, lookupErr := agenttx.LookupBinary(*t.AgentTx); lookupErr != nil {
			if t.AgentTx.Strict() {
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
	if readOnly || (useTx && !t.AgentTx.AutoApply) {
		hostMutates = false
	}

	jobs := t.Jobs()
	id, err := jobs.reserve(command, hostMutates, t.Root)
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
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
		cfg := *t.AgentTx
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
			result, runErr := agenttx.Run(jobCtx, cfg, spec)
			if runErr != nil {
				if jobCtx.Err() == nil {
					jobs.append(id, []byte(fmt.Sprintf("agent-tx: %v\n", runErr)))
				}
				jobs.finish(id, -1, false)
				return
			}
			if len(result.Stdout) > 0 {
				jobs.append(id, result.Stdout)
			}
			if len(result.Stderr) > 0 {
				jobs.append(id, result.Stderr)
			}
			summary := strings.Join(changePaths(result.Receipt.ChangedFiles), ", ")
			if result.Receipt.Decision == "blocked" || result.CliExitCode == agenttx.ExitBlocked {
				jobs.append(id, []byte("agent-tx: command blocked by policy\n"))
				jobs.finish(id, agenttx.ExitBlocked, false)
				return
			}
			if result.CliExitCode == agenttx.ExitConflict || result.Status == "conflict" {
				paths := ""
				if len(result.Conflicts) > 0 {
					paths = " on: " + strings.Join(result.Conflicts, ", ")
				}
				jobs.append(id, []byte(fmt.Sprintf(
					"agent-tx: concurrent host changes prevented commit%s; host preserved, transaction %s left active\n",
					paths, result.Receipt.TxID)))
				jobs.finish(id, agenttx.ExitConflict, false)
				return
			}
			switch result.Status {
			case "active":
				jobs.append(id, []byte(fmt.Sprintf(
					"[agent-tx] changes held in transaction %s (not applied to host): %s; run `tx commit %s` to apply\n",
					result.Receipt.TxID, summary, result.Receipt.TxID)))
			case "aborted":
				if summary != "" {
					jobs.append(id, []byte(fmt.Sprintf(
						"[agent-tx] transaction %s aborted after failure; shadow changes discarded: %s\n",
						result.Receipt.TxID, summary)))
				}
			case "ephemeral":
				if summary != "" {
					jobs.append(id, []byte(fmt.Sprintf(
						"[agent-tx] ephemeral run discarded shadow changes: %s\n", summary)))
				}
			}
			exitCode := result.Receipt.ExitCode
			if exitCode < 0 {
				exitCode = result.CliExitCode
			}
			jobs.finish(id, exitCode, result.Receipt.TimedOut)
		}()
		return agent.Result{
			Text: fmt.Sprintf("$ %s\n\n[background job %s started under agent-tx — killed after %s if still running; use wait to collect output]",
				command, id, timeout),
			Executes: true,
			Details: map[string]any{
				"job":      id,
				"command":  command,
				"agent_tx": true,
			},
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

	return agent.Result{
		Text: fmt.Sprintf("$ %s\n\n[background job %s started, pid %d — killed after %s if still running; use wait to collect output]",
			command, id, pid, timeout),
		// A started job is not a finished execution and not a mutation: it may
		// still fail, time out, or never finish. Only wait can turn the job's
		// observed terminal state into evidence.
		Executes: true,
		Details: map[string]any{
			"job":     id,
			"command": command,
			"pid":     pid,
		},
	}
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
