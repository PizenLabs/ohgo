package tools

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// IsVerificationCommand reports whether a successful shell command is a
// workspace check the runtime can treat as completion evidence.
//
// This is not an authority boundary. It decides only whether a result counts
// as evidence that a change still works, so a false negative is safe: the task
// is marked NEEDS_REVIEW instead of COMPLETED. The last executable segment must
// be the check, which keeps shell operators from masking a failure
// ("go test ./... || true" is not verification).
func IsVerificationCommand(command string) bool {
	return VerificationFor(command) != nil
}

// VerificationFor returns the structured verification evidence for a command,
// or nil when the command is not a recognised check.
//
// The scope comes from the command's own package arguments, not from the
// user's request: evidence must describe what ran, never what would have been
// convenient to have run. Without a workspace root, a command that changes
// directory is still recognised as a check but carries no scopes; callers that
// need completion evidence must use VerificationForIn.
func VerificationFor(command string) *agent.VerificationEvidence {
	return verificationFor("", command)
}

// VerificationForIn returns the structured verification evidence for a command
// that starts in root.
//
// A shell command can change directory before running its check. Relative
// package arguments are then relative to that directory, not to the workspace,
// and a check in another module says nothing about this one. Scopes are
// rebased onto the workspace; a check outside it, or one whose directory
// cannot be resolved, is not verification for this workspace.
func VerificationForIn(root, command string) *agent.VerificationEvidence {
	return verificationFor(root, command)
}

// verificationSegment is one command segment with the operator that linked it
// to the previous segment.
type verificationSegment struct {
	text string
	op   string
}

// verificationFor walks the command in execution order so a directory change
// is applied to the check that follows it. A trailing command linked with
// `&&` is harmless when it is an observation and does not mask the check; a
// disjunction, pipeline, or semicolon after the check can mask a failure and
// invalidates its evidence.
func verificationFor(root, command string) *agent.VerificationEvidence {
	rootDir, rootKnown := verificationRoot(root)
	absDir := rootDir
	dir := "."
	outside := false
	var evidence *agent.VerificationEvidence
	taskScript := ""

	setCandidate := func(candidate *agent.VerificationEvidence) {
		if evidence == nil || verificationCheckRank(candidate.Check) >= verificationCheckRank(evidence.Check) {
			evidence = candidate
		}
	}

	for _, segment := range verificationSegments(command) {
		words := shellWords(segment.text)
		program, args := programAndArgs(words)
		if segment.op != "" && segment.op != "&&" {
			// A disjunction, pipeline, or statement separator can hide a
			// failure of an earlier check. Only a check after this break can
			// establish the final state. A task-specific check script may be
			// followed by the same script's read-only observation subcommand
			// (for example `release.sh check; release.sh notes`); the script
			// check remains the receipt and the observation does not mutate.
			keepTaskReceipt := evidence != nil && evidence.TaskSpecific &&
				segment.op == ";" && taskSpecificObservationCommand(program, args, taskScript)
			if !keepTaskReceipt {
				evidence = nil
				taskScript = ""
			}
		}
		if program == "" {
			continue
		}
		base := path.Base(program)

		switch base {
		case "cd", "pushd":
			target, ok := cdDirectory(args)
			if !ok || !rootKnown {
				outside = true
				absDir = ""
				dir = ""
				continue
			}
			if filepath.IsAbs(target) {
				absDir = filepath.Clean(target)
			} else if absDir != "" {
				absDir = filepath.Clean(filepath.Join(absDir, target))
			} else {
				outside = true
				dir = ""
				continue
			}
			rel, inside := verificationRelative(rootDir, absDir)
			if !inside {
				outside = true
				dir = ""
				continue
			}
			dir = rel
			outside = false
			continue
		case "popd":
			// popd restores an earlier directory from a stack the verifier
			// does not model. Treating the result as unknown is the safe
			// direction: it becomes review, never a guessed coverage.
			outside = true
			absDir = ""
			dir = ""
			continue
		}

		if script, ok := taskSpecificVerificationScript(program, args); ok {
			checkCommand := strings.TrimSpace(segment.text)
			setCandidate(&agent.VerificationEvidence{
				Command:      checkCommand,
				Check:        contract.CheckAny,
				Class:        agent.VerificationStatic,
				Target:       verifyCommandTarget(checkCommand),
				TaskSpecific: true,
			})
			taskScript = script
			continue
		}
		if !verificationProgram(base, args) {
			keepObservation := evidence != nil &&
				((segment.op == "&&" && verificationBenignTail(segment.text)) ||
					((segment.op == "&&" || segment.op == ";") &&
						taskSpecificObservationCommand(program, args, taskScript)))
			if evidence != nil && !keepObservation {
				evidence = nil
				taskScript = ""
			}
			continue
		}
		if outside {
			if rootKnown {
				evidence = nil
				continue
			}
			// Without a root the command is still a recognised check, but its
			// directory cannot be located. Omit the scopes rather than claim a
			// coverage the caller cannot prove.
			check := verificationCheck(base, args)
			setCandidate(&agent.VerificationEvidence{
				Command: command,
				Check:   check,
				Class:   verificationClass(check),
				Target:  verifyCommandTarget(command),
			})
			continue
		}

		check := verificationCheck(base, args)
		candidate := &agent.VerificationEvidence{
			Command: command,
			Check:   check,
			Class:   verificationClass(check),
			Target:  verifyCommandTarget(command),
		}
		if base == "go" {
			scopes, ok := goVerificationScopes(args)
			if !ok {
				evidence = nil
				continue
			}
			scopes, ok = rebaseVerificationScopes(dir, scopes)
			if !ok {
				evidence = nil
				continue
			}
			candidate.Scopes = scopes
		}
		setCandidate(candidate)
	}
	return evidence
}

// PureVerificationPlan reports whether a shell command consists only of
// recognized checks, directory changes, and read-only benign tails. A
// recognized check behind an arbitrary program or mutation is not safely
// reusable: replaying it would skip the side effect or the setup program.
func PureVerificationPlan(root, command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	sawCheck := false
	for _, segment := range verificationSegments(command) {
		words := shellWords(segment.text)
		program, args := programAndArgs(words)
		if program == "" {
			continue
		}
		base := path.Base(program)
		switch base {
		case "cd", "pushd", "popd":
			continue
		}
		if verificationProgram(base, args) {
			sawCheck = true
			continue
		}
		if verificationBenignTail(segment.text) {
			continue
		}
		return false
	}
	if !sawCheck {
		return false
	}
	// The scope calculation also rejects a check run outside the workspace.
	return VerificationForIn(root, command) != nil
}

// verificationSegments splits a shell command into segments and preserves the
// separator before each one. Unlike shellSegments, redirection ampersands
// (`2>&1`) are part of the segment rather than an operator.
func verificationSegments(command string) []verificationSegment {
	var out []verificationSegment
	var current strings.Builder
	quoted := false
	var quote rune
	op := ""
	flush := func() {
		out = append(out, verificationSegment{text: current.String(), op: op})
		current.Reset()
	}
	runes := []rune(command)
	depth := 0
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quoted {
			current.WriteRune(r)
			if r == quote {
				quoted = false
			}
			continue
		}
		if r == '(' {
			depth++
			current.WriteRune(r)
			continue
		}
		if r == ')' {
			if depth > 0 {
				depth--
			}
			current.WriteRune(r)
			continue
		}
		if depth > 0 {
			current.WriteRune(r)
			continue
		}
		switch r {
		case '\'', '"':
			quoted = true
			quote = r
			current.WriteRune(r)
		case ';', '\n':
			flush()
			op = ";"
		case '&':
			if i+1 < len(runes) && runes[i+1] == '&' {
				flush()
				op = "&&"
				i++
				continue
			}
			// Redirection (`2>&1`, `&>file`) is not a command separator.
			if (i > 0 && (runes[i-1] == '>' || runes[i-1] == '<')) ||
				(i+1 < len(runes) && runes[i+1] == '>') {
				current.WriteRune(r)
				continue
			}
			flush()
			op = "&"
		case '|':
			if i+1 < len(runes) && runes[i+1] == '|' {
				flush()
				op = "||"
				i++
				continue
			}
			flush()
			op = "|"
		default:
			current.WriteRune(r)
		}
	}
	flush()
	return out
}

// verificationBenignTail reports whether a command chained after a check with
// `&&` only observes the result. A mutation or arbitrary execution after the
// check would change the state the check proved, so it invalidates the
// evidence.
func verificationBenignTail(segment string) bool {
	segment = strings.TrimSpace(segment)
	segment = strings.TrimLeft(segment, "(")
	if cut := strings.Index(segment, "||"); cut >= 0 {
		segment = segment[:cut]
	}
	words := shellWords(segment)
	program, args := programAndArgs(words)
	if program == "" {
		return true
	}
	switch path.Base(program) {
	case "echo", "printf", "true", "pwd", "ls", "stat", "wc", "cat",
		"head", "tail", "grep", "rg", "test", "[", "od", "file":
		return true
	case "git":
		sub, _ := gitSubcommand(args)
		return sub == "status" || sub == "log" || sub == "diff" || sub == "show" ||
			sub == "rev-parse" || sub == "branch" || sub == "describe"
	}
	return false
}

// verificationRoot resolves the workspace root the command starts in.
func verificationRoot(root string) (string, bool) {
	if strings.TrimSpace(root) == "" {
		return "", false
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	return filepath.Clean(abs), true
}

// cdDirectory reads the single directory operand of cd or pushd. Flags and
// shell expansions are rejected: a path the verifier cannot resolve is not a
// scope it can claim.
func cdDirectory(args []string) (string, bool) {
	target := ""
	for _, arg := range args {
		if arg == "--" {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if target != "" {
			return "", false
		}
		target = arg
	}
	if target == "" || target == "-" || strings.HasPrefix(target, "~") ||
		strings.ContainsAny(target, "$`") {
		return "", false
	}
	return target, true
}

// verificationRelative maps an absolute command directory to a
// workspace-relative directory. An absolute path outside the workspace has no
// relative scope that can stand for it.
func verificationRelative(rootDir, absDir string) (string, bool) {
	if rootDir == "" || absDir == "" {
		return "", false
	}
	rel, err := filepath.Rel(rootDir, absDir)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		return ".", true
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// rebaseVerificationScopes maps a command's package arguments onto the
// workspace after its directory changes. A scope that escapes the workspace is
// not evidence about it.
func rebaseVerificationScopes(dir string, scopes []agent.VerificationScope) ([]agent.VerificationScope, bool) {
	if dir == "" {
		return nil, false
	}
	out := make([]agent.VerificationScope, 0, len(scopes))
	for _, scope := range scopes {
		switch {
		case scope.All:
			if dir == "." {
				out = append(out, agent.VerificationScope{All: true})
			} else {
				out = append(out, agent.VerificationScope{Path: dir, Recursive: true})
			}
		case scope.Path == "" || scope.Path == ".":
			out = append(out, agent.VerificationScope{Path: dir, Recursive: scope.Recursive})
		default:
			joined := path.Clean(path.Join(dir, scope.Path))
			if joined == ".." || strings.HasPrefix(joined, "../") {
				return nil, false
			}
			out = append(out, agent.VerificationScope{Path: joined, Recursive: scope.Recursive})
		}
	}
	return out, true
}

// verificationCheck reports what kind of check a recognised command performs.
func verificationCheck(program string, args []string) contract.VerificationCheck {
	sub := firstNonFlag(args)
	switch program {
	case "go":
		switch sub {
		case "test":
			return contract.CheckTest
		case "build":
			return contract.CheckBuild
		case "vet":
			return contract.CheckVet
		}
	case "cargo":
		switch sub {
		case "test":
			return contract.CheckTest
		case "build", "check":
			return contract.CheckBuild
		}
	case "npm", "pnpm", "yarn", "bun":
		if sub == "test" {
			return contract.CheckTest
		}
		if sub == "build" {
			return contract.CheckBuild
		}
		if sub == "run" {
			next := firstNonFlagAfter(args, "run")
			if next == "test" {
				return contract.CheckTest
			}
			if next == "build" {
				return contract.CheckBuild
			}
		}
	case "pytest", "jest", "vitest", "rspec", "phpunit":
		return contract.CheckTest
	case "python", "python3":
		if pythonCheck(args) {
			return contract.CheckTest
		}
	case "make":
		switch sub {
		case "test", "race":
			return contract.CheckTest
		case "build":
			return contract.CheckBuild
		case "check", "vet":
			return contract.CheckVet
		}
	case "mvn", "gradle", "gradlew":
		switch sub {
		case "test", "verify":
			return contract.CheckTest
		case "build":
			return contract.CheckBuild
		}
	case "dotnet", "swift", "deno":
		if sub == "test" {
			return contract.CheckTest
		}
		if sub == "build" || sub == "check" {
			return contract.CheckBuild
		}
	case "mix":
		if sub == "test" {
			return contract.CheckTest
		}
	case "tsc":
		return contract.CheckBuild
	case "node":
		if hasFlag(args, "--check") {
			return contract.CheckBuild
		}
	case "staticcheck", "golangci-lint":
		return contract.CheckVet
	}
	return contract.CheckAny
}

// verificationClass maps a recognized check kind to the observation it
// provides. A test executes code; a build or vet run observes a static
// property. The distinction is what keeps a static check from supporting a
// behavioral answer claim.
func verificationClass(check contract.VerificationCheck) agent.VerificationClass {
	if check == contract.CheckTest {
		return agent.VerificationTest
	}
	return agent.VerificationStatic
}

// goVerificationScopes reads the package directories from a go command.
//
// Only explicit path-like arguments are accepted. Bare package names are not
// interpreted because a flag value is indistinguishable from a package name
// without duplicating the go command-line grammar; with no path argument the
// fallback is the current package. An absolute or otherwise unparseable path
// returns false instead: falling back to the current package would turn a
// check somewhere else into evidence for the workspace.
//
// A relative path may escape the current directory; the caller rebases it
// against the command's actual working directory and rejects an escape from
// the workspace. Keeping the relative form here is what lets
// "cd tools && go test ../ast" be recognised as the ast package.
func goVerificationScopes(args []string) ([]agent.VerificationScope, bool) {
	sub := firstNonFlag(args)
	start := 0
	for i, arg := range args {
		if arg == sub {
			start = i + 1
			break
		}
	}
	var scopes []agent.VerificationScope
	for _, arg := range args[start:] {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if arg == "and" || arg == "then" {
			break
		}
		if arg == "..." || arg == "./..." {
			return []agent.VerificationScope{{All: true}}, true
		}
		recursive := strings.HasSuffix(arg, "/...")
		raw := arg
		if recursive {
			raw = strings.TrimSuffix(arg, "/...")
		}
		if filepath.IsAbs(raw) {
			return nil, false
		}
		if !recursive && !strings.HasPrefix(arg, ".") && !strings.Contains(arg, "/") {
			continue
		}
		scope := path.Clean(strings.TrimPrefix(raw, "./"))
		if scope == "" || scope == "." {
			scopes = append(scopes, agent.VerificationScope{Path: "."})
			continue
		}
		// Keep a relative escape ("..", "../ast") so the caller can rebase it
		// against the directory the check actually ran in.
		scopes = append(scopes, agent.VerificationScope{Path: scope, Recursive: recursive})
	}
	if len(scopes) == 0 {
		// "go test" with no package argument checks the current package.
		scopes = append(scopes, agent.VerificationScope{Path: "."})
	}
	return scopes, true
}

// taskSpecificVerificationScript recognizes a repository-local check script
// invocation such as "scripts/release.sh check v1.0.8" or
// "bash scripts/release.sh check", returning its cleaned script path. The
// receipt is gated by the metadata-only mutation rule so a script check cannot
// stand in for a code or asset edit.
func taskSpecificVerificationScript(program string, args []string) (string, bool) {
	script := strings.TrimSpace(program)
	rest := args
	base := path.Base(strings.ToLower(strings.TrimSpace(program)))
	if base == "bash" || base == "sh" || base == "zsh" {
		script = ""
		for i, arg := range args {
			if strings.HasPrefix(arg, "-") {
				continue
			}
			script = arg
			rest = args[i+1:]
			break
		}
	}
	cleaned, ok := workspaceCheckScriptPath(script)
	if !ok {
		return "", false
	}
	sub := strings.ToLower(strings.TrimSpace(firstNonFlag(rest)))
	switch sub {
	case "check", "verify", "test", "validate", "lint":
		return cleaned, true
	}
	return "", false
}

// taskSpecificObservationCommand reports whether program,args invoke a
// read-only observation subcommand of the same repository check script. It
// lets a check and its immediate notes/status output share one command without
// treating an unrelated trailing mutation as the final receipt.
func taskSpecificObservationCommand(program string, args []string, script string) bool {
	script = strings.TrimSpace(script)
	if script == "" {
		return false
	}
	target := strings.TrimSpace(program)
	rest := args
	base := path.Base(strings.ToLower(strings.TrimSpace(program)))
	if base == "bash" || base == "sh" || base == "zsh" {
		target = ""
		for i, arg := range args {
			if strings.HasPrefix(arg, "-") {
				continue
			}
			target = arg
			rest = args[i+1:]
			break
		}
	}
	cleaned, ok := workspaceCheckScriptPath(target)
	if !ok || cleaned != script {
		return false
	}
	sub := strings.ToLower(strings.TrimSpace(firstNonFlag(rest)))
	switch sub {
	case "notes", "status", "version", "show", "list", "diff", "help":
		return true
	}
	return false
}

// workspaceCheckScriptPath reports whether script names a repository-local
// script and returns its cleaned path, rather than a system binary or an
// absolute/expanded path.
func workspaceCheckScriptPath(script string) (string, bool) {
	script = strings.TrimSpace(script)
	if script == "" || strings.ContainsAny(script, "$`") {
		return "", false
	}
	cleaned := path.Clean(filepath.ToSlash(script))
	if filepath.IsAbs(cleaned) || cleaned == "." || cleaned == ".." ||
		strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	if !strings.Contains(cleaned, "/") {
		return "", false
	}
	switch strings.ToLower(path.Ext(cleaned)) {
	case ".sh", ".bash", ".zsh", ".py", ".pl":
		return cleaned, true
	}
	return cleaned, strings.HasPrefix(cleaned, "scripts/")
}

// verificationProgram reports whether program, invoked with args, is a
// test/build/check command.
func verificationProgram(program string, args []string) bool {
	switch program {
	case "go":
		sub := firstNonFlag(args)
		return sub == "test" || sub == "build" || sub == "vet"
	case "cargo":
		sub := firstNonFlag(args)
		return sub == "test" || sub == "build" || sub == "check"
	case "npm", "pnpm", "yarn", "bun":
		return packageManagerCheck(args)
	case "pytest", "jest", "vitest", "rspec", "phpunit":
		return true
	case "python", "python3":
		return pythonCheck(args)
	case "make":
		sub := firstNonFlag(args)
		return sub == "test" || sub == "check" || sub == "build" ||
			sub == "race" || sub == "vet"
	case "mvn", "gradle", "gradlew":
		sub := firstNonFlag(args)
		return sub == "test" || sub == "verify" || sub == "build"
	case "dotnet":
		return firstNonFlag(args) == "test" || firstNonFlag(args) == "build"
	case "swift":
		return firstNonFlag(args) == "test" || firstNonFlag(args) == "build"
	case "mix":
		return firstNonFlag(args) == "test"
	case "deno":
		return firstNonFlag(args) == "test" || firstNonFlag(args) == "check"
	case "tsc":
		return hasFlag(args, "--noEmit")
	case "node":
		return hasFlag(args, "--check")
	case "staticcheck":
		return true
	case "golangci-lint":
		// Listing linters exits 0 without checking the code. Only "run" is a
		// verification.
		return firstNonFlag(args) == "run"
	}
	return false
}

// packageManagerCheck recognises "test" and "run test"/"run build" forms.
func packageManagerCheck(args []string) bool {
	sub := firstNonFlag(args)
	if sub == "test" || sub == "build" {
		return true
	}
	if sub == "run" {
		return firstNonFlagAfter(args, "run") == "test" || firstNonFlagAfter(args, "run") == "build"
	}
	return false
}

// pythonCheck recognises "python -m pytest" without treating every Python
// invocation as verification.
func pythonCheck(args []string) bool {
	for i, arg := range args {
		if arg == "-m" && i+1 < len(args) {
			return args[i+1] == "pytest" || args[i+1] == "unittest"
		}
	}
	return false
}

// hasFlag reports an exact flag.
func hasFlag(args []string, flag string) bool {
	for _, arg := range args {
		if arg == flag {
			return true
		}
	}
	return false
}
