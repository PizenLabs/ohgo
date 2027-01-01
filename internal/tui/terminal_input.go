package tui

// Terminal-input isolation.
//
// A terminal control sequence is not text. Bubble Tea decodes a *complete* SGR
// mouse report into tea.MouseMsg, but its input decoder is byte-stream based in
// a way that matters here:
//
//   - if the leading ESC is delivered in its own read, it becomes KeyEscape and
//     the remaining bytes are decoded as printable runes;
//   - when several reports follow that ESC, every report lands in one
//     KeyRunes message (e.g. "[<65;96;26M[<65;96;26M[<65;97;24M");
//   - and if a sequence is split at any byte boundary, the pieces arrive as
//     separate KeyRunes messages.
//
// The recogniser at this boundary consumes any terminal control sequence —
// CSI (including SGR mouse reports) and OSC — that arrives complete or split
// across messages. It retains a partial sequence until its terminator arrives
// and only ever returns ordinary text for the composer. Nothing here inspects
// assistant text, tool output, or a rendered row: provider protocol and
// terminal protocol are both decoded at their own boundaries, and the
// presentation layer never contains a cleanup regex.
//
// ESC is ambiguous on a terminal: it is both the Escape key and the first byte
// of every CSI/OSC sequence. When mouse reporting is enabled the program
// therefore defers a lone ESC for one short frame (escDisambiguationDelay) so
// a fragmented sequence can claim it. A real Escape still dispatches, just
// after that frame. In selection mode the Escape dispatches immediately and is
// still remembered so a split tail can be consumed. This is protocol
// disambiguation, not UI animation: no runtime path sleeps.

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// maxMouseSequenceBytes bounds one CSI sequence so a malformed fragment cannot
// grow memory while waiting for an impossible terminator.
const maxMouseSequenceBytes = 64

// escDisambiguationDelay is how long a lone ESC waits for the rest of a
// possible CSI/OSC sequence. One 60 Hz frame is enough for a terminal that
// wrote the sequence in more than one packet; a real Escape key costs only this
// frame, and only while mouse reporting is enabled.
const escDisambiguationDelay = 16 * time.Millisecond

// escFlushMsg releases a deferred Escape key once no protocol sequence claimed it.
type escFlushMsg struct{ seq int }

// sgrScan is the recogniser's verdict for one candidate byte slice.
type sgrScan int

const (
	// sgrNoMatch means the bytes are not an SGR mouse report or CSI sequence.
	// They are ordinary input.
	sgrNoMatch sgrScan = iota
	// sgrPartial means more bytes are required; the candidate is retained.
	sgrPartial
	// sgrComplete means one full sequence was recognised.
	sgrComplete
	// sgrInvalid means the candidate began like a sequence and then violated
	// the grammar. Its bytes are protocol-shaped, never prose.
	sgrInvalid
)

// terminalKey is the result of decoding one key message at the terminal-input
// boundary.
type terminalKey struct {
	// msg is the ordinary key to continue with. It is only meaningful when
	// done is false.
	msg tea.KeyMsg
	// reports are semantic mouse events recovered from printable runes.
	reports []tea.MouseMsg
	// cmds are follow-up commands (the deferred-Escape timer).
	cmds []tea.Cmd
	// flushEsc reports that a deferred Escape must be processed before msg.
	flushEsc bool
	// done reports that no ordinary key remains to process.
	done bool
}

// decodeTerminalInput isolates terminal protocol from user input.
//
// It runs before any overlay or composer sees the key, so a fragmented report
// or terminal response cannot be typed into a picker filter, a rename buffer,
// or the main composer.
func (p *Program) decodeTerminalInput(msg tea.KeyMsg) terminalKey {
	out := terminalKey{msg: msg}
	if msg.Type == tea.KeyRunes && msg.Paste {
		// Bracketed paste is user text by contract. It can legitimately
		// contain protocol-shaped prose (a documentation capture, for
		// example), so it never enters the recogniser and ends any pending
		// sequence instead.
		out.flushEsc = p.pendingEsc
		p.pendingEsc = false
		p.escSeq++
		p.mouseInput = ""
		p.mouseEscSeen = false
		p.osc = false
		p.oscEsc = false
		return out
	}
	if msg.Type != tea.KeyRunes && msg.Type != tea.KeySpace {
		return p.decodeTerminalNonRune(msg, out)
	}
	text := string(msg.Runes)
	if msg.Type == tea.KeySpace {
		text = " "
	}
	return p.decodeTerminalText(text, msg, out)
}

// decodeTerminalNonRune handles special keys, including Escape and the BEL
// that terminates an OSC sequence.
func (p *Program) decodeTerminalNonRune(msg tea.KeyMsg, out terminalKey) terminalKey {
	if p.osc {
		switch msg.Type {
		case tea.KeyEscape:
			// ESC may be the first byte of ST (ESC \).
			p.oscEsc = true
			out.done = true
			return out
		case tea.KeyCtrlG:
			// BEL terminates an OSC sequence.
			p.osc = false
			p.oscEsc = false
			out.done = true
			return out
		case tea.KeyCtrlC:
			// The reflex abort key must stay reachable.
			p.osc = false
			p.oscEsc = false
			out.flushEsc = p.pendingEsc
			p.pendingEsc = false
			p.escSeq++
			return out
		default:
			// No other key belongs to an OSC payload.
			p.osc = false
			p.oscEsc = false
			out.done = true
			return out
		}
	}
	if msg.Type == tea.KeyEscape {
		// A real ESC ends any retained CSI fragment: the terminal abandoned
		// that sequence.
		p.mouseInput = ""
		if p.pendingEsc {
			// A second Escape is a real key: dispatch the one already waiting
			// and let this one become the new key event.
			p.pendingEsc = false
			p.escSeq++
			out.flushEsc = true
			return out
		}
		if !p.mouseReporting || p.live != nil {
			// Selection and output-first modes do not defer Escape; remember
			// it so a split tail can still be recognised as protocol.
			p.mouseEscSeen = true
			return out
		}
		p.pendingEsc = true
		p.mouseEscSeen = true
		p.escSeq++
		seq := p.escSeq
		out.cmds = append(out.cmds, tea.Tick(escDisambiguationDelay, func(time.Time) tea.Msg {
			return escFlushMsg{seq: seq}
		}))
		out.done = true
		return out
	}
	// Any non-rune key ends a candidate. A deferred ESC is real and is
	// dispatched before this key.
	out.flushEsc = p.pendingEsc
	p.pendingEsc = false
	p.escSeq++
	p.mouseInput = ""
	p.mouseEscSeen = false
	p.osc = false
	p.oscEsc = false
	return out
}

// decodeTerminalText routes rune input through the protocol state machine.
func (p *Program) decodeTerminalText(text string, msg tea.KeyMsg, out terminalKey) terminalKey {
	if p.osc {
		return p.consumeOSCText(text, msg, out)
	}
	if p.mouseInput != "" {
		return p.consumeTerminalProtocol(text, msg, out)
	}
	switch {
	case msg.Alt && strings.HasPrefix(text, "["):
		// Bubble Tea consumed ESC as the Alt modifier; the rest is CSI.
		return p.consumeTerminalProtocol(text, msg, out)
	case msg.Alt && strings.HasPrefix(text, "]"):
		return p.consumeOSCStart(text[1:], msg, out)
	case p.mouseReporting && strings.HasPrefix(text, "[<"):
		// Consecutive reports can arrive in separate messages without a new
		// leading ESC once the first report established protocol mode.
		return p.consumeTerminalProtocol(text, msg, out)
	case p.mouseEscSeen && strings.HasPrefix(text, "["):
		p.mouseEscSeen = false
		return p.consumeTerminalProtocol(text, msg, out)
	case p.mouseEscSeen && strings.HasPrefix(text, "]"):
		p.mouseEscSeen = false
		return p.consumeOSCStart(text[1:], msg, out)
	}
	if p.pendingEsc {
		p.pendingEsc = false
		p.escSeq++
		out.flushEsc = true
	}
	p.mouseEscSeen = false
	out.msg = msg
	return out
}

// consumeTerminalProtocol scans text for any number of CSI sequences,
// including SGR mouse reports.
//
// It returns the ordinary text that surrounds them, the semantic events, and
// whether any protocol bytes were recognised or retained. A partial sequence
// is held in p.mouseInput; a malformed protocol-shaped run is dropped rather
// than returned as text, because protocol bytes must never reach the composer.
func (p *Program) consumeTerminalProtocol(text string, msg tea.KeyMsg, out terminalKey) terminalKey {
	continuing := p.mouseInput != ""
	candidate := text
	if continuing {
		candidate = p.mouseInput + text
		p.mouseInput = ""
	}

	var ordinary strings.Builder
	var reports []tea.MouseMsg
	consumed := continuing
	// protocolNext marks a position where another sequence introduced by ESC
	// (or a concatenated report in the same read) can begin. Once ordinary
	// bytes are emitted, a bare '[' is prose and must stay prose.
	protocolNext := true

scan:
	for i := 0; i < len(candidate); {
		if !protocolNext {
			ordinary.WriteByte(candidate[i])
			i++
			continue
		}
		if candidate[i] == '\x1b' {
			if i+1 < len(candidate) && candidate[i+1] == '[' {
				i++
				continue
			}
			ordinary.WriteByte(candidate[i])
			i++
			protocolNext = false
			continue
		}
		if candidate[i] != '[' {
			ordinary.WriteByte(candidate[i])
			i++
			protocolNext = false
			continue
		}
		if len(candidate)-i > maxMouseSequenceBytes {
			consumed = true
			i++
			protocolNext = false
			continue
		}
		if i+1 >= len(candidate) {
			p.mouseInput = candidate[i:]
			consumed = true
			break scan
		}
		if candidate[i+1] == '<' {
			n, report, state := scanSGRMouse(candidate[i:])
			switch state {
			case sgrComplete:
				consumed = true
				if p.mouseReporting {
					reports = append(reports, report)
				}
				i += n
				continue
			case sgrPartial:
				p.mouseInput = candidate[i:]
				consumed = true
				break scan
			case sgrInvalid:
				consumed = true
				if n < 1 {
					n = 1
				}
				i += n
				protocolNext = false
				continue
			}
		}
		n, state := scanCSI(candidate[i:])
		switch state {
		case sgrComplete:
			consumed = true
			i += n
			continue
		case sgrPartial:
			p.mouseInput = candidate[i:]
			consumed = true
			break scan
		default:
			consumed = true
			i++
			protocolNext = false
			continue
		}
	}

	if consumed {
		if p.pendingEsc {
			p.pendingEsc = false
			p.escSeq++
		}
		p.mouseEscSeen = false
		out.reports = append(out.reports, reports...)
		if ordinary.Len() == 0 {
			out.done = true
			return out
		}
		out.msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(ordinary.String())}
		if len(out.msg.Runes) == 1 && out.msg.Runes[0] == ' ' {
			out.msg.Type = tea.KeySpace
		}
		return out
	}
	if p.pendingEsc {
		p.pendingEsc = false
		p.escSeq++
		out.flushEsc = true
	}
	p.mouseEscSeen = false
	out.msg = msg
	return out
}

// scanCSI recognises any CSI sequence: '[' parameter-bytes intermediate-bytes
// final-byte, where final is 0x40..0x7e. It returns sgrComplete with the total
// width, sgrPartial at end of input, or sgrInvalid at the first offending byte.
func scanCSI(sequence string) (int, sgrScan) {
	if sequence == "" || sequence[0] != '[' {
		return 0, sgrNoMatch
	}
	i := 1
	for i < len(sequence) && sequence[i] >= 0x30 && sequence[i] <= 0x3f {
		i++
	}
	for i < len(sequence) && sequence[i] >= 0x20 && sequence[i] <= 0x2f {
		i++
	}
	if i >= len(sequence) {
		return len(sequence), sgrPartial
	}
	if sequence[i] >= 0x40 && sequence[i] <= 0x7e {
		return i + 1, sgrComplete
	}
	return i, sgrInvalid
}

// consumeOSCStart enters OSC consumption after the ESC ] introducer.
func (p *Program) consumeOSCStart(payload string, msg tea.KeyMsg, out terminalKey) terminalKey {
	if p.pendingEsc {
		p.pendingEsc = false
		p.escSeq++
	}
	p.mouseEscSeen = false
	p.mouseInput = ""
	p.osc = true
	p.oscEsc = false
	return p.consumeOSCText(payload, msg, out)
}

// consumeOSCText consumes an OSC payload until BEL or ST (ESC \), dropping it.
// Any ordinary text after the terminator resumes normal decoding.
func (p *Program) consumeOSCText(text string, msg tea.KeyMsg, out terminalKey) terminalKey {
	if p.oscEsc || msg.Alt {
		if strings.HasPrefix(text, "\\") {
			p.osc = false
			p.oscEsc = false
			text = text[1:]
			if text == "" {
				out.done = true
				return out
			}
			return p.decodeTerminalText(text, msg, out)
		}
		if p.oscEsc {
			p.oscEsc = false
			// ESC was not ST; drop it and keep consuming payload below.
		}
		if msg.Alt {
			// An Alt rune inside OSC is still payload.
			out.done = true
			return out
		}
	}
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\a':
			p.osc = false
			rest := text[i+1:]
			if rest == "" {
				out.done = true
				return out
			}
			return p.decodeTerminalText(rest, msg, out)
		case '\x1b':
			if i+1 < len(text) && text[i+1] == '\\' {
				p.osc = false
				rest := text[i+2:]
				if rest == "" {
					out.done = true
					return out
				}
				return p.decodeTerminalText(rest, msg, out)
			}
			p.oscEsc = true
			out.done = true
			return out
		}
	}
	out.done = true
	return out
}

// scanSGRMouse recognises one report:
//
//	[ESC] [ < Cb ; Cx ; Cy (M|m)
//
// The leading ESC is optional because Bubble Tea may already have consumed it
// as KeyEscape. Coordinates are 1-based on the wire and 0-based in tea.MouseMsg.
// Cb carries the button, the motion bit (32), the wheel bit (64), and the
// modifier bits.
//
// consumed is the number of bytes before the first violation on sgrInvalid, and
// the full length on sgrComplete and sgrPartial.
func scanSGRMouse(sequence string) (int, tea.MouseMsg, sgrScan) {
	if sequence == "" {
		return 0, tea.MouseMsg{}, sgrNoMatch
	}
	i := 0
	if sequence[i] == '\x1b' {
		i++
		if i == len(sequence) {
			return len(sequence), tea.MouseMsg{}, sgrPartial
		}
	}
	if sequence[i] != '[' {
		return 0, tea.MouseMsg{}, sgrNoMatch
	}
	i++
	if i == len(sequence) {
		return len(sequence), tea.MouseMsg{}, sgrPartial
	}
	if sequence[i] != '<' {
		return 0, tea.MouseMsg{}, sgrNoMatch
	}
	i++
	if i == len(sequence) {
		return len(sequence), tea.MouseMsg{}, sgrPartial
	}

	var values [3]int
	for field := 0; field < 3; field++ {
		if i == len(sequence) {
			return len(sequence), tea.MouseMsg{}, sgrPartial
		}
		if sequence[i] < '0' || sequence[i] > '9' {
			return i, tea.MouseMsg{}, sgrInvalid
		}
		value := 0
		digits := 0
		for i < len(sequence) && sequence[i] >= '0' && sequence[i] <= '9' {
			value = value*10 + int(sequence[i]-'0')
			i++
			digits++
			if digits > 6 {
				return i, tea.MouseMsg{}, sgrInvalid
			}
		}
		values[field] = value
		if field < 2 {
			if i == len(sequence) {
				return len(sequence), tea.MouseMsg{}, sgrPartial
			}
			if sequence[i] != ';' {
				return i, tea.MouseMsg{}, sgrInvalid
			}
			i++
		}
	}
	if i == len(sequence) {
		return len(sequence), tea.MouseMsg{}, sgrPartial
	}
	final := sequence[i]
	if final != 'M' && final != 'm' {
		return i, tea.MouseMsg{}, sgrInvalid
	}
	i++
	if i > maxMouseSequenceBytes {
		return i, tea.MouseMsg{}, sgrInvalid
	}

	cb, x, y := values[0], values[1]-1, values[2]-1
	if x < 0 || y < 0 {
		return i, tea.MouseMsg{}, sgrInvalid
	}

	msg := tea.MouseMsg{X: x, Y: y}
	if cb&4 != 0 {
		msg.Shift = true
	}
	if cb&8 != 0 {
		msg.Alt = true
	}
	if cb&16 != 0 {
		msg.Ctrl = true
	}
	button := cb & 3
	wheel := cb&64 != 0
	motion := cb&32 != 0

	switch {
	case wheel:
		msg.Action = tea.MouseActionPress
		if button == 0 {
			msg.Button = tea.MouseButtonWheelUp
		} else {
			msg.Button = tea.MouseButtonWheelDown
		}
	case motion:
		msg.Action = tea.MouseActionMotion
		msg.Button = mouseButtonFor(button)
	case final == 'm':
		msg.Action = tea.MouseActionRelease
		if button == 3 {
			msg.Button = tea.MouseButtonNone
		} else {
			msg.Button = mouseButtonFor(button)
		}
	default:
		msg.Action = tea.MouseActionPress
		msg.Button = mouseButtonFor(button)
	}
	return i, msg, sgrComplete
}

// mouseButtonFor maps the SGR button code to Bubble Tea's button vocabulary.
func mouseButtonFor(code int) tea.MouseButton {
	switch code {
	case 0:
		return tea.MouseButtonLeft
	case 1:
		return tea.MouseButtonMiddle
	case 2:
		return tea.MouseButtonRight
	default:
		return tea.MouseButtonNone
	}
}
