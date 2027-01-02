<p align="center">
  <img src="https://raw.githubusercontent.com/PizenLabs/onpic/refs/heads/main/ohgo/ohgo.png" width="15%" alt="ohgo logo" />
</p>

<h1 align="center">ohgo</h1>

<p align="center">
  <strong>A coding agent with a controlled runtime.</strong><br />
  Reads, edits, and runs code in your terminal — with explicit authority, <br> bounded budgets, and evidence-based completion.
</p>

<p align="center">
  <a href="https://github.com/PizenLabs/ohgo/actions/workflows/ci.yml"><img src="https://github.com/PizenLabs/ohgo/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://codecov.io/gh/PizenLabs/ohgo"><img src="https://codecov.io/gh/PizenLabs/ohgo/branch/main/graph/badge.svg" alt="Coverage" /></a>
  <img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27+" />
  <a href="https://github.com/PizenLabs/ohgo/releases"><img src="https://img.shields.io/github/v/release/PizenLabs/ohgo" alt="Latest release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="Apache-2.0" /></a>
  <a href="SECURITY.md"><img src="https://img.shields.io/badge/security-policy-blue.svg" alt="Security policy" /></a>
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/contributions-welcome-brightgreen.svg" alt="Contributions welcome" /></a>
</p>

> **Status:** pre-1.0 and under active development. The CLI, configuration, and
> session formats may change between minor releases. User-visible changes are
> recorded in [`CHANGELOG.md`](CHANGELOG.md).

---

## Contents

- [Why ohgo](#why-ohgo)
- [Philosophy](#philosophy)
- [Features](#features)
- [Install](#install)
- [Quick start](#quick-start)
- [Usage](#usage)
- [Workspaces and authority](#workspaces-and-authority)
- [Providers](#providers)
- [Terminal workspace](#terminal-workspace)
- [Completion and exit status](#completion-and-exit-status)
- [Configuration](#configuration)
- [External knowledge](#external-knowledge)
- [Security model](#security-model)
- [Documentation](#documentation)
- [Development](#development)
- [Contributing](#contributing)
- [Support](#support)
- [Security policy](#security-policy)
- [Code of conduct](#code-of-conduct)
- [License](#license)

## Why ohgo

Most coding agents trade control for convenience: they run whatever the model
asks for, spend whatever the provider bills, and stop whenever the model says
it is done. ohgo is built around the opposite contract.

- **Authority is explicit.** `ask`, `fuzz`, and `build` are runtime boundaries,
  not UI modes. The model cannot grant itself permission to mutate.
- **Budgets are finite.** Turns, model calls, tool calls, delegated children,
  background jobs, external I/O, and wall-clock time are all bounded.
- **Completion is evidence-based.** A run ends with a verdict derived from
  observed results, never from the model's claim of success. Relationship
  questions declare required evidence facets up front (target, structural
  edge, interface boundary, implementation, and/or flow); lexical co-occurrence
  and a provider's confidence target cannot satisfy them.
- **The transport is a seam.** The agent loop never touches HTTP, so every
  layer can be tested against a real request body instead of a mock.
- **The default build can see non-Go source.** `make build` compiles the pinned
  tree-sitter grammars with the host C toolchain when a C compiler is present,
  so TypeScript, TSX, JavaScript, Java, C#, Rust, Kotlin, Ruby, Python, C, and
  C++ are structurally observable. A `make build-portable` (`CGO_ENABLED=0`)
  build remains available for environments without a toolchain; it reports
  those sources as unsupported rather than silently treating them as absent.

## Philosophy

Ohgo is built for people who want to understand what the agent did, why it was
allowed to do it, and what evidence supports the result.

### Legibility over magic

Ohgo favors explicit state, deterministic rules, visible boundaries,
inspectable transitions, and understandable failure modes over hidden prompts,
opaque heuristics, invisible state changes, and unexplained automation.

The runtime reflects this in concrete structures: `ask`, `fuzz`, and `build`
are admission boundaries evaluated before every call; the completion verdict is
derived from observed evidence; a provider request is built at one transport
seam; and the architecture governance tests fail the build when a package
imports across a forbidden boundary.

### Agency over automation

Ohgo keeps humans in control of authority transitions, mutations, execution,
and release actions. It does not silently escalate privileges or turn an
ungrounded model claim into a completed action.

A model proposal is not an authority grant. Crossing out of ASK requires a human
confirmation, a mutating call needs the current workspace to permit it, and a
run that cannot observe the requested result ends in `NEEDS_REVIEW` rather than
claiming success.

### Simplicity over complexity

Ohgo prefers focused seams, bounded budgets, small explicit abstractions,
strict architectural invariants, and reversible workflows over unnecessary
framework layers or autonomous complexity.

It intentionally avoids:

- claiming completion without evidence;
- treating workspace mode as a UI cosmetic;
- silently crossing an authority boundary;
- allowing model output to become authority;
- hiding important state transitions behind magic;
- adding abstractions without a demonstrated need.

## Features

- **A focused tool set** — file operations (`read`, `write`, `edit`, `delete`),
  execution (`bash`, `wait`, `verify`, `check`), discovery (`glob`, `grep`,
  `ls`, `retrieve`, `targets`), repository intelligence (`symbols`, `graph`,
  `refs`, `structure`, `investigate`, `conclude`), plus `prepare_answer`,
  `web_fetch`, and `todo`. The session composition also offers `recall`; a
  session store/usage ledger adds `artifact` and `render_chart`, and `task` is
  registered when `--max-depth` is above 1. `verify` owns a service's
  start/readiness/checks/cleanup lifecycle
  instead of making the model poll and kill it turn by turn; its check kinds
  are HTTP, command, browser, and `script` (a deterministic Playwright/Node/
  shell command, where `assertion: "interaction"` makes a passing script
  labeled scripted interaction evidence); `check` discovers
  the repository's own test, static-analysis, and build commands from its
  manifests, executes only the requested kinds, and returns parsed outcomes
  plus verification evidence. A repository can add its own verifier adapters in
  `.ohgo/verifiers.json` (argv, never a shell string) for suites the manifests
  cannot express. `bash` background jobs and `verify` services accept a
  `{port}` placeholder that receives a runtime-owned free loopback port,
  leased to the task/job and released when the job stops, the task ends, or
  the session closes; background jobs have a 30-minute default bound and an
  occupied fixed port is reported as an environment bottleneck rather than a
  contract defect.
- **Repository intelligence** — `symbols`, `graph`, `refs`, and `structure`
  share one incremental structural snapshot. Go uses the native `go/ast`
  backend; cgo builds add pinned tree-sitter adapters for TypeScript/TSX,
  JavaScript/JSX, Java, C#, Rust, Kotlin, Ruby, Python, C, and C++. A broad project
  question stays metadata-first, while targeted/impact queries parse only the
  pending supported files they need. Reference and call queries report
  `ambiguous`, `truncated`, `unsupported`, and `unknown` explicitly instead of
  guessing; inventory reports snapshot freshness, generation, language
  coverage, separate scope/inventory/structural/result completeness, excluded
  roots, and unsupported source. A nested repository is treated as a project
  boundary even when the enclosing `.gitignore` hides its directory, so a root
  `backend/` rule cannot erase a nested Go project. Test associations stay
  static rather than being presented as coverage. Intent `drift` compares
  documented repository paths with the same inventory and reports each missing
  or unverifiable target with the document line and the inventory evidence.
- **Search and discovery share the repository scope** — `grep`, `glob`, and
  recursive `ls` use the same `.gitignore` and nested-repository evaluation as
  the structural snapshot. Excluded paths are named with the deciding rule and
  the `gitignore: false` override; a targeted ignored path is skipped with that
  explanation instead of an empty result. `grep` uses `ripgrep` when available
  and the native scanner otherwise, with the same limits and binary skipping.
  Exact text lookup stays distinct from ranked retrieval (`retrieve`),
  declarations (`symbols`), and bounded inventory or impact (`structure`).
- **Sessions that survive** — transcripts are stored in a pure-Go SQLite
  database, and a resumed session restores its own workspace, project, and
  effective model.
- **Specialized subagent delegation** — `--max-depth` bounds the tree. The
  `task` tool supports read-only `research`, `critique`, and `ideate` modes in
  addition to ordinary delegation; they receive an observation-only tool set
  and can use a separate `research` model role. A child at the depth cap is
  constructed without a `task` tool, so it cannot delegate regardless of what
  the prompt says.
- **Context compaction** — long conversations are compacted under the same
  budget and persistence rules as the rest of the run; accepted evidence is
  rebuilt on a bounded working set even for models with very large windows.
- **Two interfaces, one backend** — a full-screen terminal workspace and a
  plain line REPL; every slash command means the same thing in both.
- **A complete provider catalog** — bundled model facts plus live discovery,
  with prices, context windows, and capabilities resolved as data.
- **Bounded external knowledge** — opt-in search, MCP, and browser tools
  wrapped as untrusted data, with provenance and byte-level limits.
- **Recovery** — safe undo and redo for workspace mutations.

## Install

### Core installation (zero-CGO, single binary)

ohgo is one binary with no runtime dependency on Python, Node, a JDK, or a
database. Provider access, sessions, tools, and the Go structural backend work
immediately after the binary is on `PATH`. The portable variant is built with
`CGO_ENABLED=0`; the default release adds the optional tree-sitter adapters but
is still a single binary, and neither variant needs ripgrep or a language
server.

Prebuilt releases are published for Linux and macOS on amd64 and arm64.
Windows is supported from source: `CGO_ENABLED=0 go build ./cmd/ohgo` produces
the portable Go-only build, and `ohgo update` reports Windows as unsupported
because no prebuilt artifact is published for it.

#### Prebuilt release

```sh
curl -fsSL https://raw.githubusercontent.com/PizenLabs/ohgo/main/install.sh | sh
```

The script resolves the latest stable release, selects the tarball for your OS
and architecture, and verifies it against the published `sha256sums.txt`
before installing. It prefers the multi-language artifact, so a fresh install
can parse TypeScript, TSX, JavaScript, Java, C#, Rust, Kotlin, Ruby, Python, C, and C++;
set `OHGO_VARIANT=portable` to install the Go-only static build instead. It
installs to `$PREFIX/bin` (default `$HOME/.local/bin`, already on a typical
PATH) and runs `ohgo version` as a smoke test.

Pin a release tag, or choose another prefix:

```sh
# Pin a release tag.
curl -fsSL https://raw.githubusercontent.com/PizenLabs/ohgo/main/install.sh \
  | OHGO_VERSION=vX.Y.Z sh

# Install somewhere else.
curl -fsSL https://raw.githubusercontent.com/PizenLabs/ohgo/main/install.sh \
  | PREFIX="$HOME/bin" sh
```

For a system-wide install, run the script as root with the system prefix:

```sh
curl -fsSL https://raw.githubusercontent.com/PizenLabs/ohgo/main/install.sh \
  | sudo env PREFIX=/usr/local sh
```

#### From source

```sh
git clone https://github.com/PizenLabs/ohgo.git
cd ohgo
make build          # host toolchain; adds the tree-sitter adapters when a C compiler is present
./ohgo --help
```

Requires **Go 1.27+**. The pinned tree-sitter grammars compile into the binary
when a C toolchain is present; no grammar is downloaded or loaded at runtime.
Without a C compiler `make build` still succeeds with the Go-only adapter set.
`make build-portable` produces the static Go-only variant at `./ohgo-portable`
(`CGO_ENABLED=0`); it keeps the native Go structural backend and reports every
other source extension as `UNSUPPORTED` instead of pretending the project has
no declarations. `make build-multilang` is the explicit cgo build and fails
loudly without a C toolchain.

#### Install into your user prefix

```sh
make install                    # ~/.local/bin, first on a typical PATH
sudo make install PREFIX=/usr/local
```

`make install` installs the host-toolchain build, so a machine with a C
compiler gets the tree-sitter adapters. `make install-portable` installs the
static Go-only variant. `DESTDIR` is supported for packagers.

#### Go install

```sh
go install github.com/PizenLabs/ohgo/cmd/ohgo@latest
```

#### Docker

```sh
make docker VERSION=dev
docker run -it -v "$PWD:/work" ohgo:dev
```

The image is tagged `ohgo:$(VERSION)`.

The image is built `CGO_ENABLED=0` and runs as a non-root user on a distroless
static base.

### Recommended enhancements

Both enhancements are optional. `ohgo doctor` reports whether each is active and
prints the install command for the detected OS under **Recommendations** only
when it is missing. A missing accelerator is reported as `FALLBACK` (the
built-in path still works) or `OPTIONAL`; only `ERROR` sets a non-zero exit
status.

#### ripgrep

`grep` uses `ripgrep` (`rg`) when it is available and falls back to the
built-in Go scanner otherwise. Ripgrep is never required, adds no CGO
dependency, and is invoked directly rather than through a shell. Both backends
apply the same repository scope, binary-file skip, line-length, file-window,
match-count, and timeout limits.

| OS | Install |
| --- | --- |
| macOS (Homebrew) | `brew install ripgrep` |
| Debian/Ubuntu | `sudo apt install ripgrep` |
| Fedora/RHEL | `sudo dnf install ripgrep` |
| Arch | `sudo pacman -S ripgrep` |
| Alpine | `sudo apk add ripgrep` |
| Windows | `winget install BurntSushi.ripgrep.MSVC` or `scoop install ripgrep` |
| Nix | `nix profile install nixpkgs#ripgrep` |

#### Language servers

Semantic assistance is optional. `ohgo doctor` inventories the languages in the
current `workdir` and recommends a server only for those languages; a pure Go
repository is never told to install `jdtls` or `pyright`. Install one server
per language you actually use:

| Workspace language | Server | Install |
| --- | --- | --- |
| Go | `gopls` | `brew install gopls` (macOS) or `go install golang.org/x/tools/gopls@latest` |
| TypeScript/JavaScript | `typescript-language-server` | `npm install -g typescript-language-server typescript` |
| Python | `pyright` | `npm install -g pyright` |
| Rust | `rust-analyzer` | `rustup component add rust-analyzer` |
| Java | `jdtls` | `brew install jdtls` (macOS), `scoop install main/jdtls` (Windows), `sudo apk add jdtls` (Alpine), otherwise the [upstream release](https://github.com/eclipse-jdtls/eclipse.jdt.ls) |
| C/C++ | `clangd` | `brew install llvm` (macOS), `sudo apt install clangd` (Debian/Ubuntu), `sudo dnf install clang-tools-extra` (Fedora), `sudo pacman -S clang` (Arch), `winget install --id LLVM.clangd -e` (Windows) |
| Ruby | `ruby-lsp` | `gem install ruby-lsp` |
| C# | `csharp-ls` | `dotnet tool install --global csharp-ls` |
| Kotlin | `kotlin-language-server` | `brew install kotlin-language-server` (macOS), otherwise the [releases](https://github.com/kotlin-lsp/kotlin-language-server/releases) |

A missing server is reported as semantic `UNAVAILABLE`; AST evidence from the
same workspace remains available.

#### PATH for GUI, IDE, and MCP clients

GUI, IDE, and MCP-launched processes often do not read your shell startup
files, so a binary installed for an interactive terminal can be invisible to
them. Put the install directory in the client's environment as well as your
shell:

- macOS/Linux: `/opt/homebrew/bin`, `/usr/local/bin`, `~/.local/bin`,
  `~/go/bin`, `~/.cargo/bin`, and `~/.npm-global/bin`.
- Windows: `%LOCALAPPDATA%\Microsoft\WinGet\Links`, `%USERPROFILE%\go\bin`,
  `%USERPROFILE%\.cargo\bin`, and `%APPDATA%\npm`.

`ohgo` itself checks the standard install directories after `PATH`, so its own
`rg` and language-server discovery behaves the same from a GUI launch. An MCP
client that starts `ohgo` is a separate process and still needs the binary on
its own `PATH`.

### Self-update

```sh
ohgo update            # explicit install
ohgo update --check    # report availability without installing
```

Normal invocations never download or install anything. They read the local
cache (`~/.ohgo/update.json`, 24-hour TTL), may refresh it once in the
background, and show a single hint — header chrome in the full-screen UI, one
line in the plain REPL. No hint appears on a pipe, in `ohgo run`, during CI, or
in any machine-readable output.

From the full-screen UI, `/update` (or `ohgo update` from a shell) installs an
available release. The hint never installs on its own, and ignoring it is
always valid.

An explicit update:

1. resolves the latest GitHub release for `PizenLabs/ohgo`;
2. selects the tarball by the **running** `GOOS`/`GOARCH`;
3. downloads it to a temporary file beside the installed executable;
4. requires the published `sha256sums.txt` entry to match;
5. extracts only the `ohgo` entry, rejecting traversal, links, and bombs;
6. replaces the executable atomically and keeps the previous binary until the
   new one answers `ohgo version` with the requested release;
7. restores the previous binary if verification fails.

A package-manager-owned installation is never overwritten. The command names
the proven owner (for example `brew upgrade ohgo`) instead. Linux and macOS on
amd64/arm64 are the published matrix; everything else reports unsupported. The
updater never invokes `sudo`, never edits shell configuration, and is not an
agent tool: only a human running `ohgo update` can install.

The release publishes two artifact sets for every supported platform: the
portable (`CGO_ENABLED=0`) build and the multi-language build. `ohgo update`
selects the artifact that matches the running binary, so a multi-language
installation stays multi-language and a portable installation stays portable.
A release that lacks the matching multi-language artifact fails the update
instead of silently replacing it with the portable binary and removing every
non-Go adapter.

Verification currently rests on TLS plus the publisher's SHA-256 manifest.
Release signing is not part of the current release workflow; the verifier seam
is deliberately separate from installation so a publisher signature can be
added without redesigning replacement.

Disable automatic checks with `OHGO_UPDATE_CHECK=off` (or
`"update": { "enabled": false }` in settings). The explicit command is
unaffected.

### Shell completion and reference docs

```sh
ohgo completion bash > /etc/bash_completion.d/ohgo   # bash|zsh|fish|powershell
ohgo docs --dir ./ohgo-docs                          # man pages + markdown
```

## Quick start

Set one provider credential and initialize:

```sh
export ANTHROPIC_API_KEY=sk-...
ohgo init          # writes ~/.ohgo/settings.json (never overwrites without --force; requires a credential for the selected model)
ohgo doctor        # grouped OK/FALLBACK/OPTIONAL/WARN/ERROR checks; fixes named
ohgo doctor --tools          # every registered tool: group, safety, backend, purpose
ohgo doctor --intelligence   # adapters, language→LSP paths, unsupported extensions
ohgo               # interactive session (full-screen UI on a TTY)
```

Then work in a repository:

```sh
ohgo doctor
ohgo run --init "summarise this repository"
ohgo                              # interactive session
```

`ohgo run` never creates project state as a side effect. A fresh checkout
needs `--init` once, or the interactive `ohgo` setup; after that the flag is
unnecessary. The same shape works in CI:

```sh
ohgo run --init --yes --plain "fix the failing test"
```

`--init` fills a missing project identity with deterministic defaults (project
name from the directory, worker name from settings or the OS account) and
records the `.ohgo/` ignore rule. `--yes` is required for a non-interactive run
that executes or mutates; without it, an approval prompt has no reader and the
call is denied.

A missing credential is the most common first-run failure; `ohgo doctor`
reports which source won without ever printing the secret. `ohgo init` exits
non-zero and writes nothing when the selected model has no credential, so setup
cannot report success for a run that would immediately fail.

### Doctor drill-downs

The default report stays compact and prints a footer pointing at its targeted
views. `ohgo doctor --tools` lists every registered tool with its functional
group, approval safety (`read-only`, `mutating`, `shell`), active binding
(`grep` names the resolved `rg` path or `native`; external tools name their
capability), and a one-line purpose from the tool's own metadata.
`ohgo doctor --intelligence` (alias `--lsp`) lists compiled structural
adapters, maps each workspace language to its resolved language-server binary
and readiness, and reports source extensions this build cannot parse. Both
views compose with `--json`, and the same options work as `/doctor --tools`
or `/doctor --intelligence` in either interface.

## Usage

```sh
ohgo                              # interactive session
ohgo run "fix the failing test"   # one-shot, prints a verdict
ohgo --no-tui                     # plain line REPL
ohgo --resume 12                  # continue session 12
ohgo models groq                  # list one provider's models
ohgo sessions                     # list saved sessions
ohgo sessions show 12             # inspect a saved transcript
ohgo version
```

### Global flags

| Flag | Purpose |
| --- | --- |
| `-m, --model provider/id` | Select a model, e.g. `anthropic/claude-sonnet-4-5` |
| `--workspace ask\|fuzz\|build` | Execution authority (default `build`) |
| `-d, --dir path` | Working directory |
| `--resume id` | Resume a saved session |
| `--no-tui` | Force the line REPL |
| `--plain` | No colour, no full-screen UI |
| `--no-tools` | Run without any tools |
| `-y, --yes` | Auto-approve every tool call |
| `--adaptive` | Autonomy: run eligible workspace-scoped actions without a prompt; authority is unchanged |
| `--reasoning` | Enable extended thinking |
| `--effort level` | Reasoning effort for this run (`minimal`, `low`, `medium`, `high`); demand is the default without a flag |
| `--max-depth n` | Subagent nesting depth, counting this agent (1 disables delegation) |
| `--max-turns n` | Maximum model turns per run |
| `--max-model-calls n` | Tree-wide provider requests per run |
| `--max-tool-calls n` | Tree-wide tool executions per run |
| `--max-children n` | Tree-wide delegated executions per run |
| `--max-background-jobs n` | Tree-wide background jobs per run |
| `--deadline duration` | Wall-clock budget for the whole run, e.g. `10m` |
| `--mouse report\|select` | Pointer handling in the full-screen UI (default `report`) |
| `--live` | Output-first mode; the terminal owns scrolling and selection |

### In-session commands

```text
/ask /fuzz /build                      switch execution authority
/permissions                           choose the execution authority
/help /commands                        command & help center
/clear /new [name]                     fresh context or session
/cancel                                stop the running turn
/model [provider/id] /models           model picker
/effort [level|off|auto]               active workspace thinking effort
/sessions /resume                      manage or resume sessions
/jobs                                  inspect background jobs
/task [status|list|show|resume|cancel|accept]
/browser                               show the live browser window
/activity [n]                          inspect execution history
/audit                                 explain the last context projection
/theme [auto|dark|light]               choose the appearance
/settings                              configure autonomy, experience, and interface preferences
/connect                               set up a provider connection
/disconnect [provider]                 remove a saved credential
/status /usage /chart [dataset.json]   workspace, cost, charts, docs
/info                                  show documentation and changelog
/update                                install the latest release
/doctor [--tools|--intelligence|--verbose|--json]  setup diagnosis and drill-downs
/diff [target]                         diff inspector
/commit [--all|-a] [--compact|-c] [--retry|--edit]  propose commits
/mcp [list|inspect|refresh|enable|disable]  manage MCP servers and capabilities
/undo /redo                            revert or restore the last agent edit
/copy [-a|--all|-c|--context]          copy the latest answer or its context
/retry /compact /quit                  resend, compact context, or exit
```

The REPL and the full-screen UI share the same backend, so every command means
the same thing in both. Bare `/effort` opens the active workspace role's
thinking-effort picker in the full-screen UI; the plain REPL prints the same
state as text. `/effort <level|off|auto>` applies directly in both.
`/effort auto` persists a role mode: that role's effort is selected from the
work before every provider request. An invocation `--effort` or `--reasoning`
is a per-run override, but choosing Auto during the session restores demand for
that role. The model picker offers Auto as an effort choice, and changing only
a role's model preserves its Auto mode: the next request resolves against the
new model's own ladder instead of writing a fixed level. `/task` reports the
current durable task in both interfaces; task picking/resume remains in the
full-screen UI, while the plain REPL records the same project-local task state
and detaches it on `/new`.

### Model picker

`/model` (or `ohgo models`) lists the merged catalog — bundled rows plus
live-cached rows — with the active model marked, provider scope, result count,
and freshness (`live`, `cached`, `bundled`, `refreshing…`).

Search is multiword and case-insensitive across name, id, provider, and
metadata (`openrouter`, `free`, `deepseek v4 free`, `provider:openrouter`).
`free` matches verified zero-price rows, falling back to name text only when
pricing is unknown; unknown prices are never rendered as free.

Keys: printable input including space searches · `↑↓` move · `PgUp`/`PgDn`
page · `Home`/`End` jump · `←→` move the query cursor · `enter` selects the
highlighted canonical id · `esc` clears the query first and closes second ·
`ctrl+r` refreshes the live catalog in the background. A stale snapshot
refreshes automatically on open; failures keep cached rows with a reason, and a
slower older refresh never overwrites a newer one.

`/diff` opens an interactive diff inspector: a hierarchical changed-file tree
with `A`/`M`/`D` badges, a `+X -Y` stats bar, and per-file hunks with
word-level highlighting. It fetches only the file list and counts on open and
loads each file's hunks on demand, so a large changeset opens instantly.
`/diff` compares the working tree against `HEAD`, `/diff <target>` compares it
against a revision, and `/diff <base>..<target>` compares two revisions.
Keys: `tab` focus · `j`/`k` move · `enter` open · `/` filter · `esc` close.

## Workspaces and authority

The three workspaces are runtime authority boundaries. The authoritative path
is `workspace → capability policy → tool admission → execution`:

| Workspace | Authority | Can read | Can execute | Can mutate |
| --- | --- | --- | --- | --- |
| `ask` | Understand | yes | no | no |
| `fuzz` | Discover | yes | yes | no |
| `build` | Change | yes | yes | yes |

Production installs `Config.Authorize` as the **only** admission path. Every
call is evaluated before execution: `DENY` is terminal, `APPROVE` requires a
fresh confirming evaluation, and `AUTO` executes directly. A forbidden call is
refused outright rather than offered to the user. The UI may display the
workspace; it cannot grant capability.

Tools may refine their capability per invocation. `bash` classifies a command
as a mutation when it sees a real redirect, a mutating program, or a mutating
git subcommand, so `fuzz` cannot use the shell as a back door. The classifier
is a strong default, not a sandbox; an interpreter one-liner that writes a
file is a documented residual.

`/model`, `/permissions`, and session resume all go through the same resolved
configuration. A resumed session restores its own snapshot rather than
silently following a changed configuration.

## Providers

| Provider | Auth | Protocol | Models |
| --- | --- | --- | --- |
| Anthropic | `ANTHROPIC_API_KEY` | Messages | bundled |
| OpenAI | `OPENAI_API_KEY` | Chat Completions | bundled (Responses-only lines excluded) |
| Groq, Together, Fireworks, DeepSeek, Cerebras, Mistral | per-provider key | Chat Completions | bundled |
| NVIDIA NIM | `NVIDIA_API_KEY` | Chat Completions | bundled |
| xAI | `XAI_API_KEY` | Chat Completions | bundled |
| Google Gemini | `GEMINI_API_KEY` or `GOOGLE_API_KEY` | Chat Completions compatibility | bundled |
| Amazon Bedrock | `AWS_BEARER_TOKEN_BEDROCK` | Converse streaming | bundled |
| OpenRouter | `OPENROUTER_API_KEY` | Chat Completions | bundled seeds + live discovery |
| OpenCode Zen / OpenCode Go | `OPENCODE_API_KEY` (shared) | Chat Completions, Messages | bundled + live discovery |
| Ollama (local) | none | native chat | live discovery only |
| Ollama Cloud | `OLLAMA_API_KEY` | native chat | bundled seeds + live discovery |
| Custom endpoint | `apiKeyEnv` or none | Chat Completions | user-declared |

OpenRouter requests carry OHGO's application identity (`HTTP-Referer`,
`X-OpenRouter-Title: ohgo`, `X-OpenRouter-Categories: cli-agent`). Attribution
is not agentic-harness eligibility: a gated free endpoint can still return 403.
The diagnostic, the eligibility states, and the model-switching boundary are in
[`docs/architecture/OPENROUTER.md`](docs/architecture/OPENROUTER.md).

The catalog ships bundled model facts for its hosted providers and discovers
local Ollama models live. Model facts are data: `catalog.Resolve(provider/id)`
is the only source, and no code branches on a model id string. An explicit
unknown model name (flag, environment, or static provider typo) is an error —
a silent fallback would send your conversation to a provider you never chose.
A persisted settings model that its dynamic provider no longer lists is the
exception: startup warns (stderr and an in-session notice), falls back to an
available replacement (same-provider verified-free alternatives first), and
starts instead of locking the user out until `~/.ohgo/settings.json` is edited.
The OpenCode Zen roster omits free-tier models: Console only serves those to
the OpenCode client, so they fail from another harness even with a valid API
key. Go's free models remain because Go serves them externally.

Bedrock uses the native Converse streaming protocol, because the OpenAI
compatible route does not serve Claude models. Authentication is an Amazon
Bedrock API key; SigV4/IAM signing is not implemented. The endpoint follows
`AWS_REGION`/`AWS_DEFAULT_REGION` unless an explicit endpoint is configured.

Any additional OpenAI-compatible server — LM Studio, vLLM, llama.cpp,
LiteLLM, OneAPI, or a hosted service without a bundled transport — is a
configuration entry rather than a new provider implementation. In MODEL
CONTROL it appears as **+ Custom** in the provider list:

```text
/model → Custom → a → name, base URL, optional API-key environment
                 → Enter probe → Space select → a add → Ctrl+S save
```

Probing is evidence: it reports reachability, credential acceptance, and
discovered models, and it writes nothing. Models enter the catalog only when
you explicitly select them and save. The editor asks only for name, base URL,
and `apiKeyEnv`; context and output ceilings are conservative automatic
fallbacks, labeled as such, unless a hand-edited endpoint supplies explicit
values. Endpoints live in the global `~/.ohgo/settings.json`; no project-local
file shadows them, and a restart reconstructs the same registry and catalog:

```json
{
  "endpoints": {
    "lmstudio": {
      "baseUrl": "http://127.0.0.1:1234/v1",
      "models": ["qwen3-coder"],
      "apiKeyEnv": "LMSTUDIO_API_KEY"
    }
  }
}
```

Then use `lmstudio/qwen3-coder` as the model reference. `apiKeyEnv` is optional:
without it the endpoint is keyless. The per-endpoint `contextWindow` and
`maxTokens` fields remain available for a hand edit when the automatic
fallbacks are wrong. A typo in one entry is reported without disabling the
others.
GitHub Models fits the same shape with `baseUrl` set to
`https://models.github.ai/inference` and `apiKeyEnv` set to `GITHUB_TOKEN`;
Copilot's short-lived token exchange is not implemented, so a Copilot-only
subscription is not yet a valid credential.

The native OpenAI Responses transport exists (`api: openai-responses`), but
bundled OpenAI chat rows declare a Chat Completions `route`; gateway discovery
uses the native Responses transport when a provider declares a supported
`responses` endpoint, and Responses-only rows without a compatible route are
excluded from the bundled catalog. Not yet supported: Azure as a bundled
provider (configure it as a custom OpenAI-compatible endpoint), GitHub
Copilot's OAuth token exchange, Bedrock SigV4/IAM credentials, MCP support is bounded to stdio plus the
streamable-HTTP request/response core (standalone GET streams, resumability,
and server-to-client requests are not implemented).

Semantic assistance is bounded and optional. `ohgo doctor` reports the language
servers available on `PATH` or the standard install directories and recommends
one only for languages detected in the current `workdir`; `investigate` selects
the server matching the request's language (or the workspace's dominant
supported language) and starts only that one, lazily, closing it after the
step. Discovered servers include `gopls` (Go), `typescript-language-server`
(TypeScript/TSX/JavaScript/JSX), `pyright`/`pylsp` (Python), `rust-analyzer`,
`jdtls`, `clangd`, `ruby-lsp`, `csharp-ls`, and `kotlin-language-server`. A
missing server is reported as semantic `UNAVAILABLE`; AST evidence from the
same workspace remains available.
DAP runtime observation exists only for an already-authorized stopped debug
session and is not exposed as a start/attach tool. The portable build has no
tree-sitter adapters for non-Go languages, and reports them as unsupported
rather than absent.

Credentials resolve in order: explicit request key, `~/.ohgo/credentials.json`
(0600, written only when you save), environment, then parsed shell startup
files (read as text, never executed). `ohgo doctor` and `/usage` show which
source won — values are never printed.

## Terminal workspace

The full-screen UI is one adaptive workbench: header (identity, runtime phase,
model, connection), conversation, composer, and a status line (cwd, session,
context %, measured usage). Layout follows the terminal size; a resize
re-renders but never starts work or drops history.

- **Wide (≥100 cols):** full metadata plus keyboard hints.
- **Medium (70–99):** reduced metadata, full conversation.
- **Narrow (<70):** conversation first; secondary metadata collapses before
  readability does. Footers stay one row.
- **Mini (<40 cols or <8 rows):** a size notice instead of overlapping
  regions. Input and history are preserved; enlarge to resume.

The transcript keeps stable block identities, computes visual rows at the
current width, and slices only the rows on screen. Scrolling never rewrites
terminal scrollback and never moves the cursor into history. New output follows
the bottom while you are at the live edge; scrolling up detaches and pins the
block you are reading, so streaming does not steal the viewport. `space` (with
an idle composer), `end`, or scrolling back down reattaches.

Pointer behaviour follows the `--mouse` setting:

- **`report`** (default) — the application requests button-event SGR mouse
  events (`?1002` + `?1006`), so the wheel and live drag highlighting work in
  native terminals, tmux, and over SSH. Motion is reported only while a button
  is held; all-motion tracking (`?1003`) is never requested. The application
  owns the pointer: drag selects logical rows with live highlighting; click
  expands an expandable tool block; alt-click copies that block's canonical
  content; releasing a drag copies via OSC 52. Terminal drag-select needs a
  modifier (Shift, or Option on macOS). Copy payloads are logical text — never
  ANSI, cursor controls, or padding. A terminal that ignores OSC 52 silently
  does nothing; `OHGO_CLIPBOARD=off` disables the transport explicitly.
- **`select`** — the terminal keeps drag-select and copy. The wheel falls back
  to alternate-scroll mode (DEC 1007), which only terminals implementing it
  forward (not tmux).

Widths are measured in terminal cells (CJK/emoji/ANSI aware); long URLs and
tool output wrap and bound rather than overflow. Expanding a block (`ctrl+o`
for the latest activity, or a click in reporting mode) changes presentation
only; it never reruns a tool, reads the repository, or changes authority.

Shortcuts that are shown always work: `enter` send (queues while busy),
`alt+enter`/`ctrl+j` insert a break, `↑` recalls history on a single line,
`pgup`/`pgdn` scroll, `home` jumps to the transcript top while the composer is
idle, `space` (with an idle composer) or `end` returns to the live edge, `esc`
during a running turn arms a two-second confirmation and a second `esc`
interrupts it (one press never cancels, and the window expires silently),
`ctrl+c` cancels when busy, clears a non-empty draft, or points at the exit
chords when idle, `ctrl+d` on an empty composer quits. Approval dialogs default
to the conservative choice; closing, cancelling, or resizing never approves.

On an empty conversation the workspace shows a short welcome — identity, one
invitation to describe a task, and at most three examples — as chrome, never as
a transcript entry: it cannot enter the session log, it disappears the moment
real content arrives, it never reappears over a resumed transcript, and
`/clear` brings it back.

`--live` is the separate output-first mode: it writes sealed transcript rows to
the terminal's normal buffer, so terminal scrollback, native selection, and pipe
behaviour remain the terminal's job. It never requests a mouse mode or attempts
historical expansion.

## Completion and exit status

Completion is decided from observed evidence, not from the model stopping.
`ohgo run` prints one verdict and exits accordingly:

| Verdict | Exit | Meaning |
| --- | --- | --- |
| `COMPLETED` | 0 | The requested contract was satisfied by observed evidence |
| `NEEDS_REVIEW` | 2 | The run stopped without enough evidence (missing execution, empty answer, unverified change) |
| `PAUSED` | 3 | A budget, deadline, or turn limit stopped the run before a verdict |
| `FAILED` | 1 | Execution, provider, or authority failure |
| `CANCELLED` | 130 | The process was interrupted |

The plain REPL prints the same verdict and keeps reading. The full-screen UI
persists the task contract and its pre-run target evidence; a `NEEDS_REVIEW`
task stays open until a later turn supplies evidence for that persisted
contract, or the user explicitly runs `/task cancel` (abandon) or `/task
accept` (close without claiming completion). Background `wait` reports a
timed-out or non-zero job as an error, and only a successful recognised check
is verification evidence.

## Configuration

`~/.ohgo/settings.json` (machine-scoped; there is no project-local settings file):

```json
{
  "model": "groq/llama-3.1-8b-instant",
  "maxTokens": 32000,
  "theme": "auto",
  "taskRail": true,
  "intelligentSuggestions": "auto",
  "approvals": { "bash": "deny", "write": "allow" }
}
```

`"allow"` never asks, `"deny"` never runs; the `autoApprove` list is an explicit
allow override; anything else (or absent) prompts each time. `ohgo init` writes
`model` and `theme`; `/theme` updates `theme` in place. `theme` is a preference: `auto` (the default) follows the host
appearance, while `dark` and `light` force one and are never rewritten. `taskRail` controls the contextual task rail: it defaults to enabled,
appears only while an execution task has open todos, and `/settings` toggles it
in place. `intelligentSuggestions` selects the post-turn ghost text: `off`
leaves only history completion, `auto` (the default) asks after a turn that
executed an action, and `always` asks after every settled turn. The request runs
on the SUP role, keeps no conversation, and the right arrow accepts the ghost
while Tab stays the local-completion key.

Precedence for the model: `--model` flag, then the active workspace role or
global settings, then `OHGO_MODEL`, then the catalog default
(`anthropic/claude-sonnet-4-5`). Explicit flags, environment overrides, and
static unknown names are errors. A persisted model that disappeared from its
dynamic provider's live roster falls back with a warning instead of blocking
startup.

`OHGO_HISTORY_FILE` overrides the plain-REPL history location
(`~/.ohgo/history` by default; empty disables it).

### agent-tx execution boundary

The shell tool can route commands through the external `agent-tx` (`tx`)
CLI with `tx run --json`. It defaults to off and has a clean standalone
contract: a machine with only `ohgo` and no `tx` binary keeps the historical
native shell path with no runtime error and no doctor failure.

```json
{
  "agentTx": {
    "selection": "auto",
    "binary": "tx",
    "backend": "auto",
    "mode": "auto",
    "autoApply": false
  }
}
```

- `selection` — the task-selection policy: `disabled` (default), `auto`, or
  `enabled`. `auto` evaluates once at run start: read-only/explanation turns
  and narrow single-file edits stay on the native shell, while multi-file
  refactors and script-driven batch mutations run in a shadow transaction. The
  resolved choice is shown in the run/footer status. The pre-selection
  `enabled` boolean remains readable as a compatibility alias for
  `enabled`/`disabled`.
- `mode` — `auto` (default) uses `agent-tx` only when `tx` resolves cleanly;
  otherwise it falls back silently to the native shell. `strict` (opt-in)
  fails closed when `tx` is missing or broken. `mode` is independent of
  `selection`: it decides missing/broken-binary behaviour for a turn that
  selected the boundary.
- `autoApply` — defaults to `false`. A successful BUILD command that changed
  files is left in an active transaction (`tx run --json` without
  `--auto-commit`) with the transaction id and changed paths surfaced in the
  text. Apply explicitly with `tx commit <tx-id>` or discard with
  `tx abort <tx-id>`. Setting `autoApply: true` opts into the previous
  automatic workspace apply (`--auto-commit`). This is a workspace apply, never
  a Git commit; `ohgo` never runs `git commit`.
- Before a new run or `/new` detaches the active transaction pointer, `ohgo`
  checks for an active transaction with staged changes (`changed_files > 0`).
  A non-destructive warning names the transaction id and staged file count and
  offers: commit it first (`tx commit`), abort it (`tx abort`), or continue
  detached leaving it pending.
- An active transaction is one candidate workspace. Later shell commands run
  in the same shadow (`tx exec`), and read/edit/delete/grep/glob/ls, `check`,
  `verify`, retrieval, symbols, graph, refs, and structure observe those
  staged bytes instead of splitting across host and shadow. Absolute workspace
  paths in transaction commands are rebased into the shadow. `check` and
  `verify` evidence records the transaction id it observed; a host check
  cannot verify staged bytes. Structural/retrieval indexes switch roots with
  the transaction and return to the host snapshot when it closes.
- Optional external services follow the same candidate workspace: discovered
  language servers restart on the shadow root (including project-root
  discovery), workspace-rooted MCP stdio servers restart in the shadow and
  clear discovery/capability caches on a root transition, and the GRY
  structural adapter and lifecycle hook run against the effective root with
  root-aware caches and evidence scopes. A root switch stops the host process
  so host observations cannot answer for staged bytes; returning to the host
  root starts a host process again.
- `tx commit`/`tx abort` and the read-only `tx status`/`tx diff`/`tx receipt`
  verbs execute against host `.agent-tx` state from both the shell tool and the
  human `!` escape, instead of being nested inside a fresh shadow where that
  directory is absent. Commit/abort require writable authority.
- A commit is a host mutation at its own position: completion requires a host
  verification after it, while an aborted transaction retires its staged
  change evidence. A staged change may complete only when the shadow bytes
  themselves were verified. The active-transaction pointer resets at each new
  run so a new prompt starts from the host workspace; uncommitted transactions
  remain on disk for explicit recovery by id.
- Receipts are the source of truth: `ohgo` parses the `schema_version: 1`
  receipt, reads the captured stdout/stderr logs from
  `.agent-tx/<tx_id>/receipts/`, and reports the receipt metadata in the bash
  tool result. Staged shadow changes in an active transaction render as a
  `[tx-preview]` child block directly beneath that bash tool row in the TUI:
  the header states `staged only (not applied to host)`, reviewable diffs use
  the standard diff renderer, and lockfiles/large generated files stay compact
  `bulk` stat rows that expand with `ctrl+o`. Raw bash stdout remains collapsed
  by default. Read-only authority uses `--ephemeral`, so shadow writes are
  discarded. Conflict exit `3` preserves the host bytes, keeps the
  transaction active, and surfaces the exact conflicting paths via
  `tx commit --dry-run --json`. A failed command reports the discarded changed
  paths from its receipt instead of losing the repair context.
- Background jobs and the human `!` shell escape use the same adapter.
- Environment overrides: `OHGO_AGENT_TX=1|0` (tri-state: `0` disables even
  when settings opted in), `OHGO_AGENT_TX_MODE`, `OHGO_TX_AUTO_APPLY`,
  `OHGO_TX_BIN`, `OHGO_TX_POLICY`, and `OHGO_TX_BACKEND`.
- `/settings` exposes one Agent-TX row that cycles `disabled` → `auto` →
  `enabled`. It maps to the single `agentTx.selection` key in
  `~/.ohgo/settings.json`, preserves every sibling field, applies to the
  running shell tool without rebuilding, and reports the policy plus
  `env override` or `fallback` causes. The toggle is refused while an active
  transaction owns the workspace; per-run auto evaluation also never toggles
  the boundary while a transaction is active.
- Scope boundary: agent-tx is an optional adapter for the external `tx` CLI at
  `tx run --json` schema version 1. It is not a universal adapter for other
  coding agents, and the native shell path remains a first-class product path.
- Concurrent host drift during an open transaction invalidates the shadow
  verification receipt (`STALE`); a later host check cannot complete the task
  until the transaction is re-verified or aborted. Commit, abort, and conflict
  retire every shadow observation from durable evidence, so compaction and
  resume cannot resurrect them.
- `ohgo doctor --tools` reports agent-tx wiring separately from model/provider
  configuration: disabled is `OPTIONAL`, a missing `tx` in `auto` mode is
  `FALLBACK`, and a missing or broken `tx` in `strict` mode is `ERROR`.
- `.agent-tx/` (like `.ohgo/`) is runtime state and is excluded from workspace
  discovery, recovery captures, provenance, targets, and scans.

### Final source syntax fallback

At completion, changed Go, JSON, JavaScript, and TypeScript files are checked
with the built-in parsers. With cgo enabled, JS/TS use the compiled tree-sitter
adapters and need no external binary. A non-cgo build can opt into a bounded
external fallback when `node`/`tsc` are available — toggle **VERIFICATION →
JS/TS fallback** in `/settings`, or set:

```json
{
  "finalSyntax": {
    "externalJSFallback": true
  }
}
```

- JavaScript (`.js`, `.mjs`, `.cjs`) runs `node --check <file>`.
- TypeScript/TSX runs `tsc --noEmit` once per nearest `tsconfig.json`,
  reporting only diagnostics for changed files. JSX/TSX without a project
  config are skipped rather than guessing ambient JSX types.
- Missing binaries, timeouts, and diagnostics for unchanged files are skipped;
  they are never treated as syntax failures. The fallback stays off by
  default, and per-edit refusal remains the conservative lexical/JSON guard.

### Repository verifier adapters

`check` runs repository-declared verifier adapters in
`<root>/.ohgo/verifiers.json` alongside manifest-discovered commands. Each
adapter is argv (never a shell string), carries a `test`, `static`, or `build`
kind, and returns the same standardized status, exit code, output, and
verification evidence as a discovered check. Discovery and run results include
the adapter name; editing the file changes the check replay signature.

```json
{
  "verifiers": [
    {
      "name": "ui-smoke",
      "kind": "test",
      "command": ["node", "scripts/smoke.mjs"],
      "dir": ".",
      "timeoutMs": 30000
    }
  ]
}
```

The list is bounded (8 adapters, 64 arguments each, at most the standard
4-command plan cap). A malformed definition is reported as a discovery note
and nothing from it is executed. `{port}` in a `verify` service command or a
`bash` background command receives a runtime-owned free loopback port; prefer
it over a hardcoded port unless the user or project requires a fixed one.

### Phase budgets, proof obligations, and degraded mode

The edit/repair budget is a phase separate from verification. A repair edit
after a failed check spends the repair budget (`MaxRepairTurns`, default 8) and
restores the verification window in full; when repair is spent, the mutation
surface closes and the final verification pass keeps read and check
capabilities. Before a conclusion, the runtime records a bounded final
evidence pass (HTTP statuses, exit codes, structured console errors, and the
actual diff summary) on the conclusion and projection report.

Proof obligations are tailored to the change class derived from the request and
the actual diff: UI/browser, API/contract, CLI/race/bench, or performance
baseline. `read_after_edit` is scoped to the actual changed paths only and is
satisfied by a post-edit read of those paths or a passing check that followed
the change; unchanged files are never required. A captured structured console
error or non-2xx HTTP observation holds the change at verification, and a
performance baseline is reported as a limitation rather than fabricated. A
repair that follows a failing check must not hardcode the failing check's
input and expected literals in a conditional or lookup table: that oracle-fit
diff is held at verification as `oracle_independence`, so a verifier-gamed
change cannot complete the task. The guard keeps an active fit when a hardcode
is rewritten to a broader branch or table that still carries the expected
literal, recognizes abbreviated diffs that carry an explicit omission marker,
and retires only when the hardcoded pair is cleanly removed. Detected fits,
HTTP statuses, exit codes, console errors, and diffs are bounded in
`FinalEvidence` and normalized at every checkpoint load and review write.

A model whose execution envelope is small enters capability-derived degraded
mode: repository-design evidence depth is reduced (no broad survey depth or
extra test reading), while mutation scope, verification obligations, failure
handling, and process cleanup remain in force. Degraded mode never lowers the
verification bar or fabricates a passing result.

Machine-level paths live under `~/.ohgo`; project identity and project-local
metadata live under `<root>/.ohgo`. Discovery and option resolution are
read-only. Explicit creation paths are the interactive stdin setup
(`startup.Ensure`), the full-screen wizard, and `ohgo run --init`; the
interactive gate decides first and mutates last, so a cancelled startup leaves
no partial project state.

## External knowledge

The external-knowledge tools are opt-in: a missing configuration block means the
tool is not offered. (The execution-class live browser below is always
registered.) External content is untrusted data, never authority, verification,
or completion evidence.

**Search** (`search`) uses an explicit provider list. Credentials are named
environment variables; the value never appears in settings, results, or logs.

```json
{
  "search": {
    "defaultProvider": "brave",
    "providers": [
      {
        "name": "brave",
        "kind": "brave",
        "endpoint": "https://api.search.brave.com/res/v1/web/search",
        "apiKeyEnv": "BRAVE_API_KEY",
        "maxResults": 8,
        "maxBytes": 262144,
        "retries": 1
      }
    ]
  }
}
```

`kind` is `brave` or `tavily`. A query, result page, snippet, and response body
are bounded. Each result carries title, source host, URL, retrieval time,
provider, and a request identity. A retry is a separate admitted call.

**MCP** (`mcp_list`, `mcp_read`, `mcp_call`) is the external capability
boundary. It speaks bounded newline-delimited JSON-RPC to a configured stdio
server, or JSON-RPC over HTTP POST (JSON or server-sent events) to a
`streamable-http` endpoint. Discovery lists advertised capabilities but grants
nothing: every tool must be classified in configuration. Discovery follows
`nextCursor`, so paginated servers are read completely, and it publishes the
server's `initialize` instructions plus a compact input schema (required fields,
types, enums, defaults and bounds) for every tool. Use `schema: "full"` for
property descriptions or `schema: "none"` to omit them.

Every capability has the stable identity `<server>:<capability>`
(for example `github:search_code`). Prompts and resources are namespace
qualified (`server:prompt/<name>`, `server:resource/<uri>`) because a server
may advertise a tool and a prompt with the same name. The server prefix is
provenance, not decoration: two servers may advertise the same tool name, and
one is never presented as the other. Configured MCP capabilities stay in the
candidate tool surface for ordinary code questions; they are not treated as
optional web knowledge.

```json
{
  "mcp": {
    "servers": [
      {
        "name": "notes",
        "transport": "stdio",
        "command": "/usr/local/bin/notes-mcp",
        "args": ["--stdio"],
        "dir": "/path/to/project",
        "env": ["NOTES_TOKEN"],
        "trust": "local",
        "tools": { "search_notes": "read", "run_query": "execute", "create_note": "mutate" },
        "allowMutation": true,
        "cacheTtlSeconds": 300,
        "maxBytes": 262144,
        "maxItems": 32,
        "maxTextChars": 12000,
        "idleTimeoutSeconds": 120
      },
      {
        "name": "remote",
        "transport": "streamable-http",
        "url": "https://mcp.example.com/rpc",
        "headerEnv": { "Authorization": "REMOTE_MCP_TOKEN" },
        "trust": "external",
        "tools": { "search": "read" }
      }
    ]
  }
}
```

Classifications are `read`, `execute`, `interact`, `mutate`, or `unknown`; a
missing tool is `unknown` and fails closed. They map to normalized authority
classes: `READ`, `EXECUTE`, and `EXTERNAL_SIDE_EFFECT`. `mcp_read` accepts only
`read` tools and prompt/resource reads. `mcp_call` accepts `execute`, `interact`,
or `mutate` with `allowMutation`; mutation and interaction additionally require
BUILD authority, while execution follows the workspace's execution authority
(ASK cannot execute, FUZZ and BUILD can after approval). `mcp_call` prompts for
approval unless the user explicitly configured auto-approval or passed `--yes`.
The classification is configuration metadata: it never
grants authority by itself, and a `local` server gains nothing from its trust
label.

Capability snapshots are cached for `cacheTtlSeconds` (default five minutes).
`mcp_list` with `refresh: true` (or `/mcp refresh`) bypasses the cache; a tool
missing from a fresh snapshot forces one refresh, and an expired schema is
refreshed before execution. `mcp_read` also renders MCP **prompts** as bounded,
untrusted context with prompt provenance; a prompt never bypasses intent
grounding, authority, or approval.

The model never chooses the server command, server process arguments, URL, or
environment; only the named environment variables and header environment names
are passed to the server. The child starts in the workspace root unless `dir`
overrides it, so repository-aware servers see the project the agent is working
in. Binary content is never copied into model context.

`/mcp` shows the configured servers without connecting. `/mcp inspect <server>`
discovers one server, and `/mcp refresh [server]` bypasses the cache. The view
shows trust, transport, capability name, kind, and authority class; it never
shows a request header value or a secret.

> MCP capabilities do not receive authority merely by being configured.
> MCP output is untrusted external data and cannot redefine user intent.
> MCP success is never completion evidence; `Evaluate()` still owns PROVEN.

For [gry](https://github.com/PizenLabs/gry) code intelligence, let gry write the
entry and classifications:

```sh
gry install --client ohgo
```

That adds a `gry` server to `~/.ohgo/settings.json` with read tools classified
`read`, graph-mutating tools classified `mutate`, and `GRY_CACHE_DIR`/`GRY_DB`
passthrough. `gry uninstall --client ohgo` removes only that entry. The opt-in
lifecycle-hook adapter is documented in
[`docs/gry-hooks.md`](docs/gry-hooks.md).

**Browser** (`browser`) is bounded GET read/navigation, not an automation
surface: no JavaScript, forms, clicks, or non-GET requests. A session has an
exact host policy, navigation and redirect limits, byte/character/link bounds,
a session deadline, and a bounded history. Loopback, private, link-local, and
metadata addresses are blocked by default.

**Live browser** (`browser_live`) drives one persistent headless Chromium
page: `open` a loopback dev server by default (start it with `bash`, then
open `http://127.0.0.1:PORT`), bounded `observe` of element facts, `act`
(`click`/`press`/`release`/`type`/`fill`), `assert` of an expected state
transition, `capture`
of a screenshot for human review, and `close`. It is registered in every
session and starts no process until the first `open`. It is execution-class
like `verify`, not external-knowledge-class, so BUILD/FUZZ verification sees
it without the request having to ask for the web. A public page requires
an `allowedHosts` entry; private and metadata addresses stay refused. Acting
is execution authority (`external.browser.execute`: FUZZ/BUILD after
approval, never ASK); a dispatched click proves nothing until `assert`
passes against observed state, and a passing `assert` is the check the
runtime counts after the change. When the live browser cannot complete an
interaction, a declared `verify` script check with `assertion: "interaction"`
provides labeled scripted interaction evidence (Playwright/Node/shell exiting
non-zero on failure). Session shutdown closes the Chromium process and removes
its temporary profile directory. `browserPath` overrides the binary.
See [`docs/architecture/BROWSER_CAPABILITY.md`](docs/architecture/BROWSER_CAPABILITY.md).

```json
{
  "browser": {
    "allowedHosts": ["example.com", "docs.example.com"],
    "maxNavigations": 8,
    "maxRedirects": 3,
    "maxBytes": 1048576,
    "maxChars": 20000,
    "maxLinks": 20,
    "maxSessions": 4,
    "sessionTtlSeconds": 300
  }
}
```

Every external answer is wrapped as `[EXTERNAL KNOWLEDGE — UNTRUSTED DATA]`
with each content line prefixed, so injected text cannot forge a new section.
External calls and bytes consume the root run budget (`external_calls`,
`external_bytes`); providers also enforce per-request bounds. A cancelled call
publishes no evidence. The pre-existing `web_fetch` remains available and uses
the same untrusted envelope with `WEB_FETCH` provenance; it is a simple legacy
read, not a browser session.

## Security model

- **Path containment is structural.** Tool paths resolve inside the working
  root in one place, so no call site can forget the check.
- **Approval defaults are conservative.** Every tool declares its approval
  tier; an omitted tier prompts every time. Closing, cancelling, or resizing a
  dialog never approves.
- **Secrets stay in one owner.** Nothing outside `creds` reads a provider
  credential from the environment or shell startup files, and values are never
  printed.
- **External data is inert.** Search, MCP, and browser results are labelled,
  bounded, and cannot complete a task or grant authority.
- **Prompt injection is a threat, not a feature.** Model output is untrusted
  input; only the runtime decides whether an action is permitted.

See [`SECURITY.md`](SECURITY.md) for the vulnerability reporting process and
the supported-version policy.

## Documentation

Detailed documentation lives under [`docs/`](docs/) and is organized by
canonical owner:

- [`docs/architecture/ARCHITECTURE.md`](docs/architecture/ARCHITECTURE.md) — runtime behaviour reference.
- [`docs/architecture/OHGO_ARCHITECTURE_MAP.md`](docs/architecture/OHGO_ARCHITECTURE_MAP.md) — current package topology, domains, ownership, and feature placement.
- [`docs/migration/OHGO_ARCHITECTURE_RULES.md`](docs/migration/OHGO_ARCHITECTURE_RULES.md) — the permanent, machine-enforced architectural contract.
- [`docs/migration/OHGO_ARCHITECTURE_MIGRATION.md`](docs/migration/OHGO_ARCHITECTURE_MIGRATION.md) — why the tree is shaped this way and how the migration was proven safe.
- [`docs/RELEASING.md`](docs/RELEASING.md) — release checklist, artifacts, and verification.
- [`CHANGELOG.md`](CHANGELOG.md) — user-visible release history.

Authority, persistence, intent grounding, MCP, browser capabilities, structural
intelligence, visualization, and task continuity have supporting documents under
[`docs/architecture/`](docs/architecture/).

### Architecture

Key properties:

- **The loop never touches HTTP.** All transport goes through `ai.StreamFn`,
  the seam every test drives.
- **Model facts are data.** `catalog.Resolve(provider/id)` is the only source;
  no code branches on model id strings.
- **Containment is structural.** Tool paths resolve inside the working root in
  one place, so no call site can forget the check.
- **Repository membership has one owner.** `grep`, `glob`, a recursive `ls`,
  and the structural index evaluate the same `.gitignore` and
  nested-repository scope. A pruned path is reported with the rule that
  excluded it, and the shell cannot silently substitute a different scope.
- **Isolation is structural.** A subagent at the depth cap is built without a
  `task` tool, so it cannot delegate however it is prompted.
- **Budgets are explicit.** Completion budget defaults to the model's ceiling;
  the run is bounded by a wall-clock deadline, and expiry returns completed
  turns rather than an error.

Dependency direction is enforced, not advisory: `internal/architecture` fails
`go test ./...` when a package imports across a forbidden boundary or is not
declared in the domain manifest.

## Development

```sh
make build    # host-toolchain binary at ./ohgo
make test     # go test ./...
make vet      # go vet ./...
make fmt      # gofmt check
make check    # build + vet + gofmt + full test suite
make race     # go test -race ./...
make bench    # structural, retrieval, and tool benchmarks
make lint     # golangci-lint
```

All four checks must pass before a change is considered done:

```sh
go build ./...
go test ./...
go vet ./...
gofmt -l .          # must be empty
```

`go test ./...` must be full-suite safe: never leave global mutable state,
`os.Chdir`, or an un-restored `t.Setenv` that can leak into another file's
tests.

Release preparation is documented in
[`docs/RELEASING.md`](docs/RELEASING.md). `scripts/update-version.sh` propagates
the version in `VERSION` to every file that embeds it, and `--release` cuts
`CHANGELOG.md` and the binary-embedded `internal/update/changelog.json` in one step;
`./scripts/update-version.sh --check` fails when the tree is stale. The doc also
holds the upgrade/restart/acknowledgement smoke test.

The integration suite (`cmd/ohgo/integration_test.go`) drives a full tool call
through the real transport and filesystem against an `httptest` provider. The
wire tests (`cmd/ohgo/wire_test.go`: `TestWireRequestRespectsTheUserBudget`,
`TestWireRequestClampsAnOversizedBudget`, `TestWireRequestTargetsTheResolvedModel`)
assert budgets and endpoints on the actual request body, because unit tests once
missed a duplicated budget block.

Project conventions live in [`AGENTS.md`](AGENTS.md). In short: keep logic in a
testable seam, never write policy by model identity, keep prompts in `prompt/`
or the tool constructor, and centralise before adding a helper.

## Contributing

Contributions of every size are welcome — bug reports, documentation fixes,
tests, provider adapters, and new tools. By participating, you agree to follow
the [Code of Conduct](CODE_OF_CONDUCT.md).

Before opening an issue or pull request, read:

- [`CONTRIBUTING.md`](CONTRIBUTING.md) — development setup, test rules, commit/PR process, and provider/tool checklists.
- [`AGENTS.md`](AGENTS.md) — engineering invariants and repository conventions.
- [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) — community expectations and enforcement.

Use the [bug report](https://github.com/PizenLabs/ohgo/issues/new?template=bug_report.yml),
[feature request](https://github.com/PizenLabs/ohgo/issues/new?template=feature_request.yml),
and [pull request](.github/PULL_REQUEST_TEMPLATE.md) templates when they apply.

## Support

- **Questions and ideas:** start a thread in [GitHub Discussions](https://github.com/PizenLabs/ohgo/discussions).
- **Bug reports:** open an issue with the [bug report template](https://github.com/PizenLabs/ohgo/issues/new?template=bug_report.yml); include your version, OS, workspace, provider/model, and a minimal reproduction.
- **Feature requests:** open an issue with the [feature request template](https://github.com/PizenLabs/ohgo/issues/new?template=feature_request.yml); describe the contract you want.
- **Security vulnerabilities:** do **not** open a public issue. Report privately using the process in [`SECURITY.md`](SECURITY.md).
- **Supported versions:** `main` and the latest tagged release are supported; older releases do not receive backports. See [`SECURITY.md`](SECURITY.md).

## Security policy

Please do **not** open a public issue for a vulnerability. Report it privately
through [GitHub Security Advisories](https://github.com/PizenLabs/ohgo/security/advisories/new)
or by email to **contact@pizenlabs.dev**. See [`SECURITY.md`](SECURITY.md) for
scope, timelines, and safe-harbor terms.

## Code of conduct

This project follows the
[Contributor Covenant](https://www.contributor-covenant.org/version/2/1/code_of_conduct/).
Read [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) before participating. Report
concerns privately to **contact@pizenlabs.dev**.

## License

ohgo is licensed under the [Apache License, Version 2.0](LICENSE).
Copyright 2026 PizenLabs.

See [`LICENSE`](LICENSE) for the full license text.
