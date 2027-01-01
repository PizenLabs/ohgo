package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Contextual workspace chrome.
//
// The task tracker and integrations are projections of state the runtime
// already owns. They are rendered beside the transcript only while an open
// task has at least one open todo, so an idle, question-only, or completed
// session keeps the full-width conversation. The rail sits outside the
// transcript, so scrolling the conversation cannot move it and a tick never
// repaints the transcript just to keep a panel current. The sidebar never
// duplicates the global status bar: token usage, context percentage, path,
// branch, session, and workspace authority stay in the footer and composer
// prefix.

// Sidebar content bounds. They keep a pathological todo list or a large MCP
// roster from turning the rail into an unbounded per-frame walk.
const (
	sidebarMaxTaskItems       = 6
	sidebarMaxIntegrations    = 4
	sidebarMaxInsightRows     = 4
	stickyTaskMaxObjectiveLen = 72

	// stickyTaskMaxRows bounds the pinned task area on tiers without the rail.
	// The block includes its trailing spacer, so at most eight projection rows
	// may compete with the conversation.
	stickyTaskMaxRows = 9
	// stickyTaskMinTranscriptRows is the floor the pinned area must leave the
	// conversation. A task never turns the transcript into a status-only pane.
	stickyTaskMinTranscriptRows = 3

	// sidebarMinTaskRows is the top region the TASK section keeps before the
	// tail is laid out: heading, status summary, objective row, and one todo
	// or overflow row. The tail is budgeted first and pinned to its own rows,
	// so expanding TASK content can never move or clip integrations/insights.
	sidebarMinTaskRows = 4
	// sidebarTailFixedRows is two blank spacers plus two section headings.
	sidebarTailFixedRows = 4
	// sidebarTailMinRows is the smallest tail that still keeps both headings
	// and one content row each.
	sidebarTailMinRows = sidebarTailFixedRows + 2

	sidebarCollapsedMarker = "▸"
	sidebarExpandedMarker  = "▾"
	sidebarRetryGlyph      = "↻"
)

// sidebarHitKind names one clickable sidebar target. Retry and disclosure are
// distinct regions: clicking text or its marker toggles expansion, while only
// the explicit retry glyph triggers a retry.
type sidebarHitKind uint8

const (
	sidebarHitNone sidebarHitKind = iota
	sidebarHitObjective
	sidebarHitItem
	sidebarHitRetryTask
	sidebarHitRetryItem
)

// sidebarHit is one rectangular hit region in sidebar-local coordinates. Row
// is zero-based from the top of the rail body; columns are relative to the
// sidebar's first cell, so terminal X/Y translate by the computed layout.
type sidebarHit struct {
	Row      int
	ColStart int
	ColEnd   int
	Kind     sidebarHitKind
	Item     int
}

// sidebarFrame is the rendered rail and its hit regions. Rendering and mouse
// hit-testing both derive from this one computation, so panel offset, reserved
// tail rows, and expanded detail heights cannot disagree.
type sidebarFrame struct {
	lines []string
	hits  []sidebarHit
}

// sidebarStyler is the subset of lipgloss.Style the rail uses.
type sidebarStyler interface {
	Render(...string) string
}

// pinnedTaskArea is the medium/narrow task surface: the projection block,
// bounded to the layout's claimed rows, plus the blank spacer that separates
// it from the scrolling transcript.
//
// It is chrome, not a transcript block: the caller paints it between the title
// separator and the conversation, so the viewport can only move the rows below
// it. When the budget is a single row it falls back to the compact header, which
// keeps the task anchored even on a viewport too short for the block.
func pinnedTaskArea(state State, pal *Palette, layout Layout, maxRows int) []string {
	task := activeTaskProjection(&state)
	if task == nil || maxRows <= 0 {
		return nil
	}
	if maxRows == 1 {
		if line := renderStickyTaskRow(state, pal, layout); line != "" {
			return []string{line}
		}
		return nil
	}
	lines := taskLines(task, pal, layout)
	// The final claimed row is the spacer. Reserve one content row for the
	// overflow marker when the projection is longer than the screen allows.
	content := maxRows - 1
	if len(lines) > content {
		overflow := len(lines) - (content - 1)
		lines = lines[:content-1]
		marker := "  … +" + formatTaskCount(overflow) + " more"
		if focus := taskFocusLabel(task); focus != "" {
			marker += " · ■ " + sanitizeInline(focus)
		}
		if width := textWidth(layout); width > 0 {
			marker = truncateWordsToWidth(marker, width)
		}
		lines = append(lines, pal.Status.Render(marker))
	}
	return append(lines, "")
}

// pinnedTaskAreaLimit is the row budget the pinned task area may claim while
// leaving the conversation enough rows to stay a conversation.
func pinnedTaskAreaLimit(layout Layout) int {
	limit := layout.ConversationHeight - stickyTaskMinTranscriptRows
	if limit < 1 {
		limit = 1
	}
	if limit > stickyTaskMaxRows {
		limit = stickyTaskMaxRows
	}
	return limit
}

// renderStickyTaskRow is the narrow-terminal fallback: exactly one row under
// the title bar, carrying only the facts needed to keep the current task
// anchored while the transcript scrolls. It exists only while an open task has
// at least one open todo; the transcript's own task block returns once the task
// ends.
func renderStickyTaskRow(state State, pal *Palette, layout Layout) string {
	task := activeTaskProjection(&state)
	if task == nil {
		return ""
	}
	parts := []string{"task"}
	if objective := strings.TrimSpace(task.Summary()); objective != "" {
		if CellWidth(objective) > stickyTaskMaxObjectiveLen {
			objective = truncateWordsToWidth(objective, stickyTaskMaxObjectiveLen)
		}
		parts = append(parts, objective)
	}
	if status := taskStatusWord(task.Status); status != "" {
		parts = append(parts, status)
	}
	if progress := taskProgressLabel(task); progress != "" {
		parts = append(parts, progress)
	}
	if focus := taskFocusLabel(task); focus != "" {
		parts = append(parts, focus)
	}
	line := strings.Join(parts, " · ")
	if width := columnWidth(state, layout); width > 0 {
		line = truncateWordsToWidth(line, width)
	}
	if strings.EqualFold(strings.TrimSpace(task.Status), "NEEDS_REVIEW") ||
		taskStatusBlockedEnvironment(task.Status) {
		return pal.Warning.Render(line)
	}
	return pal.Notice.Render(line)
}

// renderWorkspaceSidebar paints the fixed right rail: task tracker first,
// then active integrations, then non-redundant task insights. It returns at
// most the body height; the frame composer pads the remainder so the divider
// stays aligned. Todo rows default to one compact summary line; the full
// description is revealed on demand by expanding the item.
func renderWorkspaceSidebar(state State, pal *Palette, layout Layout) string {
	frame := workspaceSidebarFrame(state, pal, layout)
	if len(frame.lines) == 0 {
		return ""
	}
	return strings.Join(frame.lines, "\n")
}

// workspaceSidebarFrame computes the visible rail and its hit regions.
//
// Budgeting is bottom-up: the integrations and insights tail is measured first
// and pinned to the bottom of the rail, and the TASK section receives the
// remaining rows. Expanding the objective or a todo consumes only TASK's own
// region; the tail never moves, clips, or gets overwritten.
func workspaceSidebarFrame(state State, pal *Palette, layout Layout) sidebarFrame {
	height := layout.Height - layout.HeaderLines
	if height <= 0 || layout.SidebarWidth <= 0 {
		return sidebarFrame{}
	}
	task := activeTaskProjection(&state)
	if task == nil {
		return sidebarFrame{}
	}
	inner := layout.SidebarWidth - 2
	if inner < 1 {
		inner = 1
	}
	maxTail := height - sidebarMinTaskRows
	if maxTail < sidebarTailMinRows {
		maxTail = height
	}
	if maxTail > height {
		maxTail = height
	}
	tail := sidebarTailLines(&state, task, pal, inner, maxTail)
	taskRegion := height - len(tail)
	if taskRegion < 0 {
		taskRegion = 0
	}
	frame := sidebarFrame{lines: make([]string, 0, height)}
	if taskRegion > 0 {
		sidebarTaskRegion(&frame, state, task, pal, layout, inner, taskRegion)
	}
	if len(frame.lines) > taskRegion {
		frame.lines = frame.lines[:taskRegion]
		frame.hits = filterSidebarHits(frame.hits, taskRegion)
	}
	for len(frame.lines) < taskRegion {
		frame.lines = append(frame.lines, "")
	}
	frame.lines = append(frame.lines, tail...)
	if len(frame.lines) > height {
		frame.lines = frame.lines[:height]
	}
	for len(frame.lines) < height {
		frame.lines = append(frame.lines, "")
	}
	return frame
}

// filterSidebarHits drops regions below a clipped row budget.
func filterSidebarHits(hits []sidebarHit, rows int) []sidebarHit {
	out := hits[:0]
	for _, hit := range hits {
		if hit.Row < rows {
			out = append(out, hit)
		}
	}
	return out
}

// sidebarTaskRegion writes the TASK section into frame within maxRows rows.
//
// Baseline rows (heading, summary, objective header, item headers, overflow
// marker) are placed first. Expanded detail rows use only the spare rows left
// after that baseline and reserve space for their own truncation marker, so an
// exceptionally long description degrades gracefully inside the TASK viewport.
func sidebarTaskRegion(frame *sidebarFrame, state State, task *TaskProjection, pal *Palette, layout Layout, inner, maxRows int) {
	if maxRows <= 0 {
		return
	}
	addRow := func(styled string, hits ...sidebarHit) {
		row := len(frame.lines)
		frame.lines = append(frame.lines, styled)
		for i := range hits {
			if hits[i].ColEnd <= hits[i].ColStart {
				continue
			}
			hits[i].Row = row
			frame.hits = append(frame.hits, hits[i])
		}
	}

	addRow(" " + pal.Notice.Bold(true).Render(fitSidebarText("TASK", inner)))
	summaryStyle := pal.Status
	if strings.EqualFold(strings.TrimSpace(task.Status), "NEEDS_REVIEW") ||
		taskStatusBlockedEnvironment(task.Status) {
		summaryStyle = pal.Warning
	}
	addRow(" " + summaryStyle.Render(fitSidebarText(sidebarTaskSummary(task), inner)))
	bodyBudget := maxRows - 2
	if bodyBudget <= 0 {
		return
	}

	objectiveText := task.Summary()
	hasObjective := strings.TrimSpace(task.Objective) != ""
	objectiveHeaderRows := 0
	if hasObjective && bodyBudget > 0 {
		objectiveHeaderRows = 1
		if objectiveText == "" {
			objectiveText = fitSidebarText(sanitizeInline(task.Objective), inner)
		}
	}
	itemBudget := bodyBudget - objectiveHeaderRows
	if itemBudget < 0 {
		itemBudget = 0
	}

	items := task.Items
	limit := len(items)
	if limit > sidebarMaxTaskItems {
		limit = sidebarMaxTaskItems
	}
	shownItems := 0
	overflowCount := 0
	if itemBudget > 0 && limit > 0 {
		if len(items) <= limit && len(items) <= itemBudget {
			shownItems = len(items)
		} else {
			if itemBudget >= 2 {
				shownItems = limit
				if shownItems > itemBudget-1 {
					shownItems = itemBudget - 1
				}
				overflowCount = len(items) - shownItems
			} else {
				overflowCount = len(items)
			}
		}
	}
	baseline := objectiveHeaderRows + shownItems
	if overflowCount > 0 {
		baseline++
	}
	spare := bodyBudget - baseline
	if spare < 0 {
		spare = 0
	}

	objectiveExpanded := state.TaskRailObjectiveExpanded || state.TaskRailHoverObjective
	itemExpanded := func(index int) bool {
		if index >= 0 && index < 64 && state.TaskRailExpandedItems&(uint64(1)<<uint(index)) != 0 {
			return true
		}
		return state.TaskHoverItem == index+1
	}
	contextLines := taskExpansionContextLines(task)

	var objectiveDetail []string
	if objectiveExpanded && hasObjective {
		objectiveDetail = append(objectiveDetail, wrapDetailText(task.Objective, inner, 2)...)
		for _, line := range contextLines {
			objectiveDetail = append(objectiveDetail, wrapDetailText(line, inner, 2)...)
		}
	}
	itemDetail := make([][]string, shownItems)
	if spare > 0 {
		objectiveDetail = fitDetailRows(objectiveDetail, spare, 2, inner)
		spare -= len(objectiveDetail)
		for i := 0; i < shownItems && spare > 0; i++ {
			if !itemExpanded(i) {
				continue
			}
			var desired []string
			desired = append(desired, wrapDetailText(items[i].Label, inner, 4)...)
			for _, line := range contextLines {
				desired = append(desired, wrapDetailText(line, inner, 4)...)
			}
			itemDetail[i] = fitDetailRows(desired, spare, 4, inner)
			spare -= len(itemDetail[i])
		}
	}

	if objectiveHeaderRows > 0 {
		marker := sidebarCollapsedMarker
		if objectiveExpanded {
			marker = sidebarExpandedMarker
		}
		text := marker + " " + objectiveText
		retry := taskRetryActionable(task, state.Status.Busy)
		styled, retryCol := sidebarActionRow(text, pal.Status, pal, inner, retry)
		toggleEnd := layout.SidebarWidth
		if retryCol >= 0 {
			toggleEnd = retryCol
		}
		hits := []sidebarHit{{ColStart: 0, ColEnd: toggleEnd, Kind: sidebarHitObjective, Item: -1}}
		if retryCol >= 0 {
			hits = append(hits, sidebarHit{ColStart: retryCol, ColEnd: retryCol + 1, Kind: sidebarHitRetryTask, Item: -1})
		}
		addRow(styled, hits...)
		for _, line := range objectiveDetail {
			addRow(" "+pal.Status.Render(line), sidebarHit{ColStart: 0, ColEnd: layout.SidebarWidth, Kind: sidebarHitObjective, Item: -1})
		}
	}

	for i := 0; i < shownItems; i++ {
		item := items[i]
		marker := sidebarCollapsedMarker
		if itemExpanded(i) {
			marker = sidebarExpandedMarker
		}
		glyph := taskGlyph(item.State)
		summary := item.Summary()
		if summary == "" {
			summary = fitSidebarText(sanitizeInline(item.Label), inner)
		}
		style := pal.Status
		switch item.State {
		case taskStateDone:
			style = pal.ToolDone
		case taskStateActive:
			style = pal.ToolRun
		}
		retry := taskItemRetryActionable(task, item, state.Status.Busy)
		styled, retryCol := sidebarActionRow(marker+" "+glyph+" "+summary, style, pal, inner, retry)
		toggleEnd := layout.SidebarWidth
		if retryCol >= 0 {
			toggleEnd = retryCol
		}
		hits := []sidebarHit{{ColStart: 0, ColEnd: toggleEnd, Kind: sidebarHitItem, Item: i}}
		if retryCol >= 0 {
			hits = append(hits, sidebarHit{ColStart: retryCol, ColEnd: retryCol + 1, Kind: sidebarHitRetryItem, Item: i})
		}
		addRow(styled, hits...)
		for _, line := range itemDetail[i] {
			addRow(" "+pal.Status.Render(line), sidebarHit{ColStart: 0, ColEnd: layout.SidebarWidth, Kind: sidebarHitItem, Item: i})
		}
	}

	if overflowCount > 0 {
		addRow(" " + pal.Muted.Render(fitSidebarText(fmt.Sprintf("… +%d more", overflowCount), inner)))
	}

	currentReview := task.ReviewReason != "" &&
		(strings.EqualFold(strings.TrimSpace(task.Status), "NEEDS_REVIEW") || taskStatusBlockedEnvironment(task.Status))
	if len(items) == 0 && !currentReview {
		addRow(" " + pal.Muted.Render(fitSidebarText("□ no todos", inner)))
	}
}

// sidebarTailLines builds the integrations and insights sections within
// maxRows. Both headings and at least one content row each are preserved;
// when the height is tight, listed rows yield to overflow markers instead of
// clipping a heading or the bottom of the rail.
func sidebarTailLines(state *State, task *TaskProjection, pal *Palette, inner, maxRows int) []string {
	integrations := state.Integrations
	insights := sidebarInsights(task)
	shownIntegrations := len(integrations)
	if shownIntegrations > sidebarMaxIntegrations {
		shownIntegrations = sidebarMaxIntegrations
	}
	shownInsights := len(insights)
	if shownInsights > sidebarMaxInsightRows {
		shownInsights = sidebarMaxInsightRows
	}

	integrationRows := func(shown int) []string {
		if len(integrations) == 0 {
			return []string{sidebarSimpleRow("none active", pal.Muted, inner)}
		}
		rows := make([]string, 0, shown+1)
		for i := 0; i < shown; i++ {
			item := integrations[i]
			rows = append(rows, sidebarSimpleRow(sidebarIntegrationLine(item), sidebarIntegrationStyle(item, pal), inner))
		}
		if hidden := len(integrations) - shown; hidden > 0 {
			rows = append(rows, sidebarSimpleRow(fmt.Sprintf("… +%d more", hidden), pal.Muted, inner))
		}
		return rows
	}
	insightRows := func(shown int) []string {
		if len(insights) == 0 {
			return []string{sidebarSimpleRow("no additional context", pal.Muted, inner)}
		}
		rows := make([]string, 0, shown+1)
		for i := 0; i < shown; i++ {
			rows = append(rows, sidebarSimpleRow(insights[i], pal.Status, inner))
		}
		if hidden := len(insights) - shown; hidden > 0 {
			rows = append(rows, sidebarSimpleRow(fmt.Sprintf("… +%d more", hidden), pal.Muted, inner))
		}
		return rows
	}

	if maxRows < sidebarTailMinRows {
		maxRows = sidebarTailMinRows
	}
	var ir, sr []string
	for {
		ir = integrationRows(shownIntegrations)
		sr = insightRows(shownInsights)
		if sidebarTailFixedRows+len(ir)+len(sr) <= maxRows {
			break
		}
		intCan := len(integrations) > 0 && shownIntegrations > 0
		insCan := len(insights) > 0 && shownInsights > 0
		if !intCan && !insCan {
			break
		}
		if len(ir) >= len(sr) && intCan {
			shownIntegrations--
			continue
		}
		if insCan {
			shownInsights--
			continue
		}
		if intCan {
			shownIntegrations--
			continue
		}
		break
	}

	lines := make([]string, 0, sidebarTailFixedRows+len(ir)+len(sr))
	lines = append(lines, "")
	lines = append(lines, sidebarSimpleRow("ACTIVE INTEGRATIONS", pal.Notice.Bold(true), inner))
	lines = append(lines, ir...)
	lines = append(lines, "")
	lines = append(lines, sidebarSimpleRow("INSIGHTS", pal.Notice.Bold(true), inner))
	lines = append(lines, sr...)
	if len(lines) > maxRows && maxRows > 0 {
		lines = lines[:maxRows]
	}
	return lines
}

// sidebarSimpleRow renders one padded rail row with a leading margin.
func sidebarSimpleRow(text string, style sidebarStyler, width int) string {
	return " " + style.Render(fitSidebarText(text, width))
}

// sidebarActionRow renders one expandable row and optionally a right-aligned
// retry glyph. retryCol is the sidebar-local column of the glyph, or -1 when
// the row has no retry action, so the caller can keep toggle and retry hit
// boxes disjoint.
func sidebarActionRow(text string, style sidebarStyler, pal *Palette, width int, retry bool) (string, int) {
	retry = retry && width >= 6
	budget := width
	if retry {
		budget = width - 2
	}
	left := fitSidebarText(text, budget)
	if !retry {
		return " " + style.Render(left), -1
	}
	retryCol := 1 + budget + 1
	return " " + padCells(style.Render(left), budget) + " " + pal.Warning.Render(sidebarRetryGlyph), retryCol
}

// fitSidebarText collapses whitespace to one line and bounds it to width cells
// at a word boundary with an ellipsis. Sidebar text is plain before styling.
func fitSidebarText(text string, width int) string {
	text = sanitizeInline(text)
	text = strings.Join(strings.Fields(text), " ")
	return truncateWordsToWidth(text, width)
}

// wrapDetailText wraps the full runtime text for expanded inspection. It keeps
// paragraph breaks as separate wrapped blocks and never truncates the text by
// itself; the caller bounds the result to the TASK viewport.
func wrapDetailText(text string, width, indent int) []string {
	if width <= 0 {
		return nil
	}
	if indent < 0 {
		indent = 0
	}
	if indent > width-1 {
		indent = width - 1
	}
	text = ansi.Strip(sanitizeBlock(text))
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	prefix := strings.Repeat(" ", indent)
	var out []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.Join(strings.Fields(raw), " ")
		if line == "" {
			continue
		}
		out = append(out, wrapHanging(prefix, line, width, indent)...)
	}
	return out
}

// fitDetailRows bounds expanded detail lines to maxRows. When the detail is
// longer than the viewport, the last row names how many lines were withheld,
// so the user knows to widen the terminal rather than assuming completeness.
func fitDetailRows(lines []string, maxRows, indent, width int) []string {
	if len(lines) == 0 || maxRows <= 0 {
		return nil
	}
	if len(lines) <= maxRows {
		return append([]string(nil), lines...)
	}
	if maxRows == 1 {
		return []string{truncateWordsToWidth(strings.Repeat(" ", indent)+"…", width)}
	}
	out := append([]string(nil), lines[:maxRows-1]...)
	remaining := len(lines) - (maxRows - 1)
	marker := strings.Repeat(" ", indent) + "… +" + formatTaskCount(remaining) + " more lines"
	out = append(out, truncateWordsToWidth(marker, width))
	return out
}

// taskExpansionContextLines returns failure or review context to show under an
// expanded objective/todo. These lines are on-demand detail: the sidebar's
// always-visible insights section keeps the permanent summary.
func taskExpansionContextLines(task *TaskProjection) []string {
	if task == nil {
		return nil
	}
	var out []string
	blockedEnv := taskStatusBlockedEnvironment(task.Status)
	if review := strings.TrimSpace(task.ReviewReason); review != "" &&
		(strings.EqualFold(strings.TrimSpace(task.Status), "NEEDS_REVIEW") || blockedEnv) {
		review = sanitizeReviewReason(review)
		if blockedEnv {
			out = append(out, "blocked environment: "+review)
		} else {
			out = append(out, "review: "+review)
		}
	}
	if conclusion := task.Conclusion; conclusion != nil &&
		(strings.EqualFold(strings.TrimSpace(task.Status), "NEEDS_REVIEW") || blockedEnv) {
		text := "conclusion: " + conclusion.Label()
		if summary := strings.TrimSpace(sanitizeConclusionSummary(*conclusion)); summary != "" {
			text += " — " + summary
		}
		out = append(out, text)
	}
	if errText := strings.TrimSpace(task.Err); errText != "" {
		out = append(out, "error: "+errText)
	}
	if warning := strings.TrimSpace(task.Warning); warning != "" {
		out = append(out, "warning: "+warning)
	}
	if recovery := strings.TrimSpace(task.Recovery); recovery != "" {
		out = append(out, "recovery: "+recovery)
	}
	if len(out) == 0 && taskRetryActionable(task, false) {
		if status := taskStatusWord(task.Status); status != "" {
			out = append(out, "status: "+status)
		}
	}
	return out
}

// taskRetryActionable reports whether the task row offers the dedicated retry
// trigger. A terminal task has already left the rail; a RUNNING task with no
// active turn is stalled at its current step and is retryable. FAILED is
// included for direct callers even though the rail closes terminal history.
func taskRetryActionable(task *TaskProjection, busy bool) bool {
	if task == nil {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(task.Status)) {
	case "NEEDS_REVIEW", "BLOCKED_ENV", "PAUSED", "FAILED", "BLOCKED", "STALLED":
		return true
	case "RUNNING":
		return !busy
	default:
		return false
	}
}

// taskItemRetryActionable reports whether a todo row offers its own retry
// trigger. Done work is never retried; non-done work inherits the task's
// actionable lifecycle (a failed/reviewed/paused/stalled task).
func taskItemRetryActionable(task *TaskProjection, item TaskItem, busy bool) bool {
	if task == nil || strings.EqualFold(strings.TrimSpace(item.State), taskStateDone) {
		return false
	}
	return taskRetryActionable(task, busy)
}

// sidebarTaskSummary names lifecycle and progress once. The objective is the
// previous row, so it is deliberately not repeated here.
func sidebarTaskSummary(task *TaskProjection) string {
	parts := []string{}
	if task == nil {
		return ""
	}
	if status := taskStatusWord(task.Status); status != "" {
		parts = append(parts, status)
	}
	if progress := taskProgressLabel(task); progress != "" {
		parts = append(parts, progress)
	}
	if state := strings.ToUpper(sanitizeInline(strings.TrimSpace(task.ObjectiveState))); state != "" && state != "ACTIVE" {
		parts = append(parts, strings.ToLower(state))
	}
	return strings.Join(parts, " · ")
}

// taskStatusWord normalizes the producer's lifecycle word for compact chrome.
func taskStatusWord(status string) string {
	return strings.ToLower(sanitizeInline(strings.TrimSpace(status)))
}

// taskProgressLabel reports completed and active counts without inventing a
// denominator when the producer supplied no todos.
func taskProgressLabel(task *TaskProjection) string {
	if task == nil || len(task.Items) == 0 {
		return ""
	}
	done, active := 0, 0
	for _, item := range task.Items {
		switch item.State {
		case taskStateDone:
			done++
		case taskStateActive:
			active++
		}
	}
	label := fmt.Sprintf("%d/%d done", done, len(task.Items))
	if active > 0 {
		label += fmt.Sprintf(" · %d active", active)
	}
	return label
}

// taskFocusLabel names the one in-progress todo. The list below already shows
// it; this is only for the single-row sticky header, where there is no list.
func taskFocusLabel(task *TaskProjection) string {
	if task == nil {
		return ""
	}
	for _, item := range task.Items {
		if item.State == taskStateActive {
			return sanitizeInline(item.Label)
		}
	}
	return ""
}

// sidebarIntegrationLine keeps kind, name, and truthful state on one row.
func sidebarIntegrationLine(item IntegrationStatus) string {
	marker := "○"
	if item.Active {
		marker = "●"
	}
	if item.Error != "" || strings.EqualFold(integrationState(item), "error") {
		marker = "!"
	}
	kind := strings.ToUpper(string(item.Kind))
	if kind == "" {
		kind = "INTEGRATION"
	}
	parts := []string{kind}
	if name := strings.TrimSpace(item.Name); name != "" {
		parts = append(parts, name)
	}
	state := integrationState(item)
	if state == "" {
		if item.Active {
			state = "active"
		} else {
			state = "configured"
		}
	}
	parts = append(parts, state)
	line := marker + " " + strings.Join(parts, " · ")
	if item.Error != "" {
		line += " · " + item.Error
	} else if item.Detail != "" {
		line += " · " + item.Detail
	}
	return line
}

// integrationState resolves the canonical lifecycle word, accepting the
// Status alias used by direct callers.
func integrationState(item IntegrationStatus) string {
	if state := strings.TrimSpace(item.State); state != "" {
		return state
	}
	return strings.TrimSpace(item.Status)
}

func sidebarIntegrationStyle(item IntegrationStatus, pal *Palette) sidebarStyler {
	if item.Error != "" || strings.EqualFold(integrationState(item), "error") {
		return pal.ToolError
	}
	if item.Active {
		return pal.ToolDone
	}
	return pal.Status
}

// sidebarInsights returns the task facts the tracker does not already show.
// Tokens, context, path, branch, session, and authority are intentionally
// absent: the global footer and composer prefix own them.
func sidebarInsights(task *TaskProjection) []string {
	if task == nil {
		return nil
	}
	var out []string
	if advisory := strings.TrimSpace(task.SpecAdvisory); advisory != "" {
		out = append(out, "spec advisory: "+sanitizeInline(advisory))
	}
	if review := strings.TrimSpace(task.ReviewReason); review != "" &&
		(strings.EqualFold(strings.TrimSpace(task.Status), "NEEDS_REVIEW") || taskStatusBlockedEnvironment(task.Status)) {
		review = sanitizeReviewReason(review)
		if taskStatusBlockedEnvironment(task.Status) {
			out = append(out, "environment: "+sanitizeInline(review))
		} else {
			out = append(out, "review: "+sanitizeInline(review))
		}
	}
	if recovery := strings.TrimSpace(task.Recovery); recovery != "" {
		out = append(out, "recovery: "+sanitizeInline(recovery))
	}
	if warning := strings.TrimSpace(task.Warning); warning != "" {
		out = append(out, "continuity: "+sanitizeInline(warning))
	}
	if errText := strings.TrimSpace(task.Err); errText != "" {
		out = append(out, "checkpoint: "+sanitizeInline(errText))
	}
	if id := shortTaskID(strings.TrimSpace(task.ID)); id != "" {
		out = append(out, "task: "+id)
	}
	return out
}
