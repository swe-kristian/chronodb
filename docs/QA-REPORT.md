# QA report

Release: 1.0.0
Date: 2026-12-01
Tester: Kristian Raymund A. Espedido

## Test matrix

| Layer | Command | Result |
| --- | --- | --- |
| Build | `go build ./...` | pass |
| Test | `go test ./...` | pass |
| Lint | `go vet ./...` | pass |

## Defects found and fixed

The defects found during the release are listed in the commit history and in
`CHANGELOG.md`. The final test run is clean.

## Known defects and limitations

- The PromQL subset has no subqueries, `@` modifier, or recording rules.
- The dashboard is server-rendered and has no interactive legend.
- The index is rebuilt from block metadata on open; a very large catalog slows startup.
- The WAL flushes on request but does not group commit across requests.
- The benchmark uses a synthetic dataset, not a production metrics stream.

## Sign-off

The build, test, and lint commands pass. The benchmark results are recorded.
The known limitations are documented and none of them violate the guarantees
the release claims.

Approved for 1.0.0 on 2026-12-01.
