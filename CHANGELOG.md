# Changelog

All notable changes to chronodb are documented here. The format follows Keep a
Changelog 1.1 and the project uses Semantic Versioning.

## [1.0.0] - 2026-12-01

### Added

- Columnar chunks with Gorilla-style XOR value compression and delta-of-delta timestamps
- Inverted label index with exact and regex matchers
- PromQL subset: rate, irate, increase, sum, avg, min, max, count, by, without, arithmetic, comparison, topk, bottomk, absent, histogram_quantile
- HTTP API for write, instant query, range query, series, labels, label values, status, and metrics
- Server-rendered dashboard with query editor, SVG charts, table view, and ingest stats
- WAL with recovery, retention, block compaction, and per-tenant series limits
- CLI for serve, query, ingest, and local benchmark

### Known limitations

- The PromQL subset has no subqueries, `@` modifier, or recording rules.
- The dashboard is server-rendered and has no interactive legend.
- The index is rebuilt from block metadata on open; a very large catalog slows startup.
- The WAL flushes on request but does not group commit across requests.
- The benchmark uses a synthetic dataset, not a production metrics stream.
