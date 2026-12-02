// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package encoding implements the columnar chunk format: one Gorilla style
// timestamp stream and one XOR value stream per series chunk.
package encoding

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/swe-kristian/chronodb/internal/bstream"
)

const (
	formatVersion = 1
	chunkMagic    = "CHK1"
	headerSize    = 55
)

func float64bits(v float64) uint64     { return math.Float64bits(v) }
func float64frombits(b uint64) float64 { return math.Float64frombits(b) }

// Chunk holds up to a few hundred samples of one series inside a time
// window. Writable chunks keep live encoders; chunks decoded from bytes are
// read-only and backed by the caller's buffer.
type Chunk struct {
	NumSamples int
	MinTime    int64
	MaxTime    int64
	MinValue   float64
	MaxValue   float64

	ts       *tsEncoder
	val      *valEncoder
	tsBytes  []byte
	valBytes []byte
	tsBits   int
	valBits  int
	decoded  bool
}

// NewChunk returns a writable, empty chunk.
func NewChunk() *Chunk {
	return &Chunk{ts: &tsEncoder{}, val: &valEncoder{}}
}

// Append adds a sample. Timestamps must be strictly increasing; the storage
// layer enforces that before calling.
func (c *Chunk) Append(t int64, v float64) {
	if c.decoded {
		return
	}
	if c.NumSamples == 0 {
		c.MinTime, c.MaxTime = t, t
		c.MinValue, c.MaxValue = v, v
	} else {
		if t < c.MinTime {
			c.MinTime = t
		}
		if t > c.MaxTime {
			c.MaxTime = t
		}
		if v < c.MinValue {
			c.MinValue = v
		}
		if v > c.MaxValue {
			c.MaxValue = v
		}
	}
	c.ts.Write(t)
	c.val.Write(v)
	c.NumSamples++
}

func (c *Chunk) streams() (ts, val []byte) {
	if c.decoded {
		return c.tsBytes, c.valBytes
	}
	return c.ts.w.Bytes(), c.val.w.Bytes()
}

func (c *Chunk) bitCounts() (ts, val int) {
	if c.decoded {
		return c.tsBits, c.valBits
	}
	return c.ts.w.Bits(), c.val.w.Bits()
}

// Bytes serializes the chunk: fixed header, timestamp stream, value stream.
func (c *Chunk) Bytes() []byte {
	ts, val := c.streams()
	tsBits, valBits := c.bitCounts()
	buf := make([]byte, headerSize, headerSize+len(ts)+len(val))
	copy(buf[0:4], chunkMagic)
	buf[4] = formatVersion
	binary.LittleEndian.PutUint16(buf[5:], uint16(c.NumSamples))
	binary.LittleEndian.PutUint64(buf[7:], uint64(c.MinTime))
	binary.LittleEndian.PutUint64(buf[15:], uint64(c.MaxTime))
	binary.LittleEndian.PutUint64(buf[23:], float64bits(c.MinValue))
	binary.LittleEndian.PutUint64(buf[31:], float64bits(c.MaxValue))
	binary.LittleEndian.PutUint32(buf[39:], uint32(tsBits))
	binary.LittleEndian.PutUint32(buf[43:], uint32(valBits))
	binary.LittleEndian.PutUint32(buf[47:], uint32(len(ts)))
	binary.LittleEndian.PutUint32(buf[51:], uint32(len(val)))
	buf = append(buf, ts...)
	buf = append(buf, val...)
	return buf
}

// ChunkHeader is the summary stored at the front of every chunk.
type ChunkHeader struct {
	NumSamples int
	MinTime    int64
	MaxTime    int64
	MinValue   float64
	MaxValue   float64
}

// DecodeHeader parses the fixed header without touching the streams.
func DecodeHeader(b []byte) (ChunkHeader, error) {
	if len(b) < headerSize {
		return ChunkHeader{}, fmt.Errorf("encoding: chunk shorter than header: %d bytes", len(b))
	}
	if string(b[0:4]) != chunkMagic {
		return ChunkHeader{}, fmt.Errorf("encoding: bad chunk magic %q", b[0:4])
	}
	if b[4] != formatVersion {
		return ChunkHeader{}, fmt.Errorf("encoding: unsupported chunk format %d", b[4])
	}
	return ChunkHeader{
		NumSamples: int(binary.LittleEndian.Uint16(b[5:])),
		MinTime:    int64(binary.LittleEndian.Uint64(b[7:])),
		MaxTime:    int64(binary.LittleEndian.Uint64(b[15:])),
		MinValue:   float64frombits(binary.LittleEndian.Uint64(b[23:])),
		MaxValue:   float64frombits(binary.LittleEndian.Uint64(b[31:])),
	}, nil
}

// DecodeChunk wraps serialized chunk bytes. The returned chunk aliases b.
func DecodeChunk(b []byte) (*Chunk, error) {
	h, err := DecodeHeader(b)
	if err != nil {
		return nil, err
	}
	tsBits := int(binary.LittleEndian.Uint32(b[39:]))
	valBits := int(binary.LittleEndian.Uint32(b[43:]))
	tsLen := int(binary.LittleEndian.Uint32(b[47:]))
	valLen := int(binary.LittleEndian.Uint32(b[51:]))
	if headerSize+tsLen+valLen > len(b) {
		return nil, fmt.Errorf("encoding: chunk streams exceed buffer: need %d have %d", headerSize+tsLen+valLen, len(b))
	}
	return &Chunk{
		NumSamples: h.NumSamples,
		MinTime:    h.MinTime,
		MaxTime:    h.MaxTime,
		MinValue:   h.MinValue,
		MaxValue:   h.MaxValue,
		tsBytes:    b[headerSize : headerSize+tsLen],
		valBytes:   b[headerSize+tsLen : headerSize+tsLen+valLen],
		tsBits:     tsBits,
		valBits:    valBits,
		decoded:    true,
	}, nil
}

// Iterator decodes samples in order. It is not safe for concurrent use.
type Iterator struct {
	left int
	ts   *tsDecoder
	val  *valDecoder
	t    int64
	v    float64
	err  error
}

// Iterator starts a new decoder over the chunk's current bytes.
func (c *Chunk) Iterator() *Iterator {
	ts, val := c.streams()
	return &Iterator{
		left: c.NumSamples,
		ts:   &tsDecoder{r: bstream.NewReader(ts)},
		val:  &valDecoder{r: bstream.NewReader(val)},
	}
}

// Next advances to the next sample and reports whether one is available.
func (it *Iterator) Next() bool {
	if it.err != nil || it.left == 0 {
		return false
	}
	t, err := it.ts.Next()
	if err != nil {
		it.err = err
		return false
	}
	v, err := it.val.Next()
	if err != nil {
		it.err = err
		return false
	}
	it.t, it.v = t, v
	it.left--
	return true
}

// At returns the current sample.
func (it *Iterator) At() (int64, float64) { return it.t, it.v }

// Err reports the first decode error, if any.
func (it *Iterator) Err() error { return it.err }
