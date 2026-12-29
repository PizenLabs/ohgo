package prompt

import (
	"strings"
	"testing"
)

// "used by" in ordinary prose ("the parser used by X") is not a structural
// relationship cue. A false hint beside the no-tools chat prompt produced
// contradictory turn-1 instructions.
func TestInvestigationHintDoesNotMatchOrdinaryUsedByProse(t *testing.T) {
	text := "Which parser is used by the CLI when no path has been specified?"
	if hint := InvestigationHint(text); hint != "" {
		t.Fatalf("ordinary prose received structural hint: %q", hint)
	}
	if hint := InvestigationHint("Who calls ParseOptions and what references it?"); !strings.Contains(hint, "structural relationship question") {
		t.Fatalf("real structural question lost its hint: %q", hint)
	}
}
