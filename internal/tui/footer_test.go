package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A progress stall whose evidence list mentions pre-change evidence is not a
// baseline verdict. The footer must follow the terminal conclusion.
func TestReviewHeadlineKeepsProgressAndBaselineDistinct(t *testing.T) {
	progress := "No repository change was observed. Blocked: the run stopped after consecutive turns without a change, a successful check, or a new blocker. Evidence: the required pre-change evidence is known; no meaningful task progress for 6 consecutive turns."
	if got := reviewHeadline(progress); strings.Contains(got, "baseline") {
		t.Fatalf("progress headline = %q, want no baseline claim", got)
	}
	baseline := "No repository change was observed. Blocked: the requested additive behavior was not observed absent on a static target before the change, so the addition cannot be attributed."
	if got := reviewHeadline(baseline); !strings.Contains(got, "baseline") {
		t.Fatalf("baseline headline = %q, want the baseline boundary", got)
	}
}

// The terminal conclusion is the authoritative outcome. The projection's
// generic "no meaningful task progress" review must not override a missing
// verification in the footer.
func TestReviewDetailPrefersTheTerminalConclusion(t *testing.T) {
	conclusion := &agent.RunConclusion{
		Status:  agent.ConclusionUnresolved,
		Reason:  agent.ConclusionVerificationNotEstablished,
		Summary: "the requested verification was not established after 9 turns at the verification boundary; missing: verification.",
	}
	detail := reviewDetail("no meaningful task progress: a change was observed", conclusion)
	if detail != conclusion.Summary {
		t.Fatalf("detail = %q, want the terminal conclusion", detail)
	}
	footer := reviewFooter(detail, nil, "task-1")
	if !strings.Contains(footer.Headline, "verification") {
		t.Fatalf("headline = %q, want the verification boundary", footer.Headline)
	}
	if !strings.Contains(footer.Next, "Run the required check") || !strings.Contains(footer.Next, "/task resume task-1") {
		t.Fatalf("next = %q, want the verification recovery", footer.Next)
	}
}

// A failed read is not completed work. In the live transcript one read of
// index.html succeeded while a read of styles.css failed; the footer must name
// only the file whose content was actually returned.
func TestReviewProgressCountsOnlySuccessfulReads(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{
			ToolName: "read",
			Args:     map[string]any{"path": "index.html"},
			Result:   agent.Result{Text: "1\t<html>"},
		},
		{
			ToolName: "read",
			Args:     map[string]any{"path": "styles.css"},
			Result:   agent.Result{Text: "offset 1361677760000000 is past the end of \"styles.css\"", IsError: true},
		},
	}}}
	progress := reviewProgress(turns)
	if !strings.Contains(progress, "Read: index.html") {
		t.Fatalf("progress = %q, want the successful read", progress)
	}
	if strings.Contains(progress, "styles.css") {
		t.Fatalf("progress = %q, a failed read was reported as completed", progress)
	}
}

// A shell mutation the journal attributed is a changed file even though the
// bash tool itself did not name the path. Counting only native edits made a
// live four-file change look like one file.
func TestFooterCountsJournalAttributedShellChanges(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{
			ToolName: "bash",
			Args:     map[string]any{"command": "python3 rewrite.py"},
			Result: agent.Result{
				Text:          "done",
				Mutates:       true,
				AffectedPaths: []string{"styles.css", "script.js"},
			},
		},
		{
			ToolName: "edit",
			Args:     map[string]any{"path": "index.html"},
			Result:   agent.Result{Text: "edited", Mutates: true},
		},
	}}}
	facts := collectTurnFacts(turns)
	if len(facts.changed) != 3 {
		t.Fatalf("changed = %v, want the shell paths and the edit", facts.changed)
	}
	footer := verifiedFooter(turns, "build")
	if !strings.Contains(footer.Detail, "3 files changed") {
		t.Fatalf("footer = %q, want all attributed files", footer.Detail)
	}
}

// A staged transaction receipt is a real shadow edit even though Mutates is
// false. The handoff and clean footer must count its paths instead of claiming
// Edits: 0 for a six-file release mutation.
func TestFooterCountsStagedTransactionChanges(t *testing.T) {
	changes := make([]agent.StagedChange, 0, 6)
	for _, path := range []string{
		".github/ISSUE_TEMPLATE/bug_report.yml",
		"CHANGELOG.md",
		"VERSION",
		"cmd/ohgo/main.go",
		"internal/tui/infoview.go",
		"internal/update/changelog.json",
	} {
		changes = append(changes, agent.StagedChange{
			Path: path, Op: "modify", TransactionID: "tx-release",
		})
	}
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "bash",
		Args:     map[string]any{"command": "./scripts/update-version.sh 0.1.12 --release"},
		Result: agent.Result{
			Text: "staged", Executes: true, Finished: true,
			StagedChanges: changes, TransactionID: "tx-release",
			TransactionOutcome: agent.TransactionActive,
		},
	}}}}
	footer := reviewFooter("an active agent-tx transaction holds staged changes", turns, "")
	if !strings.Contains(footer.Progress, "Edits: 6 files") {
		t.Fatalf("progress = %q, want six staged files", footer.Progress)
	}
	clean := verifiedFooter(turns, "build")
	if !strings.Contains(clean.Detail, "6 files changed") {
		t.Fatalf("footer = %q, want six staged files changed", clean.Detail)
	}
}

// A refused edit is not a verification gap. The handoff must name the change
// failure and the recovery action, while the counts stay factual.
func TestReviewFooterNamesARefusedEditAndItsRecovery(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{ToolName: "edit", Args: map[string]any{"path": "index.html"}, Result: agent.Result{Mutates: true}},
	}}}
	footer := reviewFooter(
		"the requested change was not applied: 3 consecutive turns of edit or shell attempts were refused or failed; last: approval rejected (approval_rejected): the operation was not approved",
		turns, "task-1")
	if footer.Kind != FooterReview {
		t.Fatalf("kind = %q, want review", footer.Kind)
	}
	if !strings.Contains(footer.Headline, "not applied") {
		t.Fatalf("headline = %q, want the change failure", footer.Headline)
	}
	if !strings.Contains(footer.Next, "Approve the edit") || !strings.Contains(footer.Next, "/task resume task-1") {
		t.Fatalf("next = %q, want the edit recovery and resume path", footer.Next)
	}
	if !strings.Contains(footer.Progress, "Checks: 0") || !strings.Contains(footer.Progress, "Edits: 1 file") {
		t.Fatalf("progress = %q, want factual zero checks and one successful edit", footer.Progress)
	}
}

// A clean turn closes with one deterministic verified line: counts from
// observed outcomes, never the model's closing prose.
func TestCleanTurnFooterIsDeterministicTelemetry(t *testing.T) {
	turns := []agent.Turn{{
		Results: []agent.ToolOutcome{
			{ToolName: "read", Args: map[string]any{"path": "internal/tui/view.go"}},
			{ToolName: "edit", Args: map[string]any{"path": "internal/tui/view.go"}},
			// The same path edited twice is one changed file.
			{ToolName: "edit", Args: map[string]any{"path": "internal/tui/view.go"}},
			{ToolName: "bash", Args: map[string]any{"command": "go test ./..."}},
		},
	}}
	footer := verifiedFooter(turns, "build")
	if footer.Kind != FooterVerified {
		t.Fatalf("kind = %q, want verified", footer.Kind)
	}
	const want = "✓ verified · 4 tool calls · 1 file changed · all checks clean"
	if got := footerText(footer); got != want {
		t.Fatalf("footer = %q, want %q", got, want)
	}
	// The same evidence always yields the same line.
	if again := footerText(verifiedFooter(turns, "build")); again != want {
		t.Fatalf("second derivation = %q, want %q", again, want)
	}
}

// An ASK turn states the grounded static verdict instead of implying a check or
// runtime proof ran.
func TestCleanAskFooterNamesStaticProvenance(t *testing.T) {
	footer := verifiedFooter(nil, "ask")
	const want = "✓ grounded · 0 tool calls · static analysis · provenance clean"
	if got := footerText(footer); got != want {
		t.Fatalf("footer = %q, want %q", got, want)
	}
}

// "Verified" is about the turn's checks, not the repository. A partial
// structural snapshot is named in the same line, so a shallow survey cannot
// read as full coverage; a complete one carries no note.
func TestVerifiedFooterNamesPartialStructuralCoverage(t *testing.T) {
	partial := []agent.Turn{{Results: []agent.ToolOutcome{
		{ToolName: "read", Args: map[string]any{"path": "app/page.tsx"}},
		{ToolName: "structure", Args: map[string]any{"view": "overview"}, Result: agent.Result{
			Text: "structural: UNPARSED",
			Details: map[string]any{
				"view": "overview", "parsed_files": 0, "pending_files": 77,
				"structural_complete": false, "inventory_complete": true, "truncated": true,
			},
		}},
	}}}
	footer := footerText(verifiedFooter(partial, "build"))
	if !strings.Contains(footer, "structural coverage 0/77 parsed") {
		t.Fatalf("footer = %q, want the coverage note", footer)
	}

	complete := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "structure", Args: map[string]any{"view": "overview"},
		Result: agent.Result{Text: "structural: COMPLETE", Details: map[string]any{
			"view": "overview", "parsed_files": 77, "pending_files": 0,
			"structural_complete": true, "inventory_complete": true,
		}},
	}}}}
	if got := footerText(verifiedFooter(complete, "build")); strings.Contains(got, "structural coverage") {
		t.Fatalf("complete snapshot carried a coverage note: %q", got)
	}
}

// The renderer places the clean footer below the answer and directly above
// the composer, separated from the answer by one blank row.
func TestCleanTurnFooterRendersAtTheTurnTail(t *testing.T) {
	state := New()
	state.Apply(TerminalResized{Width: 100, Height: 40})
	state.Apply(UserSubmitted{Text: "ship it", Seq: 1})
	state.Apply(AssistantDelta{Text: "Shipped the parser fix.", Seq: 1})
	state.Apply(AssistantDone{Seq: 1, Footer: verifiedFooter(nil, "ask")})

	last := state.Entries[len(state.Entries)-1]
	if last.Kind != EntryFooter || last.Footer == nil {
		t.Fatalf("last entry = %+v, want the terminal footer", last)
	}
	if got := footerText(last.Footer); got != "✓ grounded · 0 tool calls · static analysis · provenance clean" {
		t.Fatalf("footer = %q", got)
	}

	lines := strings.Split(ansi.Strip(Render(state)), "\n")
	footerRow := -1
	for i, line := range lines {
		if strings.Contains(line, "✓ grounded") {
			footerRow = i
		}
	}
	if footerRow < 1 {
		t.Fatalf("the footer is missing from the frame:\n%s", strings.Join(lines, "\n"))
	}
	if strings.TrimSpace(lines[footerRow-1]) != "" {
		t.Fatalf("the footer is not separated from the answer by a blank row:\n%s", strings.Join(lines, "\n"))
	}
	nearest := ""
	for i := footerRow + 1; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.Trim(line, "─") == "" || isComposerBorderHeader(line) {
			continue
		}
		nearest = line
		break
	}
	if !strings.HasPrefix(nearest, "›") {
		t.Fatalf("nearest row below the footer = %q, want the composer:\n%s", nearest, strings.Join(lines, "\n"))
	}
}

// A review is an amber handoff, not the muted italic notice tier. The glyph
// and the natural headline carry the state without showing the technical
// reason.
func TestReviewFooterCarriesWarningGlyphAndNaturalHeadline(t *testing.T) {
	reason := "answer provenance: the answer presents documentation-only term gocommerce as an observed repository fact"
	footer := &TurnFooter{Kind: FooterReview, Detail: reason}
	if got := footerText(footer); !strings.HasPrefix(got, "▲ Paused — the answer did not meet the evidence bar") {
		t.Fatalf("footer = %q, want the natural paused headline", got)
	}
	if strings.Contains(footerText(footer), "answer provenance") {
		t.Fatalf("footer leaked the technical reason: %q", footerText(footer))
	}
	pal := DarkPalette()
	if got := colorName(footerStyle(footer, pal).GetForeground()); got != DarkTokens().Warning {
		t.Fatalf("review footer foreground = %q, want the warning token %s", got, DarkTokens().Warning)
	}

	state := New()
	state.Apply(TerminalResized{Width: 120, Height: 40})
	state.Apply(UserSubmitted{Text: "check it", Seq: 1})
	state.Apply(AssistantDelta{Text: "It is gocommerce.", Seq: 1})
	state.Apply(AssistantDone{Seq: 1, Footer: footer})
	frame := ansi.Strip(Render(state))
	if !strings.Contains(frame, "▲ Paused —") {
		t.Fatalf("the paused headline is missing from the frame:\n%s", frame)
	}
	if strings.Contains(frame, "answer provenance") {
		t.Fatalf("the technical reason reached the frame:\n%s", frame)
	}
}

// A review is a handoff card: status, progress, and recovery. The rows wrap
// without breaking words or truncating the recovery path.
func TestReviewFooterWrapsWithoutBreakingWords(t *testing.T) {
	footer := &TurnFooter{
		Kind:     FooterReview,
		Headline: "Paused — the agent kept checking but never established the required pre-change baseline.",
		Progress: "Read: index.html, styles.css, script.js · Checks: 6 · Edits: 0",
		Next:     "Refine the request, or /task resume 7fd2b551 · /new starts fresh",
	}
	rows := footerLines(footer, 48)
	if len(rows) < 3 {
		t.Fatalf("rows = %d, want a multi-row handoff", len(rows))
	}
	if !strings.HasPrefix(rows[0], "▲ Paused — ") {
		t.Fatalf("first row = %q, want the paused headline", rows[0])
	}
	joined := strings.Join(rows, " ")
	for _, phrase := range []string{"pre-change baseline", "index.html", "styles.css", "script.js", "/task resume", "/new starts fresh"} {
		if !strings.Contains(joined, phrase) {
			t.Fatalf("card lost %q: %q", phrase, joined)
		}
	}
	for _, marker := range []string{"...", "…"} {
		if strings.Contains(joined, marker) {
			t.Fatalf("handoff was truncated with %q: %q", marker, joined)
		}
	}
	for _, row := range rows[1:] {
		if !strings.HasPrefix(row, "  ") {
			t.Fatalf("continuation row %q lacks the two-space indent", row)
		}
	}
}

// The technical detail stays available to /task and the trace, but it is not
// rendered as the user's handoff.
func TestReviewFooterKeepsTechnicalDetailOutOfTheCard(t *testing.T) {
	reason := `intent grounding: the answer treats "path" as absent without evidence covering the claim; the answer states "mock auth" as implementation state, but no source observation covers admin; the answer presents documentation-only term gocommerce as an observed repository fact`
	footer := &TurnFooter{Kind: FooterReview, Detail: reason}
	for _, width := range []int{120, 60} {
		t.Run(fmt.Sprintf("width-%d", width), func(t *testing.T) {
			rows := footerLines(footer, width)
			joined := strings.Join(rows, " ")
			for _, leak := range []string{"intent grounding", "gocommerce", "mock auth"} {
				if strings.Contains(joined, leak) {
					t.Fatalf("technical detail %q leaked into the card: %q", leak, joined)
				}
			}
			if !strings.HasPrefix(rows[0], "▲ Paused — ") {
				t.Fatalf("first row = %q, want the paused headline", rows[0])
			}
		})
	}
	if footer.Detail != reason {
		t.Fatalf("technical detail was lost: %q", footer.Detail)
	}
}

// The composed frame carries every handoff row; no render stage re-clamps the
// card to the old one-line review footer.
func TestReviewFooterRendersEveryHandoffRowInFrame(t *testing.T) {
	footer := &TurnFooter{
		Kind:     FooterReview,
		Headline: "Paused — the agent kept checking but never established the required pre-change baseline.",
		Progress: "Read: index.html, styles.css, script.js · Checks: 6 · Edits: 0",
		Next:     "Refine the request, or /task resume 7fd2b551 · /new starts fresh",
	}
	for _, width := range []int{120, 60} {
		t.Run(fmt.Sprintf("width-%d", width), func(t *testing.T) {
			state := New()
			state.Apply(TerminalResized{Width: width, Height: 40})
			state.Apply(UserSubmitted{Text: "check it", Seq: 1})
			state.Apply(AssistantDelta{Text: "It is gocommerce.", Seq: 1})
			state.Apply(AssistantDone{Seq: 1, Footer: footer})
			frame := ansi.Strip(Render(state))
			for _, row := range footerLines(footer, textWidth(ComputeLayout(state))) {
				if !strings.Contains(frame, strings.TrimRight(row, " ")) {
					t.Fatalf("frame lost handoff row %q:\n%s", row, frame)
				}
			}
		})
	}
}

// The card's logical form is the natural status, not the technical clauses.
func TestReviewFooterLogicalFormIsTheNaturalHeadline(t *testing.T) {
	footer := &TurnFooter{
		Kind:   FooterReview,
		Detail: "first finding; second finding; First finding; third finding; fourth finding",
	}
	got := footerText(footer)
	if !strings.HasPrefix(got, "▲ Paused — ") || strings.Contains(got, "first finding") {
		t.Fatalf("footer = %q, want the natural headline", got)
	}
}

// A cancelled footer, like a verified one, is a one-row status anchor.
func TestCancelledFooterTruncatesToOneLine(t *testing.T) {
	rows := footerLines(&TurnFooter{Kind: FooterCancelled}, 24)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want exactly one", len(rows))
	}
	if CellWidth(rows[0]) > 24 {
		t.Fatalf("row %q exceeds the 24-cell budget", rows[0])
	}
	if !strings.HasSuffix(rows[0], "…") {
		t.Fatalf("row %q was not truncated with an ellipsis", rows[0])
	}
}

// A cancelled turn owns the same slot and states the interruption explicitly.
func TestCancelledTurnFooterRendersOnce(t *testing.T) {
	state := New()
	state.Apply(UserSubmitted{Text: "work", Seq: 1})
	state.Apply(TurnCancelled{Seq: 1})
	state.Apply(AssistantDone{Seq: 1, Footer: verifiedFooter(nil, "build")})

	footers := 0
	var text string
	for _, entry := range state.Entries {
		if entry.Kind != EntryFooter {
			continue
		}
		footers++
		text = footerText(entry.Footer)
	}
	if footers != 1 {
		t.Fatalf("footers = %d, want exactly one slot", footers)
	}
	if text != "○ cancelled · turn interrupted by user" {
		t.Fatalf("footer = %q, want the canonical cancellation line", text)
	}
}

// A late task projection after cancellation must not push the footer away
// from the turn's tail.
func TestCancelledFooterStaysTerminalAfterLateProjection(t *testing.T) {
	state := New()
	state.Apply(UserSubmitted{Text: "work", Seq: 1})
	state.Apply(TurnCancelled{Seq: 1})
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "PAUSED", Objective: "work",
	}})

	last := state.Entries[len(state.Entries)-1]
	if last.Kind != EntryFooter || last.Footer == nil || last.Footer.Kind != FooterCancelled {
		t.Fatalf("last entry = %+v, want the cancellation footer at the tail", last)
	}
	if got := countFooterEntries(state); got != 1 {
		t.Fatalf("footers = %d, want exactly one", got)
	}
	foundTask := false
	for _, entry := range state.Entries {
		if entry.Kind == EntryTask {
			foundTask = true
		}
	}
	if !foundTask {
		t.Fatal("the late task projection was dropped")
	}
}

// A turn that stopped without completing must never borrow the verified
// verdict: its non-complete action is a review boundary.
func TestPausedTurnDoesNotClaimVerification(t *testing.T) {
	footer := turnFooterForOutcome(taskActionPause, "turn limit reached", "", nil, nil, "build", agent.Proof{})
	if footer == nil || footer.Kind != FooterReview {
		t.Fatalf("footer = %+v, want the review verdict", footer)
	}
	if footer.Detail != "turn limit reached" {
		t.Fatalf("technical detail = %q, want the runtime reason", footer.Detail)
	}
	if got := footerText(footer); !strings.HasPrefix(got, "▲ Paused — the turn limit was reached") {
		t.Fatalf("footer = %q, want the natural pause boundary", got)
	}
}

// A completed turn selects the deterministic verified summary.
func TestCompletedTurnSelectsVerifiedFooter(t *testing.T) {
	footer := turnFooterForOutcome(taskActionComplete, "", "", nil, nil, "ask", agent.Proof{})
	if footer == nil || footer.Kind != FooterVerified {
		t.Fatalf("footer = %+v, want the verified verdict", footer)
	}
}

// A hard failure already published its error line; it owns no second footer.
func TestFailedTurnLeavesTheSlotToItsErrorLine(t *testing.T) {
	if footer := turnFooterForOutcome(taskActionFail, "boom", "", errors.New("boom"), nil, "build", agent.Proof{}); footer != nil {
		t.Fatalf("footer = %+v, want no second terminal line", footer)
	}
}

// A clean footer never grows the turn: it is truncated with an ellipsis at the
// terminal width instead of wrapping.
func TestCleanFooterTruncatesToOneLine(t *testing.T) {
	footer := &TurnFooter{
		Kind:   FooterVerified,
		Detail: "4 tool calls · 2 files changed · all checks clean",
	}
	rows := footerLines(footer, 24)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want exactly one", len(rows))
	}
	if CellWidth(rows[0]) > 24 {
		t.Fatalf("row %q exceeds the 24-cell budget", rows[0])
	}
	if !strings.HasSuffix(rows[0], "…") {
		t.Fatalf("row %q was not truncated with an ellipsis", rows[0])
	}
}

// The footer is display metadata: it never enters a clipboard payload.
func TestFooterIsNotPartOfBlockCopy(t *testing.T) {
	entry := Entry{Kind: EntryFooter, Footer: &TurnFooter{Kind: FooterVerified, Detail: "4 tool calls · all checks clean"}}
	if got := BlockCopyText(entry); got != "" {
		t.Fatalf("footer copy = %q, want empty metadata", got)
	}
}

// A verified pending transaction names the exact manual resolution commands,
// with a safe fallback when the host could only report the count badge.
func TestVerifiedFooterRendersPendingTxCommitAbortHint(t *testing.T) {
	const txID = "tx-20261228-10"
	const badge = "tx pending (3 files, 0 typechanges)"
	footer := &TurnFooter{
		Kind:        FooterVerified,
		Detail:      "3 files changed · all checks clean",
		PendingTx:   badge,
		PendingTxID: txID,
	}
	got := footerText(footer)
	wantHint := "tx commit " + txID + " (apply) / tx abort " + txID + " (discard)"
	for _, want := range []string{badge, wantHint} {
		if !strings.Contains(got, want) {
			t.Fatalf("footer text = %q, want %q", got, want)
		}
	}
	rows := footerLines(footer, 160)
	if len(rows) != 2 {
		t.Fatalf("footer rows = %q, want verified line plus hint line", rows)
	}
	if !strings.Contains(rows[0], badge) || !strings.Contains(rows[1], wantHint) {
		t.Fatalf("footer rows = %q, want badge then hint", rows)
	}

	fallback := &TurnFooter{Kind: FooterVerified, Detail: "3 files changed", PendingTx: badge}
	fallbackText := footerText(fallback)
	for _, want := range []string{
		"tx commit <id> (apply) / tx abort <id> (discard)",
		"pending tx id unavailable",
	} {
		if !strings.Contains(fallbackText, want) {
			t.Fatalf("fallback footer = %q, want %q", fallbackText, want)
		}
	}
}

// A verified turn with no pending transaction keeps its single-line footer
// and never advertises transaction commands.
func TestVerifiedFooterWithoutPendingTxHasNoTxHint(t *testing.T) {
	footer := &TurnFooter{Kind: FooterVerified, Detail: "3 files changed · all checks clean"}
	rows := footerLines(footer, 160)
	if len(rows) != 1 {
		t.Fatalf("footer rows = %q, want one unchanged verified line", rows)
	}
	if text := footerText(footer); strings.Contains(text, "tx commit") || strings.Contains(text, "tx abort") ||
		strings.Contains(text, "tx pending") {
		t.Fatalf("non-tx verified footer invented transaction guidance: %q", text)
	}
}

// The structured check and verify tools are checks. The footer previously
// counted only shell commands whose text looked like a check, so a passing
// `check` run still printed "no checks run" beside it.
func TestVerifiedFooterCountsStructuredChecks(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{
			ToolName: "check",
			Args:     map[string]any{"mode": "run"},
			Result:   agent.Result{Details: map[string]any{"mode": "run", "status": "PASS"}},
		},
		{
			ToolName: "check",
			Args:     map[string]any{"mode": "discover"},
			Result:   agent.Result{Details: map[string]any{"mode": "discover", "status": "DISCOVERED"}},
		},
		{
			ToolName: "verify",
			Result:   agent.Result{Text: "ready, checks passed", Verifies: true},
		},
	}}}
	footer := footerText(verifiedFooter(turns, "build"))
	if !strings.Contains(footer, "all checks clean") || strings.Contains(footer, "no checks run") {
		t.Fatalf("footer = %q, want structured checks counted", footer)
	}
}

// An INCOMPLETE check run is a check attempt, not a clean suite: the verified
// footer must not print "all checks clean" beside it.
func TestVerifiedFooterNamesIncompleteChecks(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{
			ToolName: "check",
			Args:     map[string]any{"mode": "run"},
			Result:   agent.Result{Details: map[string]any{"mode": "run", "status": "INCOMPLETE"}},
		},
	}}}
	footer := footerText(verifiedFooter(turns, "build"))
	if !strings.Contains(footer, "checks incomplete") || strings.Contains(footer, "all checks clean") {
		t.Fatalf("footer = %q, want checks incomplete", footer)
	}
}

// The handoff snapshot names observed reads and counts check attempts, so a
// failed baseline still reads as activity rather than an empty turn.
func TestReviewHandoffSnapshotsObservedActivity(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{ToolName: "read", Args: map[string]any{"path": "index.html"}},
		{ToolName: "read", Args: map[string]any{"path": "styles.css"}},
		{ToolName: "verify", Args: map[string]any{"url": "http://127.0.0.1:8080/"}, Result: agent.Result{IsError: true}},
		{ToolName: "verify", Args: map[string]any{"url": "http://127.0.0.1:8080/"}, Result: agent.Result{Verifies: true}},
	}}}
	footer := reviewFooter("baseline:motion", turns, "7fd2b551")
	if got, want := footer.Progress, "Read: index.html, styles.css · Checks: 2 · Edits: 0"; got != want {
		t.Fatalf("progress = %q, want %q", got, want)
	}
	if !strings.Contains(footer.Next, "/task resume 7fd2b551") {
		t.Fatalf("next = %q, want the task id", footer.Next)
	}
	if strings.Contains(footerText(footer), "baseline:") {
		t.Fatalf("technical key leaked into the headline: %q", footerText(footer))
	}
}

// A read-only investigation that listed, searched, and ran a check has
// observed activity even when it read no named file path. A refused check
// never ran and must not be counted as a check attempt.
func TestReviewProgressCountsObservationsAndSkipsRefusedChecks(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{ToolName: "ls", Result: agent.Result{Text: "src\nREADME.md"}},
		{ToolName: "glob", Result: agent.Result{Text: "src/core.go"}},
		{ToolName: "bash", Args: map[string]any{"command": "go test ./..."},
			Result: agent.Result{Text: "withheld", IsError: true, CandidateRejected: true}},
		{ToolName: "bash", Args: map[string]any{"command": "go test ./..."},
			Result: agent.Result{Text: "ok", Executes: true, Finished: true, Verifies: true}},
	}}}
	progress := reviewProgress(turns)
	for _, want := range []string{"0 files (2 observation(s))", "Checks: 1", "Edits: 0"} {
		if !strings.Contains(progress, want) {
			t.Fatalf("progress = %q, want %q", progress, want)
		}
	}
}

// Pending transaction guidance is not limited to verified turns: review and
// cancelled footers carry the same canonical badge and exact manual commands.
func TestReviewAndCancelledFootersCarryPendingTxHint(t *testing.T) {
	const txID = "tx-20261228-12"
	const badge = "tx pending (2 files, 1 typechanges)"
	for _, footer := range []*TurnFooter{
		{
			Kind: FooterReview, Headline: "Blocked — environment defect", Detail: "BLOCKED_ENV",
			PendingTx: badge, PendingTxID: txID,
		},
		{
			Kind: FooterCancelled, PendingTx: badge, PendingTxID: txID,
		},
	} {
		if footer.Kind == FooterReview {
			footer.Progress = "Edits: 2 files · staged in tx"
			footer.Next = "Fix the environment blocker and rerun the check."
		}
		hint := "tx commit " + txID + " (apply) / tx abort " + txID + " (discard)"
		text := footerText(footer)
		if !strings.Contains(text, hint) {
			t.Fatalf("kind %s footer text = %q, want %q", footer.Kind, text, hint)
		}
		rows := strings.Join(footerLines(footer, 160), "\n")
		if !strings.Contains(rows, badge) || !strings.Contains(rows, hint) {
			t.Fatalf("kind %s rows = %q, want badge and hint", footer.Kind, rows)
		}
	}
}

// An incomplete tool call must not fall through to the generic evidence-boundary
// footer. Both the conclusion summary and the raw TOOL_CALL_INCOMPLETE reason
// name the cause and the split-then-resume recovery step.
func TestReviewFooterNamesIncompleteToolCallWithSplitRecovery(t *testing.T) {
	raw := `TOOL_CALL_INCOMPLETE: ai: tool call "edit": its argument JSON exceeded the 8192-byte recovery limit at 8197 bytes [8197 argument bytes, finish_reason=unset]`
	conclusion := runtimeFinalizationConclusion(raw, nil, agent.Proof{}, "task-2dbde9be", "BUILD")
	footer := reviewFooter(reviewDetail(raw, &conclusion), nil, "task-2dbde9be")
	if footer.Kind != FooterReview {
		t.Fatalf("footer kind = %s, want review", footer.Kind)
	}
	if !strings.Contains(footer.Headline, "incomplete") || !strings.Contains(footer.Headline, "tool call") {
		t.Fatalf("headline = %q, want the incomplete tool-call cause", footer.Headline)
	}
	if strings.Contains(footer.Headline, "evidence boundary") {
		t.Fatalf("headline = %q, fell back to the generic boundary", footer.Headline)
	}
	for _, want := range []string{"complete arguments", "smaller edits", "/task resume task-2dbde9be"} {
		if !strings.Contains(footer.Next, want) {
			t.Fatalf("next = %q, missing %q", footer.Next, want)
		}
	}

	rawFooter := reviewFooter(raw, nil, "")
	if !strings.Contains(rawFooter.Headline, "incomplete") {
		t.Fatalf("raw reason headline = %q, want the incomplete tool-call cause", rawFooter.Headline)
	}
	if !strings.Contains(rawFooter.Next, "smaller edits") || !strings.Contains(rawFooter.Next, "/retry") {
		t.Fatalf("raw reason next = %q, want split recovery and /retry", rawFooter.Next)
	}
}

// Multiple and foreign pending transactions are all named with exact manual
// commands; none are hidden behind one badge or single id.
func TestFooterNamesAllPendingTransactionsAndForeignState(t *testing.T) {
	footer := &TurnFooter{
		Kind:             FooterCancelled,
		PendingTx:        "tx pending (2 files, 0 typechanges) · foreign · +1 more",
		PendingTxID:      "tx-20261228-14",
		PendingTxIDs:     []string{"tx-20261228-14", "tx-20261228-13"},
		PendingTxForeign: true,
	}
	rows := strings.Join(footerLines(footer, 200), "\n")
	for _, want := range []string{
		"foreign pending transaction",
		"tx commit tx-20261228-14 (apply) / tx abort tx-20261228-14 (discard)",
		"tx commit tx-20261228-13 (apply) / tx abort tx-20261228-13 (discard)",
	} {
		if !strings.Contains(rows, want) {
			t.Fatalf("footer rows missing %q:\n%s", want, rows)
		}
	}
}

// A review boundary renders its 3-tuple handoff: the classified proof gap,
// the verified artifacts, and the minimal resume selector.
func TestReviewFooterRendersPauseHandoff(t *testing.T) {
	footer := &TurnFooter{
		Kind:     FooterReview,
		Headline: "Paused — verification did not establish the requested behavior.",
		Progress: "Read: game.js · Checks: 4 · Edits: 3 files",
		PauseHandoff: agent.PauseHandoff{
			VerifiedArtifacts:     []string{"game.js", "4 checks passed"},
			MissingProofReason:    agent.PauseCauseFlake,
			MinimalResumeSelector: "/task resume 47dffc8c",
		},
		Next: "Run the required check on the changed target, then /task resume task-1 · /new starts fresh",
	}
	rows := strings.Join(footerLines(footer, 120), "\n")
	for _, want := range []string{
		"Proof gap: flake",
		"Verified: game.js, 4 checks passed",
		"Resume: /task resume 47dffc8c",
	} {
		if !strings.Contains(rows, want) {
			t.Fatalf("handoff row lost %q:\n%s", want, rows)
		}
	}
}

// A verification pause whose failed browser assertions observed the same
// element in two different states is a timing flake, and the handoff carries
// the observed artifacts and the minimal task resume selector.
func TestPauseHandoffClassifiesMovingBrowserAssertionsAsFlake(t *testing.T) {
	assertion := func(observed string) agent.ToolOutcome {
		return agent.ToolOutcome{
			ToolName: "browser_live",
			Result: agent.Result{
				Text:    "ASSERT FAIL",
				IsError: true,
				Details: map[string]any{
					"operation": "assert", "verdict": "FAIL", "found": true,
					"url": "http://127.0.0.1:8765/index.html", "selector": "#actionText",
					"kind": "text_contains", "observed": observed,
				},
			},
		}
	}
	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{
			ToolName: "edit",
			Args:     map[string]any{"path": "game.js"},
			Result:   agent.Result{Text: "edited", Mutates: true},
		},
		{
			ToolName: "bash",
			Args:     map[string]any{"command": "node --check game.js"},
			Result:   agent.Result{Text: "OK"},
		},
		assertion("HOOK IT!"),
		assertion("Cast Line"),
	}}}
	conclusion := &agent.RunConclusion{
		Status: agent.ConclusionUnresolved,
		Reason: agent.ConclusionVerificationNotEstablished,
	}
	handoff := pauseHandoffFor(conclusion, "verification window closed", turns, "47dffc8c72a99172097bd9e", "")
	if handoff.MissingProofReason != agent.PauseCauseFlake {
		t.Fatalf("missing proof cause = %q, want flake", handoff.MissingProofReason)
	}
	if handoff.MinimalResumeSelector != "/task resume 47dffc8c" {
		t.Fatalf("resume selector = %q, want the minimal task resume", handoff.MinimalResumeSelector)
	}
	for _, want := range []string{"game.js", "1 check passed"} {
		found := false
		for _, artifact := range handoff.VerifiedArtifacts {
			if artifact == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("verified artifacts = %v, want %q", handoff.VerifiedArtifacts, want)
		}
	}
}

// A pause while a fragmented transaction is mid-flight hands off the staged
// fragment as transaction progress, not as a changed file, and a completed
// assembled call clears the pending entry in the same handoff.
func TestPauseHandoffCarriesPendingFragmentAndClearsOnAssembly(t *testing.T) {
	fragKey := "frag-0123456789abcdef01234567"
	ack := agent.ToolOutcome{
		CallID:   "frag-1",
		ToolName: "write",
		Args:     map[string]any{"path": "game.js", "content": "part one"},
		Result: agent.Result{
			Text: "fragment staged",
			EnvelopeFragment: &agent.EnvelopeFragment{
				Key: fragKey, Tool: "write", Field: "content",
				Index: 1, Next: 2, Total: 3, StagedBytes: 12000,
			},
		},
	}
	turns := []agent.Turn{{Results: []agent.ToolOutcome{ack}}}
	handoff := pauseHandoffFor(nil, "verification window closed", turns, "47dffc8c72a99172097bd9e", "")
	foundStaged := false
	for _, artifact := range handoff.VerifiedArtifacts {
		if artifact == "game.js" {
			t.Fatalf("an unapplied fragment was reported as changed file: %v", handoff.VerifiedArtifacts)
		}
		if artifact == "write fragment 1/3 staged (12000 bytes)" {
			foundStaged = true
		}
	}
	if !foundStaged {
		t.Fatalf("verified artifacts = %v, want the staged fragment handoff", handoff.VerifiedArtifacts)
	}

	// The assembled call records the transaction key and applies the file; the
	// handoff must now report the changed file, not the stale fragment.
	completed := agent.ToolOutcome{
		CallID:   "frag-2",
		ToolName: "write",
		Args:     map[string]any{"path": "game.js"},
		Result: agent.Result{
			Text:    "wrote the file",
			Mutates: true,
			Details: map[string]any{"envelope_fragment_key": fragKey},
		},
	}
	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{completed}})
	handoff = pauseHandoffFor(nil, "verification window closed", turns, "47dffc8c72a99172097bd9e", "")
	foundFile, foundStale := false, false
	for _, artifact := range handoff.VerifiedArtifacts {
		if artifact == "game.js" {
			foundFile = true
		}
		if artifact == "write fragment 1/3 staged (12000 bytes)" {
			foundStale = true
		}
	}
	if !foundFile || foundStale {
		t.Fatalf("completed handoff artifacts = %v, want the applied file and no stale fragment", handoff.VerifiedArtifacts)
	}
}
