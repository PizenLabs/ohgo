package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// The wide canvas is a real split: the transcript gets a narrower column and
// the rail stays inside the requested 25–30% band. Narrow/medium terminals do
// not crush the conversation; they reserve one sticky task row instead.
func TestWorkspaceLayoutSplitsWideAndFallsBackToStickyTask(t *testing.T) {
	task := TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "ship the parser",
		Items: []TaskItem{{State: taskStateActive, Label: "wire the lexer"}},
	}
	wide := New()
	wide.Apply(TerminalResized{Width: 140, Height: 40})
	wide.Apply(TaskProjected{Projection: task})
	layout := ComputeWorkspaceLayout(wide)
	if !layout.Sidebar || layout.TaskLines != 0 {
		t.Fatalf("wide layout = sidebar:%v taskRows:%d, want the split rail", layout.Sidebar, layout.TaskLines)
	}
	if pct := layout.SidebarWidth * 100 / layout.Width; pct < 25 || pct > 30 {
		t.Fatalf("sidebar = %d/%d = %d%%, want the 25–30%% band", layout.SidebarWidth, layout.Width, pct)
	}
	if layout.ContentWidth >= ComputeLayout(wide).ContentWidth {
		t.Fatalf("split content width = %d, want narrower than the full canvas", layout.ContentWidth)
	}

	narrow := New()
	narrow.Apply(TerminalResized{Width: 80, Height: 30})
	narrow.Apply(TaskProjected{Projection: task})
	narrowLayout := ComputeWorkspaceLayout(narrow)
	if narrowLayout.Sidebar || narrowLayout.TaskLines < 2 || !narrowLayout.TaskTracker {
		t.Fatalf("medium layout = sidebar:%v taskRows:%d tracker:%v, want the pinned task area",
			narrowLayout.Sidebar, narrowLayout.TaskLines, narrowLayout.TaskTracker)
	}
}

// The rail is transient chrome, not the default canvas. Idle sessions and
// terminal tasks keep the full-width transcript, even when integrations are
// available; a completed task settles back into history instead of pinning a
// panel beside every later turn.
func TestWorkspaceRailOnlyExistsWhileTaskIsOpen(t *testing.T) {
	integrations := IntegrationsUpdated{Items: []IntegrationStatus{
		{Kind: IntegrationMCP, Name: "github", State: "connected", Active: true},
	}}
	assertNoRail := func(t *testing.T, state State) {
		t.Helper()
		layout := ComputeWorkspaceLayout(state)
		if layout.Sidebar || layout.TaskLines != 0 || layout.TaskTracker {
			t.Fatalf("layout = sidebar:%v taskRows:%d tracker:%v, want no rail",
				layout.Sidebar, layout.TaskLines, layout.TaskTracker)
		}
		if layout.MainWidth != state.Width || layout.ContentWidth != ComputeLayout(state).ContentWidth {
			t.Fatalf("main = %d/%d, want the full-width transcript", layout.MainWidth, state.Width)
		}
		out := ansi.Strip(Render(state))
		for _, heading := range []string{"TASK", "ACTIVE INTEGRATIONS", "INSIGHTS"} {
			if strings.Contains(out, heading) {
				t.Fatalf("hidden rail still rendered %q:\n%s", heading, out)
			}
		}
	}

	idle := New()
	idle.Apply(TerminalResized{Width: 140, Height: 40})
	idle.Apply(integrations)
	assertNoRail(t, idle)

	done := New()
	done.Apply(TerminalResized{Width: 140, Height: 40})
	done.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "prove the parser",
		Items: []TaskItem{{State: taskStateActive, Label: "run the suite"}},
	}})
	done.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "COMPLETED", Objective: "prove the parser",
		Items: []TaskItem{{State: taskStateDone, Label: "run the suite"}},
	}})
	done.Apply(integrations)
	assertNoRail(t, done)

	// Narrow tiers follow the same lifecycle: the sticky fallback is not a
	// permanent row under the title bar either.
	narrowDone := done
	narrowDone.Apply(TerminalResized{Width: 80, Height: 24})
	assertNoRail(t, narrowDone)

	// The completed projection is no longer pinned, but it remains history:
	// the transcript owns it again after the rail releases the fact.
	if out := ansi.Strip(Render(done)); !strings.Contains(out, "prove the parser") {
		t.Fatalf("completed task vanished from history:\n%s", out)
	}
}

// A task without a todo plan is still a normal question even though the task
// layer records an objective. The rail must not take over the canvas until the
// execution request has produced an actual todo plan.
func TestWorkspaceRailRequiresTodoPlan(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 140, Height: 40})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "explain the module",
	}})
	layout := ComputeWorkspaceLayout(s)
	if layout.Sidebar || layout.TaskLines != 0 || layout.TaskTracker {
		t.Fatalf("question layout = sidebar:%v taskRows:%d tracker:%v, want the normal transcript",
			layout.Sidebar, layout.TaskLines, layout.TaskTracker)
	}
	out := ansi.Strip(Render(s))
	if strings.Contains(out, "ACTIVE INTEGRATIONS") || strings.Contains(out, "INSIGHTS") {
		t.Fatalf("a question opened the task rail:\n%s", out)
	}
	if !strings.Contains(out, "explain the module") {
		t.Fatalf("the task projection vanished from the transcript:\n%s", out)
	}

	// A plan keeps the rail while the task is open, even after its last todo is
	// done: the final answer still belongs to the task, and releasing the rail
	// there would move the projection back into scrolling history mid-turn.
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "explain the module",
		Items: []TaskItem{{State: taskStateDone, Label: "read go.mod"}},
	}})
	if layout := ComputeWorkspaceLayout(s); !layout.Sidebar || !layout.TaskTracker {
		t.Fatalf("layout = sidebar:%v tracker:%v, want the rail while the finished plan is still open",
			layout.Sidebar, layout.TaskTracker)
	}

	// The terminal transition releases it: the completed projection belongs to
	// history, not to the next turn.
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "COMPLETED", Objective: "explain the module",
		Items: []TaskItem{{State: taskStateDone, Label: "read go.mod"}},
	}})
	if layout := ComputeWorkspaceLayout(s); layout.Sidebar || layout.TaskTracker {
		t.Fatalf("layout = sidebar:%v tracker:%v, want no rail for a completed task", layout.Sidebar, layout.TaskTracker)
	}

	// A new open plan brings it back.
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t2", Status: "RUNNING", Objective: "explain the module",
		Items: []TaskItem{{State: taskStateActive, Label: "read go.mod"}},
	}})
	if layout := ComputeWorkspaceLayout(s); !layout.Sidebar {
		t.Fatalf("layout = %+v, want the rail after the todo plan appeared", layout)
	}
}

// The sidebar owns the task projection on wide terminals. The transcript must
// not print the same objective or todo rows a second time, and the right rail
// must not repeat the global footer's tokens, path, branch, or session.
func TestSidebarOwnsTaskAndExcludesFooterFacts(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 140, Height: 40})
	s.Status.UsageText = "1.2k tok · $0.02"
	s.Status.Cwd = "/work/root"
	s.Status.GitBranch = "feature/rail"
	s.Status.Session = "#9"
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "NEEDS_REVIEW", Objective: "ship the parser",
		ReviewReason: "targeted tests did not run",
		Items: []TaskItem{
			{State: taskStateDone, Label: "wire the lexer"},
			{State: taskStateActive, Label: "run the parser suite"},
		},
	}})
	s.Apply(IntegrationsUpdated{Items: []IntegrationStatus{
		{Kind: IntegrationMCP, Name: "github", State: "connected", Active: true, Detail: "local · 3 capabilities"},
		{Kind: IntegrationLSP, Name: "gopls", State: "ready", Active: true, Detail: "go"},
	}})

	out := ansi.Strip(Render(s))
	for _, heading := range []string{"TASK", "INTEGRATIONS", "INSIGHTS"} {
		if !strings.Contains(out, heading) {
			t.Errorf("sidebar lost %q:\n%s", heading, out)
		}
	}
	if got := strings.Count(out, "ship the parser"); got != 1 {
		t.Fatalf("task objective appeared %d times, want only the sidebar copy:\n%s", got, out)
	}
	if got := strings.Count(out, "wire the lexer"); got != 1 {
		t.Fatalf("todo appeared %d times, want only the sidebar copy:\n%s", got, out)
	}
	for _, want := range []string{"● MCP · github · connected", "● LSP · gopls · ready", "review: targeted tests did not run"} {
		if !strings.Contains(out, want) {
			t.Errorf("sidebar missing %q:\n%s", want, out)
		}
	}

	// The right column is everything after the last divider on each body row.
	for _, line := range strings.Split(out, "\n") {
		idx := strings.LastIndex(line, "│")
		if idx < 0 {
			continue
		}
		rail := line[idx+1:]
		for _, forbidden := range []string{"1.2k tok", "feature/rail", "#9", "/work/root"} {
			if strings.Contains(rail, forbidden) {
				t.Errorf("sidebar repeated footer fact %q: %q", forbidden, rail)
			}
		}
	}
}

// At 200 columns the proportional rail would reach 56 cells; the ceiling keeps
// it from becoming a second conversation. Default todo rows stay on one
// summarized line, and expanding one reveals the full label wrapped with a
// hanging indent inside the rail.
func TestUltrawideSidebarStaysCappedAndExpandsTodo(t *testing.T) {
	const label = "Rewrite index.html (editorial, evidence-led, responsive, accessible)"
	s := New()
	s.Apply(TerminalResized{Width: 200, Height: 36})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "redesign this website help me",
		Items: []TaskItem{
			{State: taskStateDone, Label: "Read script.js and remaining index.html"},
			{State: taskStateActive, Label: label},
			{State: taskStatePending, Label: "Verify live at desktop + mobile"},
		},
	}})
	layout := ComputeWorkspaceLayout(s)
	if layout.SidebarWidth != 52 {
		t.Fatalf("200-col sidebar width = %d, want the 52-cell ceiling", layout.SidebarWidth)
	}
	if layout.MainWidth < 140 {
		t.Fatalf("200-col main width = %d, want the conversation to keep the extra space", layout.MainWidth)
	}
	rail := ansi.Strip(renderWorkspaceSidebar(s, PaletteFor(s.Theme), layout))
	lines := strings.Split(rail, "\n")
	for i, line := range lines {
		if got := CellWidth(line); got > layout.SidebarWidth {
			t.Fatalf("rail row %d is %d cells, want <= %d: %q", i, got, layout.SidebarWidth, line)
		}
	}
	compact := strings.Join(strings.Fields(rail), " ")
	if !strings.Contains(compact, "Rewrite index.html") {
		t.Fatalf("200-col rail lost the compact todo summary:\n%s", rail)
	}
	if strings.Contains(compact, "editorial") {
		t.Fatalf("200-col rail dumped the hidden todo detail by default:\n%s", rail)
	}

	s.Apply(TaskSidebarToggled{Item: 1})
	rail = ansi.Strip(renderWorkspaceSidebar(s, PaletteFor(s.Theme), layout))
	lines = strings.Split(rail, "\n")
	for i, line := range lines {
		if got := CellWidth(line); got > layout.SidebarWidth {
			t.Fatalf("expanded rail row %d is %d cells, want <= %d: %q", i, got, layout.SidebarWidth, line)
		}
	}
	flat := strings.Join(strings.Fields(rail), " ")
	if !strings.Contains(flat, label) {
		t.Fatalf("expanded 200-col rail lost the full label text:\n%s", rail)
	}
	firstIdx := -1
	for i, line := range lines {
		if strings.Contains(line, "Rewrite index.html") {
			firstIdx = i
			break
		}
	}
	if firstIdx < 0 || firstIdx+1 >= len(lines) {
		t.Fatalf("expanded rail did not wrap the full label:\n%s", rail)
	}
	if strings.Contains(lines[firstIdx], label) {
		t.Fatalf("expanded rail fit the full label on one line, fixture too short: %q", lines[firstIdx])
	}
	if !strings.HasPrefix(lines[firstIdx+1], "    ") {
		t.Fatalf("expanded continuation %q lacks the hanging indent", lines[firstIdx+1])
	}
}

// A detailed todo label stays one summarized line by default; expanding it
// wraps the full text under a hanging indent so the plan remains readable in
// the narrow rail without ellipsizing the revealed description.
func TestSidebarTaskLabelsExpandWithHangingIndent(t *testing.T) {
	const label = "Rewrite styles.css (quiet tokens, no neon/effects)"
	s := New()
	s.Apply(TerminalResized{Width: 120, Height: 28})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "redesign this website help me",
		Items: []TaskItem{
			{State: taskStateDone, Label: "Read script.js and remaining index.html"},
			{State: taskStateActive, Label: label},
			{State: taskStatePending, Label: "Verify live at desktop + mobile"},
		},
	}})
	layout := ComputeWorkspaceLayout(s)
	if !layout.Sidebar {
		t.Fatalf("layout = %+v, want the wide task rail", layout)
	}
	compact := ansi.Strip(renderWorkspaceSidebar(s, PaletteFor(s.Theme), layout))
	if !strings.Contains(compact, "Rewrite styles.css") || strings.Contains(compact, "quiet tokens") {
		t.Fatalf("default todo row was not the compact summary:\n%s", compact)
	}
	if strings.Contains(compact, "quiet tokens") {
		t.Fatalf("default todo row revealed hidden detail:\n%s", compact)
	}

	s.Apply(TaskSidebarToggled{Item: 1})
	out := ansi.Strip(renderWorkspaceSidebar(s, PaletteFor(s.Theme), layout))
	var rail []string
	for _, line := range strings.Split(out, "\n") {
		rail = append(rail, strings.TrimRight(line, " "))
	}
	joinedRail := strings.Join(rail, "\n")
	flat := strings.Join(strings.Fields(joinedRail), " ")
	if !strings.Contains(flat, label) {
		t.Fatalf("expanded label lost text in the rail:\n%s", joinedRail)
	}
	firstIdx := -1
	for i, line := range rail {
		if strings.Contains(line, "Rewrite styles.css") {
			firstIdx = i
			break
		}
	}
	if firstIdx < 0 {
		t.Fatalf("expanded label missing from the rail:\n%s", joinedRail)
	}
	if strings.Contains(rail[firstIdx], label) {
		t.Fatalf("fixture did not wrap the expanded label at width 120: %q", rail[firstIdx])
	}
	contIdx := firstIdx + 1
	if contIdx >= len(rail) {
		t.Fatalf("expanded label has no continuation row:\n%s", joinedRail)
	}
	if !strings.HasPrefix(rail[contIdx], "    ") {
		t.Fatalf("continuation row %q lacks the hanging indent", rail[contIdx])
	}
	if strings.Contains(rail[firstIdx], "…") || strings.Contains(rail[contIdx], "…") {
		t.Fatalf("expanded todo was ellipsized: %q / %q", rail[firstIdx], rail[contIdx])
	}
	for _, heading := range []string{"TASK", "ACTIVE INTEGRATIONS", "INSIGHTS"} {
		if !strings.Contains(joinedRail, heading) {
			t.Errorf("rail lost %q after expanding:\n%s", heading, joinedRail)
		}
	}
}

// The sticky fallback sits immediately below the title separator and survives
// a scroll without turning into a second transcript row.
func TestStickyTaskRowStaysBelowTitleBar(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 24})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "keep the task pinned",
		Items: []TaskItem{{State: taskStateActive, Label: "follow the cursor"}},
	}})
	s.Apply(ScrollMoved{Delta: 5})
	lines := strings.Split(ansi.Strip(Render(s)), "\n")
	if len(lines) < 4 {
		t.Fatalf("render too short for chrome:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[0], "ohgo") {
		t.Fatalf("row 0 = %q, want the title bar", lines[0])
	}
	if strings.Trim(lines[1], "─") != "" {
		t.Fatalf("row 1 = %q, want the title separator", lines[1])
	}
	if !strings.Contains(lines[2], "task") || !strings.Contains(lines[2], "keep the task pinned") {
		t.Fatalf("row 2 = %q, want the sticky task tracker immediately below the title bar", lines[2])
	}
	if got := strings.Count(strings.Join(lines, "\n"), "keep the task pinned"); got != 1 {
		t.Fatalf("sticky objective appeared %d times, want one:\n%s", got, strings.Join(lines, "\n"))
	}
}

// The medium/narrow task area is chrome: a long transcript scroll moves only
// the rows below it, and the final todo row keeps the projection pinned until
// the task actually reaches its terminal state.
func TestPinnedTaskAreaSurvivesScroll(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 24})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "keep the task pinned",
		Items: []TaskItem{
			{State: taskStateDone, Label: "map the flow"},
			{State: taskStateActive, Label: "prove the defect"},
			{State: taskStatePending, Label: "land the fix"},
		},
	}})
	for i := 0; i < 20; i++ {
		s.Apply(UserSubmitted{Text: "question " + strings.Repeat("x", 20)})
		s.Apply(AssistantDelta{Text: "answer body " + strings.Repeat("y", 100)})
		s.Apply(AssistantDone{})
	}
	s.Apply(ScrollMoved{Delta: 40})

	layout := ComputeWorkspaceLayout(s)
	if layout.TaskLines < 4 || !layout.TaskTracker {
		t.Fatalf("layout = taskRows:%d tracker:%v, want the pinned projection block", layout.TaskLines, layout.TaskTracker)
	}
	rows := strings.Split(ansi.Strip(Render(s)), "\n")
	if len(rows) < layout.HeaderLines+layout.TaskLines {
		t.Fatalf("frame = %d rows, want the header and pinned area", len(rows))
	}
	pinned := strings.Join(rows[layout.HeaderLines:layout.HeaderLines+layout.TaskLines], "\n")
	for _, want := range []string{"keep the task pinned", "map the flow", "prove the defect", "land the fix"} {
		if !strings.Contains(pinned, want) {
			t.Errorf("pinned area lost %q:\n%s", want, pinned)
		}
	}
	if tail := rows[layout.HeaderLines+layout.TaskLines-1]; strings.TrimSpace(tail) != "" {
		t.Errorf("pinned area tail = %q, want its blank spacer", tail)
	}
	if got := strings.Count(strings.Join(rows, "\n"), "keep the task pinned"); got != 1 {
		t.Errorf("pinned objective appeared %d times, want one:\n%s", got, strings.Join(rows, "\n"))
	}
	if !strings.Contains(strings.Join(rows[layout.HeaderLines+layout.TaskLines:], "\n"), "lines above") {
		t.Errorf("transcript below the pinned area lost its scroll marker:\n%s", strings.Join(rows, "\n"))
	}

	// The final todo can be done while the turn is still open; the rail keeps
	// the projection pinned until completion.
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "keep the task pinned",
		Items: []TaskItem{
			{State: taskStateDone, Label: "map the flow"},
			{State: taskStateDone, Label: "prove the defect"},
			{State: taskStateDone, Label: "land the fix"},
		},
	}})
	if layout := ComputeWorkspaceLayout(s); layout.TaskLines == 0 {
		t.Fatal("a running task released the pinned area when its last todo completed")
	}
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "COMPLETED", Objective: "keep the task pinned",
		Items: []TaskItem{
			{State: taskStateDone, Label: "map the flow"},
			{State: taskStateDone, Label: "prove the defect"},
			{State: taskStateDone, Label: "land the fix"},
		},
	}})
	if layout := ComputeWorkspaceLayout(s); layout.TaskLines != 0 || layout.TaskTracker {
		t.Fatalf("completed task kept the pinned area: rows=%d tracker=%v", layout.TaskLines, layout.TaskTracker)
	}
}

// A plan longer than the area's budget stays bounded and still names the
// active todo, so the pinned area never turns into a second transcript.
func TestPinnedTaskAreaBoundsLongPlan(t *testing.T) {
	items := make([]TaskItem, 0, 30)
	for i := 0; i < 29; i++ {
		items = append(items, TaskItem{State: taskStateDone, Label: "done item"})
	}
	items = append(items, TaskItem{State: taskStateActive, Label: "the active step"})
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 16})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "bound the plan", Items: items,
	}})

	layout := ComputeWorkspaceLayout(s)
	if layout.TaskLines > stickyTaskMaxRows {
		t.Fatalf("pinned rows = %d, want at most %d", layout.TaskLines, stickyTaskMaxRows)
	}
	if layout.ConversationHeight < stickyTaskMinTranscriptRows {
		t.Fatalf("conversation rows = %d, want at least %d", layout.ConversationHeight, stickyTaskMinTranscriptRows)
	}
	rows := strings.Split(ansi.Strip(Render(s)), "\n")
	pinned := strings.Join(rows[layout.HeaderLines:layout.HeaderLines+layout.TaskLines], "\n")
	if !strings.Contains(pinned, "+") || !strings.Contains(pinned, "more") {
		t.Errorf("bounded area has no overflow marker:\n%s", pinned)
	}
	if !strings.Contains(pinned, "the active step") {
		t.Errorf("bounded area lost the active todo:\n%s", pinned)
	}
}

// A mutation result exposes its canonical diff when expanded: path, change
// metrics, syntax highlighting layered over the add/delete tint, and the exact
// collapse key.
func TestExpandedToolRendersCodeDiff(t *testing.T) {
	prev := termenv.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)

	diff := "diff --git a/internal/parser.go b/internal/parser.go\n" +
		"--- a/internal/parser.go\n" +
		"+++ b/internal/parser.go\n" +
		"@@ -1,2 +1,3 @@\n" +
		" package parser\n" +
		"+func Added() {\n" +
		"+}\n" +
		"-var old = 1\n"
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 40})
	now := time.Now()
	s.Apply(ToolStarted{ID: "c1", Name: "edit", Summary: "edit internal/parser.go", At: now})
	s.Apply(ToolFinished{ID: "c1", Text: "", Summary: "", Diff: diff, Path: "internal/parser.go", Operation: "MODIFY", At: now})
	s.Apply(FrameTick{At: now.Add(toolMinDwell)})

	out := Render(s)
	plain := ansi.Strip(out)
	for _, want := range []string{"internal/parser.go", "[+2, -1]", "ctrl+o to collapse", "+ func Added() {"} {
		if !strings.Contains(plain, want) {
			t.Errorf("expanded diff missing %q:\n%s", want, plain)
		}
	}
	// Dark add/delete tints are part of the row style, not just the mark.
	addTint := "48;2;" + rgbSeq(DarkTokens().DiffAddBackground)
	delTint := "48;2;" + rgbSeq(DarkTokens().DiffDeleteBackground)
	for _, tint := range []string{addTint, delTint} {
		if !strings.Contains(out, tint) {
			t.Errorf("expanded diff missing row tint %s", tint)
		}
	}
}

// The permission surface separates metadata from the payload and uses the same
// tinted add/delete semantics as the expanded transcript diff.
func TestApprovalMetadataAndTintedPreview(t *testing.T) {
	prev := termenv.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)

	diff := "@@ -1,2 +1,3 @@\n" +
		" package parser\n" +
		"+func Added() {\n" +
		"+}\n" +
		"-var old = 1\n"
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 30})
	s.Apply(ApprovalAsked{
		ToolName: "edit", Summary: "edit internal/parser.go", Mutating: true,
		Choices: approvalChoices,
		MutationPreview: agent.MutationPreview{
			Path: "internal/parser.go", Operation: agent.MutationModify, Diff: diff,
		},
	})
	out := Render(s)
	plain := ansi.Strip(out)
	for _, want := range []string{
		"Capability · workspace mutation",
		"Risk · elevated",
		"Preview · MODIFY · internal/parser.go",
		"[+2, -1]",
		"+ func Added() {",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("approval missing %q:\n%s", want, plain)
		}
	}
	addTint := "48;2;" + rgbSeq(DarkTokens().DiffAddBackground)
	delTint := "48;2;" + rgbSeq(DarkTokens().DiffDeleteBackground)
	for _, tint := range []string{addTint, delTint} {
		if !strings.Contains(out, tint) {
			t.Errorf("approval diff missing row tint %s", tint)
		}
	}
}

// Reasoning and responding share the throttled Braille rhythm. The frame
// changes the glyph only; the label and metadata stay fixed.
func TestSpinnerFramesAreThrottledAndReasoningAnimated(t *testing.T) {
	if spinnerInterval < 80*time.Millisecond || spinnerInterval > 100*time.Millisecond {
		t.Fatalf("spinner interval = %v, want the 80–100ms band", spinnerInterval)
	}
	for tick, want := range spinnerFrames {
		if got := spinnerGlyph(tick); got != want {
			t.Fatalf("spinnerGlyph(%d) = %q, want %q", tick, got, want)
		}
	}
	state := ThinkingState{Active: true, Phase: ThinkingRespond, Label: "respond"}
	first := ansi.Strip(RenderThinkingFrame(state, time.Now(), 0, 80)[0])
	second := ansi.Strip(RenderThinkingFrame(state, time.Now(), 1, 80)[0])
	if !strings.HasPrefix(first, spinnerFrames[0]+" respond") || !strings.HasPrefix(second, spinnerFrames[1]+" respond") {
		t.Fatalf("frames = %q / %q, want the first two spinner frames", first, second)
	}

	at := time.Now()
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 24})
	s.Apply(UserSubmitted{Text: "go", At: at})
	s.Apply(ReasoningDelta{Text: "inspect the parser", At: at})
	live := ansi.Strip(Render(s))
	if !strings.Contains(live, spinnerFrames[0]+" Thought") {
		t.Fatalf("open reasoning lost its spinner head:\n%s", live)
	}
	s.Apply(AssistantDelta{Text: "answer", At: at})
	s.Apply(FrameTick{At: at.Add(toolMinDwell)})
	settled := ansi.Strip(Render(s))
	for _, line := range strings.Split(settled, "\n") {
		if strings.Contains(line, "Thought") && strings.ContainsAny(line, "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏") {
			t.Fatalf("settled reasoning kept a spinner: %q", line)
		}
	}
}

// The MCP adapter keeps the sidebar truthful: disabled servers are omitted,
// connected is a live state, and enabled-but-not-connected is not promoted to
// connected.
func TestProjectMCPIntegrationsKeepsTruthfulState(t *testing.T) {
	rows := []MCPServerRow{
		{Name: "github", Enabled: true, Connected: true, Cached: true, Capabilities: 3, Trust: "local"},
		{Name: "configured", Enabled: true},
		{Name: "disabled", Enabled: false},
		{Name: "broken", Enabled: true, Error: "connection failed"},
	}
	items := ProjectMCPIntegrations(rows)
	if len(items) != 3 {
		t.Fatalf("items = %+v, want enabled/error rows only", items)
	}
	if !items[0].Active || items[0].State != "connected" {
		t.Errorf("connected row = %+v, want active connected", items[0])
	}
	if items[1].Active || items[1].State != "enabled" {
		t.Errorf("configured row = %+v, want enabled but not active", items[1])
	}
	if items[2].State != "error" {
		t.Errorf("failed row = %+v, want error", items[2])
	}
}

// A mutation's diff is the artifact of the call, so it is visible when the
// call finishes. Requiring ctrl+o hid the one thing the transcript exists to
// show: what the run rewrote.
func TestMutationDiffIsVisibleWithoutExpanding(t *testing.T) {
	prev := termenv.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)

	diff := "diff --git a/styles.css b/styles.css\n" +
		"--- a/styles.css\n" +
		"+++ b/styles.css\n" +
		"@@ -1,1 +1,1 @@\n" +
		"-body{color:green}\n" +
		"+body{color:yellow}\n"
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 40})
	now := time.Now()
	s.Apply(ToolStarted{ID: "c1", Name: "bash", Summary: "bash python3 rewrite.py", At: now})
	s.Apply(ToolFinished{ID: "c1", Text: "ok", Summary: "ok", Diff: diff, Path: "styles.css", Operation: "MODIFY", At: now})
	s.Apply(FrameTick{At: now.Add(toolMinDwell)})

	if tool := s.tool("c1"); tool == nil || !tool.Expanded {
		t.Fatalf("a mutation diff was not expanded: %+v", tool)
	}
	plain := ansi.Strip(Render(s))
	for _, want := range []string{"styles.css", "[+1, -1]", "+ body{color:yellow}"} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered mutation missing %q:\n%s", want, plain)
		}
	}
}

// One shell call can change several files. The diff rows must keep their file
// identity, or a reader cannot tell which path a hunk belongs to.
func TestMultiFileDiffKeepsFileSections(t *testing.T) {
	diff := "diff --git a/styles.css b/styles.css\n" +
		"--- a/styles.css\n+++ b/styles.css\n@@ -1 +1 @@\n-old-css\n+new-css\n" +
		"diff --git a/script.js b/script.js\n" +
		"--- a/script.js\n+++ b/script.js\n@@ -1 +1 @@\n-old-js\n+new-js\n"
	view := parseCodeDiff(diff)
	var names []string
	for _, line := range view.lines {
		if line.kind == codeDiffMeta {
			names = append(names, line.text)
		}
	}
	if len(names) != 2 || names[0] != "styles.css" || names[1] != "script.js" {
		t.Fatalf("file sections = %v, want [styles.css script.js]", names)
	}
	if view.add != 2 || view.del != 2 {
		t.Fatalf("counts = +%d -%d, want +2 -2", view.add, view.del)
	}
}

// diffFixture is one settled batch whose middle call carries a mutation diff.
// The reads are ordinary output and stay compact; the edit is the artifact the
// transcript exists to show.
func diffFixture() State {
	at := time.Now().Add(-time.Second)
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 40})
	s.Apply(UserSubmitted{Text: "restyle", At: at, Seq: 1})
	s.Apply(ToolStarted{ID: "read1", Name: "read", Summary: "read styles.css", At: at, Seq: 1})
	s.Apply(ToolFinished{ID: "read1", Text: "alpha one\nalpha two\n", Summary: "2 lines", At: at.Add(time.Millisecond), Seq: 1})
	s.Apply(ToolStarted{ID: "edit1", Name: "edit", Summary: "edit styles.css", At: at.Add(2 * time.Millisecond), Seq: 1})
	s.Apply(ToolFinished{
		ID: "edit1", Text: "ok", Summary: "updated",
		Diff: "diff --git a/styles.css b/styles.css\n" +
			"--- a/styles.css\n+++ b/styles.css\n" +
			"@@ -1,2 +1,2 @@\n" +
			"-body{color:green}\n" +
			"+body{color:red}\n" +
			" line-kept\n",
		Path: "styles.css", Operation: "MODIFY", At: at.Add(3 * time.Millisecond), Seq: 1,
	})
	s.Apply(ToolStarted{ID: "read2", Name: "read", Summary: "read script.js", At: at.Add(4 * time.Millisecond), Seq: 1})
	s.Apply(ToolFinished{ID: "read2", Text: "omega one\nomega two\n", Summary: "2 lines", At: at.Add(5 * time.Millisecond), Seq: 1})
	s.Apply(AssistantDelta{Text: "done", At: at.Add(time.Second), Seq: 1})
	s.Apply(AssistantDone{At: at.Add(time.Second), Seq: 1})
	return s
}

// styledLineWith returns the full ANSI row that contains needle, or "".
func styledLineWith(rendered, needle string) string {
	for _, line := range strings.Split(rendered, "\n") {
		if strings.Contains(ansi.Strip(line), needle) {
			return line
		}
	}
	return ""
}

// A batch containing a mutation diff opens by default: the diff body is
// visible without a keystroke, while the sibling reads stay compact. The
// expanded tree keeps the calls in execution order.
func TestGroupedDiffBlockIsVisibleByDefault(t *testing.T) {
	prev := termenv.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)

	s := diffFixture()
	if run := s.tool("edit1").run; run == nil || !run.isOpen {
		t.Fatal("a batch containing a mutation diff was not open by default")
	}
	if !s.tool("edit1").Expanded {
		t.Fatal("the mutation diff body was collapsed")
	}
	for _, id := range []string{"read1", "read2"} {
		if s.tool(id).Expanded {
			t.Fatalf("ordinary output %q expanded on its own", id)
		}
	}

	out := Render(s)
	plain := ansi.Strip(out)
	if !strings.Contains(plain, "- 3 tools · ") {
		t.Fatalf("diff batch did not open its telemetry tree:\n%s", plain)
	}
	for _, leaked := range []string{"alpha one", "omega one"} {
		if strings.Contains(plain, leaked) {
			t.Fatalf("ordinary tool body %q leaked into the transcript:\n%s", leaked, plain)
		}
	}
	if strings.Contains(plain, "…") {
		t.Fatalf("a diff row was truncated by the outer column clamp:\n%s", plain)
	}
	last := -1
	for _, want := range []string{"read styles.css", "edit styles.css", "body{color:green}", "body{color:red}"} {
		idx := strings.Index(plain, want)
		if idx < 0 {
			t.Fatalf("missing %q in the projection:\n%s", want, plain)
		}
		if idx < last {
			t.Fatalf("%q moved out of execution order:\n%s", want, plain)
		}
		last = idx
	}
	for _, tint := range []string{
		"48;2;" + rgbSeq(DarkTokens().DiffAddBackground),
		"48;2;" + rgbSeq(DarkTokens().DiffDeleteBackground),
	} {
		if !strings.Contains(out, tint) {
			t.Errorf("nested diff lost row tint %s", tint)
		}
	}
	for i, line := range strings.Split(out, "\n") {
		if CellWidth(line) > 100 {
			t.Errorf("line %d overflows the column: %d cells: %q", i, CellWidth(line), ansi.Strip(line))
		}
	}
}

// Toggling a group or a diff node must not change the diff row itself. The
// collapse flag decides whether the projection is emitted; colour and escape
// sequences are produced independently of that decision.
func TestDiffStylingSurvivesCollapseAndExpand(t *testing.T) {
	prev := termenv.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)

	p := NewProgram(nil, "test", 0)
	p.state = diffFixture()
	before := styledLineWith(Render(p.state), "+ body{color:red}")
	if before == "" {
		t.Fatal("fixture did not render the added diff row")
	}

	p.handleKey(tea.KeyMsg{Type: tea.KeyCtrlO})
	if p.state.tool("edit1").run.isOpen {
		t.Fatal("ctrl+o did not collapse the diff batch")
	}
	collapsed := ansi.Strip(Render(p.state))
	if strings.Contains(collapsed, "body{color:red}") || !strings.Contains(collapsed, "+ 3 tools · ") {
		t.Fatalf("collapsed batch still projected the diff body:\n%s", collapsed)
	}

	p.handleKey(tea.KeyMsg{Type: tea.KeyCtrlO})
	reopened := Render(p.state)
	if got := styledLineWith(reopened, "+ body{color:red}"); got != before {
		t.Fatalf("reopening the batch changed the diff row styling:\nbefore %q\nafter  %q", before, got)
	}

	if !p.state.ToggleToolNode("edit1") {
		t.Fatal("the diff node could not be collapsed independently")
	}
	if strings.Contains(ansi.Strip(Render(p.state)), "body{color:red}") {
		t.Fatal("node collapse did not hide the diff body")
	}
	if !p.state.ToggleToolNode("edit1") {
		t.Fatal("the diff node could not be reopened")
	}
	if got := styledLineWith(Render(p.state), "+ body{color:red}"); got != before {
		t.Fatalf("node toggle altered the diff row styling:\nbefore %q\nafter  %q", before, got)
	}
}
