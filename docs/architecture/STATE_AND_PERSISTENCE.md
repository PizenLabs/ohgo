# State, Persistence & Memory Boundaries

> **Scope:** machine, project, session, derived, and runtime state ownership.
> **Canonical topology:** [`OHGO_ARCHITECTURE_MAP.md`](OHGO_ARCHITECTURE_MAP.md).
> **Permanent rules:** [`OHGO_ARCHITECTURE_RULES.md`](../migration/OHGO_ARCHITECTURE_RULES.md) §11–§12.
> **Runtime behaviour:** [`ARCHITECTURE.md`](ARCHITECTURE.md); authority:
> [`WORKSPACE_AUTHORITY.md`](WORKSPACE_AUTHORITY.md).

How OHGO separates machine, project, session, derived, and runtime state — and
where each boundary is drawn, why, and what owns it.

This document is the ownership contract for persisted state and memory. The
authority rules live in [`OHGO_ARCHITECTURE_RULES.md`](../migration/OHGO_ARCHITECTURE_RULES.md)
§13–§14; this file answers a narrower question: **who owns each datum, where
does it live, what survives what, and what is never allowed to become durable.**

Two rules frame everything below:

> **The source tree is the authority. Everything derived is disposable.**
>
> **Model output is input, never authority.**

---

## A. Current Architecture (audit)

### Machine scope — `~/.ohgo`

| Path | Meaning | Owner | Lifecycle |
| --- | --- | --- | --- |
| `settings.json` | machine-global user settings: global user defaults (`identity.name`), model/role bindings, approvals, theme preference (`auto`/`dark`/`light`), compaction | `config` | machine; authoritative |
| `credentials.json` | provider API keys, `0600`, atomic write | `creds` | machine; authoritative; never in git |
| `sessions.db` (+ `-wal`, `-shm`) | SQLite session store: sessions, messages, artifacts | `session` | machine; authoritative; survives every project |
| `cache/<provider>-models.json` | provider/model discovery rosters, `schema_version`-stamped | `catalog` | machine; **derived**, rebuildable |
| `cache/structural/` | structural analysis result cache keyed by schema, analyzer, snapshot, and request | `structural` | machine; **derived**, disposable |
| `cache/retrieval/retrieval-index.gob` | persisted Okapi BM25 index stamped with schema, root, and options | `retrieval` | machine; **derived**, disposable; reconciled against the snapshot |
| `recovery/<hash>/recovery.db` | per-repository undo/redo edit history and automatic mutation-failure snapshots (SQLite), keyed by repository identity | `recovery` | machine; authoritative for edit history; snapshots are content-addressed backups outside the undo timeline; survives project deletion |
| `history` | prompt history (project and machine scopes), commands excluded; holds the full text of every submitted prompt, including offloaded ones | `history` | machine; durable recall, best-effort writes |
| `experience/global.json` | cross-project execution experience, versioned and bounded; written only by an explicit validated `PromoteToGlobal` | `experience` | machine; advisory; never authority or evidence |
| `update.json` | latest observed release, provenance, ETag, last error, TTL timestamps; `0600`, atomic | `update` | machine; **derived**, rebuildable, never authority |
| `update-transition.json` | last explicit version transition: operation, from/to release, completion time, post-update notice acknowledgement; `0600`, atomic | `update` | machine; authoritative lifecycle record, never inferred from version inequality |
| `update.lock` | exclusive OS advisory installation claim; released automatically on process exit | `update` | transient; removed by its owner |

`~/.ohgo` is resolved through one owner, the `state` package (`state.Dir()`,
`state.Path(...)`). Before that change `config`, `session`, `creds`, `catalog`,
and `cmd/ohgo` each joined `home + ".ohgo"` privately; five copies was five
chances to drift, and `config.Dir()` was dead code. Path resolution is now one
function.

### Project scope — `<root>/.ohgo`

| Path | Meaning | Owner | Lifecycle |
| --- | --- | --- | --- |
| `project.yml` | `{id, name, root, user.name}` — stable project identity, human-readable project name, and the project worker identity | `project` | project; authoritative; machine-local, gitignored |
| `cache/project-card.json` | bounded Project Card orientation: name, purpose, languages, signals, entry points, areas, build declarations, per-field provenance, schema version, and freshness fingerprint | `project` | project; **derived and disposable**; validated against a stat-record fingerprint of the contributing root files and layout; written only when `.ohgo/` already exists, so generating a Card never creates the project boundary; never authority or evidence |
| `progress.json` | authoritative durable task checkpoint (schema version 14, read-old/refuse-newer): identity, lifecycle, contract (including verification tiers and adversarial kind), snapshot, budget, evidence state, active role, handoff record (continuity metadata, never authority), persistent execution contract (origin + human-authorized capabilities, evidence for the transition policy, never the gate), the bounded plan (with revision/identity and execution state) and handoff reason/expected-exit/progress-note metadata, the bounded timeline and completion proof, and structured shared/role context (context schema version 2, including any bounded predecessor finding carried into a BUILD follow-up) whose evidence entries reference the same file's evidence state | `task` | project; authoritative; rewritten atomically at lifecycle boundaries, checkpoint write is the commit point |
| `task.md` | human- and model-readable task projection | `task` | project; projection only; never authoritative over `progress.json` |
| `tasks/<id>.json` | detached task archive, including its context | `task` | project; durable until resumed, cancelled, or deleted by the human |
| `experience.json` | bounded, versioned execution experience: incidents, lessons, candidates, validation, promotion, contradiction, retirement | `experience` | project; advisory; deleting it is a safe cold start |
| `ledger.jsonl` | bounded append-only action ledger: authorization decisions and observed results; compacts above 4 MiB or 4000 records | `ledger` | project; operational evidence, fail-soft; not authority |
| `scratch/prompt_<session>_<timestamp>.md` | compressed oversized master prompt (≥50 lines or ≥4000 runes; conversational filler removed, code and identifiers preserved), `0600` | `history` | ephemeral; removed on session close/switch, process exit, or startup sweep after 24h; durable raw copy lives in prompt history |

The project root is the Git worktree root when the directory is inside a repo,
otherwise the directory itself (`project.Root`). A nested directory and the
repository it lives in are one project, not two. `id` is the identity; `name`,
`root`, and `user.name` are metadata that tolerate change — `root` may go stale
when the tree moves, and renaming `name` or `user.name` never changes `id`.

**Project worker identity is project-local.** `user.name` is the human working
with *this* project, collected by the initialization gate. It is deliberately
*not* machine-global: Project A can name Alice while Project B on the same
machine names Bob. The machine-global `settings.json` may carry a default
`identity.name` that seeds the gate's prompt, but it is never the authority for
a project's worker, and the gate never writes it.

### Session scope — `sessions.db`

Provider usage is intentionally not a session-store column: the transcript
stores messages, not billed token totals. A resumed session therefore reports
token usage and context as **unavailable after restart**, never as measured
zeros. Turns run after the resume are measured and labelled partial since
restart; `/new` starts a genuinely empty ledger.

```text
sessions        (id, created_at, updated_at, cwd, model, workspace, project, title,
                 archived, protected, usage_*, fact_seq, fact_hash, task_id, task_epoch)
messages        (id, session_id → sessions, seq, role, payload, created_at)
artifacts       (id, session_id → sessions, artifact_id, kind, origin, payload, created_at)
session_facts   (id, session_id → sessions, seq, kind, payload, created_at, prev, hash)
```

**The fact log is the authority; the session row is its materialized view.**
`session_facts` is an append-only, hash-chained event log per session: every
state transition (origin, authority, title, archive/protection, measured usage,
message append, task bind/detach) is a fact, and `fact_seq`/`fact_hash` name the
log prefix the row was materialized from. Tool calls, probe results, and
observed diffs are appended as event facts too (`tool.call`, `probe.result`,
`diff.observed`) with metadata and affected paths only — never tool arguments
or result text, which stay in the transcript/evidence stores. Event facts do
not mutate session cache columns: keeping the operational event log separate
from session state is the point.

`Store.Reconcile` validates the chain and folds it into the materialized
session state. A row that disagrees with the log (stale prefix, impossible hash,
edited state column, or a row from before the fact log existed) is rebuilt from
the log; a pre-log row is first baselined into a `session.snapshot` fact so its
existing state is preserved rather than dropped. A corrupt chain returns
`ErrFactLogCorrupt` and fails closed instead of trusting either copy.

Session boundaries are facts, not row rewrites. `/new` creates a new session
with its own log origin, so it has no prefix or state shared with the prior
conversation. `/task resume` records `task.bound` on the current session's
stream at that stream's prefix; a different task cannot overwrite an existing
binding without an explicit `task.detached` fact first, and a writer holding an
old prefix is refused with `ErrStalePrefix` rather than appending to a prefix
it never observed. Adopting another session records the detach in the session
being left, and clears any binding the adopted session's own log still carries
because adoption starts detached; one session's prefix is never written into
another. Session deletion/pruning removes that session's facts with the
session; nothing rewrites them while it exists.

One machine-global database holds every project's sessions. Project association
is the `project` column — logical ownership — not a database per project.
`protected` exempts a session from automatic retention pruning; explicit
deletion still removes it because protection is a policy tag, not access
control. A session's `title` is derived synchronously from the first submitted
prompt by `promptopt.SanitizeTitle`: it is local, deterministic, and never a
provider request. Legacy rows without a title are labeled locally when the
Session Manager opens.

Replay is a conversation projection, not a row decode. An assistant row with
no text and no tool call (reasoning only, or an empty retried turn) has no
provider-sendable form: `session.ToAgentMessage` reports
`ErrDisplayOnlyMessage` and `Replay` skips it, so an older transcript cannot
re-inject an invalid assistant message into the next request. Every other role
converts exactly, and a row that cannot be converted still fails the replay by
name rather than being dropped.

### Project instructions — human-authored

| Structure | Status |
| --- | --- |
| `<project>/AGENTS.md` (primary; nearest, walked upward from root) | **exists**; read first by `prompt.ProjectContext`; human-authored, versioned, authoritative |
| `<project>/.ohgo/AGENTS.md` (optional, supplementary OHGO-local) | **read**; appended after the primary file; never written by OHGO |
| project-memory database | **does not exist**; the `memory` package defines the promotion seam without storage |

There is no LLM-authored durable project knowledge anywhere in the codebase.
The only durable knowledge about a project is a file a human wrote.

### Derived code intelligence — snapshot in process, caches on disk

| Structure | Status |
| --- | --- |
| `ast` package | an **in-process, rebuildable** structural snapshot (`ast.Index`): native Go parsing plus pinned tree-sitter adapters; no persisted graph, source tree stays authoritative |
| `~/.ohgo/cache/structural/` | versioned structural-analysis result cache; derived, disposable, rebuildable |
| `~/.ohgo/cache/retrieval/retrieval-index.gob` | persisted BM25 index stamped with schema, root, and options; derived, disposable, reconciled against the snapshot |
| `graph.db` | **does not exist**; the lifecycle is defined below, the store is deferred |

### Runtime scope

`options`, the harness, the agent loop, TUI `State`, composer, viewport, jobs,
streaming buffers, the `$sup` conversation — all process-local, none persisted
except through the explicit session/artifact writers.

### Problems found by this audit

The prior persistence slice fixed the only concrete defects (five machine-path
owners; an unversioned model cache; no project-scoped session query). This slice
corrected one ownership defect the prior audit mis-classified: the human display
name collected during project initialization was being persisted to the
machine-global `settings.json` as `identity.name`, even though the gate is
establishing the relationship between a human and *one* project. The name now
belongs to `<project>/.ohgo/project.yml` (`user.name`), where two projects on one
machine can name two different workers. The machine-global `identity.name`
survives only as a suggested default for the gate's prompt.

Everything else stayed put: credentials never enter project state, `.ohgo`
deletion re-initialises, project identity survives a move, and no code promotes
model output into durable state because no such path exists.

---

## B. Final Architecture

```text
              OHGO STATE
                  │
      ┌───────────┼───────────────┐
      │           │               │
   MACHINE     PROJECT         SESSION
      │           │               │
 settings     project.yml      sessions.db
 credentials  (id, name,       ├─ messages
 caches        worker)         └─ artifacts
 history
      │           │               │
      └───────────┼───────────────┘
                  │
   PROJECT MEMORY (AGENTS.md, human-authored)
     promotion seam: `memory` (no store)
                  │
   DERIVED CODE INTELLIGENCE (ast in-process; cache/structural,
     cache/retrieval on disk) — future graph.db: deferred, disposable
                  │
               RUNTIME
                  │
           never persisted
```

```text
~/.ohgo/                          <project>/.ohgo/
├── settings.json   (global)      ├── project.yml   (project identity +
├── credentials.json              │                  project worker identity)
├── sessions.db      (session)    ├── progress.json (durable task checkpoint)
├── recovery/        (edit DB)    ├── task.md       (task projection)
├── cache/           (derived)    ├── tasks/        (detached task archives)
├── history          (audit)      ├── experience.json (advisory)
├── update.json      (derived)    ├── ledger.jsonl  (action ledger)
└── update-transition.json        ├── history       (project prompt history)
    (lifecycle)                   ├── scratch/      (ephemeral prompts)
                                  ├── cache/project-card.json (derived orientation)
                                  └── [graph.db]    (future; derived; disposable)
```

The self-update slice adds `update.json`, `update-transition.json`, and
`update.lock`. `update.json` is a cache: a tampered record can produce a wrong
hint or a redundant request, but it cannot install anything, because
`ohgo update` resolves the release again and verifies the artifact before
replacement.

`update-transition.json` is different: it is the authoritative record of the
last explicit version transition. A successful verified update writes
`operation: update` with a pending post-update notice; an acknowledgement
consumes that notice exactly once; a rollback carries no post-update notice.
The What's New card is presented only when the operation is `update`, the
record is complete, the notice is still pending, and the record's target release
matches the running binary. Release availability and the presence of a
changelog entry never authorize the card.

`changelog.json` is release content, not state. It is embedded into the binary
from `internal/update/changelog.json` and read locally; it is never fetched from a
release API. `graph.db` and `memory.db` appear here as reserved locations with a
defined lifecycle, not as permission to write them. A store is added only when
something reads it; a database with no reader is a speculative structure.

Five scopes, plus the memory seam, no more:

- **MACHINE** — one per user/machine, independent of any project.
- **PROJECT** — one per checkout, carries identity.
- **SESSION** — one per conversation, machine-global storage, project-labelled.
- **DERIVED** — rebuildable from an authoritative source; never a source of truth.
- **RUNTIME** — dies with the process.
- **MEMORY SEAM** — decides what may become durable project knowledge; owns no storage.

### Ownership contract

The authoritative layout is fixed and minimal:

```text
Global state            ~/.ohgo/                     machine/user scope
Project state           <project>/.ohgo/             one per checkout
Project identity        <project>/.ohgo/project.yml  the sole authority
Project card cache      <project>/.ohgo/cache/project-card.json  derived orientation
Primary instructions    <project>/AGENTS.md          human-authored
Supplementary instrs    <project>/.ohgo/AGENTS.md    optional, OHGO-local
Session storage         ~/.ohgo/sessions.db          scoped by project_id
Update lifecycle        ~/.ohgo/update-transition.json  explicit transition truth
Derived state           ~/.ohgo/cache, future index  disposable, rebuildable
Release notes           internal/update/changelog.json embedded content, not state
```

Two separations carry the whole contract:

```text
global defaults   ≠   project authority
    A name in ~/.ohgo/settings.json (`identity.name`) may seed the
    initialization prompt. After initialization the project identity resolves
    from project.yml only; global settings are never its runtime authority.

project identity   ≠   project instructions
    project.yml answers "what project is this / who works on it".
    AGENTS.md answers "how should an agent operate here".
    Neither is written into the other.

project card       ≠   project identity / instructions / proof
    The Project Card is a bounded, derived orientation ("what kind of project
    is this?") rendered into the stable system prefix. It is never authority,
    completion evidence, or a substitute for reading source or running a check.
    Its cache is disposable and fingerprint-validated; a missing or malformed
    cache regenerates or omits the card without affecting the task.
```

Rule of thumb: **put each piece of state in the smallest scope that owns it, and
never let global state become an accidental authority for project-local state.**

---

## C. Ownership Matrix

| Concern | Owner | Physical storage | Authority | Lifecycle | Recovery |
| --- | --- | --- | --- | --- | --- |
| global user defaults (`identity.name`) | `config` | `~/.ohgo/settings.json` | suggestion only | machine | backup file |
| user preferences | `config` | `~/.ohgo/settings.json` | authoritative | machine | backup file |
| credentials | `creds` | `~/.ohgo/credentials.json` (`0600`) | authoritative | machine | re-enter |
| session history | `session` | `~/.ohgo/sessions.db` | authoritative | machine | backup DB |
| session fact log (append-only; tool/probe/diff events and state-boundary facts) | `session` | `~/.ohgo/sessions.db` (`session_facts`) | authoritative for the session prefix and state view | session | reconcile from log; corrupt chain fails closed |
| session state view (metadata, usage, task binding) | `session` | `~/.ohgo/sessions.db` (`sessions` row) | derived materialized view of the fact log | session | rebuild from `session_facts` on `Reconcile` |
| session artifacts | `session` | `~/.ohgo/sessions.db` | authoritative | session | backup DB |
| edit history (undo/redo) | `recovery` | `~/.ohgo/recovery/<hash>/recovery.db` | authoritative for edit history | machine | backup DB |
| automatic mutation-failure snapshots | `recovery` | `~/.ohgo/recovery/<hash>/recovery.db` (`workspace_snapshots`) | recovery/backup evidence; never undo timeline or authority; explicit `/restore` overwrites drift after confirmation and keeps a pre-restore backup | machine | verify by tree hash; never model-reachable |
| task identity and lifecycle | `task` | `<project>/.ohgo/progress.json` | authoritative | task | resume or archive |
| task shared context (facts, hypotheses, evidence, questions) | `task` | `<project>/.ohgo/progress.json` (`context`) | authoritative | task | resume or archive |
| role execution context (ASK/FUZZ/BUILD) | `task` | `<project>/.ohgo/progress.json` (`context.roles`) | authoritative for continuity; never authority | task | resume or archive |
| ASK-authored plan and deviations | `task` | `<project>/.ohgo/progress.json` (`plan`) | advisory; never authority or completion evidence | task | resume or archive |
| role handoff (source/target, disposition, carried references, reason code, expected exit) | `task` | `<project>/.ohgo/progress.json` (`handoff`) | authoritative for recovery; never authority | task | resume or archive |
| task execution contract (origin + human-authorized capabilities) | `task` | `<project>/.ohgo/progress.json` (`executionContract`) | authoritative for the transition policy; never the live gate | task | resume or archive |
| detached task | `task` | `<project>/.ohgo/tasks/<id>.json` | authoritative until closed | task | `/task resume` |
| action ledger | `ledger` | `<project>/.ohgo/ledger.jsonl` | operational evidence; not authority | project | fail-soft; compacts on size |
| verified execution experience | `experience` | `<project>/.ohgo/experience.json` | advisory only; never authority, evidence, or completion | project | delete = cold start |
| global execution experience | `experience` | `~/.ohgo/experience/global.json` | advisory only; explicit validated promotion only | machine | delete = cold start |
| project identity (`id`) | `project` | `<project>/.ohgo/project.yml` | authoritative | project | re-mint |
| project name (`name`) | `project` | `<project>/.ohgo/project.yml` | authoritative | project | re-establish via gate |
| project worker identity (`user.name`) | `project` | `<project>/.ohgo/project.yml` | authoritative | project | re-establish via gate |
| project durability (human knowledge) | `prompt` (reader) | `AGENTS.md` in git | authoritative | project (versioned) | `git` |
| promotion trust boundary | `memory` | **none** (seam) | authoritative decision | process | n/a |
| project memory store | — | **not implemented** | — | — | — |
| code intelligence snapshot | `ast` | **none** (in-process) | derived from source | process | n/a |
| structural analysis cache | `structural` | `~/.ohgo/cache/structural/` | derived | machine | delete + rebuild |
| retrieval index cache | `retrieval` | `~/.ohgo/cache/retrieval/retrieval-index.gob` | derived | machine | delete + rebuild |
| code graph | — | `<project>/.ohgo/graph.db` (reserved) | derived; source wins | derived | delete + rebuild |
| model cache | `catalog` | `~/.ohgo/cache/<provider>-models.json` | derived | machine | delete + refetch |
| prompt history | `history` | `~/.ohgo/history`, `<project>/.ohgo/history` | derived | machine + project | delete |
| oversized prompt scratch | `history` | `<project>/.ohgo/scratch/` | disposable compressed copy; history is authoritative | session | session close, exit, or 24h sweep |
| runtime (loop, turn, stream, jobs) | runtime | none | authoritative while live | process | n/a |
| TUI state | TUI/application | none | display only | process | n/a |

Rules this matrix makes true:

- **One owner per concern.** No renderer persists memory; no provider writes
  project state; no command handler invents a storage path (all machine paths
  go through `state`).
- **Derived is disposable.** Deleting `cache/`, a future `graph.db`, or
  `history` costs a rebuild, never source truth.
- **Memory has a trust gate.** Project knowledge either a human authored
  (`AGENTS.md`) or passed `memory.Promote` with sufficient provenance.

---

## D. Session Memory Boundary

A session owns everything needed to resume **one conversation**:

- messages and turns (the transcript);
- compaction summaries and the rebased history they produced;
- structured artifacts (`workspace.Artifact`: plan, finding, change, verification);
- files discussed, unresolved observations that belong to the conversation.

Task continuity is not session memory. The durable task, its structured
context, and the ASK/FUZZ/BUILD execution contexts live in the project-local
`<project>/.ohgo/progress.json`. A task survives a session boundary, a role
change, and an application restart; a session owns only the transcript and its
artifacts. A session's live attachment to a task is a boundary fact in that
session's own append-only log (`task.bound` / `task.detached`), so `/new` starts
from a fresh stream with no inherited binding and `/task resume` binds the task
only in the current session; the prior session's facts and prefix remain
untouched. See [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md).

Physical storage stays machine-global at `~/.ohgo/sessions.db`. Logical
ownership is the `project` column, queried by `session.Store.ListByProject`.
Sessions are stored globally because:

- a project may have many sessions, and a project-local database per session
  would duplicate the store;
- `sessions.db` is authoritative and must survive deleting `<project>/.ohgo`;
- moving sessions into each project would make session history part of derived
  project state, which it is not.

**Session memory is not project memory.** A decision made in one conversation is
visible only when that conversation is resumed. It becomes project knowledge only
through the explicit promotion seam (§G), never by existing.

`ListByProject` includes rows with `project = ''` (sessions recorded before
project identity existed) so history is never hidden; a session naming another
project is excluded and remains reachable by id. This is deliberate and tested.

---

## E. Project Memory Boundary

Project memory answers:

> What durable knowledge about this project should survive across sessions?

Today that knowledge lives in **`AGENTS.md`**, and only there:

- it is **human-authored** — the strongest provenance there is;
- it is **versioned in git**, so it has history and review;
- it is **read, never written** by the runtime: `prompt.ProjectContext` renders
  it into the system prompt each turn. No tool or model writes it.

There are exactly two instruction locations, with a fixed, deterministic
precedence:

```text
<project>/AGENTS.md            primary project instructions
        │                      discovered first (nearest at or above the cwd)
        ▼
<project>/.ohgo/AGENTS.md      supplementary OHGO-local instructions
                               appended after the primary file
```

The root file is the file users normally create and maintain; it is the primary
project-level instruction contract. The optional `.ohgo/AGENTS.md` is
OHGO-local supplementary instruction and is concatenated **after** the root
file, so its presence can never silently discard the root instructions. There
is no conflict-resolution system beyond that ordering: both files are rendered
verbatim, root first. `.ohgo/AGENTS.md` is read from the project root, not from
whatever directory the process started in.

One caveat, recorded rather than hidden: the primary file is found by walking
**up** from the working directory and taking the first `AGENTS.md`, so a file
in an ancestor directory (outside the project) can be read when the project
carries none. That is intended for a monorepo whose root carries shared
instructions, but it means "the nearest `AGENTS.md`" is not strictly confined to
the project. A future project-memory store must be strictly project-local; an
ancestor file is context, not project memory, and must never be written as a
project fact.

Consequences:

- There is **no `memory.db`** and this slice does not create one. No consumer
  exists — nothing assembles project memory into context except the AGENTS.md
  reader — and a store with no reader is speculative.
- The **seam** that would own a store, if one is ever justified, is the
  `memory` package (§G). It is the single place the trust boundary is decided.
- When a store is justified it belongs at `<project>/.ohgo/memory.db`:
  project-local, durable, independently queryable, provenance-aware, isolated
  between projects, and deleted only by explicit user action. It must **not** be
  merged with `graph.db`: one holds durable knowledge, the other derived
  structure, and they have different recovery semantics.

What does **not** belong to project memory: raw conversation, session summaries,
code structure, or anything a model asserted without confirmation.

---

## F. Graph Boundary

Code intelligence is **derived**, not memory. The source tree is the authority.

Today the `ast` package owns one in-process, incremental structural snapshot:
it parses each supported source file once, retains canonical declarations,
packages/namespaces, imports, resolved references, static calls, explicit
inheritance/implementation clauses, test declarations, and entrypoints, and
re-resolves relationships from retained syntax after a change. Go keeps the
native `go/ast` backend; other languages use pinned tree-sitter adapters (cgo
builds only). A normal refresh parses only added or changed files and publishes
atomically with an explicit freshness state, generation, snapshot id,
per-language coverage, structural completeness, and parse-failure count.
Nothing is written to the repository by the index.

The snapshot is adaptive: inventory and language mix are built metadata-first,
and source parsing happens only when a targeted/impact query asks for it.
Startup runs only the cheap bounded `ProbeFacts` marker probe. `.gitignore`
membership is injected from `intelligence/ignore` through the index's `Scope`
seam, so there is one repository-scope matcher rather than two.

Structural analysis results and the retrieval index are persisted only as
machine-scoped caches under `~/.ohgo/cache/`; they are derived, disposable, and
validated against the snapshot before reuse. They are not project memory or a
graph database, and the `ast` snapshot itself remains in-process.

**No `graph.db` exists in the MVP.** The number of source files, one parser pass,
the incremental update, and the model-facing query bounds do not yet justify a
schema, corruption path, migration, or lock. The store remains deferred with
this lifecycle fixed now so it is not invented ad hoc later:

```text
No graph → initial index → graph.db
graph.db → validate metadata
             ├── fresh   → reuse
             ├── stale   → incremental update
             └── invalid → rebuild
```

Metadata sufficient to decide reuse (reserved, not yet written):

```text
project_id                 # binds the graph to the project identity
source_root                # absolute root it indexed
schema_version             # store layout this build wrote
indexer_version            # parser/indexer that produced it
source fingerprint         # content/revision the graph reflects
generated_at               # when
```

Storage policy, when implemented:

- project-local, derived, disposable, rebuildable;
- **never required for basic project startup** — lazily created, never on the
  startup path;
- corruption must never prevent opening the project (treat as absent, rebuild);
- no coupling to providers or LLM code, and no conversation history inside it;
- the graph answers *what symbols exist, where a function is defined, what
  packages depend on what, and — for statically provable direct calls — who
  calls a function or what it calls*; dynamic dispatch, function values, and
  reflection remain explicitly unknown. It never answers what the user decided.

`graph.db` and `memory.db` stay separate even though both are project-local:
derived structure and durable knowledge recover differently.

---

## G. Promotion & Provenance (the trust boundary)

The runtime must never silently turn a model's claim into durable, authoritative
project knowledge. What a session observed is session state; what a human
confirmed may become project state.

### Provenance tiers

| Tier | Meaning | Authoritative? |
| --- | --- | --- |
| `Observed` | deterministic fact from project/source/tool state | yes (reproducible) |
| `Confirmed` | a human explicitly established it | yes |
| `Inferred` | a model-derived hypothesis | **no** |

### The promotion seam

`memory.Promote(candidate, now)` is the only door from session knowledge to
durable project memory:

```text
session observation
      │  explicit promote / confirmation
      ▼
memory.Promote  ── reject ──▶  Inferred without confirmation
      │
      ▼
project fact (durable, provenance preserved)
```

- `Observed` and `Confirmed` promote directly.
- `Inferred` with `Confirmed` set promotes and **keeps** `Provenance = Inferred`
  with `Confirmed = true`: a hypothesis a human accepted stays labelled as one,
  so the trust trail is preserved rather than rewritten.
- `Inferred` without confirmation returns `ErrUnconfirmed` — never stored.

A promoted `Fact` answers the questions a durable record must: *what is the
fact* (`Statement`), *why does OHGO believe it* (`Provenance`), *where did it
come from* (`Source`), *when* (`Established`), *was it human-confirmed*
(`Confirmed`), *is it still valid* (`Valid`).

The seam owns **no storage**. Storage is deferred until something reads it; the
seam exists so the trust rule has exactly one owner when that day comes.

---

## H. Recovery Semantics

| Event | Global user defaults | Sessions | Project identity + worker | Project `.ohgo` |
| --- | --- | --- | --- | --- |
| `rm <project>/.ohgo/project.yml` | survive | survive | re-minted/re-established on next run | re-created |
| `rm -rf <project>/.ohgo` | survive | survive | re-minted (new id); worker re-established project-locally | re-created |
| delete `graph.db` (future) | survive | survive | survives | project still opens; graph rebuilds |
| delete or corrupt `progress.json` | survive | survive | survives | task may recover identity/objective from `task.md`, but structured context is reported unavailable |
| delete or corrupt `experience.json` | survive | survive | survives | starts with no learned experience; no task, evidence, authority, or completion state is affected |
| delete or corrupt `experience/global.json` | survive | survive | survives | global advice disappears; project experience remains local |
| delete `memory.db` (future) | survive | survive | survives | re-created empty; **durable knowledge is lost** — explicit action only |
| project directory deleted | survive | survive (machine-global) | gone with the tree | gone |
| project renamed/moved | survive | survive (keyed by id) | **survives** (`.ohgo` moves with the tree; stale `root` tolerated) | survives |
| cache deleted | survive | survive | survives | rebuilt on discovery |
| scratch deleted | survive | survive | survives | prompt remains in history and is still recallable |
| one session deleted | survive | that session gone | survives | survives |
| `~/.ohgo` corrupted | possibly lost | possibly lost | survives | survives |

**Historical-session reassociation is not supported and is not inferred.** If
`<project>/.ohgo` is deleted, the project is re-initialised with a **new** id;
existing session rows keep the old id and do **not** silently reattach to the new
project merely because the directory name, path, or project name matches. Any
future reattachment must be an explicit, provenance-carrying operation, not a
guess. This slice documents the gap rather than inventing inference.

`rm -rf .ohgo` ≠ delete session history. Project identity — the id, the project
name, and the project worker identity — is what a deleted `.ohgo` loses,
re-established on the next launcher run. The machine-global default name
survives in `settings.json` and only seeds the re-initialization prompt; it is
never copied in as authority.

**Backup unit:** the smallest *safe* machine backup is `settings.json` +
`credentials.json` + a **SQLite-consistent** copy of `sessions.db` (never copy
`-wal`/`-shm` independently). A project backup is `project.yml` plus `AGENTS.md`;
it must never be treated as a backup of session history.

---

## I. Migration

No destructive migration was performed and none is needed.

- **Settings, credentials, `history`** — unchanged on disk; only path resolution
  moved behind `state` (prior slice).
- **Sessions** — schema is applied idempotently on open; `migrate` adds
  `workspace`, `project`, `archived`, and `protected` additively without
  rewriting rows. `project = ''` means "unidentified" and is included by
  `ListByProject`; an existing row migrates as unprotected.
- **Prompt scratch** — no migration: the directory is a process-local cache,
  created on first offload and safe to delete at any time.
- **Cache** — a version-0 file is still read; a cache this build cannot read is
  ignored and refetched; deletion is always safe.
- **`project.yml`** — gains `name` and `user.name`. An id/root-only file from an
  earlier build stays `Valid` and is completed through the initialization gate:
  the project name and worker are collected, and `project.id` is preserved
  byte-for-byte. No project's id is rotated by the schema change, and no missing
  semantic value is fabricated.
- **`settings.json`** — an existing `identity.name` becomes a suggested default
  for the worker prompt. It is never reinterpreted as authoritative project
  worker identity, never auto-copied into every project, and the gate never
  rewrites it.
- **`memory` package** — adds a pure-Go seam with no storage, so there is
  nothing on disk to migrate.

Every step is explicit, idempotent, and non-destructive.

---

## J. Tests & Validation

### New tests (this slice)

| Test | Contract it defends |
| --- | --- |
| `memory.TestInferredRequiresConfirmation` | model output never becomes durable project knowledge by being written down |
| `memory.TestConfirmedInferenceIsPromotedAndKeepsProvenance` | a human-approved hypothesis stays labelled as a hypothesis (trail preserved) |
| `memory.TestObservedIsPromotedWithoutConfirmation` | a reproducible fact stays distinguishable from a human-confirmed one |
| `memory.TestConfirmedProvenanceImpliesConfirmation` | a human statement is reported as human-confirmed |
| `memory.TestPromoteRecordsEstablishmentTimeInUTC` | establishment time is injected and comparable |
| `memory.TestPromoteRejectsMalformedCandidates` | a candidate missing a claim, tier, or source is refused at the seam |
| `project.TestDistinctProjectsHaveDistinctIDs` | two checkouts never share a project id |
| `project.TestProjectLocalMetadataShape` | the file's shape is id/name/root/user.name and absorbs no machine-global defaults |
| `session.TestStoreSchemaExcludesProjectKnowledge` | `sessions.db` never grows a project-knowledge or graph table |

Mutation checks: removing the `ErrUnconfirmed` branch fails
`TestInferredRequiresConfirmation`; forcing a constant project id fails
`TestDistinctProjectsHaveDistinctIDs`.

### Prompt offload and retention tests (this slice)

| Test | Contract it defends |
| --- | --- |
| `history.TestShouldOffloadUsesEitherHybridThreshold` | 50 lines **or** 4000 runes triggers offload; smaller prompts stay in memory |
| `history.TestScratchOffloadCompressesFluffAndPreservesCode` | the scratch file is the payload source, contains the compressed prompt, and preserves fenced code byte-for-byte |
| `history.TestScratchOffloadNeverWritesAnEmptyPayload` | an all-filler prompt falls back to the original bytes instead of an empty scratch file |
| `history.TestScratchReleaseSessionIsScoped` | session close removes only that session's eager scratch files |
| `history.TestScratchSweepRemovesOnlyOldOrphans` | the boot sweep removes >24h orphans and never an active file |
| `history.TestGlobalHistoryRecallSurvivesScratchPurge` | full prompt recall is served by global history, independent of scratch |
| `promptopt.TestSanitizeTitleStripsNoiseAndBoundsAtWordBoundaries` | local titles drop conversational noise and never split a word or end on a dangling article |
| `promptopt.TestCompressPromptPreservesCodeAndTechnicalText` | scratch compression removes filler while preserving code, inline spans, paths, and globs |
| `tui.TestPrepareTurnPromptWritesHistoryBeforeScratch` | durable history is written before the disposable copy |
| `tui.TestFullPromptRecallSurvivesScratchPurge` | Ctrl+P recalls the entire multi-line prompt after the files are gone |
| `cmd/ohgo.TestScratchSignalCleanupRemovesActiveFiles` | SIGTERM removes active scratch and preserves signal termination |
| `session.TestStoreProtectionSurvivesReopen` | the protection tag is durable across application restarts |
| `session.TestPruneSessionsPreservesProtectedAndKeepsMostRecent` | protected rows are never candidates; old unprotected rows go first |
| `session.TestPruneSessionsExceptKeepsTheLiveSession` | startup housekeeping cannot delete the session being resumed |
| `cmd/ohgo.TestCleanCommandPrunesConfiguredRetention` | `ohgo clean --keep` performs the same protected-aware pass |
| `tui.TestSessionManagerTagTogglesProtection` | `t` toggles and persists the tag through the UI seam |
| `tui.TestSettingsCleanupSectionPrunesManually` | settings shows the cleanup rows and runs the manual pass with the edited count |

Mutation checks: removing the line-count branch fails the 50-line case;
removing the rune branch fails the 4000-rune case; including protected rows in
the candidate set fails the retention test; deleting before writing history
fails the order assertion.

### Identity ownership tests (this slice)

| Test | Contract it defends |
| --- | --- |
| `startup.TestProjectWorkerIsolation` | Project A names Alice while Project B names Bob; reload confirms each from disk |
| `startup.TestWorkerIdentityNeverWrittenToGlobalSettings` | the gate persists the worker project-locally and never writes global settings |
| `startup.TestGlobalDefaultSeedsWorkerPrompt` | a global default only seeds the prompt; the confirmed value is project-local |
| `startup.TestIncompleteProjectRecoveredWithoutChangingID` | an id/root-only file is completed without rotating `project.id` |
| `startup.TestNeedsInitWithIncompleteProject` | a valid-but-incomplete project returns to the gate, not the fast path |
| `startup.TestDeleteOhgoInGitRepoRepromptsWorker` | deleting `.ohgo` re-establishes the project worker rather than resurrecting a global one |
| `project.TestEnsureWithRecordsMetadata` | `EnsureWith` persists name and worker atomically |
| `project.TestEnsureWithPreservesIDAndCompletes` | recovery adds metadata and preserves a fixed id |
| `project.TestMetadataChangeKeepsID` | changing name/worker never changes `id` |
| `project.TestIdentitySurvivesProjectMove` | id, name, and worker survive a move |
| `project.TestCompleteRequiresNameAndWorker` | completeness requires both metadata fields |
| `startup.TestFastPathDoesNotRewriteProjectFile` | a complete project.yml is byte-identical on restart |
| `cmd/ohgo.TestSessionContextResolvesProjectIdentity` | sessions stay project-scoped; A resolves Alice, never B's worker |

### Instruction hierarchy tests (this slice)

| Test | Contract it defends |
| --- | --- |
| `prompt.TestProjectContextReadsBothInstructionFiles` | root `AGENTS.md` is primary and present, `.ohgo/AGENTS.md` is supplementary, root read first |
| `prompt.TestProjectContextReadsOhgoLocalAlone` | the optional `.ohgo/AGENTS.md` contributes when it is the only file |
| `prompt.TestProjectContextReadsRootAlone` | a project with only the root file behaves as before; no empty supplementary section |
| `prompt.TestProjectContextEmptyWhenNoInstructions` | an unconfigured project emits no instructions block |
| `prompt.TestProjectContextAnchorsOhgoLocalAtProjectRoot` | `.ohgo/AGENTS.md` resolves at the project root from a nested working directory; nearest root `AGENTS.md` stays primary |

Mutation checks: ignoring `.ohgo/AGENTS.md` fails
`TestProjectContextReadsBothInstructionFiles` and
`TestProjectContextReadsOhgoLocalAlone`; anchoring the supplementary file at the
working directory instead of the project root fails
`TestProjectContextAnchorsOhgoLocalAtProjectRoot`; discarding the root file when
`.ohgo/AGENTS.md` exists fails the ordering assertion in
`TestProjectContextReadsBothInstructionFiles`.

Mutation checks: fast-pathing an incomplete project (ignoring `Identity.Complete`)
fails `TestNeedsInitWithIncompleteProject` and
`TestIncompleteProjectRecoveredWithoutChangingID`; re-minting the id whenever
metadata is supplied fails `TestEnsureWithPreservesIDAndCompletes`,
`TestMetadataChangeKeepsID`, and `TestIncompleteProjectRecoveredWithoutChangingID`.

### Existing tests that already defend these boundaries

- `project.TestIdentitySurvivesProjectMove` — project id survives rename/move.
- `session.TestStoreListByProjectScopesSessions` — project-scoped listing
  excludes other projects, keeps unidentified legacy rows.
- `state.TestDirIsUnderHome`, `state.TestDirReportsMissingHome` — machine state
  resolves under home and fails loudly without one.
- `catalog.TestCacheWithUnknownSchemaReadsAsAbsent` — a cache from a future
  schema is ignored, not decoded.
- `cmd/ohgo.TestMachineStateSurvivesProjectDeletion` — `rm -rf .ohgo`
  re-initialises the project while identity and session history survive.
- `startup` fast-path tests, `session` migration/persistence/replay, `config`
  malformed-config handling.

### Separation proven

```text
session memory  ≠ project memory   sessions.db has no knowledge table;
                                   project memory is AGENTS.md (human-authored)
project memory  ≠ graph            memory is durable human knowledge (seam);
                                   graph is derived structure; the ast snapshot
                                   is in-process and analysis/retrieval caches
                                   under ~/.ohgo/cache are disposable
graph           ≠ source authority source is authoritative; ast writes nothing,
                                   and the deferred graph.db is disposable
runtime state   ≠ durable state    TUI/loop run without a session store
```

### Repository gate

`gofmt -l .` empty, `go vet ./...`, `go build ./...`, `go test ./...`, and
`go test -race ./...` — all green. Real-CLI validation is run against an
isolated `HOME` and temporary Git projects (never the user's real `~/.ohgo`):

1. **Fresh project** — creates `<project>/.ohgo/project.yml` and
   `$HOME/.ohgo/sessions.db` only. No speculative directories, and `settings.json`
   stays absent: the worker is project-local.
2. **Second project** — distinct `project.yml` id; sessions shared physically,
   labelled by project. `project-a` records `worker = Alice`, `project-b` records
   `worker = Bob`, with no global name becoming authority for either.
3. **Restart + move** — the fast path prompts nothing and leaves `project.yml`
   byte-identical; moving the project preserves `id`, `name`, and `user.name`.
4. **Cancel** — EOF at the gate creates no `.ohgo/`, no project identity, and no
   global user-default mutation.
5. **`rm -rf proj-a/.ohgo` then run** — `project.yml` re-created with a fresh id
   and the worker re-established; `proj-b` untouched; session rows survive.
6. **Legacy global name** — an existing `settings.json` `identity.name` seeds the
   worker prompt only; the confirmed value lands in `project.yml` and the file is
   left unchanged.
7. **Delete the model cache** — `ohgo doctor` still reports the catalog and the
   session store; `cache/` stays absent until discovery refetches.
8. **Instruction hierarchy** — a project with both `<project>/AGENTS.md` and
   `<project>/.ohgo/AGENTS.md` submits the root instructions first and the
   OHGO-local instructions after it; with only one present, that one is read.

---

## Architectural Invariants

1. Global user defaults are machine/global state and only ever suggest a name;
   they are never the authority for a project worker identity.
2. Project identity (`id`), project name (`name`), and project worker identity
   (`user.name`) are project-local state. Changing name or worker never changes
   `id`; moving the project changes neither.
3. Session memory belongs to the session.
4. Project memory belongs to the project.
5. Graph data is derived code intelligence, not memory.
6. Source code remains the authority over graph-derived facts.
7. LLM output is never automatically authoritative persistent memory.
8. Promotion from session knowledge to project memory is explicit and
   provenance-preserving (`memory.Promote`).
9. Sessions remain physically global but logically project-scoped.
10. Runtime/TUI state is ephemeral.
11. Derived graph/cache state is rebuildable.
12. Deleting derived state must not destroy authoritative source or unrelated
    global state.
13. Project identity must not depend on the current filesystem path.
14. No persistent state may have multiple competing owners.
15. No speculative storage is introduced without a demonstrated lifecycle and
    consumer.
16. Project identity and project instructions are separate authorities:
    identity lives in `project.yml`, instructions in `AGENTS.md`; neither is
    written into the other.
17. Root `<project>/AGENTS.md` is the primary project instruction source and is
    read first; `<project>/.ohgo/AGENTS.md` is optional supplementary
    OHGO-local instruction, appended after it and never replacing it.
18. Project discovery is read-only; only an explicit initialization path (the
    interactive gate, the TUI wizard, or `ohgo run --init`) may create
    `<project>/.ohgo`.
19. Initialization requires explicit user commitment; a cancelled
    initialization leaves no partial project state.
20. A task identity is independent of the active session and execution role.
    Changing role never mints a new task.
21. `progress.json` is the single authoritative task checkpoint; `task.md` is a
    lossy projection and never outranks it. The checkpoint schema is version 9:
    a newer reader accepts older versions, and an older reader refuses a newer
    version rather than rewriting it without the fields it does not know.
    Version 4 adds the task's persistent execution contract. Version 5 adds the
    completion contract's required observation class and each verification
    record's observed class. Version 6 adds `COVERAGE` (a measured cycle whose
    sampled phases filled the viewport). Version 7 adds target identity to
    verification and diagnosis evidence and the contract's diagnosis
    requirement. Version 8 adds the reference artifact and enumerated candidate
    id to the durable binding and proof; a version-8 reader repairs and can
    strengthen a version-4/5/6 contract from its persisted objective. Version 9
    adds the `VISUAL` observation and class; an older reader would treat the
    unknown class as static, so an appearance requirement could be satisfied
    by a build. A version-9 reader reconciles an older contract from its
    persisted objective and leaves a result-only appearance request advisory. A
    version-1–3 checkpoint has no origin to recover, so its contract is derived
    conservatively from the restored role and reported as legacy provenance.
22. Verified facts require current, usable evidence. A hypothesis, a repeated
    assertion, an inconclusive result, or a model claim never becomes a fact by
    being recorded.
23. Role execution contexts are isolated by role, survive recovery, and never
    grant authority. A handoff record describes a transition and also never
    grants authority: only the workspace owner applies it. A proposal that was
    never approved is interrupted, never applied. An approved record is
    reconciled against the restored workspace: matching the target is applied
    without a switch, matching the source is interrupted, and any third role is
    a reported discrepancy that does not rewrite the recorded role.
24. The task timeline is a bounded index derived from recorded transitions, not a
    second transcript or a second source of truth. It references authoritative
    records by id, never copies their payloads, elides observation events before
    lifecycle boundaries, and reports a dropped-event gap instead of silently
    rewriting history.
25. Completion is proven only by the evaluator's verdict plus the task's
    recorded observations, and the requirement is explicit per contract kind:
    an answer for informational, a successful execution for execution, and an
    observed change plus a later verification for mutation. `COMPLETED` without
    a resolving proof projects as `COMPLETED_UNPROVEN`; invalidating, superseding,
    or materially contradicting the proof's evidence never rewrites the
    historical lifecycle record.
26. A completion transition is committed only when its checkpoint write
    succeeds. On failure the prior task state is restored, so an uncommitted
    proof or `COMPLETED` status is never published.
27. Recovery classification is derived on load, never persisted. It covers the
    live checkpoint and detached archives, includes a dropped completion proof,
    and names missing or repaired information. Corrupt archive files are
    recorded as diagnostics rather than silently skipped. Authority is never
    inferred from recovery, and a task that cannot progress without a human
    decision is reported as such.
28. Oversized prompt scratch is disposable. The full prompt is written to
    durable history first; closing, switching, exit, or the 24-hour sweep may
    delete every scratch file without changing what Up/Down or Ctrl+P/N recalls.
29. Session protection is a retention tag, not an access control. Automatic
    pruning must never consider a protected session; explicit human deletion
    still may.
30. Execution experience is advisory. It may name already-offered preferred
    tools and add bounded hints, but it can never reorder tool definitions,
    grant authority, bypass evidence, change completion, alter a budget, or
    write task state. A project record becomes global only through an explicit
    validated promotion.
31. A task-owned turn runs under the task's persisted authority, not the ambient
    session. `task.Task.TurnRole` derives the role from `ExecutionContract` and
    `activeRole`; the workspace owner applies it before the model is asked, and
    `Controller.Begin` refuses a live role the contract does not authorize. A
    new session's default workspace, a restored session, a different model, or
    an older checkpoint can therefore neither widen nor narrow an open task. An
    explicit per-turn workspace choice and a pending approved handoff are human
    decisions and win over the restore. A checkpoint whose recorded role the
    contract never authorized is repaired on load and reported as
    `RECONSTRUCTED`; the repair never widens the contract.

## Explicit Non-Goals

This slice did **not** build: `graph.db`, `memory.db`, embeddings, semantic
search, autonomous memory learning, agent memory agents, vector stores, a generic
repository abstraction, multiple storage backends, or any new global directory.
It did not redesign execution, providers, model selection, approval semantics,
the TUI, the `ast` searcher, or the SQLite layer.

The execution-experience layer is not project memory and not a second task
store. It records only verified path-selection lessons; it cannot create a
project fact, support a claim, or complete an objective.
