package agenttx

import (
	"path"
	"strings"
)

// ControlCommand is a parsed top-level invocation of the agent-tx CLI
// (`tx`/`agent-tx`) used to inspect or change transaction lifecycle.
type ControlCommand struct {
	// Binary is the invoked program name.
	Binary string
	// Subcommand is the first positional token after the program.
	Subcommand string
	// TxID is the positional transaction id for commit/abort, when present.
	TxID string
	// DryRun reports --dry-run: a commit inspects conflict state only.
	DryRun bool
	// Force reports --force: the caller asked to overwrite concurrent host
	// changes. The model-facing shell refuses this human override so host
	// drift cannot be silently discarded.
	Force bool
	// Help reports --help/-h: the command is documentation, not an apply.
	Help bool
}

// ParseControlCommand recognizes a shell command whose first actionable
// segment invokes the agent-tx CLI. Leading workspace cd/pushd segments are
// ignored because transaction control state lives at the workspace root.
//
// The command must start with that control verb (after cd) so a compound
// command whose later segment merely mentions tx is not executed outside its
// transaction boundary.
func ParseControlCommand(command string) (ControlCommand, bool) {
	for _, segment := range controlSegments(command) {
		words := controlWords(segment)
		if len(words) == 0 {
			continue
		}
		program, args := controlProgramAndArgs(words)
		if program == "" {
			continue
		}
		switch path.Base(program) {
		case "cd", "pushd", "popd", "true", ":":
			continue
		case "tx", "agent-tx":
			control := ControlCommand{Binary: path.Base(program)}
			control.Subcommand = controlArg(args)
			rest := controlArgsAfter(args, control.Subcommand)
			for _, arg := range args {
				switch arg {
				case "--help", "-h":
					control.Help = true
				case "--dry-run":
					control.DryRun = true
				case "--force":
					control.Force = true
				}
			}
			if control.Subcommand == "commit" || control.Subcommand == "abort" {
				control.TxID = controlArg(rest)
			}
			return control, true
		default:
			return ControlCommand{}, false
		}
	}
	return ControlCommand{}, false
}

func controlSegments(command string) []string {
	var (
		segments []string
		current  strings.Builder
		quoted   bool
		quote    rune
	)
	flush := func() {
		segments = append(segments, current.String())
		current.Reset()
	}
	for _, r := range command {
		if quoted {
			current.WriteRune(r)
			if r == quote {
				quoted = false
			}
			continue
		}
		switch r {
		case '\'', '"':
			quoted = true
			quote = r
			current.WriteRune(r)
		case ';', '&', '|', '\n', '(', ')':
			flush()
		default:
			current.WriteRune(r)
		}
	}
	flush()
	return segments
}

func controlWords(segment string) []string {
	var (
		words   []string
		current strings.Builder
		quoted  bool
		quote   rune
	)
	flush := func() {
		if current.Len() > 0 {
			words = append(words, current.String())
			current.Reset()
		}
	}
	for _, r := range segment {
		if quoted {
			if r == quote {
				quoted = false
				continue
			}
			current.WriteRune(r)
			continue
		}
		switch r {
		case '\'', '"':
			quoted = true
			quote = r
		case ' ', '\t':
			flush()
		default:
			current.WriteRune(r)
		}
	}
	flush()
	return words
}

func controlProgramAndArgs(words []string) (string, []string) {
	i := 0
	for i < len(words) {
		word := words[i]
		if strings.Contains(word, "=") && !strings.HasPrefix(word, "=") &&
			!strings.HasPrefix(word, "-") && controlAssignment(word) {
			i++
			continue
		}
		switch path.Base(words[i]) {
		case "sudo", "command", "env", "nice", "ionice", "time", "nohup", "exec", "stdbuf":
			i++
			for i < len(words) && (strings.HasPrefix(words[i], "-") || controlAssignment(words[i])) {
				i++
			}
			continue
		}
		break
	}
	if i >= len(words) {
		return "", nil
	}
	return words[i], words[i+1:]
}

func controlAssignment(word string) bool {
	name, _, ok := strings.Cut(word, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

func controlArg(args []string) string {
	for _, arg := range args {
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		if strings.ContainsAny(arg, "<>") {
			break
		}
		return arg
	}
	return ""
}

func controlArgsAfter(args []string, sub string) []string {
	if sub == "" {
		return nil
	}
	for index, arg := range args {
		if arg == sub {
			return args[index+1:]
		}
	}
	return nil
}
