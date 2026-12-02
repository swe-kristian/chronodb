// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/swe-kristian/chronodb/internal/config"
	"github.com/swe-kristian/chronodb/internal/query"
	"github.com/swe-kristian/chronodb/internal/storage"
)

func newTestServer(t *testing.T, mutate func(*config.Config)) (*httptest.Server, *storage.Storage) {
	t.Helper()
	cfg := config.Default()
	cfg.StoragePath = t.TempDir()
	cfg.FlushInterval = config.Duration(time.Hour)
	if mutate != nil {
		mutate(&cfg)
	}
	st, err := storage.Open(context.Background(), cfg.StorageConfig(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng := query.NewEngine(st, cfg.LookbackDelta.D(), cfg.MaxSamplesPerQuery)
	srv := httptest.NewServer(New(cfg, st, eng, slog.New(slog.NewTextHandler(io.Discard, nil)), "test").Handler())
	t.Cleanup(srv.Close)
	return srv, st
}

func do(t *testing.T, method, url, body string) (int, string, http.Header) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		if strings.HasPrefix(strings.TrimSpace(body), "{") || strings.HasPrefix(strings.TrimSpace(body), "[") {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode >= 400 {
		t.Logf("request %s %s -> %d %s", method, url, resp.StatusCode, string(b))
	}
	return resp.StatusCode, string(b), resp.Header
}

func decode(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("bad json %q: %v", body, err)
	}
	return m
}

func matrixValues(t *testing.T, body string) map[string][]float64 {
	t.Helper()
	m := decode(t, body)
	data := m["data"].(map[string]any)
	if data["resultType"] != "matrix" {
		t.Fatalf("resultType %v", data["resultType"])
	}
	out := map[string][]float64{}
	for _, r := range data["result"].([]any) {
		row := r.(map[string]any)
		var vals []float64
		for _, v := range row["values"].([]any) {
			pair := v.([]any)
			vals = append(vals, parseFloat(pair[1].(string)))
		}
		out[row["metric"].(map[string]any)["job"].(string)] = vals
	}
	return out
}

func parseFloat(s string) float64 {
	var f float64
	json.Unmarshal([]byte(s), &f)
	return f
}

func writeBatch(t *testing.T, srv *httptest.Server, batch string) (int, string) {
	code, body, _ := do(t, "POST", srv.URL+"/api/v1/write", batch)
	return code, body
}

const sampleBatch = `{"samples":[{"labels":{"__name__":"http_requests_total","job":"api"},"value":1,"timestamp":1700000000},{"labels":{"__name__":"http_requests_total","job":"api"},"value":2,"timestamp":1700000060},{"labels":{"__name__":"http_requests_total","job":"web"},"value":10,"timestamp":1700000000},{"labels":{"__name__":"http_requests_total","job":"web"},"value":20,"timestamp":1700000060}]}`

func TestWriteQueryRangeAndInstant(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	code, body := writeBatch(t, srv, sampleBatch)
	if code != 200 || decode(t, body)["status"] != "success" {
		t.Fatalf("write %d %s", code, body)
	}
	if data := decode(t, body)["data"].(map[string]any); data["ingested"].(float64) != 4 {
		t.Fatalf("counts %v", data)
	}
	q := srv.URL + "/api/v1/query_range?query=" + urlQuery("rate(http_requests_total[2m])") + "&start=1700000000&end=1700000060&step=60"
	code, body, _ = do(t, "GET", q, "")
	if code != 200 {
		t.Fatalf("query_range %d %s", code, body)
	}
	vals := matrixValues(t, body)
	if len(vals["api"]) != 1 || len(vals["web"]) != 1 {
		t.Fatalf("matrix %v", vals)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/query?query="+urlQuery("sum by (job) (http_requests_total)")+"&time=1700000060", "")
	m := decode(t, body)
	if code != 200 || m["status"] != "success" {
		t.Fatalf("query %d %s", code, body)
	}
	res := m["data"].(map[string]any)["result"].([]any)
	if len(res) != 2 {
		t.Fatalf("vector %v", res)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/query?query="+urlQuery("1+1"), "")
	if !strings.Contains(body, `"resultType":"scalar"`) || !strings.Contains(body, `"2"`) {
		t.Fatalf("scalar %s", body)
	}
	code, body, _ = do(t, "POST", srv.URL+"/api/v1/query_range", "query="+urlQuery("http_requests_total")+"&start=1700000000&end=1700000060&step=60")
	if code != 200 {
		t.Fatalf("form query_range %d %s", code, body)
	}
}

func urlQuery(s string) string {
	return url.QueryEscape(s)
}

func TestWriteJSONLinesAndValidation(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	code, body := writeBatch(t, srv, "{\"labels\":{\"__name__\":\"x\"},\"value\":1,\"timestamp\":1700000000}\n{\"labels\":{\"__name__\":\"y\"},\"value\":2}")
	if code != 200 {
		t.Fatalf("jsonl %d %s", code, body)
	}
	code, body, _ = do(t, "POST", srv.URL+"/api/v1/write", `{"samples":[{"labels":{"job":"x"},"value":1}]}`)
	if code != 400 || !strings.Contains(body, "__name__") {
		t.Fatalf("missing name %d %s", code, body)
	}
	code, body, _ = do(t, "POST", srv.URL+"/api/v1/write", ``)
	if code != 400 {
		t.Fatalf("empty body %d %s", code, body)
	}
	code, body, _ = do(t, "POST", srv.URL+"/api/v1/write", `not json`)
	if code != 400 {
		t.Fatalf("bad json %d %s", code, body)
	}
	code, body, _ = do(t, "POST", srv.URL+"/api/v1/write", `{"samples":[{"labels":{"__name__":"x","bad name":"v"},"value":1}]}`)
	if code != 400 {
		t.Fatalf("bad label name %d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/write", "")
	if code != 405 {
		t.Fatalf("GET write %d", code)
	}
	code, body, _ = do(t, "POST", srv.URL+"/api/v1/write", sampleBatch[:200]+`],"labels":{"__name__":"x"},"value":1}`)
	if code == 200 {
		t.Fatalf("truncated json should fail: %s", body)
	}
}

func TestDedupAndOutOfOrderCounts(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	one := func(v float64, ts int) string {
		return `{"samples":[{"labels":{"__name__":"m"},"value":` + itoa(v) + `,"timestamp":` + itoa(float64(ts)) + `}]}`
	}
	writeBatch(t, srv, one(1, 1000))
	_, body := writeBatch(t, srv, one(2, 1000))
	if d := decode(t, body)["data"].(map[string]any); d["deduped"].(float64) != 1 || d["ingested"].(float64) != 0 {
		t.Fatalf("dedup counts %v", d)
	}
	_, body = writeBatch(t, srv, one(3, 999))
	if d := decode(t, body)["data"].(map[string]any); d["outOfOrder"].(float64) != 1 {
		t.Fatalf("ooo counts %v", d)
	}
	_, body, _ = do(t, "GET", srv.URL+"/api/v1/query?query=m&time=1001", "")
	if !strings.Contains(body, `"1"`) {
		t.Fatalf("first value must win: %s", body)
	}
}

func itoa(f float64) string {
	b, _ := json.Marshal(int64(f))
	return string(b)
}

func TestBatchAndTenantLimits(t *testing.T) {
	srv, _ := newTestServer(t, func(c *config.Config) {
		c.MaxSamplesPerRequest = 2
		c.MaxSeriesPerTenant = 1
	})
	code, body, _ := do(t, "POST", srv.URL+"/api/v1/write", sampleBatch)
	if code != 413 {
		t.Fatalf("batch limit %d %s", code, body)
	}
	writeBatch(t, srv, `{"samples":[{"labels":{"__name__":"a","tenant_id":"t1"},"value":1,"timestamp":1}]}`)
	code, body, _ = do(t, "POST", srv.URL+"/api/v1/write", `{"samples":[{"labels":{"__name__":"b","tenant_id":"t1"},"value":1,"timestamp":1}]}`)
	if code != 429 || !strings.Contains(body, "limit") {
		t.Fatalf("tenant limit %d %s", code, body)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/write", strings.NewReader(`{"samples":[{"labels":{"__name__":"c"},"value":1,"timestamp":1}]}`))
	req.Header.Set("X-Scope-OrgID", "other")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("header tenant should get its own bucket: %d", resp.StatusCode)
	}
}

func TestSeriesLabelsAndValues(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	writeBatch(t, srv, sampleBatch)
	code, body, _ := do(t, "GET", srv.URL+"/api/v1/series?match[]="+urlQuery(`http_requests_total{job="api"}`), "")
	if code != 200 || !strings.Contains(body, `"job":"api"`) || strings.Contains(body, `"job":"web"`) {
		t.Fatalf("series %d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/series", "")
	if code != 400 {
		t.Fatalf("series without match %d", code)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/labels", "")
	if code != 200 || !strings.Contains(body, `"__name__"`) || !strings.Contains(body, `"job"`) {
		t.Fatalf("labels %d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/labels?match[]="+urlQuery(`http_requests_total{job="web"}`)+"&start=1700000000&end=1700000100", "")
	if code != 200 || strings.Contains(body, `"instance"`) {
		t.Fatalf("labels filtered %d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/label/job/values?match[]="+urlQuery(`http_requests_total{job="api"}`), "")
	if code != 200 || !strings.Contains(body, `["api"]`) {
		t.Fatalf("label values %d %s", code, body)
	}
}

func TestStatusMetricsAndCache(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	writeBatch(t, srv, sampleBatch)
	code, body, _ := do(t, "GET", srv.URL+"/api/v1/status", "")
	m := decode(t, body)
	data := m["data"].(map[string]any)
	if code != 200 || data["series"].(float64) != 2 || data["samplesIn"].(float64) != 4 || data["version"] != "test" {
		t.Fatalf("status %d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/metrics", "")
	if code != 200 || !strings.Contains(body, "chronodb_samples_ingested_total 4") || !strings.Contains(body, "# TYPE chronodb_series gauge") {
		t.Fatalf("metrics %d %s", code, body)
	}
	q := "/api/v1/query?query=" + urlQuery("http_requests_total") + "&time=1700000060"
	_, _, h1 := do(t, "GET", srv.URL+q, "")
	_, _, h2 := do(t, "GET", srv.URL+q, "")
	if h1.Get("X-Cache") != "miss" || h2.Get("X-Cache") != "hit" {
		t.Fatalf("cache headers %q %q", h1.Get("X-Cache"), h2.Get("X-Cache"))
	}
}

func TestQueryErrors(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	code, body, _ := do(t, "GET", srv.URL+"/api/v1/query", "")
	if code != 400 || !strings.Contains(body, "missing query") {
		t.Fatalf("%d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/query?query="+urlQuery("a and b"), "")
	if code != 400 || !strings.Contains(body, "not supported") {
		t.Fatalf("%d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/query_range?query=x&start=1700000100&end=1700000000&step=60", "")
	if code != 400 {
		t.Fatalf("reversed range %d", code)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/query_range?query=x&start=1700000000&end=1700003600&step=0", "")
	if code != 400 {
		t.Fatalf("zero step %d", code)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/query_range?query=x&start=1700000000&end=1700003600&step=0.1", "")
	if code != 400 || !strings.Contains(body, "max_points_per_range") {
		t.Fatalf("point limit %d %s", code, body)
	}
	code, body, _ = do(t, "GET", srv.URL+"/api/v1/query?query=x&time=yesterday", "")
	if code != 400 {
		t.Fatalf("bad time %d", code)
	}
}

func TestDashboard(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	writeBatch(t, srv, sampleBatch)
	code, body, _ := do(t, "GET", srv.URL+"/?query="+urlQuery("rate(http_requests_total[2m])")+"&start=1700000000&end=1700000060&step=60", "")
	if code != 200 || !strings.Contains(body, "<svg") || !strings.Contains(body, "http_requests_total") || !strings.Contains(body, "Run query") {
		t.Fatalf("dashboard %d", code)
	}
	if strings.Contains(body, "Query failed") {
		t.Fatal("dashboard showed an error state")
	}
	code, body, _ = do(t, "GET", srv.URL+"/?query="+urlQuery("a and b"), "")
	if code != 200 || !strings.Contains(body, "Query failed") {
		t.Fatalf("error state %d", code)
	}
	code, body, _ = do(t, "GET", srv.URL+"/?query="+urlQuery("nothing_here")+"&start=1700000000&end=1700000060", "")
	if code != 200 || !strings.Contains(body, "No samples in this range") {
		t.Fatalf("empty state %d", code)
	}
	code, body, _ = do(t, "GET", srv.URL+"/?partial=chart&query="+urlQuery("http_requests_total")+"&start=1700000000&end=1700000060", "")
	if code != 200 || !strings.Contains(body, "chart-region") || strings.Contains(body, "<!doctype html>") {
		t.Fatalf("partial %d", code)
	}
	code, body, _ = do(t, "GET", srv.URL+"/", "")
	if code != 200 || !strings.Contains(body, "Label browser") || !strings.Contains(body, "job") {
		t.Fatalf("index %d", code)
	}
}

func TestTimeParsing(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	for in, want := range map[string]int64{
		"1700000000": now.UnixMilli(), "1700000000.5": now.UnixMilli() + 500, "1700000000000": now.UnixMilli(),
		"2023-11-14T22:13:20Z": now.UnixMilli(), "now": now.UnixMilli(), "now-1h": now.Add(-time.Hour).UnixMilli(),
	} {
		got, err := parseTime(in, now)
		if err != nil || got != want {
			t.Errorf("parseTime(%q) = %d %v want %d", in, got, err, want)
		}
	}
	if _, err := parseTime("garbage", now); err == nil {
		t.Fatal("expected error")
	}
	if d, _ := parseDuration("90"); d != 90*time.Second {
		t.Fatalf("numeric duration %v", d)
	}
}
