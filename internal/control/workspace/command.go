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

// bareShellPrograms are build or test runners whose single-token form is an
// executable request even though the same word can occur in prose with an
// argument ("make it green"). Without this, typing "make" in ASK was treated
// as READ prose: the harness could not execute it and the model improvised an
// answer instead of asking for BUILD authority.
var bareShellPrograms = map[string]bool{
	"make": true, "gradle": true, "just": true, "bazel": true,
	"ninja": true, "msbuild": true, "mage": true,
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
	if len(fields) == 1 && bareShellPrograms[base] {
		return true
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

// readOnlyShellPrograms are programs whose normal operation only observes the
// repository. The list is deliberately finite and conservative: an unknown
// program is not a read, so a request that runs one keeps its execution
// requirement instead of being routed to ASK.
var readOnlyShellPrograms = map[string]bool{
	"ag": true, "ack": true, "awk": true, "basename": true, "bat": true,
	"cat": true, "cmp": true, "column": true, "comm": true, "cut": true,
	"df": true, "diff": true, "dirname": true, "du": true, "echo": true,
	"egrep": true, "fd": true, "fdfind": true, "fgrep": true, "file": true,
	"git":  true,
	"find": true, "grep": true, "head": true, "hexdump": true, "jq": true,
	"join": true, "less": true, "ls": true, "md5sum": true, "more": true,
	"nl": true, "od": true, "paste": true, "printf": true, "pwd": true,
	"readlink": true, "realpath": true, "rg": true, "sed": true,
	"sha1sum": true, "sha256sum": true, "sha512sum": true, "shasum": true,
	"sort": true, "stat": true, "strings": true, "tail": true, "tree": true,
	"tr": true, "type": true, "uniq": true, "wc": true, "whereis": true,
	"which": true, "xxd": true, "yq": true,
}

// readOnlyGitSubcommands are git subcommands that only observe the
// repository. Branch, tag, remote, and config need an extra flag check
// because each also carries a mutation form.
var readOnlyGitSubcommands = map[string]bool{
	"blame": true, "cat-file": true, "check-ignore": true, "describe": true,
	"diff": true, "diff-tree": true, "for-each-ref": true, "grep": true,
	"log": true, "ls-files": true, "ls-tree": true, "merge-base": true,
	"name-rev": true, "rev-parse": true, "shortlog": true, "show": true,
	"show-ref": true, "status": true, "whatchanged": true,
}

// IsReadOnlyShellCommand reports whether a request is a shell command whose
// own syntax only observes the repository.
//
// This is routing evidence, not the security boundary: it lets an ASK turn
// recognise "cat .gitignore" or "git status" as a read so the runtime does not
// offer a BUILD handoff for work the read capability already covers. The
// command still never runs through bash under ASK; the model uses the native
// read tools, and the security gate refuses any shell call there. The
// predicate is conservative: redirects, unknown programs, and git subcommands
// with a mutation form are execution requests.
func IsReadOnlyShellCommand(text string) bool {
	if !IsShellCommand(text) {
		return false
	}
	raw := strings.TrimSpace(text)
	if strings.HasPrefix(raw, "$ ") {
		raw = strings.TrimSpace(raw[2:])
	}
	if strings.HasPrefix(raw, "! ") {
		raw = strings.TrimSpace(raw[2:])
	}
	if raw == "" || strings.ContainsAny(raw, "><`") || strings.Contains(raw, "$(") {
		return false
	}
	for _, segment := range splitShellSegments(raw) {
		fields := strings.Fields(segment)
		if len(fields) == 0 {
			return false
		}
		program := strings.Trim(fields[0], `"'`)
		base := path.Base(strings.ReplaceAll(program, `\`, "/"))
		if !readOnlyShellPrograms[base] {
			return false
		}
		args := fields[1:]
		switch base {
		case "find":
			if findMutates(args) {
				return false
			}
		case "sed":
			if sedMutates(args) {
				return false
			}
		}
		if base == "git" && !gitObservation(args) {
			return false
		}
	}
	return true
}

// splitShellSegments splits a command line on its sequencing and pipe
// operators. It is a routing split, not a shell parser: quoting is not
// interpreted, which can only make the predicate more conservative because
// the resulting program name must still be in readOnlyShellPrograms.
func splitShellSegments(raw string) []string {
	replacer := strings.NewReplacer("&&", ";", "||", ";", "|", ";")
	return strings.Split(replacer.Replace(raw), ";")
}

// findMutates reports whether a find invocation names a write/exec action.
func findMutates(args []string) bool {
	for _, arg := range args {
		switch strings.Trim(arg, `"'`) {
		case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint",
			"-fprint0", "-fprintf", "-fls":
			return true
		}
	}
	return false
}

// sedMutates reports whether a sed invocation edits a file in place.
func sedMutates(args []string) bool {
	for _, arg := range args {
		value := strings.Trim(arg, `"'`)
		if value == "-i" || strings.HasPrefix(value, "-i") || value == "--in-place" {
			return true
		}
	}
	return false
}

// gitObservation reports whether a git invocation only observes state.
//
// Git can execute helper programs through configuration and diff drivers, so
// the global options that install a config or an external path are rejected
// before the subcommand is considered. The subcommand's own execution hooks
// (external diff, textconv, pager, output file) are rejected too. This is
// routing evidence, not an execution sandbox: the bash tool remains held in
// ASK, and FUZZ still runs behind the read-only OS sandbox.
func gitObservation(args []string) bool {
	if gitExecutesThroughGlobalOption(args) {
		return false
	}
	sub, rest := gitSubcommand(args)
	if hasAnyFlag(rest, "--ext-diff", "--textconv", "--open-files-in-pager",
		"--output", "-O", "--output-indicator-new", "--output-indicator-old") {
		return false
	}
	switch sub {
	case "branch":
		return !hasAnyFlag(rest, "-d", "-D", "-m", "-M", "-c", "-C",
			"--delete", "--move", "--copy", "--set-upstream",
			"--unset-upstream", "--edit-description", "-f", "--force")
	case "tag":
		return !hasAnyFlag(rest, "-d", "-a", "-s", "-f", "-m", "-F",
			"--delete", "--annotate", "--sign", "--force", "--message")
	case "remote":
		if len(rest) == 0 {
			return true
		}
		switch strings.Trim(rest[0], `"'`) {
		case "-v", "--verbose", "show", "get-url":
			return true
		}
		return false
	case "config":
		return hasAnyFlag(rest, "--get", "--get-all", "--get-regexp",
			"--list", "-l", "--show-origin")
	}
	return readOnlyGitSubcommands[sub]
}

// gitExecutesThroughGlobalOption reports whether a git invocation installs a
// configuration, external path, or transport program before its subcommand.
// Any of those can turn an observation into arbitrary execution.
func gitExecutesThroughGlobalOption(args []string) bool {
	for i := 0; i < len(args); i++ {
		value := strings.Trim(args[i], `"'`)
		switch {
		case value == "-c" || strings.HasPrefix(value, "--config-env"):
			return true
		case strings.HasPrefix(value, "-c") && !strings.HasPrefix(value, "--"):
			// Git also accepts a config assignment joined to -c
			// (-cname=value); before the subcommand it is still global.
			return true
		case strings.HasPrefix(value, "--exec-path"),
			strings.HasPrefix(value, "--upload-pack"),
			strings.HasPrefix(value, "--receive-pack"):
			return true
		case value == "-C", value == "--git-dir", value == "--work-tree",
			value == "--namespace":
			// These take a value; skip it so the subcommand scan stays aligned.
			i++
		case strings.HasPrefix(value, "-"):
			continue
		default:
			return false
		}
	}
	return false
}

// gitSubcommand returns git's subcommand, skipping the global options that
// precede it and the value they consume.
func gitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		value := strings.Trim(args[i], `"'`)
		switch value {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace":
			i++
			continue
		case "--no-pager", "--paginate", "--bare", "--literal-pathspecs":
			continue
		}
		if strings.HasPrefix(value, "-") {
			continue
		}
		return value, args[i+1:]
	}
	return "", nil
}

// hasAnyFlag reports whether args names any of the supplied options, also
// matching a joined short option such as -Dfoo.
func hasAnyFlag(args []string, flags ...string) bool {
	for _, arg := range args {
		value := strings.Trim(arg, `"'`)
		for _, flag := range flags {
			if value == flag ||
				(strings.HasPrefix(flag, "--") && strings.HasPrefix(value, flag+"=")) ||
				(len(flag) == 2 && strings.HasPrefix(value, flag)) {
				return true
			}
		}
	}
	return false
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
