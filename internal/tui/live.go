package tui

// Output-first interaction mode (the prototype).
//
// The full-screen UI in view.go owns a virtual transcript viewport: it keeps
// every rendered line in memory, slices it to the conversation height, and
// repaints the whole frame on every state change. That ownership is what makes
// the interaction boundary unstable — the wheel, drag selection and copy all
// belong to the terminal, and an application-owned scrollback wants the bytes.
//
// This mode inverts the boundary. Transcript blocks are handed to Bubble Tea
// as print lines, which the standard renderer writes above its own frame and
// the terminal scrolls into its scrollback: from then on the terminal owns
// them, so wheel scrolling, drag selection and copy stay its job. ohgo keeps a
// small live region at the bottom — the in-flight answer, the status line and
// the composer — and rewrites only that.
//
//	state → transcript blocks → terminal output   (history, append-only)
//	state → live block + status + composer        (rewritten in place)
//
// Everything that can be sealed is written exactly once. Everything still
// moving is bounded to one region the renderer owns, so no scrollback line is
// ever painted twice.
//
// The terminal lifecycle stays exactly where it was. Raw mode, hidden cursor,
// bracketed paste and their restoration on every exit path are Bubble Tea's,
// as in the alt-screen path: this mode only declines the alternate screen and
// never asks for a mouse mode, and that is the whole mechanism. Notably, it
// does not use tea.WithoutRenderer, which makes Bubble Tea skip terminal
// initialisation altogether — including raw mode, which would leave the
// composer unable to read a single keypress.

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Row budgets for the live region.
const (
	// liveSpareRows keeps the painted region off the terminal's last row: a
	// write on the last row scrolls, which would move the rows the renderer
	// is still counting on.
	liveSpareRows = 2
	// liveDefaultRows is the row budget when the terminal has not reported a
	// size — a headless run, or a test that never sent WindowSizeMsg.
	liveDefaultRows = 24
	// liveBlockCap bounds the in-flight answer so one long turn cannot grow
	// the live region past what a single repaint can reach.
	liveBlockCap = 20
	// liveCommitWalk bounds how many paragraph boundaries a cut considers.
	// A block with more of them than this is far past the point where
	// committing matters.
	liveCommitWalk = 200
)

// livePainter resolves state into history and live rows, tracking its own
// progress so each scrollback line is produced exactly once.
//
// It writes nothing. History leaves through tea.Println, which Bubble Tea's
// renderer handles; the live region is returned to the same renderer by View.
// Keeping one writer is what makes the renderer's own row accounting sound.
type livePainter struct {
	// painted is how many entries have already left for the scrollback. It
	// only moves forward.
	painted int

	// streamIndex is the entry index of the in-flight assistant answer, and
	// streamRunes is how many of its runes have already left for the
	// scrollback. Rune offsets keep every seal on a character boundary, so a
	// CJK or emoji turn can never be cut mid-rune. streamLabeled records that
	// a draft's warning label left ahead of its body and must not repeat.
	streamIndex   int
	streamRunes   int
	streamLabeled bool

	// rows is the height of the live region the renderer last painted, live
	// is the region itself, and block is the live region's non-chrome part —
	// the in-flight answer. block is what a reader of the scrollback would
	// see once the turn ends, so tests use it to reconstruct the transcript.
	rows  int
	live  []string
	block []string
}

// newLivePainter returns a painter with no progress.
func newLivePainter() *livePainter {
	return &livePainter{streamIndex: -1}
}

// render folds one state change into output.
//
// It returns the rows that have just become permanent history, and caches the
// new live region for View. The order is fixed: the caller emits the history
// before the renderer paints the next frame, which is what puts the new
// content above the live region instead of under the composer.
func (v *livePainter) render(s State) []string {
	f := v.frame(s)
	v.live = f.live()
	v.block = f.block
	v.rows = len(v.live)
	return f.history
}

// view is the live region as the renderer expects it: rows joined by newlines.
func (v *livePainter) view() string {
	return strings.Join(v.live, "\n")
}

// forget drops painting progress after the transcript is replaced (resume) or
// wiped (/clear): the scrollback already holds real lines and the painter must
// not try to reconcile against them.
func (v *livePainter) forget() {
	v.painted = 0
	v.streamIndex = -1
	v.streamRunes = 0
	v.streamLabeled = false
	v.rows = 0
	v.live = nil
	v.block = nil
}

// sealToTerminal writes whatever never became history while the session was
// alive, then retires the live region.
//
// It runs after Bubble Tea has stopped and restored the terminal, so the
// remaining rows are plain output scrolling into the terminal's scrollback.
// Without it, an answer whose turn was interrupted — or one still hidden
// behind a closing overlay — would leave the terminal with the session.
func (v *livePainter) sealToTerminal(w io.Writer, s State) {
	if w == nil {
		return
	}
	f := v.frameSealed(s)
	var b strings.Builder
	if v.rows > 0 {
		b.WriteString("\r")
		b.WriteString("\x1b[" + strconv.Itoa(v.rows) + "A")
		b.WriteString("\x1b[J")
	}
	for _, line := range f.history {
		b.WriteString(line)
		b.WriteString("\r\n")
	}
	_, _ = fmt.Fprint(w, b.String())
	v.rows = 0
	v.live = nil
	v.block = nil
}

// liveFrame is one painted frame.
//
// history becomes permanent scrollback — written once, never touched again.
// block is the in-flight answer: the rows the renderer repaints. chrome is
// the status line and the composer (or a modal overlay in their place). Only
// block and chrome are ever repainted, and block is capped by the row budget
// so the two together always fit.
type liveFrame struct {
	history []string
	block   []string
	chrome  []string
}

// live is the bottom region: what the terminal shows below the scrollback cut.
func (f liveFrame) live() []string {
	out := make([]string, 0, len(f.block)+len(f.chrome))
	out = append(out, f.block...)
	return append(out, f.chrome...)
}

// frame resolves a state into history and live rows, advancing the painter's
// own progress as it goes.
func (v *livePainter) frame(s State) liveFrame {
	pal := PaletteFor(s.Theme)
	layout := ComputeLayout(s)

	overlay := liveOverlay(s, pal, layout)
	if overlay != nil {
		// A modal owns the keyboard, so the in-flight answer is not shown.
		// It is sealed only when the overlay closes or the session ends,
		// which is why nothing is committed here.
		first := firstUnstable(s)
		f := v.sealUpTo(s, first, pal, layout)
		f.chrome = overlay
		return f
	}

	budget := liveBudget(s, layout)
	first := firstUnstable(s)
	f := v.sealUpTo(s, first, pal, layout)

	if first < len(s.Entries) {
		committed, live := v.streamLines(s, first, pal, layout, budget)
		f.history = append(f.history, committed...)
		f.block = live
	}
	if status := liveStatusLine(s, pal, layout); status != "" {
		f.chrome = append(f.chrome, status)
	}
	f.chrome = append(f.chrome, liveComposerLines(s, pal, layout)...)
	return f
}

// sealUpTo writes the entries below first that have not left yet.
//
// An assistant entry that has been streaming is finished from where the
// stream stopped, not from its beginning: the prefix is already in the
// scrollback, and re-rendering it would put the answer on screen twice.
func (v *livePainter) sealUpTo(s State, first int, pal *Palette, layout Layout) liveFrame {
	var f liveFrame
	for i := v.painted; i < first && i < len(s.Entries); i++ {
		e := s.Entries[i]
		if e.Kind == EntryAssistant && v.streamIndex == i {
			f.history = append(f.history, v.streamTail(s, i, e, pal, layout)...)
			continue
		}
		f.history = append(f.history, liveEntryLines(s, i, e, pal, layout)...)
	}
	v.painted = first
	return f
}

// streamTail renders the part of a streaming assistant entry that has not
// been sealed yet, and closes the stream.
func (v *livePainter) streamTail(s State, index int, e Entry, pal *Palette, layout Layout) []string {
	full := e.AssistantText
	if e.Discarded {
		full = e.WithdrawnText
	}
	rest := []rune(full)
	gap := v.streamRunes == 0 && index > 0 && s.Entries[index-1].Kind == EntryTool
	if v.streamRunes > 0 && v.streamRunes <= len(rest) {
		rest = rest[v.streamRunes:]
	}
	v.streamIndex, v.streamRunes, v.streamLabeled = -1, 0, false
	lines := liveMarkdownLines(string(rest), pal, layout)
	now := s.presentationAt()
	if !entryFading(e, now) {
		if age, ok := assistantFinalLineAge(e, now); ok && age < fadeDuration && len(lines) > 0 {
			lines = splitLines(fadeRenderedTail(strings.Join(lines, "\n"), age, s.Theme))
		}
	}
	if gap && len(lines) > 0 {
		lines = append([]string{""}, lines...)
	}
	return lines
}

// frameSealed resolves a state with no live region at all: everything is
// history. It is what shutdown paints.
func (v *livePainter) frameSealed(s State) liveFrame {
	pal := PaletteFor(s.Theme)
	layout := ComputeLayout(s)
	var f liveFrame
	for i := v.painted; i < len(s.Entries); i++ {
		e := s.Entries[i]
		if e.Kind == EntryAssistant && v.streamIndex == i {
			// The label and any committed prefix are already in scrollback;
			// emit only the remainder, exactly as the ordinary seal does.
			f.history = append(f.history, v.streamTail(s, i, e, pal, layout)...)
			continue
		}
		f.history = append(f.history, liveEntryLines(s, i, e, pal, layout)...)
	}
	v.painted = len(s.Entries)
	v.streamIndex, v.streamRunes, v.streamLabeled = -1, 0, false
	return f
}

// streamLines renders the live region below the sealed history: every entry
// from the first unstable one, with the in-flight assistant answer committing
// a prefix to the scrollback when it no longer fits.
func (v *livePainter) streamLines(s State, first int, pal *Palette, layout Layout, budget int) (history, live []string) {
	for i := first; i < len(s.Entries); i++ {
		e := s.Entries[i]
		revealing := e.Kind == EntryAssistant && !e.RevealAt.IsZero()
		if e.Kind == EntryAssistant && (s.openAssistant() == i || revealing) {
			if v.streamIndex != i {
				v.streamIndex, v.streamRunes, v.streamLabeled = i, 0, false
			}
			// A settled draft keeps its warning label above the revealing
			// body. Emit it once into scrollback so a later safe commit cannot
			// move the label below text that was already sealed.
			if e.Discarded && !v.streamLabeled {
				if _, label := assistantDisplay(e, s.presentationAt()); label != "" {
					history = append(history, pal.Warning.Render(label))
					v.streamLabeled = true
				}
			}
			gap := i > 0 && s.Entries[i-1].Kind == EntryTool && v.streamRunes == 0
			committed, kept := v.assistantBlock(s, i, pal, layout, budget)
			if gap && len(committed) > 0 {
				committed = append([]string{""}, committed...)
			} else if gap && len(kept) > 0 {
				live = append(live, "")
			}
			history = append(history, committed...)
			live = append(live, kept...)
			continue
		}
		live = append(live, liveEntryLines(s, i, e, pal, layout)...)
	}
	return history, live
}

// assistantBlock renders one in-flight assistant answer at index i,
// committing a prefix to the scrollback when the block no longer fits.
//
// The commit point is a blank line wherever one exists. A paragraph break is
// the only place a later wrap cannot have moved: committing mid-paragraph
// would put a render in the scrollback that the very next delta contradicts,
// and the scrollback is the thing this mode promises never to rewrite. A
// single paragraph longer than the budget has no such point, so it seals
// whole and the seam lands inside it.
func (v *livePainter) assistantBlock(s State, i int, pal *Palette, layout Layout, budget int) (history, live []string) {
	text := s.Entries[i].AssistantText
	if s.Entries[i].Discarded {
		text = s.Entries[i].WithdrawnText
	}
	if !s.Entries[i].RevealAt.IsZero() {
		text = answerRevealedText(text, s.Entries[i].RevealAt, s.presentationAt())
	}
	if v.streamIndex != i {
		v.streamIndex, v.streamRunes, v.streamLabeled = i, 0, false
	} else if v.streamRunes > len([]rune(text)) {
		v.streamRunes = 0
	}
	rest := []rune(text)[v.streamRunes:]
	if len(rest) == 0 {
		return nil, nil
	}
	// A buffered candidate has not been classified by the runtime yet. Its
	// text is held in the entry so the publication decision can replace it,
	// but nothing enters the live region or output-first scrollback until that
	// decision commits it. The telemetry line reports the review status while
	// the candidate is under audit.
	if s.Entries[i].Provisional {
		return nil, nil
	}
	lines := liveMarkdownLines(string(rest), pal, layout)
	if budget <= 0 || len(lines) <= budget {
		return nil, lines
	}
	cut := commitCut(rest, budget, pal, layout)
	if cut <= 0 || cut >= len(rest) {
		// No paragraph boundary fits: seal what there is and start fresh
		// with the next delta.
		v.streamRunes = len([]rune(text))
		return liveMarkdownLines(string(rest), pal, layout), nil
	}
	committed := liveMarkdownLines(string(rest[:cut]), pal, layout)
	v.streamRunes += cut
	return committed, liveMarkdownLines(string(rest[cut:]), pal, layout)
}

// liveMarkdownLines renders markdown to display lines plus the one blank row
// that separates it from what follows.
func liveMarkdownLines(text string, pal *Palette, layout Layout) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	rendered := RenderMarkdownWrapped(text, pal, textWidth(layout))
	if rendered == "" {
		return nil
	}
	return splitLines(rendered + "\n")
}

// commitCut returns how many runes of rest can leave for the scrollback so
// what remains live fits the budget, or -1 when no paragraph boundary does.
//
// Boundaries are walked newest first and the first one that fits wins, so the
// live block keeps as little of the answer as it safely can. An earlier
// boundary is a longer remainder and therefore never shorter, so the walk is
// monotone and the first hit is the latest that fits.
//
// The cut lands before the blank separator, not after it, so the remainder
// owns the separating blank row: the committed prefix renders without a
// trailing blank (rendering trims it) and the remainder renders with its
// leading blank intact, and joining the two reproduces the whole-document
// render exactly.
func commitCut(rest []rune, budget int, pal *Palette, layout Layout) int {
	return suffixCut(rest, budget, pal, layout)
}

// suffixCut returns the latest paragraph boundary outside a fence whose
// remainder fits the budget. It is used to commit an accepted answer, so the
// live and scrollback paths share one definition of a safe markdown cut.
func suffixCut(rest []rune, budget int, pal *Palette, layout Layout) int {
	cuts := paragraphCutsOutsideFences(rest)
	for scanned, k := 0, len(cuts)-1; k >= 0 && scanned < liveCommitWalk; k-- {
		scanned++
		i := cuts[k]
		if i <= 0 {
			continue
		}
		if len(liveMarkdownLines(string(rest[i:]), pal, layout)) <= budget {
			return i
		}
	}
	return -1
}

// paragraphCutsOutsideFences returns the rune offsets at which a prefix can
// be sealed without splitting a fenced block. A blank line inside a fence is
// not a paragraph boundary: committing there would put the opening fence in
// scrollback and render the remainder as prose, which is a different document
// from the one the model wrote.
func paragraphCutsOutsideFences(rest []rune) []int {
	var cuts []int
	inFence := false
	var marker byte
	lineStart := 0
	for i := 0; i <= len(rest); i++ {
		if i < len(rest) && rest[i] != '\n' {
			continue
		}
		trimmed := strings.TrimSpace(string(rest[lineStart:i]))
		switch {
		case !inFence && isFenceDelimiter(trimmed):
			marker, _, _, _ = fenceStyle(trimmed)
			inFence = true
		case inFence && isClosingFence(trimmed, marker):
			inFence = false
		}
		if !inFence && i > 0 && i < len(rest) && isParagraphEnd(rest, i) {
			cuts = append(cuts, i)
		}
		lineStart = i + 1
	}
	return cuts
}

// isParagraphEnd reports whether the newline at i ends a blank line.
func isParagraphEnd(rest []rune, i int) bool {
	if rest[i] != '\n' {
		return false
	}
	j := i - 1
	for j >= 0 && (rest[j] == ' ' || rest[j] == '\t' || rest[j] == '\r') {
		j--
	}
	return j >= 0 && rest[j] == '\n'
}

// liveBudget is the row budget for the in-flight answer: what the screen can
// hold, minus the status line and the composer, capped so one long turn can
// never outgrow a single repaint. Zero means append-only: the answer is
// sealed whole when its turn ends and nothing streams.
func liveBudget(s State, layout Layout) int {
	rows := liveRows(s)
	if rows <= 0 {
		return 0
	}
	budget := rows - liveChrome(s, layout)
	if budget > liveBlockCap {
		budget = liveBlockCap
	}
	if budget < 4 {
		return 0
	}
	return budget
}

// liveRows is how many rows of the screen the live region may occupy.
func liveRows(s State) int {
	if s.Height <= 0 {
		return liveDefaultRows
	}
	return s.Height - liveSpareRows
}

// liveChrome counts the rows the live region spends outside the answer.
func liveChrome(s State, layout Layout) int {
	pal := PaletteFor(s.Theme)
	n := len(liveComposerLines(s, pal, layout))
	if liveStatusLine(s, pal, layout) != "" {
		n++
	}
	return n
}

// firstUnstable is the index of the first entry that can still change: the
// in-flight assistant answer (per the state's own openAssistant), a tool run
// whose scrollback projection is not final, or another live block.
func firstUnstable(s State) int {
	first := len(s.Entries)
	now := s.presentationAt()
	if open := s.openAssistant(); open >= 0 {
		first = open
	}
	// A buffered candidate may be replaced, and a settled answer still
	// revealing its text changes every frame. Neither may be sealed into
	// scrollback before its display projection is final.
	for i, entry := range s.Entries {
		if i >= first {
			break
		}
		if entry.Kind == EntryAssistant &&
			(!entry.RevealAt.IsZero() || (entry.Provisional && !entry.Discarded)) {
			first = i
			break
		}
	}
	if open := s.openReasoning(); open >= 0 && open < first {
		first = open
	}
	for i, e := range s.Entries {
		if i >= first {
			break
		}
		if e.Kind == EntryTool && e.Tool != nil {
			// An adjacent batch is one footer, not N rows. Sealing any
			// member before the run's projection is final would freeze a row
			// the footer must replace, and scrollback cannot be rewritten.
			if run := e.Tool.run; run != nil {
				if !toolRunSealable(s, run, now) && run.start < first {
					first = run.start
				}
			} else if e.Tool.Status == ToolRunning || e.Tool.dwelling(now) {
				// A hand-built fixture may not have linked a run; keep the
				// running row itself live.
				first = i
			}
		}
		if e.Kind == EntryReasoning && e.Reasoning != nil &&
			e.Reasoning.Closed && e.Reasoning.reasoningPresentationOpen(now) {
			first = i
		}
		if e.Kind == EntryShell && e.Shell != nil && e.Shell.Status == ShellRunning {
			first = i
		}
	}
	return first
}

// toolRunSealable reports whether every row of a run may leave for the
// scrollback now.
//
// A trailing run in an active turn is provisional: the next call joins it,
// and a multi-call run then collapses into one telemetry footer. Sealing a
// member first would make that footer unpaintable, because output-first mode
// never rewrites scrollback. A run with only one member is provisional for the
// same reason until it can no longer gain a sibling.
func toolRunSealable(s State, run *toolRun, now time.Time) bool {
	if run == nil || len(run.members) == 0 {
		return true
	}
	if run.end+1 >= len(s.Entries) && s.Status.Busy {
		return false
	}
	if len(run.members) > 1 {
		return run.settledAt(now) && toolRunGroupActive(s, run, now)
	}
	return run.settledAt(now)
}

// liveEntryLines renders one sealed entry as permanent scrollback. The
// question uses the same name-and-glyph attribution as the fullscreen view, so
// both modes distinguish it identically without a painted background.
//
// Live mode cannot rewrite a line once the terminal owns it, so grouping is
// expressed without adjacency lookahead: a tool never emits its own separator,
// and the first non-tool block after a tool carries the gap. A run of calls
// therefore stays compact even when each one was sealed on a different frame.
func liveEntryLines(s State, index int, e Entry, pal *Palette, layout Layout) []string {
	lines := liveEntryLinesRaw(s, index, e, pal, layout)
	if age := s.presentationAt().Sub(e.AppearedAt); len(lines) > 0 && entryFading(e, s.presentationAt()) && age < fadeDuration {
		lines = splitLines(fadeRenderedBlock(strings.Join(lines, "\n"), age, s.Theme))
	}
	if len(lines) > 0 && index > 0 && index <= len(s.Entries) &&
		s.Entries[index-1].Kind == EntryTool && e.Kind != EntryTool {
		lines = append([]string{""}, lines...)
	}
	return lines
}

func liveEntryLinesRaw(s State, index int, e Entry, pal *Palette, layout Layout) []string {
	switch e.Kind {
	case EntryUser:
		return userPromptLines(e.UserText, s.Status.User, pal, layout)

	case EntryAssistant:
		text, label := assistantDisplay(e, s.presentationAt())
		if strings.TrimSpace(text) == "" {
			return nil
		}
		var lines []string
		if e.Runtime {
			// A runtime conclusion carries a machine-readable reason code.
			// Markdown emphasis would consume the underscores, so render the
			// record as plain wrapped text in live mode too.
			lines = wrapPlain(text, layout)
		} else {
			lines = liveMarkdownLines(text, pal, layout)
		}
		if label != "" {
			lines = append([]string{pal.Warning.Render(label)}, lines...)
		}
		now := s.presentationAt()
		if !entryFading(e, now) {
			if age, ok := assistantFinalLineAge(e, now); ok && age < fadeDuration && len(lines) > 0 {
				lines = splitLines(fadeRenderedTail(strings.Join(lines, "\n"), age, s.Theme))
			}
		}
		return lines

	case EntryReasoning:
		if e.Reasoning == nil {
			return nil
		}
		var b strings.Builder
		renderReasoningAt(&b, e.Reasoning, pal, layout, s.Status.Spinner, s.presentationAt())
		return splitLines(b.String())

	case EntryTool:
		if e.Tool == nil {
			return nil
		}
		var b strings.Builder
		now := s.presentationAt()
		currentID := ""
		if current := latestRunningToolIndex(s); current >= 0 && current < len(s.Entries) && s.Entries[current].Tool != nil {
			currentID = s.Entries[current].Tool.ID
		}
		if e.Tool.run != nil && len(e.Tool.run.members) > 1 && toolRunGroupActive(s, e.Tool.run, now) {
			if e.Tool.run.anchor() == e.Tool {
				renderToolRun(&b, e.Tool.run, pal, layout, s.Status.Spinner, currentID, s.Theme, now, nil)
			}
			return splitLines(b.String())
		}
		// Live mode groups by leading gaps (see liveEntryLines), so a tool
		// never writes its own trailing separator.
		renderToolAt(&b, e.Tool, pal, layout, latestRunningToolIndex(s) == index, false, entryGroupEnd(s.Entries, index), s.Status.Spinner, s.Theme, now)
		return splitLines(b.String())

	case EntryShell:
		if e.Shell == nil {
			return nil
		}
		var b strings.Builder
		renderShell(&b, e.Shell, pal, layout)
		return splitLines(b.String())

	case EntryChart:
		if e.Chart == nil {
			return nil
		}
		return append(renderChartInput(e.Chart, pal, textWidth(layout)), "")

	case EntryNotice:
		wrapped := wrapPlain(e.Notice, layout)
		out := make([]string, 0, len(wrapped)+1)
		for _, l := range wrapped {
			out = append(out, pal.Notice.Render(l))
		}
		return append(out, "")

	case EntryTask:
		if e.Task == nil {
			return nil
		}
		return append(taskLines(e.Task, pal, layout), "")

	case EntryFooter:
		// No separator row: the footer sits directly above the next prompt.
		// A review is a styled handoff card; every other footer stays on one row.
		return footerStyledLines(e.Footer, textWidth(layout), pal)
	}
	return nil
}

// expandedBlockLines renders one sealed expandable block's expanded projection
// as new scrollback lines for live mode.
//
// A sealed block cannot be rewritten — the terminal owns those rows now — so
// expanding one prints the same bounded projection fullscreen renders inline,
// correlated by the identical content. Collapsing flips state only: sealed
// lines stay where the terminal put them.
func expandedBlockLines(s State, id BlockID) []string {
	index := s.BlockIndex(id)
	if index < 0 || index >= len(s.Entries) {
		return nil
	}
	entry := s.Entries[index]
	pal := PaletteFor(s.Theme)
	layout := ComputeLayout(s)
	var b strings.Builder
	switch entry.Kind {
	case EntryTool:
		if entry.Tool == nil {
			return nil
		}
		if entry.Tool.run != nil && len(entry.Tool.run.members) > 1 {
			currentID := ""
			if current := latestRunningToolIndex(s); current >= 0 && current < len(s.Entries) && s.Entries[current].Tool != nil {
				currentID = s.Entries[current].Tool.ID
			}
			renderToolRun(&b, entry.Tool.run, pal, layout, s.Status.Spinner, currentID, s.Theme, s.presentationAt(), nil)
			return splitLines(b.String())
		}
		cpy := *entry.Tool
		cpy.Expanded = true
		// Explicit expansion is a request for the semantic outcome, not the
		// remaining dwell frame: show the terminal body immediately.
		cpy.DwellUntil = time.Time{}
		renderToolAt(&b, &cpy, pal, layout, false, true, true, s.Status.Spinner, s.Theme, s.presentationAt())
	case EntryReasoning:
		if entry.Reasoning == nil {
			return nil
		}
		cpy := *entry.Reasoning
		cpy.Expanded = true
		cpy.DwellUntil = time.Time{}
		renderReasoningAt(&b, &cpy, pal, layout, s.Status.Spinner, s.presentationAt())
	default:
		return nil
	}
	return splitLines(b.String())
}

// liveOverlay renders a modal overlay in place of the answer. Precedence
// matches the full-screen UI: one thing at a time owns the keyboard.
func liveOverlay(s State, pal *Palette, layout Layout) []string {
	switch {
	case s.UpdateRestart != nil:
		return liveUpdateRestartLines(s, pal, layout)
	case s.PostUpdate != nil:
		return livePostUpdateLines(s, pal, layout)
	case s.Transition != nil:
		return liveTransitionLines(s)
	case s.AgentTxGuard != nil:
		return liveAgentTxGuardLines(s, layout)
	case s.Gym != nil:
		return liveGymLines(s)
	case s.QuitConfirm != nil:
		return liveQuitConfirmLines(s, pal, layout)
	case s.Diff != nil:
		return liveDiffLines(s)
	case s.StatusModal != nil:
		return liveStatusModalLines(s, pal, layout)
	case s.UsageModal != nil:
		return liveUsageModalLines(s, pal, layout)
	case s.InfoModal != nil || s.InformationModal != nil:
		return liveInfoModalLines(s, pal, layout)
	case s.SessionModal != nil:
		return liveSessionManagerLines(s, pal, layout)
	case s.HelpModal != nil:
		return liveHelpCenterLines(s, pal, layout)
	case s.SettingsModal != nil:
		return liveSettingsLines(s, pal, layout)
	case s.ConnectModal != nil:
		return liveConnectModalLines(s, pal, layout)
	case s.ConnectKey != nil:
		return liveConnectKeyLines(s, pal, layout)
	case s.Picker != nil:
		return livePickerLines(s, pal, layout)
	case s.Pending != nil:
		return liveApprovalLines(s, layout)
	}
	return nil
}

// liveDiffLines renders the inspector in output-first mode. The model already
// bounds its own frame to the budget the program set (see syncDiffSize), so the
// rows are taken as-is.
func liveDiffLines(s State) []string {
	if s.Diff == nil {
		return nil
	}
	return splitLines(s.Diff.View())
}

// liveStatusModalLines renders the /status card in output-first mode. It is
// centered horizontally and bounded to the live region so the card never
// overflows the screen.
func liveStatusModalLines(s State, pal *Palette, layout Layout) []string {
	if s.StatusModal == nil {
		return nil
	}
	return liveModalCardLines(s, pal, layout, func(width, height int) string {
		return RenderStatusModal(*s.StatusModal, pal, width, height)
	})
}

// liveUsageModalLines renders the /usage inspector in output-first mode with
// the same centering and bound as the status card.
func liveUsageModalLines(s State, pal *Palette, layout Layout) []string {
	if s.UsageModal == nil {
		return nil
	}
	return liveModalCardLinesWidth(s, pal, layout, statusCardWidth, func(width, height int) string {
		return RenderUsageModal(*s.UsageModal, pal, width, height)
	})
}

func liveInfoModalLines(s State, pal *Palette, layout Layout) []string {
	view := s.InfoModal
	if view == nil {
		view = s.InformationModal
	}
	if view == nil {
		return nil
	}
	return liveModalCardLinesWidth(s, pal, layout, statusCardWidth, func(width, height int) string {
		return RenderInfoModal(*view, pal, width, height)
	})
}

// liveSessionManagerLines renders the Session Manager in output-first mode
// with the same centering and bound as the read-only cards.
func liveSessionManagerLines(s State, pal *Palette, layout Layout) []string {
	if s.SessionModal == nil {
		return nil
	}
	return liveModalCardLinesWidth(s, pal, layout, sessionCardWidth, func(width, height int) string {
		return RenderSessionManager(*s.SessionModal, pal, width, height)
	})
}

// liveHelpCenterLines renders the Command & Help Center in output-first mode
// with the same centering and bound as the other working modals.
func liveHelpCenterLines(s State, pal *Palette, layout Layout) []string {
	if s.HelpModal == nil {
		return nil
	}
	return liveModalCardLinesWidth(s, pal, layout, helpCardWidth, func(width, height int) string {
		return RenderHelpCenter(*s.HelpModal, pal, width, height)
	})
}

// liveSettingsLines renders /settings in output-first mode with the same
// centering and bound as the other working modals.
func liveSettingsLines(s State, pal *Palette, layout Layout) []string {
	if s.SettingsModal == nil {
		return nil
	}
	return liveModalCardLinesWidth(s, pal, layout, settingsCardWidth, func(width, height int) string {
		return RenderSettingsModal(*s.SettingsModal, !s.TaskRailDisabled, pal, width, height)
	})
}

// liveConnectModalLines renders the Provider Manager in output-first mode with
// the same centering and bound as the other working modals.
func liveConnectModalLines(s State, pal *Palette, layout Layout) []string {
	if s.ConnectModal == nil {
		return nil
	}
	return liveModalCardLinesWidth(s, pal, layout, connectCardWidth, func(width, height int) string {
		return RenderConnectModal(*s.ConnectModal, pal, width, height)
	})
}

// liveModalCardLines centers a card horizontally in the live region and trims
// it to the region's height, so a card taller than the viewport never pushes
// the scrollback.
func liveModalCardLines(s State, pal *Palette, layout Layout, build func(width, height int) string) []string {
	return liveModalCardLinesWidth(s, pal, layout, statusCardWidth, build)
}

// liveModalCardLinesWidth is liveModalCardLines with an explicit width
// resolver, so a card with a wider preferred frame keeps its own clamp.
func liveModalCardLinesWidth(s State, pal *Palette, layout Layout, widthFn func(int) int, build func(width, height int) string) []string {
	width := displayWidth(s, layout)
	limit := liveRows(s)
	card := build(widthFn(width), limit)
	cardLines := splitLines(card)
	placed := lipgloss.Place(width, len(cardLines), lipgloss.Center, lipgloss.Top, card)
	lines := splitLines(placed)
	if limit > 0 && len(lines) > limit {
		lines = lines[:limit]
	}
	return lines
}

// livePickerLines renders the selection overlay. The question is the one row
// that must never be lost, so overflow is trimmed from the item list.
func livePickerLines(s State, pal *Palette, layout Layout) []string {
	picker := s.Picker
	if picker == nil {
		return nil
	}
	// The /new creator is a modal card in both surfaces; the generic list
	// renderer has neither a border nor a name line.
	if picker.Kind == PickerNewSession {
		return liveModalCardLinesWidth(s, pal, layout, newSessionPickerWidth, func(width, height int) string {
			return renderNewSessionPickerCard(picker, pal, layout, width, height)
		})
	}
	// The effort chooser is a fixed decision card in the full-screen surface
	// too; rendering it as a generic list here would lose its title, summary,
	// and footer contract.
	if picker.Kind == PickerEfforts {
		return liveModalCardLinesWidth(s, pal, layout, choicePickerWidth, func(width, height int) string {
			return renderEffortPickerCard(picker, pal, layout, width, height, effortPickerSummary(s))
		})
	}
	if picker.Kind == PickerThemes {
		return liveModalCardLinesWidth(s, pal, layout, choicePickerWidth, func(width, height int) string {
			return renderThemePickerCard(picker, pal, layout, width, height, themeSummaryFor(s))
		})
	}
	if picker.Kind == PickerMCP {
		return liveModalCardLinesWidth(s, pal, layout, mcpPickerWidth, func(width, height int) string {
			return renderMCPPickerCard(picker, pal, layout, width, height)
		})
	}
	width := displayWidth(s, layout)
	contentWidth := pickerContentWidth(width)
	head := renderPickerHeader(picker, pal, width)
	search := renderPickerSearch(picker, pal, width)
	foot := pickerFooterLine(picker, pal, layout, width)

	filtered := picker.Filtered()
	window, start := picker.windowOf(filtered)
	rows := make([]string, 0, len(window)+2)
	for i, item := range window {
		row := renderPickerRow(start+i, picker, item, pal, layout, contentWidth)
		rows = append(rows, strings.Repeat(" ", modalPadX)+row)
	}
	if hidden := len(filtered) - start - len(window); hidden > 0 {
		rows = append(rows, pickerNoticeLine(fmt.Sprintf("… %d more", hidden), pal, width))
	}
	if picker.Kind == PickerModels {
		if status := pickerCatalogStatus(picker); status != "" {
			rows = append(rows, pickerNoticeLine(status, pal, width))
		}
	}
	room := liveRows(s) - 3 // header, search, footer
	if room < 0 {
		room = 0
	}
	if len(rows) > room {
		rows = rows[:room]
	}
	out := []string{head, search}
	out = append(out, rows...)
	return append(out, foot)
}

// liveApprovalLines renders the approval prompt, bounded to the screen.
func liveApprovalLines(s State, layout Layout) []string {
	var b strings.Builder
	bounded := layout
	bounded.Height = liveRows(s)
	renderApproval(&b, s.Pending, s.Theme, bounded)
	lines := splitLines(b.String())
	if limit := liveRows(s); len(lines) > limit {
		// Keep the question and the choices; drop the middle of the preview.
		kept := []string{lines[0]}
		return append(kept, lines[len(lines)-(limit-1):]...)
	}
	return lines
}

// liveQuitConfirmLines renders the /q quit-confirmation popup, bounded to
// the screen. It reuses the centered card so live and full-screen agree on
// the border, the horizontal buttons, and the left/right hint.
func liveQuitConfirmLines(s State, _ *Palette, layout Layout) []string {
	if s.QuitConfirm == nil {
		return nil
	}
	card := quitCard(s.QuitConfirm, quitCardWidth(displayWidth(s, layout)))
	lines := splitLines(card)
	if limit := liveRows(s); len(lines) > limit {
		lines = lines[:limit]
	}
	return lines
}

// liveTransitionLines renders the workspace-transition decision in
// output-first mode, bounded to the screen. It reuses the centered card so
// live and full-screen agree on the border, the buttons, and the key line.
func liveTransitionLines(s State) []string {
	if s.Transition == nil {
		return nil
	}
	card := transitionCard(s.Transition, transitionCardWidth(s.Width))
	lines := splitLines(card)
	if limit := liveRows(s); len(lines) > limit {
		lines = lines[:limit]
	}
	return lines
}

// liveGymLines renders the post-task learning card in output-first mode.
func liveGymLines(s State) []string {
	if s.Gym == nil {
		return nil
	}
	lines := splitLines(gymCardForTheme(s.Gym, gymCardWidth(s.Width), s.Theme))
	if limit := liveRows(s); len(lines) > limit {
		lines = lines[:limit]
	}
	return lines
}

// liveConnectKeyLines renders the /connect API-key modal in output-first mode
// with the same centering and bound as the other working modals.
func liveConnectKeyLines(s State, pal *Palette, layout Layout) []string {
	if s.ConnectKey == nil {
		return nil
	}
	return liveModalCardLinesWidth(s, pal, layout, connectCardWidth, func(width, height int) string {
		return RenderConnectKeyModal(*s.ConnectKey, pal, width, height)
	})
}

// liveStatusLine is the one-line runtime footer. It is the stable place for
// the measured turn timer and session telemetry (identity, tokens, context,
// path). The live phase belongs to the intent bar immediately above the
// composer, so this row never repeats it: one fact, one surface. The footer
// never reserves an extra row for a hand-off, and the intent bar's slot is
// live-only, so an idle frame spends no row on it.
func liveStatusLine(s State, pal *Palette, layout Layout) string {
	var parts []string
	width := displayWidth(s, layout)
	// The live phase, including a provisional answer's evidence review, is
	// owned by the intent bar above the composer. This row stays telemetry
	// only, so phase changes cannot shift its metrics.
	// Shutting down and an open review are the resting states no active
	// telemetry row claims: the turn is already settled, so the footer keeps
	// the phase word. A review must not read as an idle footer after its turn
	// footer has scrolled away.
	if runtime := DeriveRuntime(s); runtime == RuntimeShuttingDown || runtime == RuntimeReview || runtime == RuntimeBlockedEnvironment {
		parts = append(parts, RuntimeMarker(runtime)+" "+string(runtime))
	}
	if s.Status.Model != "" {
		parts = append(parts, s.Status.Model)
	}
	// The advisory sits beside the model it describes: a model switch changes
	// both, and the note is useless once scrolled away from the header. It is
	// worded as a limit, never a refusal.
	if advisory := sanitizeInline(strings.TrimSpace(s.Status.Advisory)); advisory != "" {
		parts = append(parts, advisory)
	}
	if runChoice := sanitizeInline(visibleAgentTxRun(s)); runChoice != "" {
		parts = append(parts, runChoice)
	}
	if pending := s.AgentTxPending; pending != nil && pending.Label() != "" {
		parts = append(parts, pending.Label())
	}
	// Token telemetry stays visible while streaming: the provider only
	// reports measured usage at turn completion, so the footer would sit
	// stale for the whole Responding phase without the in-flight estimate.
	// liveSessionOut/livePercent already fold OutputTokens in while busy and
	// pass through measured totals when idle.
	if s.SessionIn > 0 {
		parts = append(parts, "↑"+formatTokens(s.SessionIn))
	}
	if liveOut := liveSessionOut(s); liveOut > 0 {
		parts = append(parts, "↓"+formatTokens(liveOut))
	}
	if pct := livePercent(s); pct >= 0 {
		parts = append(parts, "ctx "+strconv.Itoa(pct)+"%")
	}
	// The measured spend sits beside the context percentage: both are runtime
	// facts from the same accounting, and a free model says so rather than
	// printing a zero price.
	if cost := sanitizeInline(strings.TrimSpace(s.Status.UsageText)); cost != "" {
		parts = append(parts, cost)
	}
	// Path carries branch plus the compact worktree state ("proj:main !6
	// ?1") so live mode orients exactly like the full-screen hint bar;
	// unknown or clean stays quiet rather than inventing zeros.
	if path := sessionPathBranch(s); path != "" {
		parts = append(parts, path)
	}
	line := withTurnElapsed(s, strings.Join(parts, " · "))
	if line == "" {
		return ""
	}
	return pal.Muted.Render(TruncateToWidth(line, width))
}

// liveComposerWidth is the text budget after the live prompt prefix. The
// prefix is the same authority boundary the full-screen composer uses
// ("build › "), so the role has one representation in both modes.
func liveComposerWidth(s State, layout Layout) int {
	w := layout.ContentWidth
	if w <= 0 {
		w = 80
	}
	if w < 3 {
		w = 3
	}
	pw := CellWidth(composerPrefix(s))
	if pw < 1 {
		pw = 2
	}
	if budget := w - pw; budget >= 1 {
		return budget
	}
	return 1
}

// liveComposerLines renders the input block: the prompt, wrapped rows with the
// block cursor, inline command discovery, the queue line, and one hint row.
//
// It is the full-screen composer's geometry without its framing rules. Those
// rules existed to pin the composer to a virtual viewport; here the composer
// is simply the last thing on screen, which is where the terminal already
// puts it.
func liveComposerLines(s State, pal *Palette, layout Layout) []string {
	if s.ConnectKey != nil || s.Picker != nil || s.HelpModal != nil || s.SettingsModal != nil || s.StatusModal != nil || s.UsageModal != nil || s.InfoModal != nil || s.InformationModal != nil || s.Pending != nil || s.QuitConfirm != nil || s.Transition != nil || s.AgentTxGuard != nil || s.Gym != nil || s.UpdateRestart != nil || s.PostUpdate != nil {
		return nil
	}
	clean, cleanCursor := sanitizeWithCursor(s.Input, s.Cursor)
	rows, cursorRow, cursorRune, haveCursor := layoutComposer(clean, cleanCursor, liveComposerWidth(s, layout))
	// Same cursor-following window as the framed composer: the caret must stay
	// painted however far the input folds past the row cap.
	shown, start := composerWindow(rows, cursorRow, s.ComposerScroll, maxComposerRows)
	ghost := s.suggestionTail()
	width := liveComposerWidth(s, layout)
	rowURLs := urlSpansForRows(rows, width)

	var out []string
	// The telemetry row appears only while a turn runs. Idle frames add no
	// row, so the transcript flows straight into the prompt.
	if bar := renderLiveTelemetryBar(s, pal, layout); bar != "" {
		out = append(out, bar)
	}
	// The palette sits strictly above the input line it completes. It is
	// expanded into one element per row so liveChrome's row count matches
	// what the painter erases and rewrites.
	if suggest := renderPaletteSuggestions(s, layout); suggest != "" {
		out = append(out, strings.Split(suggest, "\n")...)
	}
	for i, row := range shown {
		text := row
		isCursorRow := haveCursor && start+i == cursorRow
		rowCursor := -1
		if isCursorRow {
			rowCursor = cursorRune
		}
		var spans []urlSpan
		if idx := start + i; idx >= 0 && idx < len(rowURLs) {
			spans = rowURLs[idx]
		}
		text, rowCursor = highlightURLRow(pal.URL, nil, text, rowCursor, spans)
		text, rowCursor = highlightMentions(pal.Mention, text, rowCursor)
		text, rowCursor = renderPasteChips(s.Pastes, pal.Chip, text, rowCursor)
		if isCursorRow {
			cursor := pal.Cursor.Render("▌")
			if hint := s.composerHint(); hint != "" {
				text = cursor + composerHintText(hint, width, pal.Faint)
			} else {
				text = insertAt(text, rowCursor, cursor)
				text = appendGhost(text, ghost, width, pal.Ghost)
			}
		}
		prefix := composerContPrefix(s)
		if i == 0 {
			// The prompt boundary is the one authoritative role
			// representation. The activity projection never carries the role.
			prefix = composerPrefixText(s, pal)
		}
		out = append(out, prefix+text)
	}
	if queued := composerStateLine(s, pal, layout); queued != "" {
		out = append(out, queued)
	}
	hintStyle := pal.Muted
	if interruptConfirmVisible(s) {
		// The output-first surface keeps the same hazard role: a warning that
		// looks like ordinary metadata would lose the second-press instruction.
		hintStyle = ExtrasFor(s.Theme).Warning
	}
	return append(out, hintStyle.Render(liveHintsFor(s, layout)))
}

// livePaletteKeys is the compact navigation row the live region falls back to
// when the full palette key sentence cannot fit one row.
const livePaletteKeys = "↑↓ enter esc"

// liveHintsFor is the composer's hint row. It names only bindings that work
// in this mode, and no scrolling key is advertised: the terminal owns the
// wheel here and ohgo never asks it for it.
//
// The row is chosen by width, longest first, because a hint that overflows
// soft-wraps and breaks the live region's row count: the region is erased and
// rewritten from that count, so a row that silently becomes two would leave
// the composer a row below where the renderer looks for it.
//
// Both candidates come from the status projection, so the live surface cannot
// advertise a key the framed footer has already dropped as irrelevant.
func liveHintsFor(s State, layout Layout) string {
	width := displayWidth(s, layout)
	projection := projectStatusBarFor(s, statusSurfaceLive)
	if projection.notice != nil {
		if CellWidth(projection.notice.text) <= width {
			return projection.notice.text
		}
		if projection.notice.tone == statusToneNeutral {
			// A clipped navigation sentence teaches half a binding; the
			// compact form names the same keys in one row.
			return livePaletteKeys
		}
		return TruncateToWidth(projection.notice.text, width)
	}
	rail := joinStatusItems(projection.actions)
	for _, text := range []string{statusLineFor(projection), rail} {
		if text != "" && CellWidth(text) <= width {
			return text
		}
	}
	// The rail is atomic: when even the highest-priority hint cannot fit, the
	// row stays empty rather than teaching a clipped key.
	return ""
}

// printTranscript hands sealed rows to the renderer, which writes them above
// the live region so the terminal scrolls them into its scrollback.
func printTranscript(lines []string) tea.Cmd {
	return tea.Println(strings.Join(lines, "\n"))
}

// hasProvisionalAssistant reports a buffered candidate the review has not
// settled. It is a status query, not authority: the entry remains buffered
// until AssistantReconcile accepts or discards it.
func hasProvisionalAssistant(s State) bool {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := s.Entries[i]
		if entry.Kind == EntryAssistant && entry.Provisional && !entry.Discarded {
			return true
		}
	}
	return false
}
