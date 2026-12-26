package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// txControlCommand aliases the shared parser contract in the optional
// capability package so the bash tool and the human shell escape agree on
// which commands run against host transaction state.
type txControlCommand = agenttx.ControlCommand

// parseTxControlCommand recognizes a top-level agent-tx control invocation.
// Leading workspace cd is ignored because transaction control state lives at
// the workspace root; the CLI runs on the host so its nested shadow never
// hides .agent-tx from a commit or abort control verb.
func parseTxControlCommand(command string) (txControlCommand, bool) {
	return agenttx.ParseControlCommand(command)
}

// refuseForcedTxControl enforces the human-only conflict override before any
// binary lookup or native-shell fallback, so a missing tx binary cannot let
// --force reach an arbitrary executable on PATH.
func (t *BashTool) refuseForcedTxControl(
	control txControlCommand,
	mutationAttempt bool,
	affectedPaths []string,
) agent.Result {
	txID := strings.TrimSpace(control.TxID)
	if txID == "" {
		if active, ok := t.txSession().Active(); ok {
			txID = active.TxID
		}
	}
	return agent.Result{
		Text: fmt.Sprintf("command refused: transaction %s --force would overwrite concurrent host changes; resolve the conflict or abort the transaction",
			control.Subcommand),
		IsError: true, Refused: true,
		MutationAttempt: mutationAttempt, AffectedPaths: affectedPaths,
		FailureClass:  agent.ToolFailureAuthorization,
		TransactionID: txID,
	}
}

// executeTxControl runs a transaction control command on the host workspace,
// updates the shared transaction session from its outcome, and returns a
// result with structured transaction evidence.
func (t *BashTool) executeTxControl(
	ctx agent.Context,
	control txControlCommand,
	command, dir string,
	timeout time.Duration,
	runCtx context.Context,
	baseEnv []string,
	hostMutates, mutationAttempt bool,
	affectedPaths []string,
) agent.Result {
	session := t.txSession()
	activeBefore, hasActiveBefore := session.Active()
	txID := strings.TrimSpace(control.TxID)
	if txID == "" && hasActiveBefore {
		txID = activeBefore.TxID
	}
	writes := control.Subcommand == "commit" || control.Subcommand == "abort"
	if ctx.ReadOnly && writes && !control.DryRun && !control.Help {
		return agent.Result{
			Text: fmt.Sprintf("command refused: transaction %s requires writable authority; nothing ran",
				control.Subcommand),
			IsError: true, Refused: true,
			MutationAttempt: mutationAttempt, AffectedPaths: affectedPaths,
			FailureClass:  agent.ToolFailureAuthorization,
			TransactionID: txID,
		}
	}

	cmd, err := sandbox.Command(runCtx, sandbox.Spec{
		Argv:             []string{"sh", "-c", command},
		Dir:              t.Root,
		Root:             t.Root,
		ReadOnly:         ctx.ReadOnly,
		WriteContainment: t.SandboxIsolation && !ctx.ReadOnly,
	})
	if err != nil {
		return agent.ErrorResult("command refused: %v", err)
	}
	sandbox.Configure(cmd)
	if len(baseEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), baseEnv)
	}
	sink := &outputSink{onUpdate: ctx.OnProgress, command: command}
	cmd.Stdout = &streamWriter{sink: sink}
	cmd.Stderr = &streamWriter{sink: sink, stderr: true}

	started := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(started)
	sink.mu.Lock()
	stdout, stderr := sink.stdout.String(), sink.stderr.String()
	sink.mu.Unlock()

	var exitCode int
	switch {
	case runErr == nil:
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return agent.Result{
			Text:    fmt.Sprintf("command timed out after %s", timeout),
			IsError: true, MutationAttempt: mutationAttempt, Executes: true, Finished: true,
			FailureClass: agent.ToolFailureTimeout, FailureRetryable: true,
			TransactionID: txID,
		}
	case runCtx.Err() != nil:
		return agent.Result{
			Text: "command cancelled", IsError: true,
			MutationAttempt: mutationAttempt, Executes: true, Finished: true,
			FailureClass:  agent.ToolFailureCancelled,
			TransactionID: txID,
		}
	default:
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return agent.Result{
				Text: fmt.Sprintf("run command: %v", runErr), IsError: true,
				MutationAttempt: mutationAttempt, Executes: true, Finished: true,
				FailureClass:  agent.ToolFailureRuntime,
				TransactionID: txID,
			}
		}
	}

	combined := stdout
	if stderr != "" {
		if combined != "" && !strings.HasSuffix(combined, "\n") {
			combined += "\n"
		}
		combined += stderr
	}
	truncated := false
	if len(combined) > BashMaxOutput {
		combined = combined[:BashMaxOutput]
		truncated = true
	}

	text := fmt.Sprintf("$ %s\n\n%s", command, strings.TrimRight(combined, "\n"))
	if truncated {
		text += fmt.Sprintf("\n\n[output truncated at %d bytes]", BashMaxOutput)
	}
	text += fmt.Sprintf("\n\n[exit code %d, %s]", exitCode, elapsed.Round(time.Millisecond))

	txOutcome := agent.TransactionOutcome("")
	appliedPaths := []string(nil)
	discardedPaths := []string(nil)
	effectiveMutates := hostMutates
	forceError := false

	// A shell wrapper after the control verb can mask its exit status
	// (`tx commit id; echo done`). The transaction status is the source of
	// truth for whether bytes actually applied or were discarded.
	statusAfter := ""
	if txCfg := t.AgentTxConfig(); (control.Subcommand == "commit" || control.Subcommand == "abort") &&
		!control.DryRun && !control.Help && txID != "" && txCfg != nil {
		if status, statusErr := agenttx.Status(runCtx, *txCfg, t.Root, txID); statusErr == nil {
			statusAfter = status
		}
	}

	switch control.Subcommand {
	case "commit":
		applied := false
		if !control.DryRun && !control.Help && exitCode == 0 {
			if statusAfter != "" {
				applied = statusAfter == "committed"
			} else if txID == "" {
				applied = true
			}
		}
		switch {
		case applied:
			txOutcome = agent.TransactionApplied
			effectiveMutates = true
			if hasActiveBefore && (control.TxID == "" || control.TxID == activeBefore.TxID) {
				appliedPaths = activeBefore.Paths()
				session.Clear()
			}
			if len(appliedPaths) > 0 {
				affectedPaths = appliedPaths
				text += fmt.Sprintf("\n[agent-tx] transaction %s applied to host: %s",
					txID, strings.Join(appliedPaths, ", "))
			} else {
				text += fmt.Sprintf("\n[agent-tx] transaction %s applied to host", txID)
			}
		case !control.DryRun && !control.Help && exitCode == 3:
			txOutcome = agent.TransactionConflict
			effectiveMutates = false
			text += fmt.Sprintf("\n[agent-tx] commit conflict: transaction %s remains active; host files preserved",
				txID)
		case !control.DryRun && !control.Help:
			effectiveMutates = false
			if statusAfter != "" {
				// The shell exited zero (for example a trailing echo) but the
				// transaction is still active: report a failed commit instead
				// of claiming the host changed.
				forceError = true
				text += fmt.Sprintf("\n[agent-tx] commit did not apply; transaction %s remains %s",
					txID, statusAfter)
			} else if txID != "" {
				// A named transaction whose resulting status could not be
				// confirmed is never reported as applied merely because a
				// shell wrapper exited zero.
				forceError = true
				text += fmt.Sprintf("\n[agent-tx] commit outcome for %s could not be verified", txID)
			}
		default:
			effectiveMutates = false
		}
	case "abort":
		if !control.Help {
			aborted := false
			if statusAfter != "" {
				aborted = statusAfter == "aborted"
			} else if txID == "" {
				aborted = exitCode == 0
			}
			if aborted {
				txOutcome = agent.TransactionDiscarded
				effectiveMutates = false
				if hasActiveBefore && (control.TxID == "" || control.TxID == activeBefore.TxID) {
					discardedPaths = activeBefore.Paths()
					session.Clear()
				}
				if len(discardedPaths) > 0 {
					text += fmt.Sprintf("\n[agent-tx] transaction %s aborted; shadow changes discarded: %s",
						txID, strings.Join(discardedPaths, ", "))
				} else {
					text += fmt.Sprintf("\n[agent-tx] transaction %s aborted", txID)
				}
			} else {
				effectiveMutates = false
				if exitCode == 0 {
					forceError = true
					if statusAfter != "" {
						text += fmt.Sprintf("\n[agent-tx] abort did not discard transaction %s (status %s)",
							txID, statusAfter)
					} else if txID != "" {
						text += fmt.Sprintf("\n[agent-tx] abort outcome for %s could not be verified", txID)
					}
				}
			}
		}
	}

	details := map[string]any{
		"command":  command,
		"exitCode": exitCode,
		"duration": elapsed.String(),
	}
	if control.Subcommand != "" {
		txInfo := map[string]any{
			"tx_id":      txID,
			"subcommand": control.Subcommand,
		}
		if txOutcome != "" {
			txInfo["status"] = string(txOutcome)
		}
		details["agent_tx"] = txInfo
	}

	result := agent.Result{
		Text:               text,
		Details:            details,
		Mutates:            effectiveMutates,
		MutationAttempt:    mutationAttempt,
		AffectedPaths:      affectedPaths,
		TransactionID:      txID,
		TransactionOutcome: txOutcome,
		Executes:           true,
		Finished:           true,
	}
	if exitCode != 0 || forceError {
		result.IsError = true
		if txOutcome == agent.TransactionConflict {
			result.FailureClass = agent.ToolFailureRuntime
		} else {
			result.FailureClass = agent.ToolFailureCommand
		}
	}
	if txOutcome == agent.TransactionApplied {
		result.AffectedPaths = affectedPaths
	}
	if txOutcome == agent.TransactionDiscarded {
		result.Mutates = false
		result.AffectedPaths = nil
	}
	return result
}
