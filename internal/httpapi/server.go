// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package httpapi exposes the write, query and metadata endpoints plus the
// server-rendered dashboard.
package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/swe-kristian/chronodb/internal/config"
	"github.com/swe-kristian/chronodb/internal/labels"
	"github.com/swe-kristian/chronodb/internal/query"
	"github.com/swe-kristian/chronodb/internal/storage"
)

// Server wires configuration, storage and the query engine to HTTP handlers.
type Server struct {
	cfg     config.Config
	store   *storage.Storage
	eng     *query.Engine
	cache   *resultCache
	log     *slog.Logger
	start   time.Time
	version string
	mux     *http.ServeMux
}

// New builds the server and its routes.
func New(cfg config.Config, st *storage.Storage, eng *query.Engine, log *slog.Logger, version string) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		cfg:     cfg,
		store:   st,
		eng:     eng,
		cache:   newResultCache(cfg.QueryCacheSize, cfg.QueryCacheTTL.D()),
		log:     log,
		start:   time.Now(),
		version: version,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleDashboard)
	mux.HandleFunc("POST /api/v1/write", s.handleWrite)
	mux.HandleFunc("GET /api/v1/query", s.handleQuery)
	mux.HandleFunc("POST /api/v1/query", s.handleQuery)
	mux.HandleFunc("GET /api/v1/query_range", s.handleQueryRange)
	mux.HandleFunc("POST /api/v1/query_range", s.handleQueryRange)
	mux.HandleFunc("GET /api/v1/series", s.handleSeries)
	mux.HandleFunc("GET /api/v1/labels", s.handleLabels)
	mux.HandleFunc("GET /api/v1/label/{name}/values", s.handleLabelValues)
	mux.HandleFunc("GET /api/v1/status", s.handleStatus)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.mux = mux
	return s
}

// Handler returns the root handler.
func (s *Server) Handler() http.Handler { return s.mux }

// Engine returns the query engine for callers that want to evaluate
// expressions outside HTTP (the CLI bench does this).
func (s *Server) Engine() *query.Engine { return s.eng }

type rawSample struct {
	Labels    map[string]string `json:"labels"`
	Value     float64           `json:"value"`
	Timestamp float64           `json:"timestamp"`
}

type writeCounts struct {
	Ingested    int `json:"ingested"`
	Deduped     int `json:"deduped"`
	OutOfOrder  int `json:"outOfOrder"`
	Rejected    int `json:"rejected"`
	SeriesCount int `json:"series"`
}

var labelNameChars = func() [256]bool {
	var t [256]bool
	for c := 'a'; c <= 'z'; c++ {
		t[c] = true
	}
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = true
	}
	for c := '0'; c <= '9'; c++ {
		t[c] = true
	}
	t['_'] = true
	t[':'] = true
	return t
}()

func validLabelName(n string) bool {
	if n == "" {
		return false
	}
	for i := 0; i < len(n); i++ {
		if !labelNameChars[n[i]] {
			return false
		}
	}
	return true
}

func parseWriteBody(body []byte) ([]rawSample, error) {
	var batch struct {
		Samples []rawSample `json:"samples"`
	}
	if err := jsonUnmarshal(body, &batch); err == nil && batch.Samples != nil {
		return batch.Samples, nil
	}
	var out []rawSample
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rs rawSample
		if err := jsonUnmarshal([]byte(line), &rs); err != nil {
			return nil, fmt.Errorf("invalid JSON on line %d: %v", len(out)+1, err)
		}
		out = append(out, rs)
	}
	if len(out) == 0 {
		return nil, errors.New("request body contains no samples; send {\"samples\":[...]} or one JSON object per line")
	}
	return out, nil
}

func (s *Server) handleWrite(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.cfg.MaxBodyBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "limit", "request body too large or unreadable")
		return
	}
	samples, err := parseWriteBody(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_data", err.Error())
		return
	}
	if len(samples) > s.cfg.MaxSamplesPerRequest {
		writeError(w, http.StatusRequestEntityTooLarge, "limit", fmt.Sprintf("batch of %d samples exceeds max_samples_per_request=%d", len(samples), s.cfg.MaxSamplesPerRequest))
		return
	}
	tenantHeader := r.Header.Get("X-Scope-OrgID")
	now := time.Now().UnixMilli()
	var counts writeCounts
	dedupBefore := s.store.Snapshot().SamplesDeduped
	for i := range samples {
		sp := samples[i]
		if len(sp.Labels) == 0 || sp.Labels["__name__"] == "" {
			writeError(w, http.StatusBadRequest, "bad_data", fmt.Sprintf("sample %d: labels must include a non-empty __name__", i))
			return
		}
		l := make(labels.Labels, 0, len(sp.Labels)+1)
		for k, v := range sp.Labels {
			if !validLabelName(k) {
				writeError(w, http.StatusBadRequest, "bad_data", fmt.Sprintf("sample %d: invalid label name %q", i, k))
				return
			}
			l = append(l, labels.Label{Name: k, Value: v})
		}
		if tenantHeader != "" && sp.Labels[storage.TenantLabel] == "" {
			l = append(l, labels.Label{Name: storage.TenantLabel, Value: tenantHeader})
		}
		if math.IsNaN(sp.Value) {
			writeError(w, http.StatusBadRequest, "bad_data", fmt.Sprintf("sample %d: value is NaN", i))
			return
		}
		ts := sp.Timestamp
		switch {
		case ts == 0:
			ts = float64(now)
		case math.Abs(ts) < 1e11:
			ts *= 1000
		}
		err := s.store.Append(r.Context(), l, int64(ts), sp.Value)
		switch {
		case err == nil:
			// Deduplicated samples are counted from the storage counter in
			// writeCounts, not here.
		case errors.Is(err, storage.ErrOutOfOrder):
			counts.OutOfOrder++
		case errors.Is(err, storage.ErrTenantLimit):
			counts.Rejected = len(samples) - i
			s.writeCounts(w, &counts, dedupBefore, len(samples))
			writeError(w, http.StatusTooManyRequests, "limit", err.Error())
			return
		default:
			if r.Context().Err() != nil {
				writeError(w, 499, "canceled", "request canceled")
				return
			}
			s.log.Error("append failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if err := s.store.FlushLog(); err != nil {
		s.log.Error("WAL flush failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "WAL flush failed")
		return
	}
	s.writeCounts(w, &counts, dedupBefore, len(samples))
	writeJSON(w, http.StatusOK, map[string]any{"status": "success", "data": counts})
}

func (s *Server) writeCounts(_ http.ResponseWriter, c *writeCounts, dedupBefore uint64, total int) {
	snap := s.store.Snapshot()
	c.Deduped = int(snap.SamplesDeduped - dedupBefore)
	if c.Ingested == 0 {
		c.Ingested = total - c.OutOfOrder - c.Rejected - c.Deduped
	}
	c.SeriesCount = snap.Series
}

func (s *Server) queryContext(r *http.Request) (context.Context, context.CancelFunc) {
	timeout := s.cfg.QueryTimeout.D()
	if t := r.FormValue("timeout"); t != "" {
		if d, err := parseDuration(t); err == nil && d > 0 && d < timeout {
			timeout = d
		}
	}
	return context.WithTimeout(r.Context(), timeout)
}

func (s *Server) handleQuery(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.FormValue("query"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "bad_data", "missing query parameter")
		return
	}
	ts, err := parseTime(r.FormValue("time"), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_data", err.Error())
		return
	}
	key := cacheKey("query", q, fmt.Sprint(ts))
	if body, ok := s.cache.get(key); ok {
		w.Header().Set("X-Cache", "hit")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
		return
	}
	ctx, cancel := s.queryContext(r)
	defer cancel()
	res, err := s.eng.Evaluate(ctx, q, ts)
	if err != nil {
		s.queryError(w, ctx, err)
		return
	}
	body := s.formatInstant(res, ts)
	s.cache.set(key, body)
	w.Header().Set("X-Cache", "miss")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (s *Server) queryError(w http.ResponseWriter, ctx context.Context, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded), ctx.Err() == context.DeadlineExceeded:
		writeError(w, http.StatusServiceUnavailable, "timeout", "query timed out")
	case errors.Is(err, context.Canceled):
		writeError(w, 499, "canceled", "query canceled")
	default:
		writeError(w, http.StatusBadRequest, "bad_data", err.Error())
	}
}

func labelsMap(l labels.Labels) map[string]string {
	m := make(map[string]string, len(l))
	for _, lp := range l {
		m[lp.Name] = lp.Value
	}
	return m
}

type vectorResp struct {
	Metric map[string]string `json:"metric"`
	Value  jsonPoint         `json:"value"`
}

type matrixResp struct {
	Metric map[string]string `json:"metric"`
	Values []jsonPoint       `json:"values"`
}

func encodeJSON(v any) []byte {
	body, err := jsonMarshal(v)
	if err != nil {
		return []byte(`{"status":"error","errorType":"internal","error":"encoding failure"}`)
	}
	return body
}

func (s *Server) formatInstant(res query.Result, ts int64) []byte {
	if res.Type == query.ResultScalar {
		return encodeJSON(map[string]any{
			"status": "success",
			"data":   map[string]any{"resultType": "scalar", "result": jsonPoint{T: ts, V: res.Scalar}},
		})
	}
	out := make([]vectorResp, 0, len(res.Vector))
	for _, vs := range res.Vector {
		out = append(out, vectorResp{Metric: labelsMap(vs.Labels), Value: jsonPoint{T: ts, V: vs.V}})
	}
	return encodeJSON(map[string]any{
		"status": "success",
		"data":   map[string]any{"resultType": "vector", "result": out},
	})
}

type matrixSeries struct {
	Labels labels.Labels
	Points []query.Sample
}

// evalMatrix evaluates an instant expression at every step in [start, end].
func (s *Server) evalMatrix(ctx context.Context, q string, start, end, stepMs int64) ([]matrixSeries, error) {
	if stepMs <= 0 {
		return nil, errors.New("step must be positive")
	}
	if (end-start)/stepMs+1 > int64(s.cfg.MaxPointsPerRange) {
		return nil, fmt.Errorf("range produces more than max_points_per_range=%d points; increase step", s.cfg.MaxPointsPerRange)
	}
	indexOf := map[string]int{}
	var out []matrixSeries
	total := 0
	for ts := start; ts <= end; ts += stepMs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res, err := s.eng.Evaluate(ctx, q, ts)
		if err != nil {
			return nil, err
		}
		if res.Type == query.ResultScalar {
			i, ok := indexOf[""]
			if !ok {
				i = len(out)
				indexOf[""] = i
				out = append(out, matrixSeries{})
			}
			out[i].Points = append(out[i].Points, query.Sample{T: ts, V: res.Scalar})
			total++
			continue
		}
		for _, vs := range res.Vector {
			k := vs.Labels.Key()
			i, ok := indexOf[k]
			if !ok {
				i = len(out)
				indexOf[k] = i
				out = append(out, matrixSeries{Labels: vs.Labels})
			}
			out[i].Points = append(out[i].Points, query.Sample{T: ts, V: vs.V})
			total++
		}
		if s.cfg.MaxSamplesPerQuery > 0 && total > s.cfg.MaxSamplesPerQuery {
			return nil, fmt.Errorf("range result exceeds max_samples_per_query=%d", s.cfg.MaxSamplesPerQuery)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Labels.Key() < out[j].Labels.Key() })
	return out, nil
}

func (s *Server) handleQueryRange(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.FormValue("query"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "bad_data", "missing query parameter")
		return
	}
	now := time.Now()
	start, err := parseTime(r.FormValue("start"), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_data", err.Error())
		return
	}
	end, err := parseTime(r.FormValue("end"), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_data", err.Error())
		return
	}
	if start > end {
		writeError(w, http.StatusBadRequest, "bad_data", "start must not be after end")
		return
	}
	step, err := parseDuration(r.FormValue("step"))
	if err != nil || step <= 0 {
		writeError(w, http.StatusBadRequest, "bad_data", "step must be a positive duration such as 15s or 1m")
		return
	}
	key := cacheKey("range", q, fmt.Sprint(start, end, step.Milliseconds()))
	if body, ok := s.cache.get(key); ok {
		w.Header().Set("X-Cache", "hit")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
		return
	}
	ctx, cancel := s.queryContext(r)
	defer cancel()
	matrix, err := s.evalMatrix(ctx, q, start, end, step.Milliseconds())
	if err != nil {
		s.queryError(w, ctx, err)
		return
	}
	out := make([]matrixResp, 0, len(matrix))
	for _, ms := range matrix {
		pts := make([]jsonPoint, 0, len(ms.Points))
		for _, p := range ms.Points {
			pts = append(pts, jsonPoint{T: p.T, V: p.V})
		}
		out = append(out, matrixResp{Metric: labelsMap(ms.Labels), Values: pts})
	}
	body := encodeJSON(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": out}})
	s.cache.set(key, body)
	w.Header().Set("X-Cache", "miss")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (s *Server) matchParams(r *http.Request) ([]string, int64, int64, bool, error) {
	_ = r.ParseForm()
	matches := r.Form["match[]"]
	if len(matches) == 0 {
		matches = r.Form["match"]
	}
	matches = append(matches, r.Form["match"]...)
	now := time.Now()
	start, end := int64(0), now.UnixMilli()
	hasRange := false
	if v := r.FormValue("start"); v != "" {
		t, err := parseTime(v, now)
		if err != nil {
			return nil, 0, 0, false, err
		}
		start, hasRange = t, true
	}
	if v := r.FormValue("end"); v != "" {
		t, err := parseTime(v, now)
		if err != nil {
			return nil, 0, 0, false, err
		}
		end, hasRange = t, true
	}
	return matches, start, end, hasRange, nil
}

func (s *Server) handleSeries(w http.ResponseWriter, r *http.Request) {
	matches, start, end, _, err := s.matchParams(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_data", err.Error())
		return
	}
	if len(matches) == 0 {
		writeError(w, http.StatusBadRequest, "bad_data", "at least one match[] parameter is required")
		return
	}
	ctx, cancel := s.queryContext(r)
	defer cancel()
	seen := map[string]bool{}
	var out []map[string]string
	for _, m := range matches {
		vs, err := query.ParseSelector(m)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_data", err.Error())
			return
		}
		ls, err := s.store.SeriesLabels(ctx, start, end, vs.AllMatchers())
		if err != nil {
			s.queryError(w, ctx, err)
			return
		}
		for _, l := range ls {
			k := l.Key()
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, labelsMap(l))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return fmt.Sprint(out[i]["__name__"], out[i]) < fmt.Sprint(out[j]["__name__"], out[j])
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "success", "data": out})
}

// resolveRefs returns the series references selected by match[] and the
// time range. A nil map means "every series" because no filter was given.
func (s *Server) resolveRefs(ctx context.Context, r *http.Request) (map[uint64]struct{}, error) {
	matches, start, end, hasRange, err := s.matchParams(r)
	if err != nil {
		return nil, err
	}
	ix := s.store.Index()
	if len(matches) == 0 && !hasRange {
		return nil, nil
	}
	refs := map[uint64]struct{}{}
	add := func(ls []labels.Labels) {
		for _, l := range ls {
			if ref, ok := ix.Get(l.Key()); ok {
				refs[ref] = struct{}{}
			}
		}
	}
	if len(matches) == 0 {
		ls, err := s.store.SeriesLabels(ctx, start, end, nil)
		if err != nil {
			return nil, err
		}
		add(ls)
		return refs, nil
	}
	for _, m := range matches {
		vs, err := query.ParseSelector(m)
		if err != nil {
			return nil, err
		}
		if hasRange {
			ls, err := s.store.SeriesLabels(ctx, start, end, vs.AllMatchers())
			if err != nil {
				return nil, err
			}
			add(ls)
			continue
		}
		for _, ref := range ix.Refs(vs.AllMatchers()) {
			refs[ref] = struct{}{}
		}
	}
	return refs, nil
}

func (s *Server) handleLabels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.queryContext(r)
	defer cancel()
	refs, err := s.resolveRefs(ctx, r)
	if err != nil {
		s.queryError(w, ctx, err)
		return
	}
	names := s.store.Index().LabelNames(refs)
	writeJSON(w, http.StatusOK, map[string]any{"status": "success", "data": names})
}

func (s *Server) handleLabelValues(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validLabelName(name) {
		writeError(w, http.StatusBadRequest, "bad_data", "invalid label name")
		return
	}
	ctx, cancel := s.queryContext(r)
	defer cancel()
	refs, err := s.resolveRefs(ctx, r)
	if err != nil {
		s.queryError(w, ctx, err)
		return
	}
	values := s.store.Index().LabelValues(name, refs)
	writeJSON(w, http.StatusOK, map[string]any{"status": "success", "data": values})
}

func (s *Server) statusData() map[string]any {
	snap := s.store.Snapshot()
	entries, hits, misses := s.cache.stats()
	return map[string]any{
		"version":           s.version,
		"startedAt":         s.start.UTC().Format(time.RFC3339),
		"uptimeSeconds":     int(time.Since(s.start).Seconds()),
		"series":            snap.Series,
		"blocks":            snap.Blocks,
		"samplesIn":         snap.SamplesIn,
		"samplesDeduped":    snap.SamplesDeduped,
		"samplesOutOfOrder": snap.SamplesOutOfOrder,
		"samplesRejected":   snap.SamplesRejected,
		"samplesPerSec":     snap.SamplesPerSec,
		"chunksFlushed":     snap.ChunksFlushed,
		"blocksWritten":     snap.BlocksWritten,
		"bytesFlushed":      snap.BytesFlushed,
		"walBytes":          snap.WALBytes,
		"blockBytes":        snap.BlockBytes,
		"retention":         s.cfg.Retention.D().String(),
		"storagePath":       s.cfg.StoragePath,
		"queryCacheEntries": entries,
		"queryCacheHits":    hits,
		"queryCacheMisses":  misses,
		"goRoutines":        runtime.NumGoroutine(),
		"goMaxProcs":        runtime.GOMAXPROCS(0),
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "success", "data": s.statusData()})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	snap := s.store.Snapshot()
	entries, hits, misses := s.cache.stats()
	var b strings.Builder
	metric := func(name, help, typ string, v any) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, help, name, typ, name, v)
	}
	metric("chronodb_samples_ingested_total", "Samples accepted by the append path.", "counter", snap.SamplesIn)
	metric("chronodb_samples_deduplicated_total", "Samples dropped because a sample with the same timestamp already existed.", "counter", snap.SamplesDeduped)
	metric("chronodb_samples_out_of_order_total", "Samples rejected because their timestamp preceded the latest sample of the series.", "counter", snap.SamplesOutOfOrder)
	metric("chronodb_samples_rejected_total", "Samples rejected for validation, limits or write errors.", "counter", snap.SamplesRejected)
	metric("chronodb_series", "Series currently in the catalog.", "gauge", snap.Series)
	metric("chronodb_blocks", "Blocks on disk.", "gauge", snap.Blocks)
	metric("chronodb_blocks_written_total", "Blocks written by flush and compaction.", "counter", snap.BlocksWritten)
	metric("chronodb_chunks_flushed_total", "Chunks moved from the head to blocks.", "counter", snap.ChunksFlushed)
	metric("chronodb_block_bytes", "Bytes of compressed block data.", "gauge", snap.BlockBytes)
	metric("chronodb_wal_bytes", "Bytes written to the active WAL segment.", "gauge", snap.WALBytes)
	metric("chronodb_query_cache_entries", "Entries in the query result cache.", "gauge", entries)
	metric("chronodb_query_cache_hits_total", "Query result cache hits.", "counter", hits)
	metric("chronodb_query_cache_misses_total", "Query result cache misses.", "counter", misses)
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}
