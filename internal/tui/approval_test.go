package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// approvalState parks a dark-theme state on an approval at the given size.
func approvalState(w, h int, mutating bool) State {
	s := New()
	s.Apply(TerminalResized{Width: w, Height: h})
	s.Apply(ApprovalAsked{
		ToolName: "bash",
		Summary:  "bash rm -rf build",
		Reason:   "deletes build output",
		Mutating: mutating,
		Choices:  approvalChoicesFor("bash"),
	})
	return s
}

// approvalLineWith returns the first plain line containing sub, failing when
// none does.
func approvalLineWith(t *testing.T, out, sub string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, sub) {
			return line
		}
	}
	t.Fatalf("no line contains %q:\n%s", sub, out)
	return ""
}

// The dialog is a bounded rounded box: the legend rides the top border, the
// exact call and the ask sit in the body, the three answers are numbered, and
// the captured keys are named in the footer.
func TestApprovalBoxDrawsBorderedLegendAndChoices(t *testing.T) {
	out := ansi.Strip(Render(approvalState(80, 24, true)))

	title := strings.TrimSpace(approvalLineWith(t, out, approvalTitle))
	if !strings.HasPrefix(title, "╭") || !strings.HasSuffix(title, "╮") {
		t.Errorf("legend is not inline on the top border: %q", title)
	}
	bottom := strings.TrimSpace(approvalLineWith(t, out, "╰"))
	if !strings.HasSuffix(bottom, "╯") {
		t.Errorf("no rounded bottom border: %q", bottom)
	}
	for _, want := range []string{
		approvalQuestion,
		"bash rm -rf build",
		"1. Yes",
		"2. Allow 'bash' for this session",
		"3. No (default)",
		approvalFooterHint,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("approval box missing %q:\n%s", want, out)
		}
	}
	// The frame draws two side columns around the interior.
	if !strings.Contains(out, "│  ") {
		t.Errorf("frame side columns are missing:\n%s", out)
	}
}

// The frame accent reads the call's blast radius: amber for a read/inspect
// call, rose for one that mutates. The literal hex is the contract.
func TestApprovalBorderAccentFollowsBlastRadius(t *testing.T) {
	read := approvalState(80, 24, false)
	if got := approvalBorderColor(read.Pending, ThemeDark); got != DarkTokens().Warning {
		t.Errorf("read approval accent = %q, want the warning role", got)
	}
	write := approvalState(80, 24, true)
	if got := approvalBorderColor(write.Pending, ThemeDark); got != DarkTokens().Error {
		t.Errorf("mutating approval accent = %q, want the error role", got)
	}
}

// Exactly one answer carries the cursor, and it is the conservative default;
// every other answer is indented past the two-cell cursor gutter.
func TestApprovalCursorMarksOnlyTheDefaultRow(t *testing.T) {
	out := ansi.Strip(Render(approvalState(80, 24, false)))
	var marked, indented int
	for _, line := range strings.Split(out, "\n") {
		content := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "│"), "│")
		if strings.HasPrefix(content, "❯ ") {
			marked++
			if !strings.Contains(content, "3. No (default)") {
				t.Errorf("cursor marked %q, want the conservative default", strings.TrimSpace(content))
			}
		}
		if strings.HasPrefix(content, "  1. ") || strings.HasPrefix(content, "  2. ") {
			indented++
		}
	}
	if marked != 1 {
		t.Errorf("cursor rows = %d, want exactly 1:\n%s", marked, out)
	}
	if indented != 2 {
		t.Errorf("inactive answer rows indented = %d, want 2:\n%s", indented, out)
	}
}

// Accounting and rendering are the same plan: approvalLines must equal the
// rows renderApproval actually emits, or the transcript budget drifts and the
// chrome floats.
func TestApprovalLinesMatchRenderedRows(t *testing.T) {
	for _, size := range [][2]int{{40, 24}, {80, 24}, {60, 12}, {80, 10}, {120, 40}} {
		w, h := size[0], size[1]
		s := approvalState(w, h, true)
		layout := ComputeLayout(s)
		var b strings.Builder
		renderApproval(&b, s.Pending, s.Theme, layout)
		rendered := strings.Count(b.String(), "\n")
		if got := approvalLines(s.Pending, layout); got != rendered {
			t.Errorf("%dx%d: approvalLines = %d, rendered = %d", w, h, got, rendered)
		}
	}
}

// On a known-size viewport the approval block fills the frame exactly: every
// row the dialog claims is painted, and no more.
func TestApprovalFrameFillsTheViewportExactly(t *testing.T) {
	for _, size := range [][2]int{{40, 24}, {80, 24}, {100, 40}, {160, 50}} {
		w, h := size[0], size[1]
		out := Render(approvalState(w, h, false))
		if got := len(strings.Split(out, "\n")); got != h {
			t.Errorf("%dx%d rendered %d lines, want exactly %d", w, h, got, h)
		}
	}
}

// A short viewport sheds optional rows (padding, the reason, the spacers)
// before it touches the command or the answers, and it never floods the frame.
func TestApprovalBoxShedsOptionalRowsBeforeItsChoices(t *testing.T) {
	s := approvalState(60, 12, true)
	out := ansi.Strip(Render(s))
	for _, want := range []string{"bash rm -rf build", "1. Yes", "2. Allow 'bash' for this session", "3. No (default)"} {
		if !strings.Contains(out, want) {
			t.Errorf("short viewport dropped %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "deletes build output") {
		t.Errorf("short viewport kept the optional reason before the choices:\n%s", out)
	}
	if got := len(strings.Split(Render(s), "\n")); got > 12+2 {
		t.Errorf("short viewport rendered %d lines, want at most %d", got, 14)
	}
}

// The tool-specific session choice answers affirmative and then answers that tool
// without a prompt for the rest of the session; the default still denies.
func TestApprovalSessionChoiceRemembersTheTool(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	approve := p.ApprovalFunc()

	answers := make(chan bool, 1)
	go func() {
		ok, _ := approve(ai.ToolCall{ID: "c1", Name: "bash"}, agent.Approval{Tier: agent.TierWrite, Reason: "writes"})
		answers <- ok
	}()
	var request approvalRequest
	select {
	case request = <-p.approvals:
	case <-time.After(2 * time.Second):
		t.Fatal("the approval never reached the UI")
	}
	p.pending = &request
	p.state.Apply(ApprovalAsked{ToolName: "bash", Mutating: true, Choices: approvalChoicesFor("bash")})

	if got := p.state.Pending.Selected(); got != "No" {
		t.Fatalf("default = %q, want the conservative choice", got)
	}
	// The resting cursor is the last (conservative) choice; one deliberate
	// move up reaches the remembered affirmative.
	p.handleKey(navKey("up"))
	if got := p.state.Pending.Selected(); !isSessionApprovalChoice(got) {
		t.Fatalf("up moved to %q, want the session choice", got)
	}
	p.handleKey(navKey("enter"))
	select {
	case ok := <-answers:
		if !ok {
			t.Fatal("the session choice denied the tool")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the blocked tool never received the answer")
	}

	// The next call of the same tool is answered without opening a prompt.
	second := make(chan bool, 1)
	go func() {
		ok, _ := approve(ai.ToolCall{ID: "c2", Name: "bash"}, agent.Approval{Tier: agent.TierWrite})
		second <- ok
	}()
	select {
	case ok := <-second:
		if !ok {
			t.Fatal("a session-approved tool was denied")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a session-approved tool still blocked on a prompt")
	}
}

// Diff approval previews carry green/red ANSI styling on +/- lines.
func TestApprovalDiffPreviewStylesAdditionsAndDeletions(t *testing.T) {
	prev := termenv.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)

	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 24})
	s.Apply(ApprovalAsked{
		ToolName: "write",
		Summary:  "write /tmp/x",
		Mutating: true,
		Choices:  approvalChoicesFor("bash"),
		MutationPreview: agent.MutationPreview{
			Operation: agent.MutationModify,
			Diff:      "+ added line\n- removed line\n@@ -1,1 +1,1 @@",
		},
	})
	out := Render(s)
	if !strings.Contains(out, rgbSeq(DarkTokens().DiffAddForeground)) {
		t.Errorf("approval preview lacks green ANSI styling for + lines:\n%s", ansi.Strip(out))
	}
	if !strings.Contains(out, rgbSeq(DarkTokens().DiffDeleteForeground)) {
		t.Errorf("approval preview lacks red ANSI styling for - lines:\n%s", ansi.Strip(out))
	}
	if !strings.Contains(out, rgbSeq(DarkTokens().DiffHeader)) {
		t.Errorf("approval preview lacks cyan ANSI styling for @@ lines:\n%s", ansi.Strip(out))
	}
}

// A short payload is shown in full; a long one shows the first five display
// rows, a counter, and a toggle that reveals the rest without changing the
// selected answer.
func TestApprovalPayloadUsesBoundedInspection(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 40})
	s.Apply(ApprovalAsked{
		ToolName: "bash",
		Summary:  "echo one\necho two\necho three\necho four\necho five\necho six\necho seven",
		Choices:  approvalChoicesFor("bash"),
	})
	out := ansi.Strip(Render(s))
	for _, want := range []string{"echo one", "echo five", "+ 2 more lines · v expand"} {
		if !strings.Contains(out, want) {
			t.Fatalf("collapsed payload missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "echo six") {
		t.Fatalf("collapsed payload already shows the tail:\n%s", out)
	}
	if got := s.Pending.Selected(); got != "No" {
		t.Fatalf("selection changed while inspecting: %q", got)
	}

	s.Apply(ApprovalToggled{})
	out = ansi.Strip(Render(s))
	for _, want := range []string{"echo six", "echo seven", "v collapse · 7 lines"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expanded payload missing %q:\n%s", want, out)
		}
	}
	if got := s.Pending.Selected(); got != "No" {
		t.Fatalf("selection changed while expanding: %q", got)
	}

	// A payload that already fits carries no counter.
	short := New()
	short.Apply(TerminalResized{Width: 80, Height: 40})
	short.Apply(ApprovalAsked{
		ToolName: "bash",
		Summary:  "echo one\necho two",
		Choices:  approvalChoicesFor("bash"),
	})
	if got := ansi.Strip(Render(short)); strings.Contains(got, "more lines") {
		t.Fatalf("short payload was described as truncated:\n%s", got)
	}
}

// The resolved action names the practical effect, and the structured security
// projection is not dumped into the dialog as prose.
func TestApprovalShowsResolvedActionNotTelemetry(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 90, Height: 40})
	s.Apply(ApprovalAsked{
		ToolName: "check",
		Summary:  "check",
		Action:   "Discover test/build/static-analysis commands in . (dry-run; no process runs)",
		Reason:   "capability: exec\nscope: workspace\nrisk: MEDIUM\nreason: a workspace-scoped operation",
		Choices:  approvalChoicesFor("check"),
	})
	out := ansi.Strip(Render(s))
	if !strings.Contains(out, "Action · Discover test/build/static-analysis commands") {
		t.Fatalf("resolved action is missing:\n%s", out)
	}
	if strings.Contains(out, "capability:") || strings.Contains(out, "scope: workspace") {
		t.Fatalf("security telemetry leaked into the dialog:\n%s", out)
	}
	if !strings.Contains(out, "Allow 'check' for this session") {
		t.Fatalf("session grant does not name the tool:\n%s", out)
	}
}

// The approval summary is the full invocation, while the collapsed transcript
// badge stays compact.
func TestApprovalSummaryKeepsTheWholeCommand(t *testing.T) {
	command := "echo " + strings.Repeat("payload ", 40)
	summary := ToolInvocationForCall("bash", map[string]any{"command": command})
	if summary != "bash "+strings.Join(strings.Fields(command), " ") {
		t.Fatalf("invocation = %q, want the whole command", summary)
	}
	if compact := ToolSummaryForCall("bash", map[string]any{"command": command}); !strings.Contains(compact, "…") {
		t.Fatalf("compact summary = %q, want the badge to stay bounded", compact)
	}
	multiline := ToolInvocationForCall("bash", map[string]any{"command": "echo one\necho two"})
	if multiline != "bash echo one\necho two" {
		t.Fatalf("multiline invocation = %q, want the script structure preserved", multiline)
	}
}

// The concrete tools get a resolved action instead of their bare name.
func TestToolActionForCallNamesTheEffect(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"check", map[string]any{"mode": "discover", "path": "internal"}, "Discover test/build/static-analysis commands in internal (dry-run; no process runs)"},
		{"verify", map[string]any{"checks": []any{map[string]any{}, map[string]any{}}}, "Run 2 verification checks"},
		{"targets", map[string]any{"path": "."}, "List animated components in . (read-only)"},
		{"bash", map[string]any{"command": "rm -rf build"}, "Run the exact shell command shown below"},
	}
	for _, tc := range cases {
		if got := ToolActionForCall(tc.name, tc.args); got != tc.want {
			t.Errorf("%s action = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A batch of concurrent tool calls can each block on approval. Each request
// must wait its turn, and answering one must reach its own caller; replacing
// the visible request strands the earlier tool forever and hangs the turn.
func TestConcurrentApprovalsQueueWithoutLosingAnAnswer(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	approve := p.ApprovalFunc()

	type outcome struct {
		tool   string
		ok     bool
		reason string
	}
	results := make(chan outcome, 2)
	for _, name := range []string{"mcp_read", "mcp_list"} {
		name := name
		go func() {
			ok, reason := approve(
				ai.ToolCall{ID: name, Name: name},
				agent.Approval{Tier: agent.TierExec, Reason: "needs " + name},
			)
			results <- outcome{tool: name, ok: ok, reason: reason}
		}()
	}
	pull := func() approvalRequest {
		t.Helper()
		select {
		case req := <-p.approvals:
			return req
		case <-time.After(2 * time.Second):
			t.Fatal("approval request never reached the UI")
			return approvalRequest{}
		}
	}
	await := func() outcome {
		t.Helper()
		select {
		case got := <-results:
			return got
		case <-time.After(2 * time.Second):
			t.Fatal("blocked tool never received its answer")
			return outcome{}
		}
	}

	first := pull()
	p.update(approvalPrompt{request: first})
	if p.pending == nil || p.pending.toolName != first.toolName {
		t.Fatalf("first approval was not presented: pending=%v", p.pending)
	}

	second := pull()
	p.update(approvalPrompt{request: second})
	if p.pending == nil || p.pending.toolName != first.toolName {
		t.Fatalf("second approval replaced the displayed one: pending=%+v", p.pending)
	}

	p.answer(true, "")
	if got := await(); got.tool != first.toolName || !got.ok {
		t.Fatalf("first tool outcome = %+v, want approved answer for %s", got, first.toolName)
	}
	if p.pending == nil || p.pending.toolName != second.toolName {
		t.Fatalf("queued approval was not presented after the first answer: pending=%+v", p.pending)
	}

	p.answer(false, "denied by user")
	if got := await(); got.tool != second.toolName || got.ok {
		t.Fatalf("second tool outcome = %+v, want denial for %s", got, second.toolName)
	}
	if p.pending != nil {
		t.Fatalf("pending approval survived the answer: %+v", p.pending)
	}
}

// Ctrl+C / Esc cancels the turn context. A tool blocked on approval must
// unblock from that cancellation even when the UI never presented or answered
// its specific request.
func TestCancelledTurnReleasesBlockedApproval(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.cancelTurn = cancel
	p.turnCtx = ctx
	p.mu.Unlock()

	approve := p.ApprovalFunc()
	done := make(chan approvalAnswer, 1)
	go func() {
		ok, reason := approve(
			ai.ToolCall{ID: "c1", Name: "mcp_read"},
			agent.Approval{Tier: agent.TierExec, Reason: "reads external data"},
		)
		done <- approvalAnswer{approved: ok, reason: reason}
	}()

	// The request reaches the queue but is deliberately not shown or answered.
	select {
	case <-p.approvals:
	case <-time.After(2 * time.Second):
		t.Fatal("approval request never reached the queue")
	}

	p.turnTerminal.Store(turnTerminalOpen)
	p.cancelTurnNow()

	select {
	case reply := <-done:
		if reply.approved {
			t.Fatal("a cancelled turn approved the blocked tool")
		}
		if !strings.Contains(reply.reason, "cancel") {
			t.Fatalf("release reason = %q, want cancellation", reply.reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled turn left the tool blocked on approval")
	}
}

// v and space toggle the payload without moving the answer cursor, so a user
// can inspect a long command before deciding.
func TestApprovalToggleKeysInspectWithoutSelecting(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 80, Height: 40})
	p.state.Apply(ApprovalAsked{
		ToolName: "bash",
		Summary:  "echo one\necho two\necho three\necho four\necho five\necho six",
		Choices:  approvalChoicesFor("bash"),
	})
	if _, _ = p.handleKey(navKey("v")); !p.state.Pending.Expanded {
		t.Fatal("v did not expand the payload")
	}
	if got := p.state.Pending.Selected(); got != "No" {
		t.Fatalf("v moved the selection to %q", got)
	}
	if _, _ = p.handleKey(tea.KeyMsg{Type: tea.KeySpace}); p.state.Pending.Expanded {
		t.Fatal("space did not collapse the payload")
	}
	if got := p.state.Pending.Selected(); got != "No" {
		t.Fatalf("space moved the selection to %q", got)
	}
}

// The production approval path carries the full invocation, the resolved
// action, and the tool-specific session label the dialog renders.
func TestApprovalPromptWiringCarriesInspectableContext(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	approve := p.ApprovalFunc()
	done := make(chan bool, 1)
	go func() {
		ok, _ := approve(ai.ToolCall{
			ID:        "c1",
			Name:      "check",
			Arguments: map[string]any{"mode": "discover"},
		}, agent.Approval{Tier: agent.TierExec, Reason: "capability: exec\nscope: workspace\nrisk: MEDIUM"})
		done <- ok
	}()
	var request approvalRequest
	select {
	case request = <-p.approvals:
	case <-time.After(2 * time.Second):
		t.Fatal("the approval never reached the UI")
	}
	request.answer <- approvalAnswer{approved: false, reason: "test"}
	<-done

	if request.summary != "check" {
		t.Fatalf("summary = %q, want the invocation", request.summary)
	}
	if !strings.Contains(request.action, "dry-run") {
		t.Fatalf("action = %q, want the resolved discovery effect", request.action)
	}
	choices := approvalChoicesFor(request.toolName)
	if len(choices) != 3 || choices[1] != "Allow 'check' for this session" {
		t.Fatalf("choices = %q, want a tool-specific session grant", choices)
	}
}
