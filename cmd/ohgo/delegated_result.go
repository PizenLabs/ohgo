package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// delegationResultPath returns the structured result path a parent supplied
// for this delegated child, or "" outside delegation.
func delegationResultPath() string {
	return strings.TrimSpace(os.Getenv(contract.DelegationResultEnv))
}

// writeDelegatedResultFile writes the child's structured verdict atomically
// enough for the parent: the parent reads only after the process exits, so a
// single small write is sufficient. Failure is non-fatal to the child run,
// which still reports its verdict on stdout.
func writeDelegatedResultFile(path string, result contract.DelegatedResult) {
	if path == "" {
		return
	}
	data, err := json.Marshal(result)
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o600)
}

// recordDelegatedRunResult publishes the full evidence-based verdict after a
// headless child turn. The parent uses the structured state and provider
// classification, not the shell wrapper's exit status.
func recordDelegatedRunResult(outcome runOutcome, turns []agent.Turn, intent contract.IntentContract, runErr error) {
	path := delegationResultPath()
	if path == "" {
		return
	}
	result := contract.DelegatedResult{
		Schema:    contract.DelegatedResultSchema,
		State:     string(outcome.State),
		Reason:    outcome.Reason,
		OK:        outcome.State == runCompleted,
		Turns:     len(turns),
		ToolCalls: countToolCalls(turns),
	}
	result.Mutated, result.Verified = agent.CompletionEvidence(turns, intent.Kind == contract.ObjectiveMutation)
	result.VerificationChecks, result.VerificationClasses = agent.CompletionVerificationKinds(turns, intent.Kind == contract.ObjectiveMutation)
	if reason := agent.ProviderFailureReason(runErr); reason != "" {
		result.ProviderFailure = true
		result.ProviderFailureReason = reason
	} else if reason := contract.ProviderFailureReason(outcome.Reason); reason != "" {
		result.ProviderFailure = true
		result.ProviderFailureReason = reason
	}
	writeDelegatedResultFile(path, result)
}

// persistDelegationFallback writes a minimal failure verdict when a delegated
// process exits before reaching the headless completion path (for example an
// initialization or routing error). A rich result already written is left
// untouched.
func persistDelegationFallback(err error) {
	path := delegationResultPath()
	if path == "" {
		return
	}
	if info, statErr := os.Stat(path); statErr == nil && info.Size() > 0 {
		return
	}
	result := contract.DelegatedResult{Schema: contract.DelegatedResultSchema}
	var exit *headlessExit
	switch {
	case err == nil:
		result.State = string(runCompleted)
		result.OK = true
	case errors.As(err, &exit):
		result.State = string(exit.outcome.State)
		result.Reason = exit.outcome.Reason
		result.OK = exit.outcome.State == runCompleted
	default:
		result.State = string(runFailed)
		result.Reason = err.Error()
	}
	if reason := agent.ProviderFailureReason(err); reason != "" {
		result.ProviderFailure = true
		result.ProviderFailureReason = reason
	} else if reason := contract.ProviderFailureReason(result.Reason); reason != "" {
		result.ProviderFailure = true
		result.ProviderFailureReason = reason
	}
	writeDelegatedResultFile(path, result)
}
