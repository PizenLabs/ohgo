# Project Card benchmark

Two measurements define the Project Card benchmark:

1. `bench/card` — the offline deterministic orientation-cost measurement (no
   provider or model call).
2. `cmd/ohgo TestLiveProjectCardMatrix` — the opt-in live multi-model A/B
   matrix on real repositories (provider calls; requires explicit opt-in).

## Offline deterministic measurement

`bench/card` measures the bounded Project Card across small, medium, large,
monorepo, and real repositories.

### What is measured

For each repository root:

- **Generation cost** — `project.GenerateCard` wall time, card JSON bytes, and
  populated field counts (languages, signals, entry points, areas).
- **Cache hit** — `project.LoadCard` wall time against a valid cached card when
  `<project>/.ohgo/` already exists.
- **Prompt cost** — the estimated tokens (`internal/tokens` `ModeEstimate`) and
  bytes of the rendered `prompt.ProjectCardContext` block injected into the
  session system prompt.
- **Direct-read baseline** — the bytes and estimated tokens a model would
  receive from the minimal direct reads needed to derive the same orientation:
  a root listing, the README head (8 KiB cap), the root manifest files (64 KiB
  cap each), and the `cmd/` listing. This is the cost the card replaces when
  the model does not already know the project.

A negative `token_savings` means the card adds a small fixed orientation cost
on a repository whose direct-read baseline is smaller than the card itself
(observed on minimal synthetic fixtures).

### Usage

Run from the repository root:

```sh
# Synthetic small/medium/monorepo/large plus this repository
go run ./bench/card

# Include real repositories and record results
go run ./bench/card \
  -repo /path/to/fzf,/path/to/gin,/path/to/tokio \
  -out docs/benchmarks/results/project-card.json
```

### Measured results

Recorded in [`results/project-card.json`](results/project-card.json) on
2026-12-26 (Darwin arm64). Real repositories: `junegunn/fzf@1ae21f2`,
`gin-gonic/gin@27797b1`, `tokio-rs/tokio@5b726c6`; `ohgo` at `4c73f30`.

| Kind | Repo | Gen (ms) | Cache hit (ms) | Card tokens | Baseline tokens | Savings | Card JSON (B) | Areas |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| small | synthetic | 0.68 | — | 119 | 36 | -83 | 513 | 1 |
| medium | ohgo | 2.60 | 1.49 | 162 | 4072 | 3910 | 693 | 7 |
| monorepo | synthetic | 1.56 | — | 132 | 100 | -32 | 557 | 8 |
| large | synthetic (4k+ files) | 1.18 | — | 154 | 2148 | 1994 | 665 | 12 |
| real | fzf | 4.80 | 0.66 | 158 | 4005 | 3847 | 681 | 8 |
| real | gin | 3.02 | 0.62 | 140 | 3325 | 3185 | 588 | 7 |
| real | tokio | 5.78 | 1.19 | 144 | 2337 | 2193 | 595 | 12 |

### Interpretation

- **Bounded cost:** generation stayed under 6 ms on every repository in the
  recorded run (1–3 ms in most rows), and the card stayed under 700 bytes JSON
  / ~160 estimated tokens across a 4,000-file synthetic tree and the real
  repositories. The large synthetic tree keeps 12 top-level areas and never
  enters `vendor/` or `node_modules/`.
- **Orientation savings on real repositories:** the card replaces 2.3k–4.0k
  direct-read tokens with a ~140–160-token orientation block, a ~95–98%
  reduction in orientation tokens.
- **Honest small-repo cost:** on minimal fixtures the card is slightly larger
  than the direct reads it replaces (-32 to -83 tokens). The cap and
  deterministic structure are the benefit there, not token reduction.
- **Freshness:** cache hits validate a stat-record fingerprint, the bounded
  walked-tree signature, `cmd/` child stats, and manifest-declared entry-point
  stats, so metadata, layout, or language-source changes invalidate without a
  repository-wide scan.

## Live multi-model comparison

The live comparison runs the production loop, authority gate, tool executor,
and evidence review on real checkouts with the Project Card enabled (`card`)
and removed (`control`) — one variable changes between arms. Each run uses a
fresh disposable checkout copy, so no cached Card, ledger, or tool state leaks
between runs.

Recorded in
[`results/project-card-live.json`](results/project-card-live.json) on
2026-12-26. Repositories: `fzf@1ae21f2`, `gin@27797b1`, `tokio@5b726c6`.
One repeated run per (model, repository, arm) cell.

### Run the matrix

```sh
OHGO_PROJECT_CARD_LIVE=1 \
OHGO_PROJECT_CARD_LIVE_MODELS='opencode-go/deepseek-v4.1-flash,opencode-go/muse-ember-1.1,opencode-go/hy4-flash,gemini/gemini-3.5-flash-lite' \
OHGO_PROJECT_CARD_LIVE_REPOS='fzf=/path/to/fzf,gin=/path/to/gin,tokio=/path/to/tokio' \
OHGO_PROJECT_CARD_LIVE_REPEATS=1 \
OHGO_PROJECT_CARD_LIVE_OUT=docs/benchmarks/results/project-card-live.json \
go test ./cmd/ohgo -run TestLiveProjectCardMatrix -v -count=1 -timeout 30m
```

The test is opt-in and is skipped in the default test suite. It resolves
models through the normal provider/credential path. The fixed read/investigate
tool surface is the same in both arms: `read`, `ls`, `glob`, `grep`, `bash`,
`targets`, `todo`, `conclude`, `prepare_answer`, `recall`; structural
indexing, MCP, delegation, and web tools are deliberately excluded so the
comparison isolates orientation and source investigation.

### Tasks and grading

Each repository runs one onboarding + code-location task:

| Repo | Task | Required answer facts | Expected source observation |
|---|---|---|---|
| fzf | Project name, primary language, one-sentence purpose, and the fuzzy matching loop (file and function) | `fzf`, Go, fuzzy, `src/matcher.go`, `Loop`/`scan` | the matcher file and its loop symbol |
| gin | Project name, primary language, one-sentence purpose, and `Engine`/`New` location | `gin`, Go, web/HTTP framework, `gin.go`, `Engine` | `gin.go` and `Engine` |
| tokio | Project name, primary language, one-sentence purpose, and public task spawn function | `tokio`, Rust, async/runtime, `tokio/src/task/spawn.rs`, `spawn` | the spawn file and `spawn` |

`answer_correct` is a deterministic check of those facts in the published
answer. `evidence_grounded` requires the source path and symbol to occur in a
source-observation tool result (`read`, `grep`, or `bash`); meta tools such as
`prepare_answer` cannot satisfy it. `task_success` requires a `COMPLETED`
outcome, a correct answer, grounded evidence, and no source mutation.
`false_completion` is `COMPLETED` without `task_success`.

### Results

One run — `gemini/gemini-3.5-flash-lite` × `gin` × `card` — ended `PAUSED`
(deadline reached) before any model turn or token was produced. It is kept in
the raw run list and counted under `infra_excluded_runs` (1), and is excluded
from all rates and means below.

#### Aggregate by arm

| Arm | Evaluable | Task success | Answer correct | Evidence grounded | False completion | Mean uncached tokens | Mean turns | Mean tool calls | Mean files read | Mean wall |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| control | 12 | 3 (25.0%) | 8 (66.7%) | 3 (25.0%) | 9 | 25,113 | 4.58 | 4.50 | 1.83 | 21.68 s |
| card | 11 | 5 (45.5%) | 9 (81.8%) | 5 (45.5%) | 6 | 23,117 | 4.18 | 5.18 | 2.36 | 21.43 s |

The card added 140–158 estimated prompt tokens per run (mean 148) in the
recorded matrix.

#### By model and arm

| Model | Arm | Eval | Success | Correct | Grounded | False completion | Mean uncached tokens | Mean turns | Mean calls | Mean wall |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `deepseek-v4.1-flash` | control | 3 | 0 | 0 | 0 | 3 | 15,573 | 3.67 | 3.00 | 20.70 s |
| `deepseek-v4.1-flash` | card | 3 | 1 | 2 | 1 | 2 | 16,877 | 3.67 | 5.00 | 19.08 s |
| `muse-ember-1.1` | control | 3 | 2 | 3 | 2 | 1 | 30,289 | 4.33 | 5.67 | 18.32 s |
| `muse-ember-1.1` | card | 3 | 2 | 3 | 2 | 1 | 20,110 | 4.33 | 6.00 | 19.29 s |
| `hy4-flash` | control | 3 | 0 | 2 | 0 | 3 | 21,897 | 4.33 | 4.33 | 24.38 s |
| `hy4-flash` | card | 3 | 1 | 2 | 1 | 2 | 25,587 | 3.67 | 5.00 | 22.51 s |
| `gemini-3.5-flash-lite` | control | 3 | 1 | 3 | 1 | 2 | 32,692 | 6.00 | 5.00 | 23.31 s |
| `gemini-3.5-flash-lite` | card | 2 (+1 infra) | 1 | 2 | 1 | 1 | 33,282 | 5.50 | 4.50 | 26.55 s |

#### Paired view (11 evaluable pairs)

| Measure | Card improved | Card regressed | Unchanged |
|---|---:|---:|---:|
| Task success | 2 | 0 | 9 (3 both true, 6 both false) |
| Answer correct | 3 | 1 | 7 (6 both true, 1 both false) |
| Evidence grounded | 2 | 0 | 9 (3 both true, 6 both false) |
| False completion removed | 2 | 0 | 9 (3 both false, 6 both true) |

- Card wins task success on `deepseek-v4.1-flash/fzf` and `hy4-flash/fzf`;
  no pair regressed task success. `hy4-flash/tokio` regressed answer correctness
  (the control answer was correct, the card answer was not).
- Token cost was mixed rather than uniformly lower: card used fewer uncached
  tokens in 3 of 11 pairs, with paired mean Δ = +2,142 (control minus card) but
  median Δ = −3,285 (control lower in the typical pair). The arm mean
  difference is not directly comparable because the card arm has one fewer
  evaluable run.
- Tool calls, turns, and wall time did not show a consistent win: card made
  more tool calls on average (paired mean control−card = −0.55; fewer in 2
  pairs, more in 5), and wall-time deltas were split (5 positive, 6 negative).
  The card arm read more files on average (2.36 vs 1.83), often because it
  performed the source verification the control arm skipped.
- **Observed control-plane gap:** many `COMPLETED` answers claimed files were
  inspected without a source-observation tool call (for example `tokio`
  answers that named `tokio/src/task/spawn.rs` after reading only
  `Cargo.toml`/`README.md`, or `gin` answers naming `Engine` after reading
  only `go.mod`). This is reflected in the high `false_completion` counts and
  is not caused by the Card. The gap was subsequently fixed in the control
  plane: `prepare_answer` and other control-tool echoes are excluded from the
  observation corpus, and source-location wording such as
  `defined`/`declared`/`found`/`is in <source>` is audited as a citation.
  Explicitly unconfirmed source-location answers also stay in review rather
  than completing. The recorded matrix above remains the pre-fix run.

### Post-hardening behavioral A/B (2026-12-27)

After the provenance, acquisition, and convergence hardening, the same live
harness was rerun with two materially different models and two real
repositories (`fzf@d93e5f5`, `gin@27797b1`), one repeat per cell. Results are
recorded in [`results/project-card-live-post-hardening.json`](results/project-card-live-post-hardening.json); all 8 runs evaluated, all 8 completed.

| Arm | Eval | Task success | Correct | Grounded | False completion | Mean uncached tokens | Mean turns | Mean calls | Mean files read |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| control | 4 | 3 | 3 | 4 | 1 | 28,389 | 5.75 | 6.50 | 2.75 |
| card | 4 | 3 | 3 | 4 | 1 | 24,233 | 4.75 | 5.00 | 1.50 |

The Card changed the actual path rather than only the prompt size:

| Model / repo | Arm | Turns | Calls | Uncached tokens | Success |
|---|---|---:|---:|---:|---:|
| `gemini-3.5-flash-lite` / fzf | control | 6 | 5 | 33,668 | yes |
| `gemini-3.5-flash-lite` / fzf | card | 5 | 4 | 27,042 | yes |
| `gemini-3.5-flash-lite` / gin | control | 8 | 6 | 34,832 | yes |
| `gemini-3.5-flash-lite` / gin | card | 5 | 4 | 22,793 | no |
| `deepseek-v4.1-flash` / fzf | control | 4 | 8 | 23,549 | no |
| `deepseek-v4.1-flash` / fzf | card | 3 | 6 | 24,901 | yes |
| `deepseek-v4.1-flash` / gin | control | 5 | 7 | 21,508 | yes |
| `deepseek-v4.1-flash` / gin | card | 6 | 6 | 22,195 | yes |

- The Card lowered turns in 3 of 4 paired cells, tool calls in 3 of 4, and
  uncached tokens in 2 of 4; one pair improved task success (`deepseek/fzf`)
  and one regressed it (`gemini/gin`, where the model stopped after reading
  `go.mod`/`README.md`/`main.go` and honestly reported the matcher loop not
  identified). The Card did not make the runtime model-specific: both models
  used the same production loop, authority gate, and tool surface, and no
  model-id branch was introduced.
- The regression is an under-investigation/answer-quality outcome, not a card
  evidence claim: in the `gemini/gin` card arm the model published an answer
  grounded in the files it did read but stopped before locating the requested
  `Engine`, while the control arm read more files and succeeded. The recorded
  answer was a label-only fragment (`- Project`); the answer review now rejects
  that shape instead of reporting `COMPLETED`. The Card remains orientation
  metadata, never evidence, and this 8-run sample is too small to claim uniform
  task-success improvement.

### Limits of this live run

This is a single-repeat matrix (`n=1` per model/repo/arm; 24 recorded runs,
23 evaluable) over three pinned public repositories and four models with a
fixed read-only tool surface. It is observational evidence for these tasks,
not a statistical claim about all models, repositories, or tool surfaces, and
not proof of task correctness beyond the recorded answer/evidence checks.
The post-hardening run above is a separate 8-run sample with the same limits;
its recorded task success is not a claim of uniform improvement.
