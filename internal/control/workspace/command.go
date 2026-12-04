package workspace

import (
	"path"
	"strings"
)

// shellPrograms are command names a single-line request may open with. A
// request that begins with one of these and carries shell arguments is a
// command line, not prose: it asks to run the named program, so treating it as
// a read objective withholds the execution surface the request needs.
//
// The list is deliberately finite. Unknown programs are not guessed from
// position alone; a user may type a path (accepted below) or a natural request
// whose first word happens to be a program name.
var shellPrograms = map[string]bool{
	"ag": true, "ansible": true, "apt": true, "apt-get": true, "awk": true,
	"bash": true, "brew": true, "bun": true, "cargo": true, "chmod": true,
	"chown": true, "cmake": true, "composer": true, "cp": true, "curl": true,
	"cut": true, "deno": true, "df": true, "dig": true, "docker": true,
	"docker-compose": true, "dotnet": true, "du": true, "dnf": true,
	"echo": true, "env": true, "eslint": true, "file": true, "fish": true,
	"flutter": true, "gh": true, "git": true, "glab": true, "go": true,
	"grep": true, "gunicorn": true, "gzip": true, "gunzip": true,
	"head": true, "helm": true, "http-server": true, "java": true,
	"javac": true, "jq": true, "kill": true, "kubectl": true, "ln": true,
	"live-server": true, "lsof": true, "ls": true, "mkdir": true,
	"mongosh": true, "mvn": true, "mvnw": true, "mysql": true, "nc": true,
	"netstat": true, "npx": true, "npm": true, "nslookup": true, "pacman": true,
	"php": true, "pgrep": true, "ping": true, "pip": true, "pip3": true,
	"pkill": true, "pnpm": true, "pod": true, "podman": true, "printf": true,
	"ps": true, "psql": true, "pytest": true, "pwd": true, "redis-cli": true,
	"rg": true, "rm": true, "rmdir": true, "rsync": true, "rustup": true,
	"scp": true, "sed": true, "service": true, "sh": true, "sort": true,
	"sqlite3": true, "ssh": true, "ss": true, "stat": true, "sudo": true,
	"systemctl": true, "tail": true, "tar": true, "telnet": true,
	"terraform": true, "tofu": true, "tr": true, "traceroute": true,
	"tsc": true, "touch": true, "unzip": true, "uvicorn": true, "vite": true,
	"wc": true, "webpack": true, "wget": true, "xargs": true,
	"xcodebuild": true, "yarn": true, "yq": true, "zsh": true, "zip": true,
}

// ambiguousShellPrograms also occur as ordinary English words or verbs. They
// count as a command only when the arguments carry shell syntax; otherwise
// "open the page" or "find the bug" stays a natural request.
var ambiguousShellPrograms = map[string]bool{
	"cat": true, "find": true, "make": true, "node": true, "open": true,
	"python": true, "python3": true,
}

// IsShellCommand reports whether a request is itself a single-line shell
// command rather than prose that names one.
//
// The distinction is about capability, not authority: a command line asks the
// runtime to run a program, so its contract must require execution. The
// security boundary still evaluates the command, and a mutating command still
// passes the approval gate. The predicate is conservative: multi-line input,
// questions, assignments, and ambiguous English program names without shell
// arguments are not commands.
func IsShellCommand(text string) bool {
	raw := strings.TrimSpace(text)
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	// A pasted shell prompt is still a command. Only the prompt form with its
	// separator is stripped: "$HOME/bin/tool" contains a program path, not a
	// prompt marker.
	if strings.HasPrefix(raw, "$ ") {
		raw = strings.TrimSpace(raw[2:])
	}
	if strings.HasPrefix(raw, "! ") {
		raw = strings.TrimSpace(raw[2:])
	}
	if raw == "" || strings.HasSuffix(raw, "?") {
		return false
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return false
	}
	program := strings.Trim(fields[0], `"'`)
	if program == "" || strings.Contains(program, "=") {
		return false
	}
	base := path.Base(strings.ReplaceAll(program, `\`, "/"))
	// An explicitly path-qualified program is a command regardless of whether
	// the binary is in the list. A bare directory ("src/") is not: it has no
	// executable spelling.
	if strings.HasPrefix(program, "./") || strings.HasPrefix(program, "../") ||
		strings.HasPrefix(program, "/") || strings.HasPrefix(program, "~") {
		return !strings.HasSuffix(program, "/")
	}
	if !shellPrograms[base] && !ambiguousShellPrograms[base] {
		return false
	}
	if base == "go" {
		return goSubcommand(fields[1:]) || shellArgumentSignal(raw, fields[1:])
	}
	if ambiguousShellPrograms[base] {
		return shellArgumentSignal(raw, fields[1:])
	}
	return true
}

// goSubcommand recognizes the Go tool's own subcommands. "go deeper" is prose;
// "go test ./..." is a command even without a flag.
func goSubcommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch strings.Trim(args[0], `"'`) {
	case "build", "clean", "doc", "env", "fix", "fmt", "generate", "get",
		"install", "list", "mod", "run", "test", "tool", "version", "vet",
		"work":
		return true
	default:
		return false
	}
}

// shellArgumentSignal reports syntax that distinguishes a command's arguments
// from English prose: an option, a path, a URL, or a shell operator.
func shellArgumentSignal(raw string, args []string) bool {
	if strings.ContainsAny(raw, "|&;<>`") || strings.Contains(raw, "$(") {
		return true
	}
	for _, arg := range args {
		value := strings.Trim(arg, `"'`)
		switch {
		case value == "":
			continue
		case strings.HasPrefix(value, "-") && value != "-":
			return true
		case strings.Contains(value, "/") || strings.Contains(value, "://"):
			return true
		case strings.HasPrefix(value, ".") || strings.HasPrefix(value, "~"):
			return true
		case looksLikeFile(value):
			return true
		}
	}
	return false
}
