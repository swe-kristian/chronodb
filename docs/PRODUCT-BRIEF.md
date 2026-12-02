# Product brief: chronodb

## Problem

Metrics pipelines need a store that accepts millions of samples per second and answers aggregation queries over billions of rows without a separate query cluster. chronodb keeps the columnar chunk format, the inverted index, and the query engine in one small Go codebase so the trade-offs are visible.

## Target users

- SREs who want a small, readable metrics store.
- Engineers building an observability stack on their own hardware.
- Students learning columnar compression and PromQL evaluation.

## Jobs to be done

- Ingest batches of samples over HTTP.
- Answer rate and aggregation queries over a time range.
- Keep disk usage bounded with retention and compaction.
- Inspect ingest health and query results in a dashboard.

## Scope

Columnar chunks, Gorilla compression, an inverted label index, a PromQL subset, an HTTP API, a dashboard, a WAL, retention, compaction, and a CLI.

## Non-goals

Distributed querying, long-term object storage, recording rules, alerting, and a full PromQL implementation.

## Success metrics

- Ingest at least 1M samples/sec on two cores.
- Answer a rate aggregation over 1M samples in under 10ms.
- Compress typical metrics below 12 bytes per sample.
- Pass all unit, integration, and race tests.

## Assumptions

- The dataset fits on one machine's disk.
- Queries are analytical, not high-concurrency OLTP.
- The HTTP API is behind a trusted network.

## Risks

- A regex matcher that selects most series degrades to a scan.
- Compaction can merge more blocks than necessary.
- The dashboard has no authentication.

## Release criteria for 1.0.0

All stories in `docs/STORIES.md` are Done with a passing test. The build,
test, and lint commands in the README pass. The benchmark results are recorded
with the environment. The known limitations are documented.
