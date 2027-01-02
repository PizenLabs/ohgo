package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/charmbracelet/x/ansi"
)

// A bash heredoc carries source code inside the command text. The expanded
// body must syntax-highlight it instead of printing one flat colour.
func TestBashHeredocBodyUsesCodeHighlighting(t *testing.T) {
	forceFadeRendering(t)
	at := time.Now().Add(-time.Second)
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 40})
	s.Apply(UserSubmitted{Text: "create page", At: at, Seq: 1})
	s.Apply(ToolStarted{ID: "b1", Name: "bash", Summary: "cat > index.html", At: at, Seq: 1})
	s.Apply(ToolFinished{
		ID:      "b1",
		Text:    "$ cat > index.html << 'HTML'\n<div class=\"card\">hello</div>\nHTML\n\n[exit code 0, 5ms]",
		Summary: "1 line", At: at.Add(10 * time.Millisecond), Seq: 1,
	})
	s.Apply(ToolToggled{ID: "b1"})

	out := Render(s)
	if !strings.Contains(out, DarkPalette().CodeString.Render(`"card"`)) {
		t.Fatalf("heredoc HTML body lost string highlighting:\n%q", out)
	}
	if !strings.Contains(out, "48;2;"+rgbSeq(DarkTokens().CodeBackground)) {
		t.Fatalf("heredoc HTML body did not render on the code surface:\n%q", out)
	}
	if got := ansi.Strip(out); !strings.Contains(got, `<div class="card">hello</div>`) {
		t.Fatalf("highlighting changed the heredoc content:\n%s", got)
	}
}

// A fenced unified diff must use the same add/delete row tints as the mutation
// card, and an untagged HTML fence must infer its highlighter.
func TestMarkdownDiffFenceAndBareFenceHighlighting(t *testing.T) {
	forceFadeRendering(t)
	pal := DarkPalette()
	diffOut := RenderMarkdownWrapped("```diff\n--- a/game.js\n+++ b/game.js\n@@ -1 +1 @@\n-old line\n+new line\n```\n", pal, 80)
	for _, tint := range []string{
		"48;2;" + rgbSeq(DarkTokens().DiffAddBackground),
		"48;2;" + rgbSeq(DarkTokens().DiffDeleteBackground),
	} {
		if !strings.Contains(diffOut, tint) {
			t.Fatalf("fenced diff missing row tint %s: %q", tint, diffOut)
		}
	}
	if got := ansi.Strip(diffOut); !strings.Contains(got, "-old line") || !strings.Contains(got, "+new line") {
		t.Fatalf("fenced diff changed its rows:\n%s", got)
	}

	bare := RenderMarkdownWrapped("```\n<!DOCTYPE html>\n<div class=\"card\">hi</div>\n```\n", pal, 80)
	if !strings.Contains(bare, pal.CodeString.Render(`"card"`)) {
		t.Fatalf("untagged HTML fence was not highlighted: %q", bare)
	}
}

// The heading role outranks inline emphasis inside its label: a bold marker
// spelling in a heading must still render with the violet heading role.
func TestHeadingWithInlineBoldKeepsHeadingRole(t *testing.T) {
	forceFadeRendering(t)
	pal := DarkPalette()
	out := RenderMarkdownWrapped("## **Summary**\n", pal, 80)
	if !strings.Contains(out, "38;2;"+rgbSeq(DarkTokens().Heading)) {
		t.Fatalf("heading with bold label lost the heading role: %q", out)
	}
	if strings.Contains(out, "38;2;"+rgbSeq(DarkTokens().Emphasis)) {
		t.Fatalf("inline emphasis overrode the heading role: %q", out)
	}
	if got := strings.TrimSpace(ansi.Strip(out)); got != "Summary" {
		t.Fatalf("heading text = %q, want Summary", got)
	}
}

// Reasoning is returned model text; markdown inside it keeps its hierarchy
// (titles, emphasis, code) in the muted thought palette instead of showing
// literal ** markers in one flat colour.
func TestExpandedReasoningRendersMarkdownHierarchy(t *testing.T) {
	forceFadeRendering(t)
	pal := DarkPalette()
	entry := &ReasoningEntry{
		Text:     "# Title\n\n**Bold** and `code`.\n",
		Expanded: true, Closed: true, EndedAt: time.Now(),
	}
	var b strings.Builder
	renderReasoning(&b, entry, pal, Layout{ContentWidth: 80, Mode: LayoutWide}, 0)
	out := b.String()
	if !strings.Contains(out, "38;2;"+rgbSeq(DarkTokens().ThoughtHeader)) {
		t.Fatalf("reasoning heading did not use the thought emphasis role: %q", out)
	}
	if !strings.Contains(out, pal.Thought.Render("Bold")) {
		t.Fatalf("reasoning emphasis did not use the thought emphasis role: %q", out)
	}
	if !strings.Contains(out, pal.InlineCode.Render("code")) {
		t.Fatalf("reasoning inline code lost its code pill: %q", out)
	}
	if got := ansi.Strip(out); strings.Contains(got, "**") || strings.Contains(got, "# Title") {
		t.Fatalf("reasoning leaked literal markdown markers:\n%s", got)
	}
}

// The entrance fade preserves multi-role blocks so hierarchy never flashes
// away, while a uniform block still eases in from the surface colour.
func TestFadePreservesSemanticStyling(t *testing.T) {
	forceFadeRendering(t)
	pal := DarkPalette()
	multi := pal.Heading.Render("Title") + "\n" + pal.Assistant.Render("body")
	if got := fadeRenderedBlock(multi, 0, ThemeDark); got != multi {
		t.Fatalf("fade flattened a multi-style block:\n got %q\nwant %q", got, multi)
	}
	single := pal.Assistant.Render("plain answer")
	got := fadeRenderedBlock(single, 0, ThemeDark)
	if got == single || !strings.Contains(got, "38;2;"+rgbSeq(DarkTokens().SurfaceSelection)) {
		t.Fatalf("uniform block skipped its entrance fade: %q", got)
	}
}

// Output-first history is printed once and never repainted: sealing a fast
// diff or a closing answer line must not freeze the entrance-flattened colour.
func TestLiveSealPreservesDiffTintAndClosingLine(t *testing.T) {
	forceFadeRendering(t)
	now := time.Now()
	s := New()
	s.Apply(TerminalResized{Width: 110, Height: 40})
	painter := newLivePainter()
	var history []string
	step := func(e Event) {
		s.Apply(e)
		history = append(history, painter.frame(s).history...)
	}
	diff := "diff --git a/game.js b/game.js\n--- a/game.js\n+++ b/game.js\n@@ -1 +1 @@\n-old\n+new\n"
	step(UserSubmitted{Text: "create", At: now, Seq: 1})
	step(ToolStarted{ID: "b1", Name: "bash", Summary: "cat > game.js", At: now, Seq: 1})
	step(ToolFinished{ID: "b1", Text: "ok", Diff: diff, Path: "game.js", Operation: "CREATE", Summary: "created", At: now.Add(20 * time.Millisecond), Seq: 1})
	step(ToolStarted{ID: "b2", Name: "bash", Summary: "cat > style.css", At: now.Add(30 * time.Millisecond), Seq: 1})
	step(ToolFinished{ID: "b2", Text: "ok", Summary: "created", At: now.Add(40 * time.Millisecond), Seq: 1})
	answer := "## Summary\n\nDone **now**.\n"
	step(AssistantDelta{Text: answer, At: now.Add(50 * time.Millisecond), Seq: 1})
	step(AssistantReconcile{Text: answer, Answer: agent.AnswerCommitted, At: now.Add(50 * time.Millisecond), Seq: 1})
	// A frame tick before the answer settles leaves the closing line inside its
	// fade window when the turn seals.
	step(FrameTick{At: now.Add(60 * time.Millisecond)})
	step(AssistantDone{At: now.Add(70 * time.Millisecond), Seq: 1})
	step(FrameTick{At: now.Add(200 * time.Millisecond)})

	joined := strings.Join(history, "\n")
	if !strings.Contains(joined, "48;2;"+rgbSeq(DarkTokens().DiffAddBackground)) {
		t.Fatal("sealed live history lost the diff add tint")
	}
	var answerLine string
	for _, line := range history {
		if strings.Contains(ansi.Strip(line), "Done now.") {
			answerLine = line
			break
		}
	}
	if answerLine == "" {
		t.Fatalf("live history never sealed the answer:\n%s", ansi.Strip(joined))
	}
	if !strings.Contains(answerLine, "38;2;"+rgbSeq(DarkTokens().TextPrimary)) {
		t.Fatalf("sealed answer line kept an entrance-fade colour: %q", answerLine)
	}
	if strings.Contains(joined, "38;2;"+rgbSeq(DarkTokens().SurfaceSelection)) {
		t.Fatalf("sealed live history kept an entrance-fade colour:\n%q", joined)
	}
}
