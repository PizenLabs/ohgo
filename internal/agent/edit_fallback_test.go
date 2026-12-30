package agent

import (
	"strings"
	"testing"
)

func TestEditFallbackLocksAfterTwoFailuresUntilReadAndNarrowing(t *testing.T) {
	edit := &runEdit{
		editFailures:  map[string]int{"a.go": 2},
		editReadSince: map[string]bool{"a.go": false},
		editOldLen:    map[string]int{"a.go": 20},
	}
	args := map[string]any{"path": "a.go", "old_string": "01234567890123456789"}
	if reason := edit.editRetryRefusal(args); !strings.Contains(reason, "re-read") {
		t.Fatalf("unread retry reason = %q, want re-read requirement", reason)
	}
	edit.editReadSince["a.go"] = true
	if reason := edit.editRetryRefusal(args); !strings.Contains(reason, "narrow") && !strings.Contains(reason, "write") {
		t.Fatalf("same-width retry reason = %q, want narrowing or write requirement", reason)
	}
	narrow := map[string]any{"path": "a.go", "old_string": "0123456789"}
	if reason := edit.editRetryRefusal(narrow); reason != "" {
		t.Fatalf("narrower retry refused: %s", reason)
	}
	// A successful edit resets the streak so a later unrelated failure is not locked.
	(&Loop{}).recordEditFailureState(edit, []ToolOutcome{{
		ToolName: "edit",
		Args:     narrow,
		Result:   Result{Text: "Replaced", Mutates: true},
	}})
	if len(edit.editFailures) != 0 || edit.editReadSince["a.go"] || edit.editOldLen["a.go"] != 0 {
		t.Fatalf("success did not reset fallback state: %+v", edit)
	}
}
