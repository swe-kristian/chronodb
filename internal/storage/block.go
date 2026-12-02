// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swe-kristian/chronodb/internal/encoding"
	"github.com/swe-kristian/chronodb/internal/labels"
)

const (
	blockMagic   = "CHDB"
	blockVersion = 1
	blockHeader  = 5
)

// Meta describes a block on disk.
type Meta struct {
	MinTime    int64  `json:"minTime"`
	MaxTime    int64  `json:"maxTime"`
	NumSamples int    `json:"numSamples"`
	NumSeries  int    `json:"numSeries"`
	Created    string `json:"created"`
	Format     int    `json:"format"`
}

type chunkRef struct {
	start, end uint32
	minT, maxT int64
}

type blockSeries struct {
	labels labels.Labels
	chunks []chunkRef
}

// Block is an immutable, memory-mapped columnar file plus its parsed index.
type Block struct {
	dir        string
	meta       Meta
	f          *os.File
	data       []byte
	mmapped    bool
	series     map[uint64]*blockSeries
	numSamples int
	createdAt  time.Time
}

type blockEntry struct {
	ref    uint64
	labels labels.Labels
	chunks [][]byte
}

// writeBlock serializes entries into a new directory under blocksDir. The
// directory is written under a .tmp name and renamed, so a crash never
// leaves a half-written block visible.
func writeBlock(blocksDir string, entries []blockEntry) (*Block, error) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].ref < entries[j].ref })
	meta := Meta{MinTime: int64(1) << 62, MaxTime: -(int64(1) << 62), Created: time.Now().UTC().Format(time.RFC3339), Format: blockVersion}
	for _, e := range entries {
		meta.NumSeries++
		for _, cb := range e.chunks {
			h, err := encoding.DecodeHeader(cb)
			if err != nil {
				return nil, err
			}
			meta.NumSamples += h.NumSamples
			if h.MinTime < meta.MinTime {
				meta.MinTime = h.MinTime
			}
			if h.MaxTime > meta.MaxTime {
				meta.MaxTime = h.MaxTime
			}
		}
	}
	if meta.NumSamples == 0 {
		return nil, nil
	}
	data := encodeBlock(entries)
	tmp := filepath.Join(blocksDir, fmt.Sprintf("%013d-%013d-%d.tmp", meta.MinTime, meta.MaxTime, time.Now().UnixNano()))
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, err
	}
	if err := writeFileSync(filepath.Join(tmp, "data"), data); err != nil {
		return nil, err
	}
	mb, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeFileSync(filepath.Join(tmp, "meta.json"), mb); err != nil {
		return nil, err
	}
	if err := syncDir(tmp); err != nil {
		return nil, err
	}
	final := strings.TrimSuffix(tmp, ".tmp")
	if err := os.Rename(tmp, final); err != nil {
		return nil, err
	}
	if err := syncDir(blocksDir); err != nil {
		return nil, err
	}
	return openBlock(final)
}

func encodeBlock(entries []blockEntry) []byte {
	size := blockHeader + 4
	for _, e := range entries {
		size += 8 + len(labels.Encode(e.labels)) + 4
		for _, c := range e.chunks {
			size += 4 + len(c)
		}
	}
	buf := make([]byte, 0, size)
	buf = append(buf, blockMagic...)
	buf = append(buf, blockVersion)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(entries)))
	for _, e := range entries {
		buf = binary.LittleEndian.AppendUint64(buf, e.ref)
		buf = append(buf, labels.Encode(e.labels)...)
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(e.chunks)))
		for _, c := range e.chunks {
			buf = binary.LittleEndian.AppendUint32(buf, uint32(len(c)))
			buf = append(buf, c...)
		}
	}
	return buf
}

func writeFileSync(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func openBlock(dir string) (*Block, error) {
	mb, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, err
	}
	var meta Meta
	if err := json.Unmarshal(mb, &meta); err != nil {
		return nil, err
	}
	if meta.Format != blockVersion {
		return nil, fmt.Errorf("storage: block %s has unsupported format %d", dir, meta.Format)
	}
	b := &Block{dir: dir, meta: meta, series: map[uint64]*blockSeries{}}
	if b.createdAt, err = time.Parse(time.RFC3339, meta.Created); err != nil {
		b.createdAt = time.Time{}
	}
	f, err := os.Open(filepath.Join(dir, "data"))
	if err != nil {
		return nil, err
	}
	b.f = f
	if err := b.mapFile(); err != nil {
		f.Close()
		return nil, err
	}
	if err := b.parse(); err != nil {
		b.Close()
		return nil, err
	}
	return b, nil
}

func (b *Block) parse() error {
	d := b.data
	if len(d) < blockHeader+4 || string(d[0:4]) != blockMagic || d[4] != blockVersion {
		return fmt.Errorf("storage: block %s has a bad header", b.dir)
	}
	numSeries := int(binary.LittleEndian.Uint32(d[5:]))
	off := 9
	need := func(n int) error {
		if off+n > len(d) {
			return fmt.Errorf("storage: block %s truncated at offset %d", b.dir, off)
		}
		return nil
	}
	for i := 0; i < numSeries; i++ {
		if err := need(8); err != nil {
			return err
		}
		ref := binary.LittleEndian.Uint64(d[off:])
		off += 8
		l, n, err := labels.Decode(d[off:])
		if err != nil {
			return fmt.Errorf("storage: block %s: %w", b.dir, err)
		}
		off += n
		if err := need(4); err != nil {
			return err
		}
		numChunks := int(binary.LittleEndian.Uint32(d[off:]))
		off += 4
		chunks := make([]chunkRef, 0, numChunks)
		for j := 0; j < numChunks; j++ {
			if err := need(4); err != nil {
				return err
			}
			length := int(binary.LittleEndian.Uint32(d[off:]))
			off += 4
			if err := need(length); err != nil {
				return err
			}
			h, err := encoding.DecodeHeader(d[off : off+length])
			if err != nil {
				return fmt.Errorf("storage: block %s: %w", b.dir, err)
			}
			chunks = append(chunks, chunkRef{start: uint32(off), end: uint32(off + length), minT: h.MinTime, maxT: h.MaxTime})
			off += length
			b.numSamples += h.NumSamples
		}
		b.series[ref] = &blockSeries{labels: l, chunks: chunks}
	}
	return nil
}

// Close releases the mapping and file handle.
func (b *Block) Close() {
	if b.data != nil && b.mmapped {
		munmap(b.data)
	}
	b.data = nil
	if b.f != nil {
		b.f.Close()
		b.f = nil
	}
}
