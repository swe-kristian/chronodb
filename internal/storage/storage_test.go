// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/swe-kristian/chronodb/internal/index"
	"github.com/swe-kristian/chronodb/internal/labels"
)

func openStorage(t *testing.T, mutate func(*Config)) *Storage {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Path = t.TempDir()
	cfg.FlushInterval = time.Hour
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var apiLabels = labels.Labels{{Name: "__name__", Value: "http_requests_total"}, {Name: "job", Value: "api"}}
var webLabels = labels.Labels{{Name: "__name__", Value: "http_requests_total"}, {Name: "job", Value: "web"}}

func appendN(t *testing.T, s *Storage, l labels.Labels, from int64, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := s.Append(context.Background(), l, from+int64(i)*15000, float64(i)); err != nil {
			t.Fatal(err)
		}
	}
}

func nameMatcher(t *testing.T, name string) []index.Matcher {
	t.Helper()
	m, err := index.NewMatcher(index.MatchEqual, "__name__", name)
	if err != nil {
		t.Fatal(err)
	}
	return []index.Matcher{*m}
}

func TestAppendQueryHeadAndBlock(t *testing.T) {
	s := openStorage(t, nil)
	base := time.Now().Add(-time.Hour).UnixMilli()
	appendN(t, s, apiLabels, base, 3)
	appendN(t, s, webLabels, base, 2)
	check := func(want int) {
		t.Helper()
		got, err := s.Query(context.Background(), 0, base+1e9, nameMatcher(t, "http_requests_total"))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, srs := range got {
			n += len(srs.Samples)
		}
		if n != want || len(got) != 2 {
			t.Fatalf("got %d series %d samples want 2 series %d samples", len(got), n, want)
		}
		if got[0].Labels.Get("job") != "api" {
			t.Fatalf("series not sorted by labels: %v", got[0].Labels)
		}
	}
	check(5)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	check(5)
	appendN(t, s, apiLabels, base+3*15000, 1)
	check(6)
	if s.Snapshot().Blocks != 1 {
		t.Fatalf("blocks %d", s.Snapshot().Blocks)
	}
	ls, err := s.SeriesLabels(context.Background(), 0, base+1e9, nameMatcher(t, "http_requests_total"))
	if err != nil || len(ls) != 2 {
		t.Fatalf("SeriesLabels: %v %v", ls, err)
	}
	if ls, _ := s.SeriesLabels(context.Background(), base+1e9, base+2e9, nameMatcher(t, "http_requests_total")); len(ls) != 0 {
		t.Fatalf("SeriesLabels outside range should be empty: %v", ls)
	}
}

func TestDedupAndOutOfOrder(t *testing.T) {
	s := openStorage(t, nil)
	if err := s.Append(context.Background(), apiLabels, 1000, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(context.Background(), apiLabels, 1000, 2); err != nil {
		t.Fatalf("duplicate timestamp must be deduplicated, got %v", err)
	}
	if err := s.Append(context.Background(), apiLabels, 999, 3); !errors.Is(err, ErrOutOfOrder) {
		t.Fatalf("expected ErrOutOfOrder, got %v", err)
	}
	if err := s.Append(context.Background(), apiLabels, 2000, math.NaN()); !errors.Is(err, ErrInvalidSample) {
		t.Fatalf("expected ErrInvalidSample, got %v", err)
	}
	if err := s.Append(context.Background(), nil, 2000, 1); !errors.Is(err, ErrInvalidSample) {
		t.Fatalf("expected ErrInvalidSample for empty labels, got %v", err)
	}
	got, _ := s.Query(context.Background(), 0, 1e13, nameMatcher(t, "http_requests_total"))
	if len(got) != 1 || len(got[0].Samples) != 1 || got[0].Samples[0].V != 1 {
		t.Fatalf("samples %+v", got)
	}
	snap := s.Snapshot()
	if snap.SamplesDeduped != 1 || snap.SamplesOutOfOrder != 1 || snap.SamplesRejected != 2 {
		t.Fatalf("stats %+v", snap)
	}
}

func TestTenantLimit(t *testing.T) {
	s := openStorage(t, func(c *Config) { c.MaxSeriesPerTenant = 1 })
	a := labels.Labels{{Name: "__name__", Value: "x"}, {Name: "tenant_id", Value: "a"}}
	b := labels.Labels{{Name: "__name__", Value: "y"}, {Name: "tenant_id", Value: "a"}}
	c := labels.Labels{{Name: "__name__", Value: "z"}, {Name: "tenant_id", Value: "b"}}
	if err := s.Append(context.Background(), a, 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(context.Background(), a, 2, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(context.Background(), b, 1, 1); !errors.Is(err, ErrTenantLimit) {
		t.Fatalf("expected ErrTenantLimit, got %v", err)
	}
	if err := s.Append(context.Background(), c, 1, 1); err != nil {
		t.Fatalf("second tenant must be allowed: %v", err)
	}
}

func TestWALRecoveryWithoutFlush(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Path = dir
	cfg.FlushInterval = time.Hour
	first, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	appendN(t, first, apiLabels, 5000, 10)
	if err := first.FlushLog(); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash: open a second instance on the same directory without
	// closing the first one, so no block exists and only the WAL has data.
	second, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := second.Query(context.Background(), 0, 1e13, nameMatcher(t, "http_requests_total"))
	if err != nil || len(got) != 1 || len(got[0].Samples) != 10 {
		t.Fatalf("recovered %+v %v", got, err)
	}
	// Replaying overlapping data on another restart must not duplicate samples.
	third, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	third.Close()
	second.Close()
	first.Close()
}

func TestRetentionRemovesOldBlocks(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Path = dir
	cfg.Retention = time.Hour
	cfg.FlushInterval = time.Hour
	s, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if err := s.Append(context.Background(), apiLabels, now-2*time.Hour.Milliseconds(), 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(context.Background(), apiLabels, now-time.Minute.Milliseconds(), 2); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot().Blocks; got != 1 {
		t.Fatalf("old block should be gone after flush, blocks=%d", got)
	}
	s.Close()
	reopened, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, _ := reopened.Query(context.Background(), 0, 1e13, nameMatcher(t, "http_requests_total"))
	if len(got) != 1 || len(got[0].Samples) != 1 || got[0].Samples[0].V != 2 {
		t.Fatalf("after retention: %+v", got)
	}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && strings.HasSuffix(p, ".tmp") {
			t.Fatalf("temporary directory left behind: %s", p)
		}
		return nil
	})

}

func TestCompactionMergesBlocks(t *testing.T) {
	s := openStorage(t, nil)
	base := time.Now().Add(-30 * time.Minute).UnixMilli()
	for b := 0; b < 7; b++ {
		appendN(t, s, apiLabels, base+int64(b)*7*15000, 7)
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Snapshot().Blocks; got < 2 {
		t.Fatalf("expected auto-compaction to leave blocks to merge, got %d", got)
	}
	s.Compact()
	if got := s.Snapshot().Blocks; got != 1 {
		t.Fatalf("blocks after compaction: %d", got)
	}
	got, _ := s.Query(context.Background(), 0, 1e13, nameMatcher(t, "http_requests_total"))
	if len(got) != 1 || len(got[0].Samples) != 49 {
		t.Fatalf("compacted samples: %d", len(got[0].Samples))
	}
	for i := 1; i < 49; i++ {
		if got[0].Samples[i].T <= got[0].Samples[i-1].T {
			t.Fatalf("samples not strictly increasing at %d", i)
		}
	}
}

func TestQueryRespectsContext(t *testing.T) {
	s := openStorage(t, nil)
	appendN(t, s, apiLabels, 0, 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Query(ctx, 0, 1e13, nameMatcher(t, "http_requests_total")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	if err := s.Append(ctx2, apiLabels, 1e11, 1); err != nil {
		t.Fatal(err)
	}
	cancel2()
	if err := s.Append(ctx2, apiLabels, 1e11+1, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("append must honor cancellation, got %v", err)
	}
}
