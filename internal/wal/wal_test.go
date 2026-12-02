// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package wal

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/swe-kristian/chronodb/internal/labels"
)

type replayed struct {
	series  map[uint64]labels.Labels
	samples []sample
}

type sample struct {
	ref uint64
	t   int64
	v   float64
}

func collect(t *testing.T, dir string) replayed {
	t.Helper()
	var r replayed
	r.series = map[uint64]labels.Labels{}
	err := Recover(dir,
		func(ref uint64, l labels.Labels) error { r.series[ref] = l; return nil },
		func(ref uint64, ts int64, v float64) error {
			r.samples = append(r.samples, sample{ref, ts, v})
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLogAndRecover(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	l := labels.Labels{{Name: "__name__", Value: "x"}}
	if err := w.LogSeries(1, l); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := w.LogSample(1, int64(i)*1000, float64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := collect(t, dir)
	if len(r.series) != 1 || r.series[1].Get("__name__") != "x" || len(r.samples) != 3 || r.samples[2].v != 2 {
		t.Fatalf("replay %+v", r)
	}
}

func TestTornTailIsDroppedAndTrimmed(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	w.LogSeries(1, labels.Labels{{Name: "__name__", Value: "x"}})
	w.LogSample(1, 1, 1)
	w.LogSample(1, 2, 2)
	w.Close()
	path := filepath.Join(dir, segmentName(1))
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.Write([]byte{recSample, 100, 0, 0, 0, 1, 2, 3}) // torn record
	f.Close()
	if r := collect(t, dir); len(r.samples) != 2 {
		t.Fatalf("expected valid prefix only, got %+v", r.samples)
	}
	// Reopening trims the torn tail so new records stay readable.
	w2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	w2.LogSample(1, 3, 3)
	w2.Close()
	if r := collect(t, dir); len(r.samples) != 3 || r.samples[2].t != 3 {
		t.Fatalf("after trim: %+v", r.samples)
	}
}

func TestRotateCheckpointDropsOldSegments(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	w.LogSeries(1, labels.Labels{{Name: "__name__", Value: "x"}})
	w.LogSample(1, 1, 1)
	if err := w.Rotate(); err != nil {
		t.Fatal(err)
	}
	w.LogSample(1, 2, 2)
	w.Close()
	if _, err := os.Stat(filepath.Join(dir, segmentName(1))); !os.IsNotExist(err) {
		t.Fatalf("old segment should be removed: %v", err)
	}
	r := collect(t, dir)
	if len(r.samples) != 1 || r.samples[0].t != 2 {
		t.Fatalf("replay after rotate: %+v", r.samples)
	}
}

func TestCorruptRecordStopsReplay(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir)
	w.LogSample(1, 1, 1)
	w.LogSample(1, 2, 2)
	w.Close()
	path := filepath.Join(dir, segmentName(1))
	data, _ := os.ReadFile(path)
	data[recHeaderLen+24+5] ^= 0xff // corrupt the CRC of the second record
	os.WriteFile(path, data, 0o644)
	if r := collect(t, dir); len(r.samples) != 1 {
		t.Fatalf("expected 1 valid sample, got %+v", r.samples)
	}
}
