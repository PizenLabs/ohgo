# Real-task benchmark harness

`bench/realtasks` measures representative repository tasks without requiring a
provider key or network access. Task definitions live as data in
`bench/realtasks/tasks.json` (embedded in the binary; pass `--tasks` to use an
alternate file). Each task names real repository targets and an argv
verification command. Missing verification infrastructure is its own task
class and outcome, never a logic failure.

## Usage

Run from the repository root:

```sh
# Validate the task set and target paths; execute nothing.
go run ./bench/realtasks --dry-run

# Run deterministic local verification and write a measured baseline.
go run ./bench/realtasks --static
# writes docs/benchmarks/results/realtasks-static.json

# Aggregate an opted-in live run's recorded results.
go run ./bench/realtasks --results path/to/recorded-results.json \
  --out docs/benchmarks/results/realtasks-recorded.json
```

`--static` accepts `--repo`, `--tasks`, `--out`, and `--timeout`. It executes
each task's `verify_command` directly (no shell) in the repository root, records
the exit status and wall-clock verify time, and probes declared `command`,
`env`, and `path` infrastructure requirements first. A task whose required
infrastructure is absent is reported as `MISSING_INFRA` and is not executed.
`--dry-run` and the package tests are offline and require no credentials.

## Measurements and provenance

The harness distinguishes two artifacts:

- **measured static** (`measurement: "measured"`, `source: "local-static"`):
  local verifier results from `--static`. It records static pass/fail,
  missing-infrastructure count, and verify time in milliseconds. It makes no
  claim about model completion.
- **recorded live** (`measurement: "recorded"`): aggregation of result records
  produced by an opted-in live agent run. Live execution is not part of
  `go test` or the default harness mode, and this repository contains no
  fabricated live records.

The current committed baseline is
`docs/benchmarks/results/realtasks-static.json`, generated from an actual
`--static` run against this checkout. Its `task_set_hash` identifies the task
definition set it measured.

### Recorded result schema

A recorded file has `schema_version: 1`, optional provenance (`model`,
`provider`, `repository`, `repository_revision`, `recorded_at`), and one record
per task in `results`:

```json
{
  "schema_version": 1,
  "measurement": "recorded",
  "model": "pinned-model-id",
  "provider": "provider",
  "results": [
    {
      "task_id": "go-experience-demotion",
      "class": "go-library",
      "outcome": "NEEDS_REVIEW",
      "review_valid": true,
      "repair_turns": 2,
      "uncached_tokens": 1840,
      "verify_time_ms": 320,
      "true_defect_present": true
    }
  ]
}
```

Outcomes are `COMPLETED`, `NEEDS_REVIEW`, `FAILED`, or `MISSING_INFRA`.
`review_valid` is meaningful only for `NEEDS_REVIEW`; a `NEEDS_REVIEW` record
with `review_valid: false` is counted as excluded and enters no denominator.
`uncached_tokens` is provider input not served from prompt cache plus provider
output tokens. One record per task is required per file; use separate files for
different models, arms, or repeats.

## Metric definitions

All rates and means are computed over **evaluable** records: non-missing
infrastructure records, excluding invalid `NEEDS_REVIEW` reviews.

- `completed_rate`: `COMPLETED / evaluable`.
- `valid_needs_review_rate`: valid `NEEDS_REVIEW / evaluable`; invalid reviews
  are excluded and counted in `invalid_needs_review_excluded`.
- `failed_rate`: `FAILED / evaluable`.
- `repair_turns`: total, mean per evaluable task, and maximum.
- `uncached_tokens`: total, mean per evaluable task, and maximum. The per-task
  list is emitted under `tasks`.
- `verify_time_ms`: total, mean per evaluable task, and maximum measured
  verification time.
- `true_defect_detection.rate`: among evaluable tasks whose ground truth has
  `true_defect_present: true`, the fraction whose outcome is a valid
  `NEEDS_REVIEW`. A `COMPLETED` outcome on a defect task counts as missed.
- `missing_infrastructure`: count, per-class counts, and task IDs. These records
  are excluded from every logic rate and quality aggregate above.
