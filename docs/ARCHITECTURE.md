# Architecture

## Context

Samples enter through the HTTP write handler or the ingest CLI. Each sample is appended to a per-series in-memory chunk and to the WAL. The head is flushed to an immutable columnar block on a timer; blocks are compacted and old blocks are removed by retention. The inverted index maps label matchers to series references. The query engine parses PromQL, resolves selectors through the index, reads chunks from memory or mmap, and evaluates functions and aggregations. The dashboard is server-rendered HTML with inline SVG and no external frontend framework.

## Components

`internal/encoding` holds the chunk codec. `internal/bstream` is the bit stream. `internal/index` is the inverted label index. `internal/labels` is the label model. `internal/storage` owns the head, WAL, blocks, retention, and compaction. `internal/query` is the PromQL lexer, parser, evaluator, and functions. `internal/httpapi` is the HTTP API and dashboard. `cmd/chronodb` is the CLI.

## Data flow

Write: HTTP or CLI -> parse labels -> series lookup -> WAL append -> chunk append. Read: PromQL -> parse -> index matchers -> series refs -> block/chunk scan -> vector math -> JSON or dashboard.

## Consistency and failure model

A sample acknowledged by the write handler is in the WAL and in the head. A crash recovers the WAL and replays it into the head. Duplicates at the same timestamp keep the first value and are counted. Out-of-order samples are rejected. Blocks are immutable once written; a failed compaction leaves the source blocks in place.

## Security

The HTTP API has no authentication in 1.0.0. Bind it to a private interface or put it behind a trusted proxy. The data directory contains the WAL and blocks in plaintext; protect it with filesystem permissions.

## Performance model

Ingest is bounded by the WAL append and the per-series lock. Queries are bounded by the number of series selected and the chunks scanned. The benchmark at 500 series and 1M samples reaches about 1.7M samples/sec on two cores and answers a rate aggregation over 1M samples in about 2.8ms p50.

## ADR index

- ADR-0001: Gorilla-style chunk compression
- ADR-0002: inverted label index
- ADR-0003: PromQL subset and parser
- ADR-0004: immutable blocks and compaction
- ADR-0005: server-rendered dashboard
- ADR-0006: WAL and retention policy
