// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package storage ties together the in-memory head, the WAL, on-disk
// columnar blocks, the inverted index and retention.
package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/swe-kristian/chronodb/internal/encoding"
	"github.com/swe-kristian/chronodb/internal/index"
	"github.com/swe-kristian/chronodb/internal/labels"
	"github.com/swe-kristian/chronodb/internal/wal"
)

var (
	ErrOutOfOrder    = errors.New("storage: sample timestamp out of order")
	ErrInvalidSample = errors.New("storage: invalid sample")
	ErrTenantLimit   = errors.New("storage: tenant series limit reached")
	ErrClosed        = errors.New("storage: closed")
)

// TenantLabel names the label used to attribute series to tenants.
const TenantLabel = "tenant_id"

// Config controls the storage engine.
type Config struct {
	Path               string
	Retention          time.Duration
	BlockWindow        time.Duration
	MaxSamplesPerChunk int
	MaxSeriesPerTenant int
	FlushInterval      time.Duration
}

// DefaultConfig returns the documented defaults.
func DefaultConfig() Config {
	return Config{
		Path:               "data",
		Retention:          15 * 24 * time.Hour,
		BlockWindow:        2 * time.Hour,
		MaxSamplesPerChunk: 120,
		MaxSeriesPerTenant: 0,
		FlushInterval:      30 * time.Second,
	}
}

// Stats holds monotonic counters updated along the append path.
type Stats struct {
	SamplesIn         atomic.Uint64
	SamplesDeduped    atomic.Uint64
	SamplesOutOfOrder atomic.Uint64
	SamplesRejected   atomic.Uint64
	SeriesCreated     atomic.Uint64
	ChunksFlushed     atomic.Uint64
	BlocksWritten     atomic.Uint64
	BytesFlushed      atomic.Uint64
}

// StatsSnapshot is a point-in-time view for /status and /metrics.
type StatsSnapshot struct {
	SamplesIn         uint64  `json:"samplesIn"`
	SamplesDeduped    uint64  `json:"samplesDeduped"`
	SamplesOutOfOrder uint64  `json:"samplesOutOfOrder"`
	SamplesRejected   uint64  `json:"samplesRejected"`
	SeriesCreated     uint64  `json:"seriesCreated"`
	ChunksFlushed     uint64  `json:"chunksFlushed"`
	BlocksWritten     uint64  `json:"blocksWritten"`
	BytesFlushed      uint64  `json:"bytesFlushed"`
	Series            int     `json:"series"`
	Blocks            int     `json:"blocks"`
	WALBytes          int64   `json:"walBytes"`
	BlockBytes        int64   `json:"blockBytes"`
	SamplesPerSec     float64 `json:"samplesPerSec"`
}

const shardCount = 16

type shard struct {
	mu     sync.RWMutex
	series map[uint64]*memSeries
}

type memSeries struct {
	mu        sync.Mutex
	labels    labels.Labels
	chunks    []*encoding.Chunk
	lastTs    int64
	lastValue float64
	hasLast   bool
}

// Storage is safe for concurrent use. One goroutine flushes and compacts;
// appends take only per-series locks plus the index read lock.
type Storage struct {
	cfg       Config
	log       *slog.Logger
	ix        *index.Index
	shards    [shardCount]*shard
	wal       *wal.WAL
	mu        sync.RWMutex
	blocks    []*Block
	tenantsMu sync.Mutex
	tenants   map[string]int
	stats     Stats
	rateMu    sync.Mutex
	ratePrev  uint64
	rateAt    time.Time
	rate      float64
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closed    atomic.Bool
}

// Open loads existing blocks, replays the WAL and starts background
// maintenance. Cancel ctx or call Close to stop it.
func Open(ctx context.Context, cfg Config, log *slog.Logger) (*Storage, error) {
	if cfg.Path == "" {
		cfg.Path = "data"
	}
	if cfg.Retention <= 0 {
		cfg.Retention = 15 * 24 * time.Hour
	}
	if cfg.BlockWindow <= 0 {
		cfg.BlockWindow = 2 * time.Hour
	}
	if cfg.MaxSamplesPerChunk <= 0 {
		cfg.MaxSamplesPerChunk = 120
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 30 * time.Second
	}
	if log == nil {
		log = slog.Default()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	blocksDir := filepath.Join(cfg.Path, "blocks")
	walDir := filepath.Join(cfg.Path, "wal")
	for _, d := range []string{cfg.Path, blocksDir, walDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	s := &Storage{cfg: cfg, log: log, ix: index.New(), tenants: map[string]int{}}
	s.ctx, s.cancel = context.WithCancel(ctx)
	for i := range s.shards {
		s.shards[i] = &shard{series: map[uint64]*memSeries{}}
	}
	if err := s.loadBlocks(blocksDir); err != nil {
		return nil, err
	}
	w, err := wal.Open(walDir)
	if err != nil {
		return nil, err
	}
	s.wal = w
	recovered := 0
	err = wal.Recover(walDir,
		func(ref uint64, l labels.Labels) error { return s.ix.AddWithRef(ref, l) },
		func(ref uint64, t int64, v float64) error {
			recovered++
			return s.appendRecovered(ref, t, v)
		},
	)
	if err != nil {
		w.Close()
		return nil, fmt.Errorf("storage: wal recovery: %w", err)
	}
	if recovered > 0 {
		s.log.Info("replayed WAL", "samples", recovered, "segment", w.Segment())
	}
	s.enforceRetention(time.Now())
	s.wg.Add(2)
	go s.flushLoop()
	go s.retentionLoop()
	return s, nil
}

func (s *Storage) loadBlocks(blocksDir string) error {
	entries, err := os.ReadDir(blocksDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(blocksDir, e.Name())
		if strings.HasSuffix(e.Name(), ".tmp") {
			os.RemoveAll(dir)
			continue
		}
		b, err := openBlock(dir)
		if err != nil {
			s.log.Warn("skipping unreadable block", "dir", dir, "err", err)
			continue
		}
		for ref, bs := range b.series {
			if err := s.ix.AddWithRef(ref, bs.labels); err != nil {
				s.log.Error("block series conflicts with index", "err", err)
			}
		}
		s.blocks = append(s.blocks, b)
	}
	sort.Slice(s.blocks, func(i, j int) bool { return s.blocks[i].meta.MinTime < s.blocks[j].meta.MinTime })
	return nil
}

// Close stops background work, flushes the head and releases the WAL.
func (s *Storage) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	s.cancel()
	s.wg.Wait()
	err := s.Flush()
	if werr := s.wal.Close(); err == nil {
		err = werr
	}
	for _, b := range s.blocksSnapshot() {
		b.Close()
	}
	return err
}

// Config returns the effective configuration.
func (s *Storage) Config() Config { return s.cfg }

// FlushLog pushes buffered WAL records to the operating system. The HTTP
// write path calls it once per request so acknowledged samples survive a
// process crash without paying an fsync per request.
func (s *Storage) FlushLog() error { return s.wal.Flush() }

// Index exposes the series catalog for metadata endpoints.
func (s *Storage) Index() *index.Index { return s.ix }

// Append writes one sample. Same-timestamp duplicates keep the first value
// and count as deduplicated; older timestamps are rejected as out of order.
func (s *Storage) Append(ctx context.Context, l labels.Labels, t int64, v float64) error {
	if s.closed.Load() {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(l) == 0 || math.IsNaN(v) {
		s.stats.SamplesRejected.Add(1)
		return ErrInvalidSample
	}
	l = labels.New(l)
	key := l.Key()
	ref, ok := s.ix.Get(key)
	if !ok {
		var err error
		ref, err = s.createSeries(l, key)
		if err != nil {
			s.stats.SamplesRejected.Add(1)
			return err
		}
	}
	ms := s.series(ref, l)
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.hasLast {
		if t == ms.lastTs {
			s.stats.SamplesDeduped.Add(1)
			return nil
		}
		if t < ms.lastTs {
			s.stats.SamplesOutOfOrder.Add(1)
			return ErrOutOfOrder
		}
	}
	// The WAL write happens under the series lock so records for one series
	// stay in timestamp order, which keeps replay in order too.
	if err := s.wal.LogSample(ref, t, v); err != nil {
		s.stats.SamplesRejected.Add(1)
		return err
	}
	s.appendToChunk(ms, t, v)
	ms.lastTs, ms.lastValue, ms.hasLast = t, v, true
	s.stats.SamplesIn.Add(1)
	return nil
}

func (s *Storage) createSeries(l labels.Labels, key string) (uint64, error) {
	_ = key
	tenant := l.Get(TenantLabel)
	if tenant == "" {
		tenant = "default"
	}
	s.tenantsMu.Lock()
	if s.cfg.MaxSeriesPerTenant > 0 && s.tenants[tenant] >= s.cfg.MaxSeriesPerTenant {
		s.tenantsMu.Unlock()
		return 0, fmt.Errorf("%w: tenant %q already has %d series", ErrTenantLimit, tenant, s.cfg.MaxSeriesPerTenant)
	}
	s.tenantsMu.Unlock()
	ref, created := s.ix.CreateOrGet(l)
	if !created {
		return ref, nil
	}
	if err := s.wal.LogSeries(ref, l); err != nil {
		return 0, err
	}
	s.tenantsMu.Lock()
	s.tenants[tenant]++
	s.tenantsMu.Unlock()
	s.stats.SeriesCreated.Add(1)
	return ref, nil
}

func (s *Storage) series(ref uint64, l labels.Labels) *memSeries {
	sh := s.shards[int(ref%shardCount)]
	sh.mu.RLock()
	ms := sh.series[ref]
	sh.mu.RUnlock()
	if ms != nil {
		return ms
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if ms = sh.series[ref]; ms != nil {
		return ms
	}
	ms = &memSeries{labels: l}
	sh.series[ref] = ms
	return ms
}

func (s *Storage) appendToChunk(ms *memSeries, t int64, v float64) {
	n := len(ms.chunks)
	if n == 0 {
		ms.chunks = append(ms.chunks, encoding.NewChunk())
	} else {
		c := ms.chunks[n-1]
		if c.NumSamples >= s.cfg.MaxSamplesPerChunk || t-c.MinTime >= int64(s.cfg.BlockWindow) {
			ms.chunks = append(ms.chunks, encoding.NewChunk())
		}
	}
	ms.chunks[len(ms.chunks)-1].Append(t, v)
}

// appendRecovered applies a WAL record without re-logging it. Samples that
// overlap an already flushed block are dropped so replay is idempotent.
func (s *Storage) appendRecovered(ref uint64, t int64, v float64) error {
	l, ok := s.ix.LabelsFor(ref)
	if !ok {
		return fmt.Errorf("storage: WAL sample for unknown series ref %d", ref)
	}
	ms := s.series(ref, l)
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.hasLast && t <= ms.lastTs {
		return nil
	}
	s.appendToChunk(ms, t, v)
	ms.lastTs, ms.lastValue, ms.hasLast = t, v, true
	return nil
}

func (s *Storage) blocksSnapshot() []*Block {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Block, len(s.blocks))
	copy(out, s.blocks)
	return out
}

// Snapshot reports counters and sizes. The ingest rate is an exponential
// moving average sampled when Snapshot is called.
func (s *Storage) Snapshot() StatsSnapshot {
	in := s.stats.SamplesIn.Load()
	now := time.Now()
	s.rateMu.Lock()
	if s.rateAt.IsZero() {
		s.rateAt = now
		s.ratePrev = in
	} else if dt := now.Sub(s.rateAt).Seconds(); dt >= 1 {
		inst := float64(in-s.ratePrev) / dt
		if s.rate == 0 {
			s.rate = inst
		} else {
			s.rate = 0.5*s.rate + 0.5*inst
		}
		s.rateAt = now
		s.ratePrev = in
	}
	rate := s.rate
	s.rateMu.Unlock()

	var blockBytes int64
	for _, b := range s.blocksSnapshot() {
		blockBytes += int64(len(b.data))
	}
	return StatsSnapshot{
		SamplesIn:         s.stats.SamplesIn.Load(),
		SamplesDeduped:    s.stats.SamplesDeduped.Load(),
		SamplesOutOfOrder: s.stats.SamplesOutOfOrder.Load(),
		SamplesRejected:   s.stats.SamplesRejected.Load(),
		SeriesCreated:     s.stats.SeriesCreated.Load(),
		ChunksFlushed:     s.stats.ChunksFlushed.Load(),
		BlocksWritten:     s.stats.BlocksWritten.Load(),
		BytesFlushed:      s.stats.BytesFlushed.Load(),
		Series:            s.ix.SeriesCount(),
		Blocks:            len(s.blocksSnapshot()),
		WALBytes:          s.wal.Size(),
		BlockBytes:        blockBytes,
		SamplesPerSec:     rate,
	}
}
