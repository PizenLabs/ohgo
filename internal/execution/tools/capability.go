package tools

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// commandCapability classifies a shell invocation for the runtime authority
// layer.
//
// The declared tier of the bash tool is exec, because that is what it usually
// does. But a shell command can also change the repository, and the authority
// boundary must see that: FUZZ may run a build but must not rewrite a file
// (§5.2, §5.3). This classification is conservative on purpose.
//
// It is a risk and evidence input, not the no-mutation boundary. The security
// decision carries a ReadOnly bit derived from the authority, and the bash tool
// enforces it with an OS sandbox; that is what stops a program this classifier
// does not recognise. A classifier can never be the whole boundary for an
// arbitrary command.
func commandCapability(command string) agent.Tier {
	if commandWrites(command) {
		return agent.TierWrite
	}
	return agent.TierExec
}

// commandCapabilityInRoot classifies a shell invocation against the workspace
// it will run in.
//
// A redirect to an absolute path outside the workspace writes somewhere else,
// not into the repository. FUZZ may execute such a command: starting a local
// server that logs to a temporary file is an observation, not a source change.
// The root-less classifier remains conservative because it cannot prove where a
// target lands.
func commandCapabilityInRoot(command, root string) agent.Tier {
	if commandWritesInRoot(command, root) {
		return agent.TierWrite
	}
	return agent.TierExec
}

// CommandMutates reports whether a shell command provably changes the
// workspace.
//
// It is the exported form of the admission classifier, so the "!" shell escape
// gates on exactly the rule the bash tool's admission uses. Only one
// classification exists; a second copy would be free to drift from what the
// runtime actually enforces.
func CommandMutates(command string) bool {
	return commandWrites(command)
}

// CommandMutatesInRoot reports whether a shell command provably changes the
// workspace rooted at root.
//
// It is the root-aware form of CommandMutates: a redirect to an absolute path
// outside root is not a repository change. Callers that know the workspace use
// this form so an execution workspace does not refuse an ordinary temporary
// probe.
func CommandMutatesInRoot(command, root string) bool {
	return commandWritesInRoot(command, root)
}

// sortWritesFile reports whether sort would write to a named output file
// (`-o FILE` / `--output=FILE`) rather than standard output.
func sortWritesFile(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--output" || strings.HasPrefix(arg, "--output=") {
			return true
		}
		if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
			continue
		}
		for i := 1; i < len(arg); i++ {
			if arg[i] == 'o' {
				return true
			}
			if strings.ContainsRune("kStT", rune(arg[i])) {
				// The rest of this word is an option value, not more flags.
				break
			}
		}
	}
	return false
}

// CommandObservesInRoot reports whether a shell command is a pure read-only
// inspection whose exact result may be replayed as an observation.
//
// It is deliberately narrower than "does not mutate": a build, test runner, or
// arbitrary interpreter can have effects outside the workspace and must still
// execute every time. Only shell-level inspection of repository state (and
// the directory changes that select it) qualifies. Reuse is guarded by the
// loop's observation cache, which a definite workspace change invalidates.
func CommandObservesInRoot(command, root string) bool {
	command = strings.TrimSpace(command)
	if command == "" || commandWritesInRoot(command, root) {
		return false
	}
	// Command substitution, backticks, and heredocs can run or inject arbitrary
	// programs; they are never a plain inspection.
	if strings.Contains(command, "`") || strings.Contains(command, "$(") ||
		strings.Contains(command, "<<") {
		return false
	}
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if program == "" {
			continue
		}
		if !observesOnlyProgram(path.Base(program), args) {
			return false
		}
	}
	return true
}

// observesOnlyProgram reports whether one program in a compound command only
// reads state the runtime can observe.
func observesOnlyProgram(program string, args []string) bool {
	switch program {
	case "ls", "cat", "head", "tail", "wc", "grep", "egrep", "fgrep", "rg",
		"file", "stat", "pwd", "echo", "printf", "true", "test", "which",
		"type", "du", "df", "uniq", "cut", "tr", "jq", "yq", "column", "diff",
		"comm", "nl", "basename", "dirname", "realpath", "readlink", "uname",
		"id", "whoami", "tree", "cd", "pushd", "popd":
		return true
	case "sed":
		return !hasInPlaceFlag("sed", args)
	case "sort":
		return !sortWritesFile(args)
	case "git":
		switch firstNonFlag(args) {
		case "status", "diff", "log", "show", "blame", "grep", "rev-parse",
			"ls-files", "describe", "shortlog":
			return true
		}
	}
	return false
}

// CommandMayRewriteWorkspace reports whether a command is shaped like a
// workspace rewrite even when its write targets are opaque to the static
// classifier.
//
// It is deliberately a conservative *attempt* signal, not authority: an inline
// interpreter heredoc can write a file without naming it in argv, so a failed
// python script would otherwise look like an ordinary failed probe and a model
// could retry it forever. The security boundary still classifies the command
// itself; this only lets the control plane count failed edit/shell attempts.
func CommandMayRewriteWorkspace(command, root string) bool {
	if CommandMutatesInRoot(command, root) {
		return true
	}
	lower := strings.ToLower(command)
	if !strings.Contains(lower, "<<") {
		return false
	}
	interpreter := false
	for _, name := range []string{"python", "python3", "node", "perl", "ruby", "php", "awk", "gawk", "sh", "bash", "zsh"} {
		if strings.Contains(lower, name) {
			interpreter = true
			break
		}
	}
	if !interpreter {
		return false
	}
	if strings.Contains(lower, ".write(") || strings.Contains(lower, "writefile") ||
		strings.Contains(lower, "file.write") || strings.Contains(lower, "replace(") {
		return true
	}
	if strings.Contains(lower, "open(") {
		for _, mode := range []string{"'w'", `"w"`, "'a'", `"a"`} {
			if strings.Contains(lower, mode) {
				return true
			}
		}
	}
	return false
}

// CommandAbsence reports whether a finished shell command's non-zero exit is a
// successful negative observation rather than an execution failure.
//
// Search programs use exit code 1 for "nothing matched": grep, rg, and
// git grep all report a normal empty result that way. Treating it as a runtime
// failure turned a completed task into NEEDS_REVIEW merely because the model
// checked for a string that was no longer there. Exit code 2 and above remain
// real failures. Only the final executed segment is inspected: in a pipeline
// the exit status belongs to the last program, and a wrapper that is not a
// search program did not establish the absence.
func CommandAbsence(command string, exitCode int) bool {
	if exitCode != 1 {
		return false
	}
	segments := shellSegments(command)
	for i := len(segments) - 1; i >= 0; i-- {
		segment := strings.TrimSpace(segments[i])
		if segment == "" {
			continue
		}
		return segmentSearches(segment)
	}
	return false
}

// segmentSearches reports whether one shell segment runs a search program whose
// exit code 1 means "no matches".
func segmentSearches(segment string) bool {
	program, args := programAndArgs(shellWords(segment))
	switch path.Base(program) {
	case "grep", "egrep", "fgrep", "rg", "ag", "ack", "ack-grep":
		return true
	case "git":
		sub, _ := gitSubcommand(args)
		return sub == "grep"
	}
	return false
}

// This is a deterministic pre-execution boundary, not a classifier: it only
// names a target the command's own syntax spells out (a redirect, rm, cp, mv,
// mkdir, sed -i, …). It deliberately does not guess through command
// substitution, globs, or an interpreter whose arguments are opaque. The
// authoritative BUILD workspace is unrestricted for ordinary tool caches
// (npm, Go, cargo), so the boundary rejects persistent writes outside the
// workspace while allowing temporary execution artifacts such as
// /tmp/nextapp.
func OutsideWorkspaceMutation(command, root string) (string, bool) {
	root = strings.TrimSpace(root)
	if root == "" || strings.TrimSpace(command) == "" {
		return "", false
	}
	root = resolveCommandPath(root)
	for _, target := range commandWriteTargets(command, root) {
		if pathWithinRoot(root, target) || isTemporaryPath(target) {
			continue
		}
		return target, true
	}
	return "", false
}

// OutsideWorkspaceRead reports the first filesystem target a command names that
// is outside the workspace, and therefore outside the task's read authority.
//
// Every dedicated read capability is already confined to the workspace root.
// A shell is the one execution path where the same target can be requested
// again after a read was refused, so the boundary is enforced here from the
// command's own syntax, below the model and independently of its spelling.
//
// It is a target analysis, not a string filter. It resolves literal paths
// against the command's effective working directory, recognises the utilities
// whose positional arguments are paths, treats a `cd`/`pushd` out of the
// workspace as the scope escape it is, and recurses into `sh -c` payloads.
// Arbitrary shell expansions are not evaluated; an existing `$HOME`-relative,
// `~`-relative, or absolute literal is still refused, because the observed
// escape shape named the target directly. That makes the boundary deliberately
// conservative in the safe direction: a command whose target cannot be analysed
// is refused rather than allowed to discover the scope itself.
//
// Unlike the write boundary, the temporary-area exemption is conditional: the
// operating system's temporary tree is a staging sandbox for a workspace that
// lives elsewhere, but when the workspace itself is rooted there, that tree is
// its neighborhood and a sibling directory is a sibling project. A read is
// repository evidence, and evidence must come from the authorized workspace or
// its staging area.
//
// It never decides whether a command may run; it only names an unauthorized
// target so the authority layer can refuse it.
func OutsideWorkspaceRead(command, root string) (string, bool) {
	root = strings.TrimSpace(root)
	if root == "" || strings.TrimSpace(command) == "" {
		return "", false
	}
	root = resolveCommandPath(root)
	if target, outside := outsideReadTarget(command, root, root); outside {
		return target, true
	}
	return outsideReadLiteral(command, root)
}

// outsideReadTarget analyses compound commands, tracking `cd` so a relative
// read after a directory change is resolved where the shell would run it.
func outsideReadTarget(command, cwd, root string) (string, bool) {
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		base := path.Base(program)
		switch base {
		case "cd", "pushd":
			raw := firstNonFlag(args)
			if raw == "" {
				if home, err := os.UserHomeDir(); err == nil {
					next := resolveCommandPath(home)
					if !pathWithinRoot(root, next) {
						return next, true
					}
					cwd = next
				}
				continue
			}
			next, ok := resolveShellPath(raw, cwd)
			if !ok {
				continue
			}
			if !pathWithinRoot(root, next) && !readOutsideAllowed(root, next) {
				return next, true
			}
			cwd = next
			continue
		}
		if program == "" {
			continue
		}
		for _, raw := range readProgramArgs(base, args) {
			target, ok := resolveShellPath(raw, cwd)
			if !ok || pathWithinRoot(root, target) || isCharDevice(raw) ||
				readOutsideAllowed(root, target) {
				continue
			}
			return target, true
		}
		// A nested shell repeats the same authority question one level down.
		if base == "sh" || base == "bash" || base == "zsh" || base == "dash" || base == "ksh" {
			if payload := dashCPayload(args); payload != "" {
				if target, outside := outsideReadTarget(payload, cwd, root); outside {
					return target, true
				}
				continue
			}
		}
		if base == "xargs" {
			inner, innerArgs := programAndArgs(args)
			if inner != "" {
				for _, raw := range readProgramArgs(path.Base(inner), innerArgs) {
					target, ok := resolveShellPath(raw, cwd)
					if !ok || pathWithinRoot(root, target) || isCharDevice(raw) ||
						readOutsideAllowed(root, target) {
						continue
					}
					return target, true
				}
			}
		}
	}
	return "", false
}

// outsideReadLiteral refuses an existing absolute or $HOME-relative path that
// the command names anywhere, including inside a shell loop the segment
// analyzer cannot model. It is the conservative fallback the authority layer
// prefers over silently allowing an unanalysable target.
func outsideReadLiteral(command, root string) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	if home != "" {
		home = resolveCommandPath(home)
	}
	for _, segment := range shellSegments(command) {
		for _, word := range shellWords(segment) {
			raw := strings.TrimSpace(strings.Trim(word, `"'`))
			if raw == "" {
				continue
			}
			raw = strings.ReplaceAll(raw, "${HOME}", home)
			raw = strings.ReplaceAll(raw, "$HOME", home)
			// A glob is expanded by the shell before the program runs. Its
			// literal prefix is still the directory the command will read, so
			// a `for … in $HOME/*` loop cannot hide the scope escape.
			if index := strings.IndexAny(raw, "*?["); index > 0 {
				prefix := raw[:index]
				if strings.HasSuffix(prefix, "/") {
					prefix = strings.TrimSuffix(prefix, "/")
				} else {
					prefix = filepath.Dir(prefix)
				}
				raw = prefix
			}
			if raw == "" {
				continue
			}
			if !filepath.IsAbs(raw) && !strings.HasPrefix(raw, "~/") && raw != "~" {
				continue
			}
			target, ok := resolveShellPath(raw, root)
			if !ok {
				continue
			}
			info, statErr := os.Stat(target)
			if statErr != nil || info == nil {
				continue
			}
			if pathWithinRoot(root, target) || readOutsideAllowed(root, target) {
				continue
			}
			// Only the user's own tree is the repository sibling shape this
			// boundary exists to stop. System paths (/usr/bin, /dev/null,
			// /etc/hosts) are ordinary program inputs, not workspace evidence.
			if home == "" || !pathWithinRoot(home, target) {
				continue
			}
			return target, true
		}
	}
	return "", false
}

// readOutsideAllowed reports a target outside root that a command may still
// read: the operating system's temporary area is a staging sandbox for build
// artifacts, execution probes, and scratch files.
//
// The exemption disappears when the workspace itself lives in that area. A
// project rooted there is a workspace whose neighborhood is the temporary tree,
// not a sandbox around an unrelated one, so a sibling directory is a sibling
// project and stays out of scope.
func readOutsideAllowed(root, target string) bool {
	return isTemporaryPath(target) && !isTemporaryPath(root)
}

// readProgramArgs returns the raw path arguments of a program whose
// positional arguments name files to read.
func readProgramArgs(program string, args []string) []string {
	nonFlags := func() []string {
		var out []string
		for _, arg := range args {
			if strings.HasPrefix(arg, "-") || arg == "--" {
				continue
			}
			out = append(out, arg)
		}
		return out
	}
	switch program {
	case "cat", "bat", "head", "tail", "less", "more", "wc", "file", "stat",
		"ls", "du", "tree", "nl", "od", "xxd", "hexdump", "strings", "sort",
		"uniq", "diff", "cmp", "comm", "join", "paste", "cut", "jq", "yq",
		"zcat", "gzcat", "md5", "md5sum", "shasum", "sha1sum", "sha256sum",
		"realpath", "readlink":
		return nonFlags()
	case "grep", "egrep", "fgrep", "rg", "ag", "ack", "ack-grep":
		return searchPathArgs(args)
	case "sed":
		return sedPathArgs(args)
	case "find":
		return findStartPaths(args)
	case "python", "python3", "node", "perl", "ruby", "php", "awk", "gawk":
		if payload := evalPayload(args); payload != "" {
			// Inline programs are opaque. An absolute literal inside them is
			// the only statically visible target, so it becomes the refusal
			// point rather than an unreviewable read.
			return absoluteLiterals(payload)
		}
		if program == "awk" || program == "gawk" {
			// The first positional argument is the program text, not a file.
			if hasAnyFlag(args, "-f", "--file") {
				return nonFlags()
			}
			return positionalAfterFirst(args)
		}
		if first := firstNonFlag(args); first != "" {
			return []string{first}
		}
		return nil
	}
	return nil
}

// positionalAfterFirst returns the non-flag arguments after the first one.
func positionalAfterFirst(args []string) []string {
	var out []string
	seen := false
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") || arg == "--" {
			continue
		}
		if !seen {
			seen = true
			continue
		}
		out = append(out, arg)
	}
	return out
}

// hasAnyFlag reports whether any of the spellings appear in args.
func hasAnyFlag(args []string, names ...string) bool {
	for _, arg := range args {
		for _, name := range names {
			if arg == name {
				return true
			}
		}
	}
	return false
}

// searchPathArgs returns the path operands of a search program: every
// positional argument after the pattern.
func searchPathArgs(args []string) []string {
	patternSeen := false
	for _, arg := range args {
		if arg == "--files" {
			patternSeen = true
			break
		}
	}
	var out []string
	skipValue := false
	for _, arg := range args {
		if skipValue {
			skipValue = false
			continue
		}
		switch arg {
		case "-e", "--regexp", "-f", "--file", "-g", "--glob", "-t", "--type":
			skipValue = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if !patternSeen {
			patternSeen = true
			continue
		}
		out = append(out, arg)
	}
	return out
}

// sedPathArgs returns the file operands of sed, skipping an inline script.
func sedPathArgs(args []string) []string {
	var out []string
	scriptFromFlag := false
	for _, arg := range args {
		if arg == "-e" || arg == "--expression" || arg == "-f" || arg == "--file" {
			scriptFromFlag = true
			break
		}
	}
	skipValue := false
	scriptSeen := false
	for _, arg := range args {
		if skipValue {
			skipValue = false
			continue
		}
		if arg == "-e" || arg == "--expression" || arg == "-f" || arg == "--file" {
			skipValue = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if !scriptFromFlag && !scriptSeen {
			scriptSeen = true
			continue
		}
		out = append(out, arg)
	}
	return out
}

// findStartPaths returns the roots a find traversal starts from: the
// positional arguments before the first predicate.
func findStartPaths(args []string) []string {
	var out []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") || arg == "(" || arg == "!" {
			break
		}
		out = append(out, arg)
	}
	return out
}

// dashCPayload returns the script argument of `sh -c '…'`.
func dashCPayload(args []string) string {
	for i, arg := range args {
		if arg == "-c" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// evalPayload returns the inline program argument of an interpreter's
// -c / -e flag.
func evalPayload(args []string) string {
	for i, arg := range args {
		if (arg == "-c" || arg == "-e" || arg == "-E" || arg == "--eval") && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// absoluteLiterals returns the absolute-looking tokens in an opaque payload.
func absoluteLiterals(payload string) []string {
	var out []string
	for _, field := range strings.Fields(payload) {
		field = strings.Trim(field, "\"'`;,()[]{}")
		if strings.HasPrefix(field, "//") || strings.HasPrefix(field, "/*") {
			// Inline scripts contain comments and regular-expression literals.
			// Treating their leading slashes as a filesystem path refused
			// ordinary workspace probes ("node -e" with a // comment) as
			// reads of the host root.
			continue
		}
		if strings.HasPrefix(field, "/") {
			out = append(out, field)
		}
	}
	return out
}

// CommandAffectedPaths returns the repository-relative paths a command's own
// syntax deterministically writes.
//
// It is completion evidence, not authorization: a command this function cannot
// parse yields no paths and the host's edit journal remains the only source of
// attribution.
func CommandAffectedPaths(command, root string) []string {
	root = strings.TrimSpace(root)
	if root == "" || strings.TrimSpace(command) == "" {
		return nil
	}
	root = resolveCommandPath(root)
	seen := map[string]bool{}
	var out []string
	for _, target := range commandWriteTargets(command, root) {
		if !pathWithinRoot(root, target) {
			continue
		}
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == "." || rel == "" || strings.HasPrefix(rel, "..") {
			continue
		}
		rel = filepath.ToSlash(rel)
		if !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}

// commandWriteTargets resolves every deterministic write target in a command.
func commandWriteTargets(command, root string) []string {
	// A heredoc body is data for the interpreter, not shell syntax. Splitting
	// it as shell segments made every JavaScript arrow (">") look like an
	// output redirect and attributed arbitrary code tokens as changed paths;
	// a Node measurement script then poisoned the run with a fake scope
	// violation. Strip the bodies before the shell grammar sees them.
	command = stripHeredocBodies(command)
	cwd := root
	var out []string
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		base := path.Base(program)
		if base == "cd" || base == "pushd" {
			raw := firstNonFlag(args)
			if raw == "" {
				// A bare cd goes to HOME, not to the current directory. Treating
				// it as a no-op would resolve a later relative write to the
				// workspace when the shell would actually write to HOME.
				if home, err := os.UserHomeDir(); err == nil {
					cwd = resolveCommandPath(home)
				}
				continue
			}
			if next, ok := resolveShellPath(raw, cwd); ok {
				cwd = next
			}
			continue
		}
		if base == "popd" {
			// A directory stack is not modelled. Leaving the cwd unchanged is
			// the safe direction for a boundary: it cannot turn an outside
			// write into a claimed workspace write.
			continue
		}
		out = append(out, redirectTargets(segment, cwd)...)
		if program == "" {
			continue
		}
		for _, raw := range writeProgramArgs(base, args) {
			if target, ok := resolveShellPath(raw, cwd); ok {
				out = append(out, target)
			}
		}
	}
	return out
}

// redirectTargets returns the resolved file targets of output redirections in
// one shell segment. Descriptor duplications and character devices are not
// filesystem mutations.
func redirectTargets(segment, cwd string) []string {
	var out []string
	quoted := false
	var quote rune
	runes := []rune(segment)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quoted {
			if r == quote {
				quoted = false
			}
			continue
		}
		if r == '\'' || r == '"' {
			quoted = true
			quote = r
			continue
		}
		if r != '>' {
			continue
		}
		j := i + 1
		if j < len(runes) && runes[j] == '>' {
			j++
		}
		if j < len(runes) && runes[j] == '&' {
			i = j
			continue
		}
		for j < len(runes) && (runes[j] == ' ' || runes[j] == '\t') {
			j++
		}
		target := readWord(runes, j)
		if target == "" || isCharDevice(target) {
			continue
		}
		if resolved, ok := resolveShellPath(target, cwd); ok {
			out = append(out, resolved)
		}
	}
	return out
}

// writeProgramArgs returns the path arguments of a program whose only effect
// on each argument is a write or a removal.
func writeProgramArgs(program string, args []string) []string {
	nonFlags := func() []string {
		var out []string
		for _, arg := range args {
			if strings.HasPrefix(arg, "-") || arg == "--" {
				continue
			}
			out = append(out, arg)
		}
		return out
	}
	switch program {
	case "rm", "rmdir", "unlink", "shred", "touch", "mknod":
		return nonFlags()
	case "mkdir", "truncate":
		var out []string
		for i := 0; i < len(args); i++ {
			arg := args[i]
			if arg == "-m" || arg == "-s" || arg == "--mode" || arg == "--size" || arg == "-d" {
				i++
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			out = append(out, arg)
		}
		return out
	case "cp", "install", "rsync", "ln":
		// Only the destination is written; the sources may be read from
		// anywhere, including a temporary staging directory.
		values := nonFlags()
		if len(values) < 2 {
			return nil
		}
		return values[len(values)-1:]
	case "mv":
		// The source leaves its path and the destination is written, so both
		// are workspace changes.
		return nonFlags()
	case "tee":
		return nonFlags()
	case "chmod", "chown", "chgrp":
		values := nonFlags()
		if len(values) < 2 {
			return nil
		}
		return values[1:]
	case "dd":
		var out []string
		for _, arg := range args {
			if strings.HasPrefix(arg, "of=") {
				out = append(out, strings.TrimPrefix(arg, "of="))
			}
		}
		return out
	case "sed":
		if !hasInPlaceFlag(program, args) {
			return nil
		}
		values := nonFlags()
		if len(values) < 2 {
			return nil
		}
		return values[1:]
	case "perl":
		if !hasInPlaceFlag(program, args) {
			return nil
		}
		var out []string
		skipScript := false
		for _, arg := range args {
			if skipScript {
				skipScript = false
				continue
			}
			if arg == "-e" || arg == "-E" {
				skipScript = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				// -eSCRIPT carries the script in the same word.
				continue
			}
			out = append(out, arg)
		}
		return out
	case "gofmt", "goimports":
		if !hasInPlaceFlag(program, args) {
			return nil
		}
		return nonFlags()
	}
	return nil
}

// resolveShellPath resolves one shell path argument against the command's
// current directory. A shell expansion or an empty value is not deterministic,
// so it returns false rather than guessing.
func resolveShellPath(raw, cwd string) (string, bool) {
	raw = strings.TrimSpace(strings.Trim(raw, `"'`))
	if raw == "" {
		return "", false
	}
	switch {
	case strings.ContainsAny(raw, "$`*?[]{}"):
		return "", false
	case raw == "~" || strings.HasPrefix(raw, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		raw = filepath.Join(home, strings.TrimPrefix(raw, "~"))
	case filepath.IsAbs(raw):
	default:
		raw = filepath.Join(cwd, raw)
	}
	return resolveCommandPath(raw), true
}

// pathWithinRoot reports whether target is inside root.
func pathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// isTemporaryPath reports whether target is inside an operating-system
// temporary directory, where a command may stage execution artifacts.
func isTemporaryPath(target string) bool {
	candidates := []string{os.TempDir()}
	if value := strings.TrimSpace(os.Getenv("TMPDIR")); value != "" {
		candidates = append(candidates, value)
	}
	candidates = append(candidates, "/tmp", "/var/tmp")
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if pathWithinRoot(resolveCommandPath(candidate), target) {
			return true
		}
	}
	return false
}

// CommandDestructive reports whether a shell command is destructive or
// system-level, which the security layer classifies as high risk.
//
// It is conservative in the safe direction: a command this classifier does not
// recognise is merely medium risk, while one it does recognise is surfaced as
// high risk in the approval decision. It never decides authorization itself —
// risk is an input to policy, not a decision.
func CommandDestructive(command string) bool {
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if program == "" {
			continue
		}
		if destructiveProgram(path.Base(program), args) {
			return true
		}
	}
	return false
}

// destructiveProgram reports whether a program is destructive or system-level.
func destructiveProgram(program string, args []string) bool {
	switch program {
	case "rm", "rmdir", "shred", "dd", "truncate", "mknod",
		"mkfs", "wipefs", "fdisk", "parted",
		"shutdown", "reboot", "halt", "poweroff",
		"kill", "killall", "pkill",
		"chmod", "chown", "chgrp",
		"systemctl", "launchctl", "docker", "kubectl":
		return true
	case "git":
		switch firstNonFlag(args) {
		case "clean", "reset", "push", "filter-branch", "gc", "prune", "rebase":
			return true
		}
	case "tx", "agent-tx":
		// Aborting or rolling back a transaction discards staged shadow work,
		// and a forced gc removes stale pending transactions. These require
		// explicit human approval even under adaptive autonomy, so a model
		// cannot resolve a foreign pending transaction by discarding it.
		switch firstNonFlag(args) {
		case "abort", "rollback":
			return true
		case "gc":
			return hasFlag(args, "--force")
		}
	}
	return false
}

// CommandNetwork reports whether a shell command can reach a remote actor.
//
// It is an eligibility input, not an authorization decision: an adaptive run
// refuses to grant a prompt-free execution to a command that can send or fetch
// data outside the machine. Like CommandDestructive it is conservative in the
// safe direction — a false positive only costs one prompt, while a false
// negative would quietly widen the envelope.
//
// Package managers are recognised by subcommand: `npm test` and `cargo build`
// stay local checks, while `npm install` and `cargo add` can fetch.
func CommandNetwork(command string) bool {
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if program == "" {
			continue
		}
		if networkProgram(path.Base(program), args) {
			return true
		}
	}
	return false
}

// networkProgram reports whether a program can perform network I/O.
func networkProgram(program string, args []string) bool {
	switch program {
	case "curl", "wget", "nc", "netcat", "ncat", "telnet", "ssh", "scp",
		"sftp", "rsync", "ftp", "lftp", "socat", "dig", "nslookup", "host",
		"ping", "ping6", "traceroute", "tracepath", "whois",
		"aws", "gcloud", "az", "gh", "heroku", "fly", "flyctl", "vercel",
		"netlify", "supabase", "terraform":
		return true
	case "git":
		switch firstNonFlag(args) {
		case "clone", "fetch", "pull", "push", "ls-remote", "remote", "submodule":
			return true
		}
		return false
	case "go":
		return goNetwork(args)
	case "npm", "pnpm", "yarn", "bun":
		switch firstNonFlag(args) {
		case "test", "run", "exec", "start", "build", "lint":
			return false
		}
		return true
	case "pip", "pip3", "uv":
		switch firstNonFlag(args) {
		case "list", "show", "freeze", "check":
			return false
		}
		return true
	case "poetry", "pipenv":
		switch firstNonFlag(args) {
		case "run", "show", "env":
			return false
		}
		return true
	case "cargo":
		switch firstNonFlag(args) {
		case "test", "build", "check", "run", "clippy", "fmt", "doc", "bench":
			return false
		}
		return true
	case "dotnet":
		switch firstNonFlag(args) {
		case "test", "build", "run":
			return false
		}
		return true
	case "gem", "composer", "bundle", "mvn", "gradle", "brew", "port",
		"apt", "apt-get", "yum", "dnf", "pacman", "zypper", "apk",
		"nix", "nix-env":
		return true
	}
	return false
}

// goNetwork reports whether a `go` invocation needs the network.
func goNetwork(args []string) bool {
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		switch arg {
		case "get", "install":
			return true
		case "mod":
			if i+1 < len(args) {
				switch args[i+1] {
				case "download", "tidy", "verify", "vendor":
					return true
				}
			}
			return false
		}
		// The first positional word is the subcommand.
		return false
	}
	return false
}

// CommandLocal reports whether a shell command is a recognised local
// build/check/read tool whose effects stay on the machine.
//
// It is the provenance half of eligibility: a known test runner, formatter,
// linter, or read-only utility may run unprompted in adaptive mode, while an
// opaque program (an interpreter, a downloaded binary, a project script) may
// not. The list is not an authority grant — authority is still the workspace's
// — and an unrecognised program simply falls back to a prompt, which is the
// safe default.
func CommandLocal(command string) bool {
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if program == "" {
			continue
		}
		if !localProgram(path.Base(program), args) {
			return false
		}
	}
	return true
}

// localProgram reports whether one program is a recognised local tool.
func localProgram(program string, args []string) bool {
	switch program {
	// Read-only observation utilities: a shell equivalent of the read/search
	// tools, with no remote effect.
	case "ls", "cat", "head", "tail", "wc", "grep", "egrep", "fgrep", "rg",
		"file", "stat", "pwd", "echo", "printf", "true", "test",
		"which", "type", "du", "df", "uniq", "cut", "tr",
		"jq", "yq", "column", "diff", "comm", "nl", "basename", "dirname",
		"realpath", "readlink", "date", "uname", "id", "whoami", "tree",
		"cd", "pushd", "popd":
		// cd/pushd/popd are shell builtins: they move the process working
		// directory and have no network or external side effect. The workspace
		// boundary still checks the path they name before execution.
		return true
	case "sed":
		// A read-only sed pipeline is local work; -i/--in-place turns it into
		// a workspace write and stays out of the local observation envelope.
		return !hasInPlaceFlag("sed", args)
	case "sort":
		return !sortWritesFile(args)
	// Build, test, format, and lint toolchains. Their local subcommands are
	// handled below where a program can also fetch.
	case "gofmt", "goimports", "golint", "staticcheck", "gotestsum",
		"golangci-lint", "rustc", "rustfmt", "shellcheck", "shfmt",
		"tsc", "eslint", "prettier", "biome", "jest", "vitest", "mocha",
		"pytest", "ruff", "black", "mypy", "isort", "flake8", "rspec",
		"phpunit", "ctest", "cmake", "ninja", "bazel", "rake", "make":
		return true
	case "go":
		switch firstNonFlag(args) {
		case "test", "build", "vet", "fmt", "run", "list", "env", "version", "doc":
			return true
		}
		return false
	case "git":
		switch firstNonFlag(args) {
		case "status", "diff", "log", "show", "blame", "grep", "rev-parse",
			"ls-files", "describe", "shortlog":
			return true
		}
		return false
	case "npm", "pnpm", "yarn", "bun":
		switch firstNonFlag(args) {
		case "test", "run", "exec", "start", "build", "lint":
			return true
		}
		return false
	case "cargo":
		switch firstNonFlag(args) {
		case "test", "build", "check", "run", "clippy", "fmt", "doc", "bench":
			return true
		}
		return false
	case "python", "python3":
		// Only the stdlib test runner is recognised; an arbitrary script is
		// opaque, because its network behavior cannot be established.
		return moduleIs(args, "pytest") || moduleIs(args, "unittest")
	case "node":
		return containsFlag(args, "--test")
	case "dotnet":
		switch firstNonFlag(args) {
		case "test", "build", "run":
			return true
		}
		return false
	case "mvn", "gradle", "gradlew":
		switch firstNonFlag(args) {
		case "test", "compile", "verify":
			return true
		}
		return false
	case "mix":
		switch firstNonFlag(args) {
		case "test", "compile":
			return true
		}
		return false
	case "swift":
		switch firstNonFlag(args) {
		case "test", "build":
			return true
		}
		return false
	}
	return false
}

// moduleIs reports whether a Python invocation runs module as a script.
func moduleIs(args []string, module string) bool {
	for i, arg := range args {
		if arg == "-m" && i+1 < len(args) {
			return args[i+1] == module
		}
	}
	return false
}

// containsFlag reports whether args contains an exact flag.
func containsFlag(args []string, flag string) bool {
	for _, arg := range args {
		if arg == flag {
			return true
		}
	}
	return false
}

// CommandSensitive reports whether a shell command reads credential-shaped
// process or keychain state.
//
// It is deliberately small: the workspace filesystem is already bounded by the
// read authority, so this only covers commands whose purpose is to print the
// environment or a secret store. A command this classifier does not recognise
// stays out of the class, which is why the class is one input among several
// rather than a replacement for the security gate.
func CommandSensitive(command string) bool {
	for _, segment := range shellSegments(command) {
		if sensitiveWords(shellWords(segment)) {
			return true
		}
	}
	return false
}

// sensitiveWords reports whether one command segment prints credentials.
//
// `env` is also a command wrapper, so it only counts as a dump when it has no
// program after it: `env` alone prints the environment, while
// `env VAR=1 go test` runs a command.
func sensitiveWords(words []string) bool {
	i := 0
	for i < len(words) {
		switch path.Base(words[i]) {
		case "sudo", "command", "nice", "ionice", "time", "nohup", "exec", "stdbuf":
			i++
			for i < len(words) && (strings.HasPrefix(words[i], "-") || isAssignment(words[i])) {
				i++
			}
			continue
		case "env":
			for _, word := range words[i+1:] {
				if strings.HasPrefix(word, "-") || isAssignment(word) {
					continue
				}
				return sensitiveProgram(path.Base(word))
			}
			return true
		default:
			return sensitiveProgram(path.Base(words[i]))
		}
	}
	return false
}

// sensitiveProgram names the programs whose purpose is to print secrets.
func sensitiveProgram(program string) bool {
	switch program {
	case "printenv", "env", "security", "op", "pass", "keychain":
		return true
	}
	return false
}

// commandWrites reports whether a shell command provably mutates the
// filesystem or the repository.
func commandWrites(command string) bool {
	return commandWritesInRoot(command, "")
}

// commandWritesInRoot reports whether a shell command provably mutates the
// repository rooted at root, or any filesystem when root is empty.
func commandWritesInRoot(command, root string) bool {
	if hasOutputRedirectInRoot(command, root) {
		return true
	}
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if program == "" {
			continue
		}
		if mutatingProgramInRoot(path.Base(program), args, root) {
			return true
		}
	}
	return false
}

// mutatingProgramInRoot reports whether a program mutates when run with args.
// The root bounds the programs whose only effect is writing the file they name;
// other programs still mutate regardless of their arguments.
func mutatingProgramInRoot(program string, args []string, root string) bool {
	switch program {
	case "rm", "rmdir", "mv", "cp", "install", "touch", "truncate", "dd",
		"mkdir", "chmod", "chown", "chgrp", "ln", "shred", "rsync",
		"unlink", "mknod", "setfacl":
		if root == "" {
			return true
		}
		// A program whose only effect is writing the path it names is not a
		// repository mutation when every named path is outside the workspace
		// (for example cleaning up a temporary probe under /tmp). Keep the
		// conservative true result when no target can be parsed.
		targets := writeProgramArgs(program, args)
		if len(targets) == 0 {
			return true
		}
		resolvedRoot := resolveCommandPath(root)
		for _, raw := range targets {
			if target, ok := resolveShellPath(raw, root); ok && pathWithinRoot(resolvedRoot, target) {
				return true
			}
		}
		return false
	case "tee":
		// tee writes to its targets, but a target that is a character device
		// (/dev/null) is not a repository mutation. An absolute target outside
		// the workspace is execution, for the same reason a redirect is.
		return writesToFileInRoot(args, root)
	case "sed", "perl", "gofmt", "goimports":
		return hasInPlaceFlag(program, args)
	case "npm", "pnpm", "yarn", "pip", "pip3", "cargo", "go", "composer",
		"bundle", "gem", "poetry", "uv":
		return hasMutatingSubcommand(program, args)
	case "git":
		return gitMutates(args)
	case "tx", "agent-tx":
		// Transaction control verbs can apply shadow bytes to the host. The
		// optional backend is still a writable capability, so FUZZ/ASK must
		// refuse commit, abort, run, exec, and rollback like any other shell
		// mutation; status/diff/receipt and inspection flags are read-only.
		if hasFlag(args, "--help") || hasFlag(args, "-h") {
			return false
		}
		switch firstNonFlag(args) {
		case "commit":
			return !hasFlag(args, "--dry-run")
		case "abort", "run", "exec", "begin", "checkpoint", "rollback":
			return true
		}
		return false
	case "find":
		return findMutates(args)
	}
	return false
}

// findMutates reports find predicates whose own effect is a write: -delete
// removes the matched entries, and the -fprint family writes a file.
//
// -exec is deliberately not modelled. The executed program and its arguments
// are opaque to static parsing, and the OS sandbox remains the boundary that
// stops an unrecognised program.
func findMutates(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-delete", "-fprint", "-fprint0", "-fprintf":
			return true
		}
	}
	return false
}

// writesToFileInRoot reports whether any non-flag argument names a real file,
// as opposed to a character device or a path outside root.
func writesToFileInRoot(args []string, root string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if isCharDevice(arg) {
			continue
		}
		if redirectWritesOutsideRoot(arg, root) {
			continue
		}
		return true
	}
	return false
}

// hasInPlaceFlag reports an in-place edit flag (-i, -w), which turns a
// formatting/editing program into a writer.
//
// Only option words are inspected. A file name or script argument routinely
// contains 'i' or 'w' (src/client/Checkout.tsx), and scanning every word as if
// it were a flag classified a read-only sed as a mutation. That false positive
// made FUZZ refuse ordinary inspection.
func hasInPlaceFlag(program string, args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if strings.HasPrefix(arg, "--") {
			// sed's --in-place[=SUFFIX] is the only long write flag among the
			// programs classified here. Other long options are not writes.
			if program == "sed" && (arg == "--in-place" || strings.HasPrefix(arg, "--in-place=")) {
				return true
			}
			continue
		}
		if len(arg) < 2 || arg[0] != '-' {
			continue
		}
		if shortOptionWrites(program, arg[1:]) {
			return true
		}
	}
	return false
}

// shortOptionWrites scans one short option cluster for an in-place flag.
//
// Some options consume the rest of their word (-Mstrict), so scanning must stop
// there; otherwise the argument's text is mistaken for more flags.
func shortOptionWrites(program, cluster string) bool {
scan:
	for i := 0; i < len(cluster); i++ {
		letter := cluster[i]
		switch program {
		case "gofmt", "goimports":
			// -w writes; -l and -d only report.
			if letter == 'w' {
				return true
			}
		case "sed":
			if letter == 'i' {
				return true
			}
			if letter == 'e' || letter == 'f' || letter == 'l' {
				// The rest of this word is an argument, not more flags.
				break scan
			}
		case "perl":
			if letter == 'i' {
				return true
			}
			// -w is warnings, not a write. Options that take the rest of the
			// word are scripts, modules, or include paths, not flag clusters.
			if letter == 'e' || letter == 'E' || letter == 'M' || letter == 'm' || letter == 'I' {
				break scan
			}
		}
	}
	return false
}

// hasMutatingSubcommand reports package-manager subcommands that write
// manifests, lockfiles, or installed trees into the project.
func hasMutatingSubcommand(program string, args []string) bool {
	sub := firstNonFlag(args)
	switch program {
	case "go":
		if sub == "get" || sub == "install" || sub == "work" {
			return true
		}
		// "go mod tidy"/"go mod edit" rewrite go.mod/go.sum; "go mod
		// download"/"verify" only populate the module cache.
		if sub == "mod" {
			modSub := firstNonFlagAfter(args, "mod")
			return modSub == "tidy" || modSub == "edit"
		}
		return false
	case "cargo":
		return sub == "add" || sub == "remove" || sub == "install" || sub == "fix"
	case "pip", "pip3", "poetry", "uv", "composer", "bundle", "gem":
		return sub == "install" || sub == "add" || sub == "remove" || sub == "update" || sub == "uninstall"
	case "npm", "pnpm", "yarn":
		switch sub {
		case "install", "i", "ci", "add", "remove", "rm", "uninstall", "update", "upgrade", "publish", "link":
			return true
		}
		return false
	}
	return false
}

// firstNonFlagAfter returns the first non-flag argument that follows sub.
func firstNonFlagAfter(args []string, sub string) string {
	for i, arg := range args {
		if arg != sub {
			continue
		}
		for _, rest := range args[i+1:] {
			if !strings.HasPrefix(rest, "-") {
				return rest
			}
		}
		return ""
	}
	return ""
}

// gitMutates reports whether a git invocation changes the worktree, the index,
// or the repository. Read subcommands (status, log, diff, show, blame, …) leave
// it untouched and stay exec.
//
// The subcommand is resolved past the global options that consume a value.
// `git -C repo commit` and `git -c core.pager=cat commit` change the repository
// exactly like `git commit`; treating the option's value as the subcommand made
// the runtime miss the change and report execution instead of mutation.
func gitMutates(args []string) bool {
	sub, rest := gitSubcommand(args)
	switch sub {
	case "commit", "add", "rm", "mv", "checkout", "switch", "restore", "reset",
		"clean", "merge", "rebase", "cherry-pick", "revert", "apply",
		"am", "init", "clone", "fetch", "pull", "push", "gc", "prune",
		"filter-branch", "submodule":
		return true
	case "tag":
		return tagMutates(rest)
	case "stash":
		// "git stash" with no subcommand pushes (mutating); list and show
		// only read.
		sub := firstNonFlag(rest)
		return sub != "list" && sub != "show"
	case "branch":
		return branchMutates(rest)
	case "config":
		return configMutates(rest)
	case "worktree":
		return subcommandIn(rest, "add", "remove", "prune", "move", "lock", "unlock")
	case "notes":
		return subcommandIn(rest, "add", "copy", "append", "edit", "merge", "prune", "remove")
	case "remote":
		return subcommandIn(rest, "add", "remove", "rm", "rename", "set-url", "set-head", "prune", "update")
	}
	return false
}

// gitDiscardsWorktree reports whether a git invocation throws away edits or
// untracked files in the working tree.
//
// These commands are refused before execution: the changes may be the user's
// own work or a previous run's pending fix, and a real run ran
// `git checkout HEAD -- index.html styles.css` to get a "clean baseline",
// deleting the uncommitted fix it had been asked to complete. A branch switch
// is not a discard (git itself refuses one that would overwrite), so only the
// path and force forms match.
func gitDiscardsWorktree(args []string) bool {
	sub, rest := gitSubcommand(args)
	switch sub {
	case "checkout":
		if hasFlag(rest, "-f") || hasFlag(rest, "--force") {
			return true
		}
		for index, arg := range rest {
			if arg == "--" {
				return index+1 < len(rest)
			}
		}
		// `git checkout .` names the whole worktree even without `--`. A bare
		// name stays a branch reference, because refusing `git checkout main`
		// would break an ordinary branch switch.
		return firstNonFlag(rest) == "."
	case "restore":
		if hasFlag(rest, "--worktree") || hasFlag(rest, "-W") {
			return true
		}
		return !hasFlag(rest, "--staged") && !hasFlag(rest, "-S")
	case "reset":
		return hasFlag(rest, "--hard")
	case "clean":
		if hasFlag(rest, "-n") || hasFlag(rest, "--dry-run") {
			return false
		}
		return hasFlag(rest, "--force") || shortFlagSet(rest, 'f')
	case "switch":
		return hasFlag(rest, "--discard-changes") || hasFlag(rest, "-f") || hasFlag(rest, "--force")
	}
	return false
}

// discardingGitCommand returns the shell segment that discards uncommitted
// worktree changes, if any.
func discardingGitCommand(command string) (string, bool) {
	for _, segment := range shellSegments(command) {
		program, args := programAndArgs(shellWords(segment))
		if path.Base(program) != "git" {
			continue
		}
		if gitDiscardsWorktree(args) {
			return strings.TrimSpace(segment), true
		}
	}
	return "", false
}

// shortFlagSet reports whether a combined short flag such as -fd contains
// flag.
func shortFlagSet(args []string, flag byte) bool {
	for _, arg := range args {
		if len(arg) < 2 || !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") {
			continue
		}
		if strings.ContainsRune(arg[1:], rune(flag)) {
			return true
		}
	}
	return false
}

// gitGlobalValueOptions are the git options whose next word is a value, not the
// subcommand. An option spelled with an attached value (`--git-dir=.git`)
// already starts with a dash and needs no special case.
var gitGlobalValueOptions = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true,
	"--namespace": true, "--exec-path": true, "--super-prefix": true,
	"--config-env": true,
}

// gitSubcommand resolves the subcommand a git invocation runs and the arguments
// that follow it. An invocation with no subcommand returns "", nil.
//
// A shell wrapper or an assignment is already removed by programAndArgs, so the
// remaining words are git's own. Reading the first non-flag word directly was
// wrong for the value-taking options above: it returned the option's value, so
// a mutating subcommand appeared to be absent.
func gitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			if i+1 < len(args) {
				return args[i+1], args[i+2:]
			}
			return "", nil
		case gitGlobalValueOptions[arg]:
			i++
		case strings.HasPrefix(arg, "-"):
			// Another option. Options that take an attached value
			// (--git-dir=.git) are one word, so nothing else is skipped.
		default:
			return arg, args[i+1:]
		}
	}
	return "", nil
}

// subcommandIn reports whether the first positional argument is one of names.
func subcommandIn(args []string, names ...string) bool {
	first := firstNonFlag(args)
	for _, name := range names {
		if first == name {
			return true
		}
	}
	return false
}

// branchMutates reports whether `git branch` with args changes refs.
//
// Listing flags (and a pattern after --list) only read. A delete, move, or copy
// flag writes. So does any bare name, because `git branch feature` creates that
// branch: classifying it as a read made a real ref change invisible.
func branchMutates(args []string) bool {
	listing := false
	for _, arg := range args {
		switch {
		case arg == "-l", arg == "--list", arg == "-a", arg == "--all",
			arg == "-r", arg == "--remotes", arg == "-v", arg == "-vv",
			arg == "--show-current", arg == "-i", arg == "--ignore-case":
			listing = true
		case strings.HasPrefix(arg, "--contains"), strings.HasPrefix(arg, "--merged"),
			strings.HasPrefix(arg, "--no-merged"), strings.HasPrefix(arg, "--points-at"),
			strings.HasPrefix(arg, "--sort"), strings.HasPrefix(arg, "--format"),
			strings.HasPrefix(arg, "--column"):
			listing = true
		case strings.HasPrefix(arg, "-d"), strings.HasPrefix(arg, "-D"),
			strings.HasPrefix(arg, "-m"), strings.HasPrefix(arg, "-M"),
			strings.HasPrefix(arg, "-c"), strings.HasPrefix(arg, "-C"),
			arg == "-u", arg == "--set-upstream-to", arg == "--unset-upstream",
			arg == "--edit-description":
			return true
		}
	}
	if listing {
		return false
	}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return true
		}
	}
	return false
}

// configMutates reports whether `git config` with args writes configuration.
//
// Reading a key (`git config user.name`, `git config --get user.name`) and
// listing are reads. Two positional words are key and value, which writes. The
// values of the options that consume one (--file, --type, --default, …) are not
// positional words and must not be counted as a write.
func configMutates(args []string) bool {
	positional := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--add", arg == "--unset", arg == "--unset-all",
			arg == "--replace-all", arg == "--rename-section", arg == "--remove-section",
			arg == "-e", arg == "--edit":
			return true
		case arg == "-f", arg == "--file", arg == "--blob", arg == "-t",
			arg == "--type", arg == "--default", arg == "--comment":
			i++
		case strings.HasPrefix(arg, "-"):
			// A flag, or an option with an attached value.
		default:
			positional++
		}
	}
	return positional >= 2
}

// tagMutates reports whether `git tag` with args changes the repository.
//
// Listing and verifying only read: `git tag`, `git tag -l`, `git tag -n`,
// `git tag -v <name>`, and the filtering and display selectors below. Deleting,
// forcing, annotating, signing, or messaging writes, and so does any positional
// tag name, which the command treats as a tag to create.
//
// This argument-aware form exists because classifying a plain listing as a
// mutation does not merely over-report: the runtime then demands a check for a
// change that never happened, so the task cannot leave the verification stage
// and a BUILD run deadlocks against an obligation only it can see.
func tagMutates(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-d", "--delete", "-f", "--force", "-a", "--annotate",
			"-s", "--sign", "-m", "--message", "-F", "--file", "-u", "--local-user":
			return true
		}
	}
	for _, arg := range args {
		switch {
		case arg == "-l", arg == "--list", arg == "-v", arg == "--verify",
			strings.HasPrefix(arg, "-n"),
			strings.HasPrefix(arg, "--contains"),
			strings.HasPrefix(arg, "--points-at"),
			strings.HasPrefix(arg, "--merged"),
			strings.HasPrefix(arg, "--no-merged"),
			strings.HasPrefix(arg, "--no-contains"),
			strings.HasPrefix(arg, "--sort"),
			strings.HasPrefix(arg, "--format"),
			strings.HasPrefix(arg, "--column"):
			// A selector cannot create or delete a tag, even when a pattern,
			// commit, or format string follows it.
			return false
		}
	}
	// With no selector and no flag, `git tag` lists. A positional argument is
	// the tag name to create.
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return true
		}
	}
	return false
}

// GitObservation reports whether a finished shell command inspected
// version-control state without changing it. A VCS-state question is answered
// by that inspection, so the run can prove it looked rather than guessed.
//
// A mutating invocation is excluded: a commit or a push changes the repository
// and is a change obligation, not an observation of the current state.
func GitObservation(command string, exitCode int, root string) bool {
	if exitCode != 0 {
		return false
	}
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if path.Base(program) != "git" || !gitRepositoryInRoot(args, root) {
			continue
		}
		if !gitMutates(args) {
			return true
		}
	}
	return false
}

// GitAbsenceNamespaces reports the VCS namespaces one finished shell command
// established empty for the workspace rooted at root.
//
// A complete enumeration (`git tag -l`, `git branch -a`, `git remote`) is
// evidence, not narration: an empty listing is the whole list, so an answer
// reporting no tags is a bounded observation rather than an unproven absence.
// The tool publishes it so the completion gate can tell the two apart without
// re-implementing shell grammar in the agent kernel.
//
// It is deliberately narrow. Only a successful, unpiped command whose git
// segment unambiguously enumerates a whole namespace counts: a selector, a
// pattern, a pipeline, or an invocation that names another repository
// establishes nothing about this workspace. An output that states the absence
// outright ("No commits yet") counts regardless of exit status, because that
// sentence is itself the observation.
func GitAbsenceNamespaces(command, output string, exitCode int, root string) []string {
	if strings.Contains(command, "`") || strings.Contains(command, "$(") ||
		strings.Contains(command, "||") || strings.Contains(command, "|") {
		return nil
	}
	lowerOutput := strings.ToLower(output)
	if strings.Contains(lowerOutput, "not a git repository") {
		return nil
	}
	// The observation must be about this workspace. A command that only names
	// another repository establishes nothing here, including the wording of its
	// output ("No commits yet").
	local := false
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if path.Base(program) == "git" && gitRepositoryInRoot(args, root) {
			local = true
			break
		}
	}
	if !local {
		return nil
	}
	seen := map[string]bool{}
	var namespaces []string
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			namespaces = append(namespaces, name)
		}
	}
	if strings.Contains(lowerOutput, "no commits yet") ||
		strings.Contains(lowerOutput, "does not have any commits yet") {
		add("commit")
	}
	// A truncated listing is not the whole namespace, so it proves nothing.
	if exitCode != 0 || strings.Contains(output, "[output truncated") {
		return namespaces
	}
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if path.Base(program) != "git" || !gitRepositoryInRoot(args, root) {
			continue
		}
		sub, rest := gitSubcommand(args)
		if namespace := completeGitEnumeration(sub, rest); namespace != "" {
			add(namespace)
		}
	}
	return namespaces
}

// completeGitEnumeration names the namespace one git invocation lists in full,
// or "" when the invocation selects, filters, verifies, or writes instead.
func completeGitEnumeration(sub string, args []string) string {
	switch sub {
	case "tag":
		for _, arg := range args {
			switch arg {
			case "-l", "--list", "-n", "--column", "-i", "--ignore-case":
				continue
			}
			if strings.HasPrefix(arg, "-n") || strings.HasPrefix(arg, "--sort") ||
				strings.HasPrefix(arg, "--format") || strings.HasPrefix(arg, "--column") {
				continue
			}
			// A positional word is a pattern, a verify target, or a tag to
			// create; none of them lists the whole namespace.
			return ""
		}
		return "tag"
	case "branch":
		for _, arg := range args {
			switch arg {
			case "-a", "--all", "-r", "--remotes", "-l", "--list", "-v", "-vv",
				"--show-current", "-i", "--ignore-case":
				continue
			}
			if strings.HasPrefix(arg, "--contains") || strings.HasPrefix(arg, "--merged") ||
				strings.HasPrefix(arg, "--no-merged") || strings.HasPrefix(arg, "--points-at") ||
				strings.HasPrefix(arg, "--sort") || strings.HasPrefix(arg, "--format") ||
				strings.HasPrefix(arg, "--column") {
				continue
			}
			return ""
		}
		return "branch"
	case "remote":
		for _, arg := range args {
			if arg != "-v" && arg != "--verbose" {
				return ""
			}
		}
		return "remote"
	case "stash":
		if firstNonFlag(args) == "list" {
			return "stash"
		}
	case "worktree":
		if firstNonFlag(args) == "list" {
			return "worktree"
		}
	case "notes":
		if firstNonFlag(args) == "" || firstNonFlag(args) == "list" {
			return "note"
		}
	}
	return ""
}

// gitRepositoryInRoot reports whether a git invocation whose repository the
// command names explicitly still names this workspace. An empty root means the
// caller did not bound the observation, so it is accepted.
func gitRepositoryInRoot(args []string, root string) bool {
	root = strings.TrimSpace(root)
	if root == "" {
		return true
	}
	root = resolveCommandPath(root)
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-C":
			if i+1 >= len(args) {
				return false
			}
			target, ok := resolveShellPath(args[i+1], root)
			if !ok || !pathWithinRoot(root, target) {
				return false
			}
			i++
		case args[i] == "--git-dir", args[i] == "--work-tree",
			strings.HasPrefix(args[i], "--git-dir="), strings.HasPrefix(args[i], "--work-tree="):
			// The repository or worktree is named explicitly and is not resolved
			// here, so the observation cannot be attributed to this workspace.
			return false
		}
	}
	return true
}

// firstNonFlag returns the first argument that is not a flag.
func firstNonFlag(args []string) string {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return arg
		}
	}
	return ""
}

// hasOutputRedirectInRoot reports whether the command redirects a stream into a
// real file. Redirects to a character device (/dev/null, /dev/stdout, …) and
// file-descriptor duplications (`>&2`, `2>&1`) do not mutate the repository
// and are ignored.
//
// With a root, an absolute target outside that root is also ignored: it writes
// outside the repository, which is execution rather than a source change.
func hasOutputRedirectInRoot(command, root string) bool {
	quoted := false
	var quote rune
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quoted {
			if r == quote {
				quoted = false
			}
			continue
		}
		if r == '\'' || r == '"' {
			quoted = true
			quote = r
			continue
		}
		if r != '>' {
			continue
		}
		// Skip the second '>' of a ">>" append, and any fd duplication.
		j := i + 1
		if j < len(runes) && runes[j] == '>' {
			j++
		}
		// ">&N" and "N>&M" duplicate a descriptor, they do not open a file.
		if j < len(runes) && runes[j] == '&' {
			i = j
			continue
		}
		for j < len(runes) && (runes[j] == ' ' || runes[j] == '\t') {
			j++
		}
		target := readWord(runes, j)
		if target == "" || isCharDevice(target) {
			i = j
			continue
		}
		if redirectWritesOutsideRoot(target, root) {
			i = j
			continue
		}
		return true
	}
	return false
}

// redirectWritesOutsideRoot reports whether the redirect target is an absolute
// path that resolves outside root. A relative target, a shell expansion, or an
// unresolved path is not proof of an outside write, so the caller treats it as
// a workspace write.
func redirectWritesOutsideRoot(target, root string) bool {
	root = strings.TrimSpace(root)
	target = strings.TrimSpace(target)
	if root == "" || target == "" {
		return false
	}
	if target == "~" || strings.HasPrefix(target, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		target = filepath.Join(home, strings.TrimPrefix(target, "~"))
	}
	if !filepath.IsAbs(target) {
		return false
	}
	root = resolveCommandPath(root)
	target = resolveCommandPath(target)
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveCommandPath resolves a path to the spelling the OS compares, including
// symlinks on the nearest existing ancestor. A target file usually does not
// exist yet, so the unresolved suffix is reattached after the ancestor is
// resolved.
func resolveCommandPath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = filepath.Clean(path)
	}
	dir := absolute
	var suffix []string
	for {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return filepath.Clean(absolute)
		}
		suffix = append(suffix, filepath.Base(dir))
		dir = parent
	}
}

// readWord reads one shell word starting at index j.
func readWord(runes []rune, j int) string {
	var b strings.Builder
	quoted := false
	var quote rune
	for ; j < len(runes); j++ {
		r := runes[j]
		if quoted {
			if r == quote {
				quoted = false
				continue
			}
			b.WriteRune(r)
			continue
		}
		if r == '\'' || r == '"' {
			quoted = true
			quote = r
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '&' || r == '|' {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// isCharDevice reports whether a redirect target is a device file, which is
// not a repository mutation.
func isCharDevice(target string) bool {
	switch target {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/zero", "/dev/fd/1", "/dev/fd/2":
		return true
	}
	return strings.HasPrefix(target, "/dev/fd/")
}

// stripHeredocBodies removes heredoc payloads from a shell command while
// preserving the command line that starts each heredoc. The shell parser only
// needs the operator and the delimiter to know a heredoc is attached; the body
// is interpreter input and must never be read as redirections or commands.
//
// Only "<<" (and "<<-") starts a heredoc. "<<<" is a here-string and is left
// alone. The delimiter may be quoted or bare. A quoted delimiter disables
// expansion in the shell, but the termination rule is the same: a line whose
// leading tabs (for "<<-") and trailing newline are removed equals the
// delimiter.
func stripHeredocBodies(command string) string {
	if !strings.Contains(command, "<<") {
		return command
	}
	lines := strings.Split(command, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		out = append(out, line)
		delim, stripTabs, ok := heredocDelimiter(line)
		if !ok {
			continue
		}
		for i++; i < len(lines); i++ {
			candidate := lines[i]
			if stripTabs {
				candidate = strings.TrimLeft(candidate, "\t")
			}
			if candidate == delim {
				out = append(out, lines[i])
				break
			}
		}
	}
	return strings.Join(out, "\n")
}

// heredocDelimiter reports the delimiter introduced by a heredoc operator on
// one line and whether the operator uses tab stripping (<<-). It scans outside
// quotes and ignores "<<<".
func heredocDelimiter(line string) (string, bool, bool) {
	quoted := false
	var quote rune
	for i := 0; i < len(line); i++ {
		ch := rune(line[i])
		if quoted {
			if ch == quote {
				quoted = false
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quoted = true
			quote = ch
			continue
		}
		if ch != '<' || i+1 >= len(line) || line[i+1] != '<' {
			continue
		}
		if i+2 < len(line) && line[i+2] == '<' {
			i += 2
			continue
		}
		j := i + 2
		stripTabs := false
		if j < len(line) && line[j] == '-' {
			stripTabs = true
			j++
		}
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		start := j
		var delimiter strings.Builder
		for j < len(line) {
			c := line[j]
			if c == '\'' || c == '"' {
				if delimiter.Len() == 0 && j == start {
					j++
					continue
				}
				break
			}
			if c == ' ' || c == '\t' || c == ';' || c == '&' || c == '|' || c == ')' {
				break
			}
			delimiter.WriteByte(c)
			j++
		}
		if delimiter.Len() == 0 {
			return "", false, false
		}
		return delimiter.String(), stripTabs, true
	}
	return "", false, false
}

// shellSegments splits a command on unquoted statement and pipeline
// separators, so each program in a compound command is classified.
func shellSegments(command string) []string {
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

// shellWords splits a segment into words, dropping simple assignment prefixes
// and wrapper programs so the real command is classified.
func shellWords(segment string) []string {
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

// programAndArgs finds the program a segment runs, skipping environment
// assignments and the wrapper programs that only prefix another command.
func programAndArgs(words []string) (string, []string) {
	i := 0
	for i < len(words) {
		word := words[i]
		if strings.Contains(word, "=") && !strings.HasPrefix(word, "=") &&
			!strings.HasPrefix(word, "-") && isAssignment(word) {
			i++
			continue
		}
		break
	}
	for i < len(words) {
		switch path.Base(words[i]) {
		case "sudo", "command", "env", "nice", "ionice", "time", "nohup", "exec", "stdbuf":
			i++
			// Skip a wrapper's own flags and assignments.
			for i < len(words) && (strings.HasPrefix(words[i], "-") || isAssignment(words[i])) {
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

// isAssignment reports whether a word is a NAME=value environment assignment.
func isAssignment(word string) bool {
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
