# Operations

## Build and install

```bash
go build ./...
```

## Run

```bash
./bin/chronodb serve --storage.path /tmp/chronodb --listen 127.0.0.1:8080
```

## Configuration

`--storage.path` sets the data directory. `--retention` sets how long blocks are kept. `--listen` sets the HTTP bind address. The server also accepts a JSON config file with the same fields as `internal/config`.

## Backup and recovery

Stop the server and copy the data directory, or take a filesystem snapshot that includes the WAL and blocks. The WAL checksums detect a torn copy. To restore, place the directory at `--storage.path` and start the server.

## Monitoring

`/api/v1/status` reports series, blocks, WAL bytes, samples in, deduped, out-of-order, and samples per second. `/metrics` exposes Prometheus-format counters and histograms.

## Troubleshooting

If queries return empty, check the query time range and the lookback delta. If ingest is slow, check the WAL flush interval and the disk. If the dashboard shows an error state, run the same query through the CLI to see the parser error.

## Upgrade

Stop the process, replace the binary, and restart. The on-disk format is
versioned; a newer build refuses an incompatible format rather than guessing.
