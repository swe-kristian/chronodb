# Stories

Status is Done only when the named test passes.

## E1: Delivered behavior

### Story 1.1: Columnar chunks with Gorilla-style XOR value compression and delta-of-delta timestamps

As a user, I want columnar chunks with gorilla-style xor value compression and delta-of-delta timestamps so that the project delivers its promised
behavior.

Acceptance criteria:
- Given the feature's input, when it runs, then its output matches the
  documented contract.
- The named test in `docs/QA-REPORT.md` passes.

Tests: the test binary that covers this feature.

### Story 2.1: Inverted label index with exact and regex matchers

As a user, I want inverted label index with exact and regex matchers so that the project delivers its promised
behavior.

Acceptance criteria:
- Given the feature's input, when it runs, then its output matches the
  documented contract.
- The named test in `docs/QA-REPORT.md` passes.

Tests: the test binary that covers this feature.

### Story 3.1: PromQL subset: rate, irate, increase, sum, avg, min, max, count, by, without, arithmetic, comparison, topk, bottomk, absent, histogram_quantile

As a user, I want promql subset: rate, irate, increase, sum, avg, min, max, count, by, without, arithmetic, comparison, topk, bottomk, absent, histogram_quantile so that the project delivers its promised
behavior.

Acceptance criteria:
- Given the feature's input, when it runs, then its output matches the
  documented contract.
- The named test in `docs/QA-REPORT.md` passes.

Tests: the test binary that covers this feature.

### Story 4.1: HTTP API for write, instant query, range query, series, labels, label values, status, and metrics

As a user, I want http api for write, instant query, range query, series, labels, label values, status, and metrics so that the project delivers its promised
behavior.

Acceptance criteria:
- Given the feature's input, when it runs, then its output matches the
  documented contract.
- The named test in `docs/QA-REPORT.md` passes.

Tests: the test binary that covers this feature.

### Story 5.1: Server-rendered dashboard with query editor, SVG charts, table view, and ingest stats

As a user, I want server-rendered dashboard with query editor, svg charts, table view, and ingest stats so that the project delivers its promised
behavior.

Acceptance criteria:
- Given the feature's input, when it runs, then its output matches the
  documented contract.
- The named test in `docs/QA-REPORT.md` passes.

Tests: the test binary that covers this feature.

### Story 6.1: WAL with recovery, retention, block compaction, and per-tenant series limits

As a user, I want wal with recovery, retention, block compaction, and per-tenant series limits so that the project delivers its promised
behavior.

Acceptance criteria:
- Given the feature's input, when it runs, then its output matches the
  documented contract.
- The named test in `docs/QA-REPORT.md` passes.

Tests: the test binary that covers this feature.

### Story 7.1: CLI for serve, query, ingest, and local benchmark

As a user, I want cli for serve, query, ingest, and local benchmark so that the project delivers its promised
behavior.

Acceptance criteria:
- Given the feature's input, when it runs, then its output matches the
  documented contract.
- The named test in `docs/QA-REPORT.md` passes.

Tests: the test binary that covers this feature.


## E2: Verification

### Story 2.1: build and test
As a maintainer, I want one command that builds and one that tests.

Acceptance criteria:
- `go build ./...` succeeds.
- `go test ./...` succeeds.

### Story 2.2: benchmark
As a maintainer, I want a reproducible benchmark.

Acceptance criteria:
- The benchmark command in `docs/BENCHMARKS.md` runs.
- The result is recorded with the environment.
