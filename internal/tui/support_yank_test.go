package tui

import (
	"bytes"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func supportYankProgram(t *testing.T, answer string) (*Program, *bytes.Buffer) {
	t.Helper()
	p := NewProgram(nil, "test", 0)
	var out bytes.Buffer
	p.termOut = &out
	p.clipboard = OSC52Sequence
	p.state.Width, p.state.Height = 100, 30
	p.state.Apply(SupportOpened{Model: "m"})
	if answer != "" {
		p.state.Apply(SupportStarted{Seq: 1, Request: "what is Go?", Model: "m"})
		p.state.Apply(SupportDone{Seq: 1, Text: answer})
	}
	return p, &out
}

// Two y presses with an empty support composer copy the current answer as
// logical text: raw markdown survives, terminal controls do not, and the
// ephemeral panel is neither closed nor copied into the transcript.
func TestSupportYYCopiesAnswer(t *testing.T) {
	answer := "Go is \x1b[1mcompiled\x1b[0m.\r\n\r\n```go\nfmt.Println()\n```\n"
	p, out := supportYankProgram(t, answer)
	entriesBefore := len(p.state.Entries)

	keyPress(p, runes("y"))
	if p.state.SupportPanel.Input != "y" {
		t.Fatalf("single y did not stay composer text: %q", p.state.SupportPanel.Input)
	}
	if out.Len() != 0 || p.state.CopyNotice == copyNoticeText {
		t.Fatal("a single y reported a copy")
	}

	keyPress(p, runes("y"))
	want := "Go is compiled.\n\n```go\nfmt.Println()\n```\n"
	if got := transportDecode(t, out.String()); got != want {
		t.Fatalf("clipboard = %q, want logical support answer %q", got, want)
	}
	if p.state.CopyNotice != copyNoticeText {
		t.Fatalf("copy notice = %q, want %q", p.state.CopyNotice, copyNoticeText)
	}
	if p.state.SupportPanel.Input != "" || p.state.SupportPanel.Cursor != 0 {
		t.Fatalf("chord left composer text behind: %q at %d", p.state.SupportPanel.Input, p.state.SupportPanel.Cursor)
	}
	if p.state.SupportPanel == nil || p.state.SupportPanel.Status != SupportCompleted {
		t.Fatal("yy disturbed the completed support panel")
	}
	if len(p.state.Entries) != entriesBefore {
		t.Fatalf("yy changed transcript entries from %d to %d", entriesBefore, len(p.state.Entries))
	}
}

// Fast typing may arrive as one KeyRunes batch; pasted text and drafts must
// never be mistaken for the chord.
func TestSupportYYChordBoundary(t *testing.T) {
	// Batched "yy" from an empty composer triggers.
	p, out := supportYankProgram(t, "answer")
	keyPress(p, runes("yy"))
	if got := transportDecode(t, out.String()); got != "answer" {
		t.Fatalf("batched yy copied %q, want answer", got)
	}

	// A paste of "yy" is literal text, not the chord.
	p, out = supportYankProgram(t, "answer")
	keyPress(p, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("yy"), Paste: true})
	if p.state.SupportPanel.Input != "yy" {
		t.Fatalf("pasted yy = %q, want literal text", p.state.SupportPanel.Input)
	}
	if out.Len() != 0 {
		t.Fatal("pasted yy wrote to the clipboard")
	}

	// With a draft in the composer, yy appends as text.
	p, out = supportYankProgram(t, "answer")
	keyPress(p, runes("yes"))
	keyPress(p, runes("yy"))
	if p.state.SupportPanel.Input != "yesyy" {
		t.Fatalf("draft after yy = %q, want yesyy", p.state.SupportPanel.Input)
	}
	if out.Len() != 0 {
		t.Fatal("yy copied over an existing draft")
	}

	// Without an answer, yy stays text so the composer is never hijacked.
	p, out = supportYankProgram(t, "")
	keyPress(p, runes("yy"))
	if p.state.SupportPanel.Input != "yy" {
		t.Fatalf("yy with no answer = %q, want literal text", p.state.SupportPanel.Input)
	}
	if out.Len() != 0 {
		t.Fatal("yy with no answer reported a copy")
	}
}

// A running turn owns the keyboard: yy cannot copy a partial answer or enter
// the composer. A disabled clipboard never claims success.
func TestSupportYYRunningAndDisabledClipboard(t *testing.T) {
	p, out := supportYankProgram(t, "")
	p.state.Apply(SupportStarted{Seq: 1, Request: "q", Model: "m"})
	p.state.Apply(SupportDelta{Seq: 1, Text: "partial"})
	keyPress(p, runes("yy"))
	if p.state.SupportPanel.Input != "" {
		t.Fatalf("running support accepted composer text: %q", p.state.SupportPanel.Input)
	}
	if out.Len() != 0 || p.state.CopyNotice == copyNoticeText {
		t.Fatal("running support reported a copy")
	}

	p, out = supportYankProgram(t, "answer")
	p.clipboard = nil
	keyPress(p, runes("yy"))
	if out.Len() != 0 || p.state.CopyNotice == copyNoticeText {
		t.Fatal("disabled clipboard claimed a copy")
	}
	found := false
	for _, e := range p.state.Entries {
		if e.Kind == EntryNotice && strings.Contains(e.Notice, "clipboard is unavailable") {
			found = true
		}
	}
	if !found {
		t.Fatalf("entries = %+v, want an unavailable-clipboard notice", p.state.Entries)
	}
}

// The compact footer advertises the chord only in the idle/completed state
// where it works.
func TestSupportFooterAdvertisesYY(t *testing.T) {
	s := openCompletedSupport(t, "plain answer")
	if out := stripANSI(Render(s)); !strings.Contains(out, "yy copy") {
		t.Fatal("completed support footer does not advertise yy copy")
	}
	running := New()
	running.Width, running.Height = 100, 30
	running.Apply(SupportOpened{Model: "m"})
	running.Apply(SupportStarted{Seq: 1, Request: "q", Model: "m"})
	if out := stripANSI(Render(running)); strings.Contains(out, "yy copy") {
		t.Fatal("running support footer advertises a chord that is disabled")
	}
}
