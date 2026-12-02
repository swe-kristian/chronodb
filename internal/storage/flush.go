// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/swe-kristian/chronodb/internal/encoding"
	"github.com/swe-kristian/chronodb/internal/labels"
	"github.com/swe-kristian/chronodb/internal/query"
)

const (
	compactMinBlocks = 6
	compactMaxGroup  = 16
)

func (s *Storage) flushLoop() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.FlushInterval)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			if err := s.Flush(); err != nil {
				s.log.Error("head flush failed", "err", err)
			}
		}
	}
}

func (s *Storage) retentionLoop() {
	defer s.wg.Done()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.enforceRetention(time.Now())
			s.maybeCompact()
		}
	}
}

type headSnapshot struct {
	ref    uint64
	labels labels.Labels
	chunks []*encoding.Chunk
}

// Flush writes every head chunk into a new block, then rotates the WAL so
// the segments holding those samples can be dropped. If the block write
// fails the chunks are put back and the WAL keeps them recoverable.
func (s *Storage) Flush() error {
	snap := s.collectHead()
	if len(snap) == 0 {
		return nil
	}
	entries := make([]blockEntry, 0, len(snap))
	chunks := 0
	for _, e := range snap {
		be := blockEntry{ref: e.ref, labels: e.labels, chunks: make([][]byte, 0, len(e.chunks))}
		for _, c := range e.chunks {
			be.chunks = append(be.chunks, c.Bytes())
		}
		chunks += len(e.chunks)
		entries = append(entries, be)
	}
	b, err := writeBlock(filepath.Join(s.cfg.Path, "blocks"), entries)
	if err != nil {
		s.restoreHead(snap)
		return err
	}
	if b == nil {
		return nil
	}
	s.mu.Lock()
	s.blocks = append(s.blocks, b)
	s.mu.Unlock()
	s.stats.BlocksWritten.Add(1)
	s.stats.ChunksFlushed.Add(uint64(chunks))
	s.stats.BytesFlushed.Add(uint64(len(b.data)))
	if err := s.wal.Rotate(); err != nil {
		s.log.Error("WAL rotation failed after flush; old segments retained", "err", err)
	}
	s.log.Info("flushed head to block", "block", filepath.Base(b.dir), "series", len(entries), "samples", b.meta.NumSamples, "bytes", len(b.data))
	s.enforceRetention(time.Now())
	s.maybeCompact()
	return nil
}

// Compact runs block compaction immediately regardless of block count.
func (s *Storage) Compact() { s.compactBlocks(true) }

func (s *Storage) collectHead() []headSnapshot {
	var snap []headSnapshot
	for _, sh := range s.shards {
		sh.mu.RLock()
		for ref, ms := range sh.series {
			ms.mu.Lock()
			if len(ms.chunks) > 0 {
				snap = append(snap, headSnapshot{ref: ref, labels: ms.labels, chunks: ms.chunks})
				ms.chunks = nil
			}
			ms.mu.Unlock()
		}
		sh.mu.RUnlock()
	}
	return snap
}

func (s *Storage) restoreHead(snap []headSnapshot) {
	for _, e := range snap {
		ms := s.series(e.ref, e.labels)
		ms.mu.Lock()
		ms.chunks = append(e.chunks, ms.chunks...)
		ms.mu.Unlock()
	}
}

// maybeCompact merges blocks that fall inside the same two-hour window so
// the block count stays bounded without hurting retention granularity.
func (s *Storage) maybeCompact() { s.compactBlocks(false) }

func (s *Storage) compactBlocks(force bool) {
	blocks := s.blocksSnapshot()
	if !force && len(blocks) < compactMinBlocks {
		return
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].meta.MinTime < blocks[j].meta.MinTime })
	var group []*Block
	flushGroup := func() {
		if len(group) >= 2 {
			if err := s.compact(group); err != nil {
				s.log.Error("compaction failed", "err", err)
			}
		}
		group = nil
	}
	for _, b := range blocks {
		if len(group) > 0 && (b.meta.MinTime-group[0].meta.MinTime > int64(2*s.cfg.BlockWindow) || len(group) >= compactMaxGroup) {
			flushGroup()
		}
		group = append(group, b)
	}
	flushGroup()
}

type mergeSeries struct {
	labels  labels.Labels
	samples []query.Sample
}

func (m *mergeSeries) add(t int64, v float64) {
	n := len(m.samples)
	if n > 0 && m.samples[n-1].T == t {
		m.samples[n-1].V = v
		return
	}
	if n > 0 && m.samples[n-1].T > t {
		i := sort.Search(n, func(i int) bool { return m.samples[i].T >= t })
		if i < n && m.samples[i].T == t {
			m.samples[i].V = v
			return
		}
		m.samples = append(m.samples, query.Sample{})
		copy(m.samples[i+1:], m.samples[i:])
		m.samples[i] = query.Sample{T: t, V: v}
		return
	}
	m.samples = append(m.samples, query.Sample{T: t, V: v})
}

func (s *Storage) compact(group []*Block) error {
	sort.Slice(group, func(i, j int) bool {
		if group[i].createdAt.Equal(group[j].createdAt) {
			return group[i].dir < group[j].dir
		}
		return group[i].createdAt.Before(group[j].createdAt)
	})
	merged := map[uint64]*mergeSeries{}
	for _, b := range group {
		for ref, bs := range b.series {
			m := merged[ref]
			if m == nil {
				m = &mergeSeries{labels: bs.labels}
				merged[ref] = m
			}
			for _, cr := range bs.chunks {
				c, err := encoding.DecodeChunk(b.data[cr.start:cr.end])
				if err != nil {
					return err
				}
				it := c.Iterator()
				for it.Next() {
					t, v := it.At()
					m.add(t, v)
				}
			}
		}
	}
	entries := make([]blockEntry, 0, len(merged))
	for ref, m := range merged {
		entries = append(entries, blockEntry{ref: ref, labels: m.labels, chunks: rechunk(m.samples, s.cfg.MaxSamplesPerChunk, int64(s.cfg.BlockWindow))})
	}
	nb, err := writeBlock(filepath.Join(s.cfg.Path, "blocks"), entries)
	if err != nil {
		return err
	}
	if nb == nil {
		return errors.New("compaction produced no samples")
	}
	old := map[string]bool{}
	for _, b := range group {
		old[b.dir] = true
	}
	s.mu.Lock()
	kept := make([]*Block, 0, len(s.blocks)-len(group)+1)
	for _, b := range s.blocks {
		if !old[b.dir] {
			kept = append(kept, b)
		}
	}
	if nb != nil {
		kept = append(kept, nb)
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].meta.MinTime < kept[j].meta.MinTime })
	s.blocks = kept
	s.mu.Unlock()
	for _, b := range group {
		b.Close()
		os.RemoveAll(b.dir)
	}
	s.log.Info("compacted blocks", "from", len(group), "to", filepath.Base(nb.dir), "series", len(entries), "samples", nb.meta.NumSamples)
	return nil
}

func rechunk(samples []query.Sample, maxSamples int, window int64) [][]byte {
	var chunks []*encoding.Chunk
	for _, smp := range samples {
		if n := len(chunks); n == 0 || chunks[n-1].NumSamples >= maxSamples || smp.T-chunks[n-1].MinTime >= window {
			chunks = append(chunks, encoding.NewChunk())
		}
		chunks[len(chunks)-1].Append(smp.T, smp.V)
	}
	out := make([][]byte, len(chunks))
	for i, c := range chunks {
		out[i] = c.Bytes()
	}
	return out
}

func (s *Storage) enforceRetention(now time.Time) {
	cutoff := now.Add(-s.cfg.Retention).UnixMilli()
	s.mu.Lock()
	kept := s.blocks[:0]
	var removed []*Block
	for _, b := range s.blocks {
		if b.meta.MaxTime < cutoff {
			removed = append(removed, b)
		} else {
			kept = append(kept, b)
		}
	}
	s.blocks = kept
	s.mu.Unlock()
	for _, b := range removed {
		b.Close()
		if err := os.RemoveAll(b.dir); err != nil {
			s.log.Error("retention could not remove block", "dir", b.dir, "err", err)
			continue
		}
		s.log.Info("retention removed block", "block", filepath.Base(b.dir), "samples", b.meta.NumSamples)
	}
}
