// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package wal implements the write-ahead log that makes ingested samples
// durable until the head is flushed to a block.
package wal

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/swe-kristian/chronodb/internal/labels"
)

const (
	recSeries byte = 1
	recSample byte = 2

	recHeaderLen = 1 + 4 + 4 // type, payload length, CRC32 of payload
	maxRecordLen = 1 << 20
	bufSize      = 1 << 16
)

// WAL is an append-only log split into numbered segments. A checkpoint file
// names the first segment still needed for recovery; segments before it are
// deleted once their samples live in a block.
type WAL struct {
	mu      sync.Mutex
	dir     string
	f       *os.File
	w       *bufio.Writer
	seg     int
	written int64
}

// Open creates or reopens the log directory and trims a torn tail record
// left by a crash so appends stay readable.
func Open(dir string) (*WAL, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	seg := 1
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if n, ok := parseSegment(e.Name()); ok && n > seg {
			seg = n
		}
	}
	w := &WAL{dir: dir, seg: seg}
	path := filepath.Join(dir, segmentName(seg))
	if err := truncateToValid(path); err != nil {
		return nil, err
	}
	if err := w.openSegment(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *WAL) openSegment() error {
	if w.f != nil {
		if err := w.w.Flush(); err != nil {
			return err
		}
		if err := w.f.Close(); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(filepath.Join(w.dir, segmentName(w.seg)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f = f
	w.w = bufio.NewWriterSize(f, bufSize)
	w.written = st.Size()
	return nil
}

// LogSeries records a series definition before any of its samples.
func (w *WAL) LogSeries(ref uint64, l labels.Labels) error {
	payload := make([]byte, 0, 32)
	payload = binary.LittleEndian.AppendUint64(payload, ref)
	payload = append(payload, labels.Encode(l)...)
	return w.writeRec(recSeries, payload)
}

// LogSample records one sample.
func (w *WAL) LogSample(ref uint64, t int64, v float64) error {
	var payload [24]byte
	binary.LittleEndian.PutUint64(payload[0:], ref)
	binary.LittleEndian.PutUint64(payload[8:], uint64(t))
	binary.LittleEndian.PutUint64(payload[16:], math.Float64bits(v))
	return w.writeRec(recSample, payload[:])
}

func (w *WAL) writeRec(typ byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var hdr [recHeaderLen]byte
	hdr[0] = typ
	binary.LittleEndian.PutUint32(hdr[1:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(hdr[5:], crc32.ChecksumIEEE(payload))
	if _, err := w.w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.w.Write(payload); err != nil {
		return err
	}
	w.written += int64(recHeaderLen + len(payload))
	return nil
}

// Flush pushes buffered records to the file. The HTTP write path calls it
// once per request so a process crash loses nothing that was acknowledged.
func (w *WAL) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Flush()
}

// Sync flushes and fsyncs the active segment.
func (w *WAL) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.w.Flush(); err != nil {
		return err
	}
	return w.f.Sync()
}

// Size reports bytes handed to the active segment, including buffered data.
func (w *WAL) Size() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.written
}

// Segment reports the active segment number.
func (w *WAL) Segment() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seg
}

// Rotate starts a new segment and writes the checkpoint that lets recovery
// skip everything before it. Call it only after the samples in older
// segments are durable in a block.
func (w *WAL) Rotate() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.w.Flush(); err != nil {
		return err
	}
	if err := w.f.Sync(); err != nil {
		return err
	}
	next := w.seg + 1
	w.seg = next
	if err := w.openSegment(); err != nil {
		return err
	}
	if err := writeCheckpoint(w.dir, next); err != nil {
		return err
	}
	removeSegmentsBefore(w.dir, next)
	return nil
}

// Close flushes and closes the active segment.
func (w *WAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	if err := w.w.Flush(); err != nil {
		w.f.Close()
		return err
	}
	err := w.f.Close()
	w.f = nil
	return err
}

func segmentName(seg int) string { return fmt.Sprintf("%06d.log", seg) }

func parseSegment(name string) (int, bool) {
	if !strings.HasSuffix(name, ".log") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(name, ".log"))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

type checkpoint struct {
	Start string `json:"start"`
}

func writeCheckpoint(dir string, seg int) error {
	b, err := json.Marshal(checkpoint{Start: segmentName(seg)})
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "checkpoint.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := syncDir(dir); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "checkpoint.json"))
}

func readCheckpoint(dir string) int {
	b, err := os.ReadFile(filepath.Join(dir, "checkpoint.json"))
	if err != nil {
		return 1
	}
	var cp checkpoint
	if err := json.Unmarshal(b, &cp); err != nil {
		return 1
	}
	if n, ok := parseSegment(cp.Start); ok {
		return n
	}
	return 1
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func removeSegmentsBefore(dir string, seg int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if n, ok := parseSegment(e.Name()); ok && n < seg {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func truncateToValid(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	valid, err := forEachRecord(data, nil)
	if err != nil {
		return err
	}
	if valid < len(data) {
		return os.Truncate(path, int64(valid))
	}
	return nil
}

// forEachRecord walks length-prefixed, CRC-checked records and returns the
// offset of the first invalid or incomplete record. fn may be nil.
func forEachRecord(data []byte, fn func(typ byte, payload []byte) error) (int, error) {
	off := 0
	for off+recHeaderLen <= len(data) {
		length := int(binary.LittleEndian.Uint32(data[off+1:]))
		if length > maxRecordLen {
			break
		}
		end := off + recHeaderLen + length
		if end > len(data) {
			break
		}
		payload := data[off+recHeaderLen : end]
		if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(data[off+5:]) {
			break
		}
		if fn != nil {
			if err := fn(data[off], payload); err != nil {
				return off, err
			}
		}
		off = end
	}
	return off, nil
}

// Recover replays every segment from the checkpoint onward. onSeries is
// called before any sample that references it. Replaying stops at the first
// corrupt record in a segment and continues with the next segment.
func Recover(dir string, onSeries func(ref uint64, l labels.Labels) error, onSample func(ref uint64, t int64, v float64) error) error {
	start := readCheckpoint(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var segs []int
	for _, e := range entries {
		if n, ok := parseSegment(e.Name()); ok && n >= start {
			segs = append(segs, n)
		}
	}
	sort.Ints(segs)
	for _, n := range segs {
		if err := replaySegment(filepath.Join(dir, segmentName(n)), onSeries, onSample); err != nil {
			return err
		}
	}
	return nil
}

func replaySegment(path string, onSeries func(uint64, labels.Labels) error, onSample func(uint64, int64, float64) error) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_, err = forEachRecord(data, func(typ byte, payload []byte) error {
		switch typ {
		case recSeries:
			if len(payload) < 8 {
				return nil
			}
			ref := binary.LittleEndian.Uint64(payload)
			l, _, err := labels.Decode(payload[8:])
			if err != nil {
				return err
			}
			return onSeries(ref, l)
		case recSample:
			if len(payload) != 24 {
				return nil
			}
			return onSample(
				binary.LittleEndian.Uint64(payload[0:]),
				int64(binary.LittleEndian.Uint64(payload[8:])),
				math.Float64frombits(binary.LittleEndian.Uint64(payload[16:])),
			)
		default:
			return nil
		}
	})
	return err
}
