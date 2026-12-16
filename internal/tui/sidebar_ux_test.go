package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Summary projection is deterministic, human-readable, and derived without
// mutating the full runtime payload used by planning and audit.
func TestTaskSummaryProjectionIsDeterministicAndPreservesRuntimeText(t *testing.T) {
	objective := "# Repair the parser\n\nThe parser drops nested blocks in the preview.\n\n- keep legacy syntax working"
	projection := TaskProjection{ID: "t1", Status: "RUNNING", Objective: objective}
	first := projection.Summary()
	if first != "Repair the parser" {
		t.Fatalf("objective summary = %q, want the heading text", first)
	}
	if projection.Summary() != first {
		t.Fatal("objective summary is not deterministic")
	}
	if projection.Objective != objective {
		t.Fatalf("summary mutated the runtime objective: %q", projection.Objective)
	}

	itemLabel := "- [ ] **Rewrite** index.html (editorial, evidence-led, responsive, accessible)\n\nMore detail that belongs in the runtime todo."
	item := TaskItem{State: taskStateActive, Label: itemLabel}
	firstItem := item.Summary()
	if firstItem != "Rewrite index.html" {
		t.Fatalf("todo summary = %q, want the action without the hidden parenthetical", firstItem)
	}
	if item.Summary() != firstItem {
		t.Fatal("todo summary is not deterministic")
	}
	if item.Label != itemLabel {
		t.Fatalf("summary mutated the runtime todo label: %q", item.Label)
	}

	long := strings.Repeat("alpha beta gamma delta ", 20)
	bounded := truncateWordsToWidth(long, 40)
	if CellWidth(bounded) > 40 {
		t.Fatalf("bounded summary = %q (%d cells), want <= 40", bounded, CellWidth(bounded))
	}
	if !strings.HasSuffix(bounded, "…") {
		t.Fatalf("bounded summary = %q, want an ellipsis", bounded)
	}
	// The ellipsis must land after a whole word rather than inside one.
	before := strings.TrimSuffix(bounded, "…")
	if before != strings.TrimSpace(before) {
		t.Fatalf("bounded summary kept trailing space: %q", bounded)
	}
	trimmed := strings.TrimSpace(long)
	if !strings.HasPrefix(trimmed, before) {
		t.Fatalf("bounded summary %q is not a prefix of the source", bounded)
	}
	if len(trimmed) > len(before) && trimmed[len(before)] != ' ' && trimmed[len(before)] != '\t' {
		t.Fatalf("bounded summary %q cut inside a word", bounded)
	}
}

// Fullscreen sidebar rows stay one line each by default, hiding multi-paragraph
// objectives and verbose todo details until the user asks for them.
func TestFullscreenSidebarDefaultsToSingleLineSummaries(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 140, Height: 32})
	fullObjective := "# Repair the parser\n\nComplete parser objective paragraph with many implementation details that must not fill the rail."
	itemLabel := "Review every generated parser fixture for nested block regressions and update snapshots"
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: fullObjective,
		Items: []TaskItem{
			{State: taskStateDone, Label: "Map the parser grammar (full audit details pending)"},
			{State: taskStateActive, Label: itemLabel},
		},
	}})
	layout := ComputeWorkspaceLayout(s)
	if !layout.Sidebar {
		t.Fatalf("layout = %+v, want the fullscreen sidebar", layout)
	}
	rail := ansi.Strip(renderWorkspaceSidebar(s, PaletteFor(s.Theme), layout))
	lines := strings.Split(rail, "\n")
	if len(lines) != layout.Height-layout.HeaderLines {
		t.Fatalf("rail rows = %d, want %d", len(lines), layout.Height-layout.HeaderLines)
	}
	if strings.Contains(rail, "Complete parser objective paragraph") {
		t.Fatalf("default rail dumped the full multi-paragraph objective:\n%s", rail)
	}
	if strings.Contains(rail, "nested block regressions") {
		t.Fatalf("default rail dumped the full verbose todo:\n%s", rail)
	}
	summaryRows := 0
	for _, line := range lines {
		if strings.Contains(line, "Repair the parser") {
			summaryRows++
		}
	}
	if summaryRows != 1 {
		t.Fatalf("objective summary occupied %d rows, want 1:\n%s", summaryRows, rail)
	}
	itemRows := 0
	for _, line := range lines {
		if strings.Contains(line, "Review every generated") {
			itemRows++
		}
	}
	if itemRows != 1 {
		t.Fatalf("todo summary occupied %d rows, want 1:\n%s", itemRows, rail)
	}
	if !strings.Contains(rail, "…") {
		t.Fatalf("narrow todo summary should end in a safe ellipsis:\n%s", rail)
	}
}

// Mouse expansion/collapse targets the clicked row, reveals the full runtime
// text wrapped inside the rail, and collapses back without touching lower
// sections.
func TestSidebarMouseClickExpandsAndCollapsesFullDetails(t *testing.T) {
	p := newSidebarMouseProgram(t)
	fullObjective := "# Repair the parser\n\nRuntime paragraph: replace the recursive descent fallback and verify the nested block path."
	itemLabel := "Rewrite parser fixture expectations for nested block diagnostics and incremental recovery"
	p.state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "PAUSED", Objective: fullObjective,
		Items: []TaskItem{{State: taskStateActive, Label: itemLabel}},
	}})
	layout := ComputeWorkspaceLayout(p.state)
	if !layout.Sidebar {
		t.Fatalf("layout = %+v, want the sidebar", layout)
	}

	x, y := sidebarCellFor(t, p.state, layout, "Rewrite parser fixture")
	p.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
	if p.state.TaskRailExpandedItems != 1 {
		t.Fatalf("expanded bits = %b, want todo 0 expanded", p.state.TaskRailExpandedItems)
	}
	rail := sidebarPlain(p.state)
	flat := strings.Join(strings.Fields(rail), " ")
	if !strings.Contains(flat, itemLabel) {
		t.Fatalf("expanded todo did not reveal the full runtime label:\n%s", rail)
	}
	if !strings.Contains(rail, "ACTIVE INTEGRATIONS") || !strings.Contains(rail, "INSIGHTS") {
		t.Fatalf("expanded todo displaced the tail sections:\n%s", rail)
	}

	// The summary header row stays at the same position; clicking it again
	// collapses the item cleanly.
	x, y = sidebarCellFor(t, p.state, layout, "Rewrite parser fixture")
	p.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
	if p.state.TaskRailExpandedItems != 0 {
		t.Fatalf("expanded bits = %b, want collapsed", p.state.TaskRailExpandedItems)
	}
	if got := sidebarPlain(p.state); strings.Contains(got, "incremental") {
		t.Fatalf("collapsed todo still rendered the full label:\n%s", got)
	}

	x, y = sidebarCellFor(t, p.state, layout, "Repair the parser")
	p.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
	if !p.state.TaskRailObjectiveExpanded {
		t.Fatal("objective click did not expand the full objective")
	}
	rail = sidebarPlain(p.state)
	if !strings.Contains(strings.Join(strings.Fields(rail), " "), "recursive descent fallback") {
		t.Fatalf("expanded objective did not reveal the full runtime text:\n%s", rail)
	}
	x, y = sidebarCellFor(t, p.state, layout, "Repair the parser")
	p.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
	if p.state.TaskRailObjectiveExpanded {
		t.Fatal("objective click did not collapse")
	}
}

// Hovering an item previews its full details; leaving the rail collapses the
// preview so expansion remains on-demand and transient.
func TestSidebarMouseHoverPreviewsAndCollapsesDetails(t *testing.T) {
	p := newSidebarMouseProgram(t)
	itemLabel := "Rewrite parser fixture expectations for nested block diagnostics"
	p.state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "PAUSED", Objective: "prove the parser",
		Items: []TaskItem{{State: taskStateActive, Label: itemLabel}},
	}})
	layout := ComputeWorkspaceLayout(p.state)
	x, y := sidebarCellFor(t, p.state, layout, "Rewrite parser fixture")
	p.Update(tea.MouseMsg{Button: tea.MouseButtonNone, Action: tea.MouseActionMotion, X: x, Y: y})
	if p.state.TaskHoverItem != 1 {
		t.Fatalf("hover item = %d, want item 0 hovered", p.state.TaskHoverItem)
	}
	if flat := strings.Join(strings.Fields(sidebarPlain(p.state)), " "); !strings.Contains(flat, itemLabel) {
		t.Fatalf("hover did not reveal the full todo text:\n%s", sidebarPlain(p.state))
	}
	p.Update(tea.MouseMsg{Button: tea.MouseButtonNone, Action: tea.MouseActionMotion, X: 1, Y: y})
	if p.state.TaskHoverItem != 0 {
		t.Fatalf("hover item = %d after leaving sidebar, want cleared", p.state.TaskHoverItem)
	}
	if got := sidebarPlain(p.state); strings.Contains(got, "nested block diagnostics") {
		t.Fatalf("hover preview stayed open after leaving the sidebar:\n%s", got)
	}
}

// The retry glyph has its own hit box: clicking the item text only expands,
// while clicking the glyph invokes retry without toggling expansion.
func TestSidebarRetryTriggerIsSeparateFromExpansionHitBox(t *testing.T) {
	p := newSidebarMouseProgram(t)
	p.state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "NEEDS_REVIEW", Objective: "prove the parser",
		ReviewReason: "targeted tests did not run",
		Items:        []TaskItem{{State: taskStateActive, Label: "run the parser suite"}},
	}})
	layout := ComputeWorkspaceLayout(p.state)
	rail := ansi.Strip(renderWorkspaceSidebar(p.state, PaletteFor(p.state.Theme), layout))

	// Click item text: expands, never retries.
	x, y := sidebarCellFor(t, p.state, layout, "run the parser suite")
	p.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
	if p.state.TaskRailExpandedItems&1 == 0 {
		t.Fatal("clicking item text did not expand the todo")
	}
	if noticesContain(p.state, "nothing to retry") {
		t.Fatal("clicking item text accidentally triggered retry")
	}

	// Collapse again through the text row.
	x, y = sidebarCellFor(t, p.state, layout, "run the parser suite")
	p.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
	if p.state.TaskRailExpandedItems&1 != 0 {
		t.Fatal("second text click did not collapse the todo")
	}

	// Click the dedicated retry glyph on the item row.
	itemLine := -1
	for i, line := range strings.Split(rail, "\n") {
		if strings.Contains(line, "run the parser suite") && strings.Contains(line, sidebarRetryGlyph) {
			itemLine = i
			break
		}
	}
	if itemLine < 0 {
		t.Fatalf("item row has no dedicated retry glyph:\n%s", rail)
	}
	line := strings.Split(rail, "\n")[itemLine]
	glyphCol := strings.Index(line, sidebarRetryGlyph)
	if glyphCol < 0 {
		t.Fatalf("item row lost retry glyph: %q", line)
	}
	rx := layout.MainWidth + 1 + CellWidth(line[:glyphCol])
	ry := layout.HeaderLines + itemLine
	expandedBefore := p.state.TaskRailExpandedItems
	p.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: rx, Y: ry})
	if p.state.TaskRailExpandedItems != expandedBefore {
		t.Fatalf("retry glyph changed expansion: before=%b after=%b", expandedBefore, p.state.TaskRailExpandedItems)
	}
	if !noticesContain(p.state, "nothing to retry") {
		t.Fatalf("retry glyph did not invoke the retry action:\n%s", ansi.Strip(p.View()))
	}
}

// Lower sections are pinned to their own rows: expanding long task/todo text
// never moves, clips, or overwrites ACTIVE INTEGRATIONS or INSIGHTS, and the
// expanded text is gracefully bounded inside the TASK viewport.
func TestSidebarTailHasStrictHeightIsolationUnderExpandedTask(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 140, Height: 24})
	s.Apply(IntegrationsUpdated{Items: []IntegrationStatus{
		{Kind: IntegrationMCP, Name: "github", State: "connected", Active: true},
		{Kind: IntegrationLSP, Name: "gopls", State: "ready", Active: true},
		{Kind: IntegrationMCP, Name: "browser", State: "configured"},
		{Kind: IntegrationLSP, Name: "bashls", State: "configured"},
	}})
	longObjective := "# Repair the parser\n\n" + strings.Repeat("full objective detail sentence with many words ", 14)
	longItem := strings.Repeat("rewrite the generated parser fixture detail and update the snapshot ", 12)
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "NEEDS_REVIEW", Objective: longObjective,
		ReviewReason: "targeted tests did not run",
		Warning:      "bounded log record was withheld",
		Items: []TaskItem{
			{State: taskStateDone, Label: "map the parser flow"},
			{State: taskStateActive, Label: longItem},
		},
	}})
	layout := ComputeWorkspaceLayout(s)
	if !layout.Sidebar {
		t.Fatalf("layout = %+v, want the sidebar", layout)
	}
	height := layout.Height - layout.HeaderLines
	baseline := strings.Split(ansi.Strip(renderWorkspaceSidebar(s, PaletteFor(s.Theme), layout)), "\n")
	if len(baseline) != height {
		t.Fatalf("baseline rail rows = %d, want %d", len(baseline), height)
	}
	tailStart := -1
	for i, line := range baseline {
		if strings.Contains(line, "ACTIVE INTEGRATIONS") {
			tailStart = i - 1
			break
		}
	}
	if tailStart < 0 {
		t.Fatalf("baseline rail lost ACTIVE INTEGRATIONS:\n%s", strings.Join(baseline, "\n"))
	}
	baselineTail := strings.Join(baseline[tailStart:], "\n")
	for _, want := range []string{"ACTIVE INTEGRATIONS", "● MCP · github · connected", "INSIGHTS", "review: targeted tests did not run"} {
		if !strings.Contains(baselineTail, want) {
			t.Fatalf("baseline tail lost %q:\n%s", want, baselineTail)
		}
	}

	s.Apply(TaskSidebarToggled{Item: -1})
	s.Apply(TaskSidebarToggled{Item: 1})
	expanded := strings.Split(ansi.Strip(renderWorkspaceSidebar(s, PaletteFor(s.Theme), layout)), "\n")
	if len(expanded) != height {
		t.Fatalf("expanded rail rows = %d, want %d", len(expanded), height)
	}
	expandedTail := strings.Join(expanded[tailStart:], "\n")
	if expandedTail != baselineTail {
		t.Fatalf("expanding TASK displaced or clipped the tail:\nbaseline:\n%s\nexpanded:\n%s", baselineTail, expandedTail)
	}
	taskRegion := strings.Join(expanded[:tailStart], "\n")
	if !strings.Contains(taskRegion, "more lines") {
		t.Fatalf("exceptionally long expanded detail was not truncated with a marker:\n%s", taskRegion)
	}
	if strings.Contains(taskRegion, "ACTIVE INTEGRATIONS") {
		t.Fatalf("TASK content bled into the tail region:\n%s", taskRegion)
	}
}

func newSidebarMouseProgram(t *testing.T) *Program {
	t.Helper()
	p := NewProgram(nil, "test", 0, WithMouseReporting())
	p.state.Apply(TerminalResized{Width: 140, Height: 32})
	return p
}

// sidebarPlain renders the painted rail as plain text, matching the right
// column the frame composer places beside the transcript.
func sidebarPlain(state State) string {
	layout := ComputeWorkspaceLayout(state)
	return ansi.Strip(renderWorkspaceSidebar(state, PaletteFor(state.Theme), layout))
}

// sidebarCellFor resolves a target substring to the terminal cell of its first
// occurrence in the painted rail.
func sidebarCellFor(t *testing.T, state State, layout Layout, needle string) (int, int) {
	t.Helper()
	rail := ansi.Strip(renderWorkspaceSidebar(state, PaletteFor(state.Theme), layout))
	for row, line := range strings.Split(rail, "\n") {
		if idx := strings.Index(line, needle); idx >= 0 {
			return layout.MainWidth + 1 + CellWidth(line[:idx]), layout.HeaderLines + row
		}
	}
	t.Fatalf("sidebar target %q not found:\n%s", needle, rail)
	return 0, 0
}

func noticesContain(state State, needle string) bool {
	for i := len(state.Entries) - 1; i >= 0; i-- {
		if state.Entries[i].Kind == EntryNotice && strings.Contains(state.Entries[i].Notice, needle) {
			return true
		}
	}
	return false
}
