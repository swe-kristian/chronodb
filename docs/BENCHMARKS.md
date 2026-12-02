# Benchmarks

## Environment

| Item | Value |
| --- | --- |
| CPU | 2 cores, x86-64 |
| RAM | 4 GB |
| Kernel | Linux 5.10.134 |
| OS | Debian container |
| Toolchain | Go 1.23.4 |

The machine is a shared sandbox. Absolute numbers are for comparing this
project with itself and with the baseline on the same box.

## Results

| Benchmark | Result |
| --- | --- |
| Ingest, 500 series, 1M samples | 1,701,587 samples/sec |
| Rate aggregation over 1M samples | p50 2.80 ms, p95 3.01 ms |
| Compressed block size | 9.05 bytes/sample |
| Small rate aggregation over 2k samples | p50 0.52 ms |

## Method

The local benchmark command writes 1,000,000 samples across 500 series, then runs `sum(rate(bench_requests_total[5m]))` 20 times and reports p50 and p95. It also reports the compressed block size per sample.

## Reproduction

```bash
go run ./cmd/chronodb bench local --storage.path /tmp/chronodb-bench --series 500 --samples 1000000 --procs 2
```

## Caveats

- The sandbox has 2 cores and shared I/O. Absolute numbers are not capacity
  planning.
- The benchmark uses the default configuration unless stated.
- External comparisons are noted when they were run; otherwise the gap is
  stated in the limitations.
