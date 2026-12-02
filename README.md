# chronodb

chronodb is a columnar time-series database with Gorilla-style compression, an inverted label index, and a PromQL-subset query engine.

Version 1.0.0. Author: Kristian Raymund A. Espedido. License: Apache-2.0.

## Why it exists

Metrics pipelines need a store that accepts millions of samples per second and answers aggregation queries over billions of rows without a separate query cluster. chronodb keeps the columnar chunk format, the inverted index, and the query engine in one small Go codebase so the trade-offs are visible.

## Quick start

```bash
go build -o bin/chronodb ./cmd/chronodb
./bin/chronodb serve --storage.path /tmp/chronodb --listen 127.0.0.1:8080
# in another terminal
./bin/chronodb ingest --url http://127.0.0.1:8080 --series 50 --samples 240
./bin/chronodb query --url http://127.0.0.1:8080 --query 'sum(rate(http_requests_total[5m]))'
```

The dashboard is served at `http://127.0.0.1:8080/`. The write API accepts Prometheus-style JSON at `/api/v1/write`; the query API is at `/api/v1/query` and `/api/v1/query_range`.

## What is implemented

- Columnar chunks with Gorilla-style XOR value compression and delta-of-delta timestamps
- Inverted label index with exact and regex matchers
- PromQL subset: rate, irate, increase, sum, avg, min, max, count, by, without, arithmetic, comparison, topk, bottomk, absent, histogram_quantile
- HTTP API for write, instant query, range query, series, labels, label values, status, and metrics
- Server-rendered dashboard with query editor, SVG charts, table view, and ingest stats
- WAL with recovery, retention, block compaction, and per-tenant series limits
- CLI for serve, query, ingest, and local benchmark

## How it works

Samples enter through the HTTP write handler or the ingest CLI. Each sample is appended to a per-series in-memory chunk and to the WAL. The head is flushed to an immutable columnar block on a timer; blocks are compacted and old blocks are removed by retention. The inverted index maps label matchers to series references. The query engine parses PromQL, resolves selectors through the index, reads chunks from memory or mmap, and evaluates functions and aggregations. The dashboard is server-rendered HTML with inline SVG and no external frontend framework.

## Measured results

All numbers were measured on the sandbox used to build this release: 2 CPU
cores, 4 GB RAM, Linux 5.10. Raw output and the method are in
`docs/BENCHMARKS.md`.

| Benchmark | Result |
| --- | --- |
| Ingest, 500 series, 1M samples | 1,701,587 samples/sec |
| Rate aggregation over 1M samples | p50 2.80 ms, p95 3.01 ms |
| Compressed block size | 9.05 bytes/sample |
| Small rate aggregation over 2k samples | p50 0.52 ms |

## Project layout

```
cmd/chronodb/      CLI
internal/encoding/   chunk codec
internal/bstream/    bit stream
internal/index/      inverted label index
internal/labels/     label model
internal/storage/    head, WAL, blocks, retention
internal/query/      PromQL parser and evaluator
internal/httpapi/     HTTP API and dashboard
bench/               benchmark helpers
```

## Development

```bash
go build ./...
go test ./...
```

## Known limitations

- The PromQL subset has no subqueries, `@` modifier, or recording rules.
- The dashboard is server-rendered and has no interactive legend.
- The index is rebuilt from block metadata on open; a very large catalog slows startup.
- The WAL flushes on request but does not group commit across requests.
- The benchmark uses a synthetic dataset, not a production metrics stream.

## License

Apache-2.0. See `LICENSE`. Third-party notices are in `NOTICE` and
`THIRD_PARTY.md`. The project is maintained by Kristian Raymund A. Espedido.
