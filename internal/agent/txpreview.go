package agent

// TxPreview is the bounded, structured preview of files staged in an
// unapplied agent-tx transaction shadow.
//
// It is tool-owned outcome metadata, never authority: every file here lives
// in the shadow workspace and has not been written to the host. The TUI
// projects it as a child block under the command that produced it; the model
// continues to receive the tool's ordinary Text.
type TxPreview struct {
	// TxID names the transaction holding the staged changes.
	TxID string `json:"tx_id"`
	// Files are the staged files in deterministic path order.
	Files []TxPreviewFile `json:"files"`
}

// TxPreviewFile is one staged file inside a TxPreview.
type TxPreviewFile struct {
	// Path is repository-relative and slash-separated.
	Path string `json:"path"`
	// Op is the receipt operation: add, modify, or delete.
	Op string `json:"op,omitempty"`
	// Added and Removed count the changed lines on each side.
	Added   int `json:"added,omitempty"`
	Removed int `json:"removed,omitempty"`
	// Note explains why a textual diff is unavailable, for example binary or
	// unreadable. Empty for a computed text diff.
	Note string `json:"note,omitempty"`
	// Diff is a bounded unified diff body. It may be empty for large bulk or
	// generated files.
	Diff string `json:"diff,omitempty"`
	// Bulk marks a lockfile or large generated file whose diff stays compact
	// by default so it cannot crowd out ordinary source changes.
	Bulk bool `json:"bulk,omitempty"`
	// TypeChange marks a staged path whose filesystem kind differs from the
	// host (for example a symlink materialized as a regular file).
	TypeChange bool `json:"type_change,omitempty"`
}
