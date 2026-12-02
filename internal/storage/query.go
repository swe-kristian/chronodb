// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/swe-kristian/chronodb/internal/encoding"
	"github.com/swe-kristian/chronodb/internal/index"
	"github.com/swe-kristian/chronodb/internal/labels"
	"github.com/swe-kristian/chronodb/internal/query"
)

// Query returns every series selected by ms with samples in [mint, maxt],
// merging head and block data. Later sources win on duplicate timestamps.
func (s *Storage) Query(ctx context.Context, mint, maxt int64, ms []index.Matcher) ([]query.Series, error) {
	refs := s.ix.Refs(ms)
	out := make([]query.Series, 0, len(refs))
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l, ok := s.ix.LabelsFor(ref)
		if !ok {
			continue
		}
		samples, err := s.samplesFor(ctx, ref, mint, maxt)
		if err != nil {
			return nil, err
		}
		if len(samples) == 0 {
			continue
		}
		out = append(out, query.Series{Labels: l, Samples: samples})
	}
	sortSeries(out)
	return out, nil
}

func sortSeries(s []query.Series) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].Labels.Key() < s[j-1].Labels.Key(); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// SeriesLabels returns the label sets of series selected by ms that have at
// least one sample in [mint, maxt], without loading samples.
func (s *Storage) SeriesLabels(ctx context.Context, mint, maxt int64, ms []index.Matcher) ([]labels.Labels, error) {
	refs := s.ix.Refs(ms)
	out := make([]labels.Labels, 0, len(refs))
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !s.seriesInRange(ref, mint, maxt) {
			continue
		}
		if l, ok := s.ix.LabelsFor(ref); ok {
			out = append(out, l)
		}
	}
	return out, nil
}

func (s *Storage) seriesInRange(ref uint64, mint, maxt int64) bool {
	for _, b := range s.blocksSnapshot() {
		if b.meta.MinTime > maxt || b.meta.MaxTime < mint {
			continue
		}
		if bs := b.series[ref]; bs != nil {
			for _, cr := range bs.chunks {
				if cr.maxT >= mint && cr.minT <= maxt {
					return true
				}
			}
		}
	}
	if ms := s.headSeries(ref); ms != nil {
		ms.mu.Lock()
		defer ms.mu.Unlock()
		for _, c := range ms.chunks {
			if c.NumSamples > 0 && c.MaxTime >= mint && c.MinTime <= maxt {
				return true
			}
		}
	}
	return false
}

func (s *Storage) headSeries(ref uint64) *memSeries {
	sh := s.shards[int(ref%shardCount)]
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	return sh.series[ref]
}

func (s *Storage) samplesFor(ctx context.Context, ref uint64, mint, maxt int64) ([]query.Sample, error) {
	var out []query.Sample
	add := func(t int64, v float64) {
		if t < mint || t > maxt {
			return
		}
		n := len(out)
		if n > 0 && out[n-1].T == t {
			out[n-1].V = v
			return
		}
		if n > 0 && out[n-1].T > t {
			i := 0
			for i < n && out[i].T < t {
				i++
			}
			if i < n && out[i].T == t {
				out[i].V = v
				return
			}
			out = append(out, query.Sample{})
			copy(out[i+1:], out[i:])
			out[i] = query.Sample{T: t, V: v}
			return
		}
		out = append(out, query.Sample{T: t, V: v})
	}
	for _, b := range s.blocksSnapshot() {
		if b.meta.MinTime > maxt || b.meta.MaxTime < mint {
			continue
		}
		bs := b.series[ref]
		if bs == nil {
			continue
		}
		for _, cr := range bs.chunks {
			if cr.maxT < mint || cr.minT > maxt {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			c, err := encoding.DecodeChunk(b.data[cr.start:cr.end])
			if err != nil {
				return nil, fmt.Errorf("storage: block %s: %w", b.dir, err)
			}
			it := c.Iterator()
			for it.Next() {
				t, v := it.At()
				add(t, v)
			}
			if err := it.Err(); err != nil {
				return nil, fmt.Errorf("storage: block %s: %w", b.dir, err)
			}
		}
	}
	if ms := s.headSeries(ref); ms != nil {
		ms.mu.Lock()
		for _, c := range ms.chunks {
			if c.NumSamples == 0 || c.MaxTime < mint || c.MinTime > maxt {
				continue
			}
			it := c.Iterator()
			for it.Next() {
				t, v := it.At()
				add(t, v)
			}
		}
		ms.mu.Unlock()
	}
	if err := ctx.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return nil, err
	}
	return out, nil
}
