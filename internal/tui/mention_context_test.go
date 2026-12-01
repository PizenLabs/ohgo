package tui

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// mentionTestStyle is the distinct highlight a valid reference receives. It
// runs through a private ANSI256 renderer so the style always emits escapes:
// on a colorless test terminal the styling would otherwise collapse to the
// plain text and the assertions could not fail.
func mentionTestStyle() lipgloss.Style {
	renderer := lipgloss.NewRenderer(io.Discard)
	renderer.SetColorProfile(termenv.ANSI256)
	return renderer.NewStyle().Foreground(lipgloss.Color(DarkTokens().Brand)).Bold(true)
}

// TestHighlightMentionsStylesOnlyReferenceTokens proves the composer highlight
// marks path references — including folders — while leaving an "@" inside a word
// or a bare "@" as prose.
func TestHighlightMentionsStylesOnlyReferenceTokens(t *testing.T) {
	style := mentionTestStyle()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "leading", in: "@tui/app.go check", want: style.Render("@tui/app.go") + " check"},
		{name: "middle", in: "see @tui/app.go now", want: "see " + style.Render("@tui/app.go") + " now"},
		{name: "trailing punctuation", in: "@main.go, then", want: style.Render("@main.go") + ", then"},
		{name: "folder", in: "@pkg/ util", want: style.Render("@pkg/") + " util"},
		{name: "email stays prose", in: "mail foo@bar.com", want: "mail foo@bar.com"},
		{name: "bare at stays prose", in: "@ + x", want: "@ + x"},
	}
	for _, tt := range tests {
		got, _ := highlightMentions(style, tt.in, -1)
		if got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestHighlightMentionsRemapsCursorPastEscapes proves the cursor still lands
// where the caret is drawn: styling inserts escape runes, and a cursor that did
// not account for them would drift from the character the user is editing.
func TestHighlightMentionsRemapsCursorPastEscapes(t *testing.T) {
	style := mentionTestStyle()
	text, cursor := highlightMentions(style, "see @a.go now", 9)
	marked := insertAt(text, cursor, "|")
	if !strings.Contains(marked, style.Render("@a.go")+"| now") {
		t.Fatalf("cursor = %d rendered %q, want it just after the styled reference", cursor, marked)
	}
}

// TestComposerStylesMentionReferences proves the composer render path actually
// applies the mention style, so the highlight is not a dead helper.
func TestComposerStylesMentionReferences(t *testing.T) {
	pal := forcedPalette()
	pal.Mention = mentionTestStyle()
	s := New()
	s.Apply(TerminalResized{Width: 80, Height: 24})
	text := "read @tui/app.go now"
	s.Apply(ComposerChanged{Text: text, Cursor: len([]rune(text))})
	out := renderComposer(s, pal, ComputeLayout(s))
	if !strings.Contains(out, pal.Mention.Render("@tui/app.go")) {
		t.Fatalf("composer output did not style the reference:\n%q", out)
	}
}

// TestParseMentionsDedupesAndSkipsFolders proves the turn pipeline reads each
// referenced file at most once and never tries to attach a directory.
func TestParseMentionsDedupesAndSkipsFolders(t *testing.T) {
	got := parseMentions("see @tui/app.go and @pkg/ then @tui/app.go, plus @main.go")
	want := []string{"tui/app.go", "main.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseMentions = %v, want %v", got, want)
	}
}

// TestMentionContextReadsFilesAndWarnsOnFailures proves a resolvable reference
// contributes its bytes while an unreadable one warns explicitly instead of
// silently contributing empty context.
func TestMentionContextReadsFilesAndWarnsOnFailures(t *testing.T) {
	read := func(path string) (string, error) {
		if path == "tui/app.go" {
			return "package tui", nil
		}
		return "", errors.New("no such file")
	}
	text, images, warnings := ResolveMentions("see @tui/app.go and @missing.go", read, nil)
	if len(images) != 0 {
		t.Errorf("images = %d, want none", len(images))
	}
	if !strings.Contains(text, "tui/app.go") || !strings.Contains(text, "package tui") {
		t.Fatalf("context = %q, want the path and its content", text)
	}
	if strings.Contains(text, "missing.go") {
		t.Errorf("context = %q, want no block for an unreadable reference", text)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "missing.go") {
		t.Fatalf("warnings = %v, want one naming the missing reference", warnings)
	}
}

// A quoted reference resolves the whole path, including its spaces, so an
// attached filename is not truncated at the first word.
func TestMentionContextReadsQuotedPathWithSpaces(t *testing.T) {
	const path = "Notes 2026-11-28 at 4.15.58 PM.txt"
	read := func(got string) (string, error) {
		if got != path {
			return "", errors.New("no such file")
		}
		return "PNG", nil
	}
	text, images, warnings := ResolveMentions(`see @"`+path+`" now`, read, nil)
	if len(images) != 0 {
		t.Fatalf("images = %d, want none", len(images))
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
	if !strings.Contains(text, path) {
		t.Fatalf("context = %q, want the full path", text)
	}
}

// TestMentionContextNilReaderResolvesNothing proves the feature is off when the
// owner installs no reader: "@" stays a completion affordance and no context is
// invented.
func TestMentionContextNilReaderResolvesNothing(t *testing.T) {
	text, images, warnings := ResolveMentions("see @a.go", nil, nil)
	if text != "" || len(images) != 0 || len(warnings) != 0 {
		t.Fatalf("got (%q, %d images, %v), want nothing resolved with a nil reader", text, len(images), warnings)
	}
}

// An image reference is not text context. It is validated by the image seam and
// carried as the block the model can observe, even when a text reader exists.
func TestMentionContextAttachesImageAsImageInput(t *testing.T) {
	const path = "Screenshot 2026-11-28 at 5.06.31 PM.png"
	image := ai.ImageContent{MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
	text, images, warnings := ResolveMentions(
		`look at @"`+path+`"`,
		func(string) (string, error) { t.Fatal("an image was read as text"); return "", nil },
		func(got string) (ai.ImageContent, error) {
			if got != path {
				return ai.ImageContent{}, errors.New("no such file")
			}
			return image, nil
		},
	)
	if text != "" {
		t.Fatalf("text context = %q, want no text block for an image", text)
	}
	if len(images) != 1 || images[0].Path != path || images[0].Content.MediaType != image.MediaType {
		t.Fatalf("images = %+v, want the referenced image", images)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
}

// A runtime without an image seam must not read the image as text or pretend it
// was attached. The warning names the artifact.
func TestMentionContextWithoutImageReaderWarns(t *testing.T) {
	const path = "Screenshot.png"
	text, images, warnings := ResolveMentions("see @"+path, func(string) (string, error) {
		t.Fatal("an image was read as text")
		return "", nil
	}, nil)
	if text != "" || len(images) != 0 {
		t.Fatalf("got (%q, %d images), want no attachment", text, len(images))
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], path) {
		t.Fatalf("warnings = %v, want one naming the image", warnings)
	}
}

// TestRunTurnInjectsMentionedFileContent is the end-to-end contract: a prompt
// naming a file delivers that file's real bytes to the model, alongside the
// loop's own system prompt. The bytes travel in the request's runtime suffix;
// the system prefix stays stable so the provider cache survives the turn.
func TestRunTurnInjectsMentionedFileContent(t *testing.T) {
	var captured ai.Request
	loop, err := agent.New(agent.Config{
		Model:  ai.Model{ID: "m", Provider: "p"},
		System: []ai.SystemPromptBlock{{Text: "base system prompt"}},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			captured = req
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetMentionReader(func(path string) (string, error) {
		if path != "tui/app.go" {
			return "", errors.New("no such file")
		}
		return "package tui\nconst sentinel = 1", nil
	})
	p.runTurn("explain @tui/app.go")

	if !runtimeContains(captured.Messages, "sentinel = 1") {
		t.Fatalf("runtime tail = %#v, want the referenced file content attached", captured.Messages)
	}
	if systemContains(captured.System, "sentinel = 1") {
		t.Fatalf("system = %+v, want the referenced bytes out of the cached prefix", captured.System)
	}
	if !systemContains(captured.System, "base system prompt") {
		t.Fatalf("system = %+v, want the base system prompt preserved", captured.System)
	}
}

// TestRunTurnWarnsOnUnreadableMention proves a bad reference becomes a visible
// warning rather than a silent omission.
func TestRunTurnWarnsOnUnreadableMention(t *testing.T) {
	p := NewProgram(scriptedLoop(t, "ok"), "test", 0)
	p.SetMentionReader(func(string) (string, error) { return "", errors.New("no such file") })
	p.runTurn("see @gone.go")

	var notices []string
	done := false
	timeout := time.After(2 * time.Second)
	for !done {
		select {
		case event := <-p.events:
			switch e := event.(type) {
			case Notice:
				notices = append(notices, e.Text)
			case AssistantDone:
				done = true
			}
		case <-timeout:
			t.Fatal("turn never completed")
		}
	}
	if !strings.Contains(strings.Join(notices, "\n"), "@gone.go") {
		t.Fatalf("notices = %v, want one naming the missing reference", notices)
	}
}

// TestRunTurnClearsMentionContextBetweenTurns proves per-turn context does not
// leak: a prompt with no reference must not inherit the previous turn's files.
func TestRunTurnClearsMentionContextBetweenTurns(t *testing.T) {
	var requests []ai.Request
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			requests = append(requests, req)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetMentionReader(func(string) (string, error) { return "SENTINEL CONTENT", nil })
	p.runTurn("read @a.go")
	p.runTurn("just chatting")

	if len(requests) != 2 {
		t.Fatalf("captured %d requests, want 2", len(requests))
	}
	if !runtimeContains(requests[0].Messages, "SENTINEL CONTENT") {
		t.Fatalf("first request = %#v, want the reference attached", requests[0].Messages)
	}
	if runtimeContains(requests[1].Messages, "SENTINEL CONTENT") {
		t.Fatalf("second request = %#v, want the previous turn's context cleared", requests[1].Messages)
	}
}

// runtimeContains reports whether the request's trailing runtime state holds
// needle.
func runtimeContains(messages []ai.Message, needle string) bool {
	if len(messages) == 0 {
		return false
	}
	tail, ok := messages[len(messages)-1].(ai.RuntimeStateMessage)
	return ok && strings.Contains(tail.Text, needle)
}

// systemContains reports whether any system block holds needle.
func systemContains(blocks []ai.SystemPromptBlock, needle string) bool {
	for _, block := range blocks {
		if strings.Contains(block.Text, needle) {
			return true
		}
	}
	return false
}

// A referenced image reaches the model as an image block, not as text and not
// only as a path the model would have to rediscover with a tool.
func TestRunTurnAttachesImageToTheUserMessage(t *testing.T) {
	var captured ai.Request
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "vision", Provider: "p", InputModalities: []string{"text", "image"}},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			captured = req
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetMentionImageReader(func(path string) (ai.ImageContent, error) {
		if path != "Screenshot.png" {
			return ai.ImageContent{}, errors.New("no such file")
		}
		return ai.ImageContent{MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}, nil
	})
	p.runTurn("see @Screenshot.png")

	images := requestImages(captured.Messages)
	if len(images) != 1 || images[0].MediaType != "image/png" {
		t.Fatalf("request images = %+v, want the referenced image block", images)
	}
}

// A model that does not advertise image input must not be handed pixels. The
// runtime says the reference was withheld instead of letting the transcript
// imply an observation that never happened.
func TestRunTurnWithholdsImageFromTextOnlyModel(t *testing.T) {
	var captured ai.Request
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "text-only", Provider: "p", InputModalities: []string{"text"}},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			captured = req
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetMentionImageReader(func(string) (ai.ImageContent, error) {
		return ai.ImageContent{MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}, nil
	})
	p.runTurn("see @Screenshot.png")

	if images := requestImages(captured.Messages); len(images) != 0 {
		t.Fatalf("request images = %+v, want none for a text-only model", images)
	}
	var notices []string
drain:
	for {
		select {
		case event := <-p.events:
			if notice, ok := event.(Notice); ok {
				notices = append(notices, notice.Text)
			}
		default:
			break drain
		}
	}
	joined := strings.Join(notices, "\n")
	for _, want := range []string{"Screenshot.png", "does not accept image input"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("notices = %v, want %q", notices, want)
		}
	}
}

// requestImages returns every image block in a request's user messages.
func requestImages(messages []ai.Message) []ai.ImageContent {
	var out []ai.ImageContent
	for _, message := range messages {
		user, ok := message.(ai.UserMessage)
		if !ok {
			continue
		}
		for _, block := range user.Content {
			if image, ok := block.(ai.ImageContent); ok {
				out = append(out, image)
			}
		}
	}
	return out
}
