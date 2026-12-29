package agent

import (
	"strings"
	"testing"
)

// The observed small-model plan wrote "html is 368 lines long and script.js is
// 493 lines long". The only path token in the sentence was script.js, so the
// audit bound 368 to script.js and told the model to correct script.js to 493 —
// a correction that was already true and left the real defect (the unscoped
// "368") in place. A count must not borrow a path that introduces a different
// count in the same sentence.
func TestUnnamedLineCountDoesNotBorrowTheNextClausePath(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("index.html", "1\t<html>\n", 368),
		claimRead("script.js", "1\tconst x = 1;\n", 493),
	}}}
	// The three shapes the observed plans used for the same two files.
	for _, sentence := range []string{
		"html is 368 lines long and script.js is 493 lines long",
		"html (368 lines), script.js (493 lines), styles.css",
		"html at 368 lines, script.js at 493 lines, and styles.css",
	} {
		issue := lineCountClaimIssue(sentence, turns)
		if issue == nil {
			t.Fatalf("an unscoped line count was accepted: %q", sentence)
		}
		if strings.Contains(issue.Detail, "script.js has about 368") ||
			strings.Contains(issue.Claim, "script.js: 368") {
			t.Fatalf("368 was attributed to script.js for %q: %+v", sentence, issue)
		}
		if !strings.Contains(issue.Detail, "index.html") {
			t.Fatalf("the repair did not name the observed file for 368 in %q: %+v", sentence, issue)
		}
	}
}

// Naming the file on the count keeps the normal parenthetical binding.
func TestNamedLineCountsInOneSentenceStayBound(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("index.html", "1\t<html>\n", 368),
		claimRead("script.js", "1\tconst x = 1;\n", 493),
	}}}
	sentence := "index.html (368 lines), script.js (493 lines)"
	if issue := lineCountClaimIssue(sentence, turns); issue != nil {
		t.Fatalf("explicitly named counts were rejected: %+v", issue)
	}
}

// The named form the model should reach after one correction is accepted: the
// web asset is a real coordinate and each count stays with its own file.
func TestNamedWebLineCountsAreAccepted(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("index.html", "1\t<html>\n", 368),
		claimRead("script.js", "1\tconst x = 1;\n", 493),
	}}}
	plan := AnswerPlan{Claims: []string{
		"index.html is 368 lines and script.js is 493 lines",
	}}
	if issues := ReviewAnswerPlan(claimContract(), turns, plan, EvidenceProvenance{}); len(issues) != 0 {
		t.Fatalf("named web line counts were reviewed: %+v", issues)
	}
}

// A comma or conjunction introduces another subject. A parenthetical
// annotation after a path is part of that path's own claim, so its comma must
// not sever the binding.
func TestParentheticalLineCountKeepsItsPath(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("order_factory.go", "1\tx\n", 97),
		claimRead("order.go", "1\tx\n", 413),
	}}}
	sentence := "**`order_factory.go`** (read in full, 97 lines) and " +
		"**`order.go`** (read, 413 lines)"
	if issue := lineCountClaimIssue(sentence, turns); issue != nil {
		t.Fatalf("a parenthetical count was bound across the conjunction: %+v", issue)
	}
}

// A count may precede its path ("1200 lines in src/App.tsx"). A read-window
// count in a trailing parenthetical describes the excerpt, not a second file
// claim, so it must not steal the path.
func TestLineCountBeforePathWithReadWindowStaysBound(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("src/App.tsx", "1\tx\n", 1200),
	}}}
	sentence := "about 1200 lines in src/App.tsx (first 90 lines read)"
	if issue := lineCountClaimIssue(sentence, turns); issue != nil {
		t.Fatalf("a count before its path was unbound by its own read window: %+v", issue)
	}
}

// The refusal the model actually reads must name the file that can repair the
// bare count. The observed small-model trace was told to correct script.js to
// 493 even though script.js already reported 493; the unscoped 368 belonged to
// index.html.
func TestPlanRefusalNamesTheObservedFileForAnUnscopedCount(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("index.html", "1\t<html>\n", 368),
		claimRead("script.js", "1\tconst x = 1;\n", 493),
	}}}
	plan := AnswerPlan{Claims: []string{
		"html is 368 lines long and script.js is 493 lines long",
	}}
	issues := ReviewAnswerPlan(claimContract(), turns, plan, EvidenceProvenance{})
	if len(issues) == 0 {
		t.Fatal("the unscoped count was accepted")
	}
	refusal := AnswerPlanRefusal(issues)
	if strings.Contains(refusal, "script.js has about 368") {
		t.Fatalf("the refusal charged 368 to script.js: %s", refusal)
	}
	if !strings.Contains(refusal, "index.html") {
		t.Fatalf("the refusal did not name the observed file: %s", refusal)
	}
}

// Two explicit count claims in one sentence keep their own paths.
func TestTwoLineCountClaimsKeepTheirOwnPaths(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("src/App.tsx", "1\tx\n", 1200),
		claimRead("src/util.ts", "1\tx\n", 90),
	}}}
	sentence := "src/App.tsx is 1200 lines and src/util.ts is 90 lines"
	if issue := lineCountClaimIssue(sentence, turns); issue != nil {
		t.Fatalf("explicit per-file counts were misattributed: %+v", issue)
	}
}

// The stale-index answer said the indexed line was "off by 27 lines" from the
// live line. That is a delta between two observed coordinates, not a file
// total; the line-count audit must not demand a whole-file measurement.
func TestLineOffsetDeltaIsNotAFileLineCount(t *testing.T) {
	sentence := "The indexed line 473 is off by 27 lines from the current line 500."
	if issue := lineCountClaimIssue(sentence, nil); issue != nil {
		t.Fatalf("line offset delta was audited as a file total: %+v", issue)
	}
	if issue := lineCountClaimIssue("README.md is about 27 lines.", nil); issue == nil {
		t.Fatal("a genuine unmeasured file line count was accepted")
	}
}
