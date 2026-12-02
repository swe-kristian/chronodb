# Architecture decision records

## ADR-0001: Gorilla-style compression

Status: accepted for 1.0.0.

Context. Metrics values repeat and change slowly. A general compression library would add dependencies and latency.

Decision. Encode timestamps with delta-of-delta and values with XOR, using the leading-zero and trailing-zero window from Gorilla.

Consequences. The codec is fast and compact for typical metrics. Random or noisy values compress less well. The bit stream is custom and must be fuzzed.

## ADR-0002: Inverted label index

Status: accepted for 1.0.0.

Context. PromQL selects series by label matchers. A scan over every series is too slow at millions of series.

Decision. Build an inverted index from label name/value to postings lists, with exact and regex matchers.

Consequences. Selection is fast for selective matchers. A regex that matches most values degenerates to a scan. The index is rebuilt from block metadata on open.

## ADR-0003: PromQL subset

Status: accepted for 1.0.0.

Context. A full PromQL implementation is a large parser and evaluator. The dashboard and common alerts need a subset.

Decision. Implement the lexer, parser, and evaluator for the functions listed in the README, with by/without grouping and vector matching.

Consequences. Common queries work. Unsupported operators and functions return a clear error. The parser is tested with golden cases and fuzzing.

## ADR-0004: Immutable blocks and compaction

Status: accepted for 1.0.0.

Context. The head must be flushed to disk without blocking ingest. Old blocks must be merged to bound the file count.

Decision. Write immutable columnar blocks on a timer, merge blocks inside the same two-hour window, and remove blocks older than retention.

Consequences. Ingest stays append-only. A failed compaction leaves the source blocks. The compaction policy is simple and may merge more than necessary.

## ADR-0005: Server-rendered dashboard

Status: accepted for 1.0.0.

Context. The dashboard must work without a frontend build step and must not add a CDN dependency.

Decision. Render HTML on the server with inline CSS and SVG charts, and use a small amount of vanilla JavaScript for the query form.

Consequences. The dashboard is one binary and has no external assets. Rich interactions are limited compared with a SPA.

## ADR-0006: WAL and retention

Status: accepted for 1.0.0.

Context. Acknowledged samples must survive a crash. Retention must bound disk usage without dropping recent data.

Decision. Write every sample to a WAL, flush on request, and remove blocks whose max time is older than retention.

Consequences. A crash loses at most the unflushed tail. Retention is evaluated after each flush and once a minute.
