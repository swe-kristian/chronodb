# API reference

Write: `POST /api/v1/write` with `{"samples":[{"labels":{"__name__":"x","job":"api"},"value":1,"timestamp":1700000000}]}` or one JSON object per line. Query: `GET /api/v1/query?query=...&time=...`. Range: `GET /api/v1/query_range?query=...&start=...&end=...&step=...`. Series: `GET /api/v1/series?match[]=...`. Labels: `GET /api/v1/labels`. Label values: `GET /api/v1/label/<name>/values`. Status: `GET /api/v1/status`. Metrics: `GET /metrics`.

## Errors

Errors are returned as typed values or non-zero exit codes. See the source
for the exact error names and the README for the client-visible behavior.
