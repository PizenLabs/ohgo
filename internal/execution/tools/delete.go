package tools

import (
	"fmt"
	"os"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

// DeleteTool removes a file.
type DeleteTool struct {
	Base
	// Root bounds every delete.
	Root string
	// Transactions, when active, routes deletes into the transaction shadow.
	Transactions *agenttx.Session
}

// NewDeleteTool returns a delete tool rooted at root.
func NewDeleteTool(root string) *DeleteTool {
	tool := &DeleteTool{Root: root}
	tool.Base = NewBase("delete",
		"Delete a file from the filesystem.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file, absolute or relative to the working directory.",
				},
			},
			"required": []string{"path"},
		},
		agent.Approval{Tier: agent.TierWrite, Reason: "deletes a file"},
	)
	tool.SetMutationOperations(contract.ChangeDelete)
	tool.SetActionClasses(agent.ActionMutate, agent.ActionRequiresExisting)
	return tool
}

// Execute implements agent.Tool.
func (t *DeleteTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}
	raw, err := pathArg(args)
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	if err := validateLazyMutationPath(t.Root, raw, t.Transactions); err != nil {
		return agent.ErrorResult("resolve path: %v", err)
	}
	root, active, inTx, refusal := prepareMutationWorkspace(ctx.Ctx, "delete", t.Root, t.Transactions)
	if refusal != nil {
		return *refusal
	}
	path, err := resolveWorkspacePath(t.Root, root, raw)
	if err != nil {
		return agent.ErrorResult("resolve path: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return agent.ErrorResult("read %q: %v", raw, err)
	}
	original := string(data)
	sourceHash, err := atomicRemoveVerified(path, data)
	if err != nil {
		return agent.ErrorResult("delete %q: %v", raw, err)
	}
	relPath := repositoryPath(root, path, raw)
	mutates, staged, txID, txOutcome := stagedMutationResultFields(t.Transactions, active, inTx, t.Root, root, relPath, agent.MutationDelete)
	text := fmt.Sprintf("Deleted %s.", raw)
	if inTx {
		text += fmt.Sprintf(" Staged in transaction %s (not applied to host).", active.TxID)
	}
	binary := !isTextContent(original)
	p := makePreview(raw, agent.MutationDelete, original, "", binary)
	ev := evidenceFromPreview(p, "success")
	details := map[string]any{
		"path":              relPath,
		"operation":         string(agent.MutationDelete),
		"mutation":          string(agent.MutationDelete),
		"mutation_type":     string(agent.MutationDelete),
		"type":              string(agent.MutationDelete),
		"op":                string(agent.MutationDelete),
		"diff":              p.Diff,
		"delta":             p.Delta,
		"content_delta":     p.Delta,
		"binary":            p.Binary,
		"unsupported":       p.Unsupported,
		"result":            "success",
		"status":            "success",
		"source_hash":       sourceHash,
		"mutation_evidence": ev,
	}
	if inTx {
		details["transaction_id"] = active.TxID
		details["staged"] = true
	}
	return agent.Result{
		Text:               text,
		Mutates:            mutates,
		StagedChanges:      staged,
		TransactionID:      txID,
		TransactionOutcome: txOutcome,
		Details:            details,
	}
}
