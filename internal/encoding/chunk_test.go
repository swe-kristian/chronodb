// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package encoding

import (
	"encoding/binary"
	"math"
	"math/rand"
	"testing"
)

func decodeAll(t *testing.T, c *Chunk) [][2]any {
	t.Helper()
	var out [][2]any
	it := c.Iterator()
	for it.Next() {
		ts, v := it.At()
		out = append(out, [2]any{ts, v})
	}
	if err := it.Err(); err != nil {
		t.Fatalf("iterator error: %v", err)
	}
	return out
}

func roundTrip(t *testing.T, ts []int64, vs []float64) {
	t.Helper()
	c := NewChunk()
	for i := range ts {
		c.Append(ts[i], vs[i])
	}
	got := decodeAll(t, c)
	if len(got) != len(ts) {
		t.Fatalf("in-memory: got %d samples want %d", len(got), len(ts))
	}
	d, err := DecodeChunk(c.Bytes())
	if err != nil {
		t.Fatalf("DecodeChunk: %v", err)
	}
	got = decodeAll(t, d)
	if len(got) != len(ts) {
		t.Fatalf("serialized: got %d samples want %d", len(got), len(ts))
	}
	for i := range ts {
		if got[i][0].(int64) != ts[i] {
			t.Fatalf("sample %d: ts %d want %d", i, got[i][0], ts[i])
		}
		if math.Float64bits(got[i][1].(float64)) != math.Float64bits(vs[i]) {
			t.Fatalf("sample %d: value %v want %v", i, got[i][1], vs[i])
		}
	}
	maxTs := ts[0]
	for _, t := range ts {
		if t > maxTs {
			maxTs = t
		}
	}
	if d.MinTime != ts[0] || d.MaxTime != maxTs {
		t.Fatalf("header range %d..%d want %d..%d", d.MinTime, d.MaxTime, ts[0], maxTs)
	}
}

func TestChunkRoundTrip(t *testing.T) {
	var ts []int64
	var vs []float64
	for i := 0; i < 120; i++ {
		ts = append(ts, int64(i)*15000)
		vs = append(vs, 100+50*math.Sin(float64(i)/7)+math.Float64frombits(rand.Uint64()%1000))
	}
	roundTrip(t, ts, vs)

	var cts []int64
	var cvs []float64
	for i := 0; i < 10; i++ {
		cts = append(cts, int64(i)*60000)
		cvs = append(cvs, 42)
	}
	roundTrip(t, cts, cvs)

	// A single sample and an empty chunk both serialize.
	roundTrip(t, []int64{1700000000000}, []float64{-1.5})
	empty := NewChunk()
	if d, err := DecodeChunk(empty.Bytes()); err != nil || d.NumSamples != 0 {
		t.Fatalf("empty chunk decode: %v %+v", err, d)
	}
}

func TestDeltaOfDeltaEdgeCases(t *testing.T) {
	// dod: +1000 first, 0, +8191 (max 14-bit), -8192 (min 14-bit), then a jump
	// that needs the 64-bit escape and a negative jump that does too.
	ts := []int64{0, 1000, 2000, 2000 + 1000 + 8191, 2000 + 1000 + 8191 + 1000 - 8192}
	ts = append(ts, ts[4]+(1<<40))
	ts = append(ts, ts[5]-(1<<40)+1000)
	vs := make([]float64, len(ts))
	for i := range vs {
		vs[i] = float64(i)
	}
	roundTrip(t, ts, vs)
}

func TestXOREdgeCases(t *testing.T) {
	vs := []float64{1, 1, -1, 1, 0, math.SmallestNonzeroFloat64, math.MaxFloat64, 1e-300, 1e300, 1 + 1e-15, math.Copysign(0, -1)}
	ts := make([]int64, len(vs))
	for i := range ts {
		ts[i] = int64(i) * 1000
	}
	roundTrip(t, ts, vs)
}

func TestLeadingZeroWindowReuse(t *testing.T) {
	// Values that differ only in low mantissa bits reuse the previous window.
	ts := []int64{0, 1000, 2000, 3000}
	vs := []float64{1.0000001, 1.0000002, 1.0000003, 1.0000004}
	roundTrip(t, ts, vs)
}

func TestCompressionRatio(t *testing.T) {
	c := NewChunk()
	n := 120
	for i := 0; i < n; i++ {
		c.Append(int64(i)*15000, 1000+100*math.Sin(float64(i)/10)+float64(i%7))
	}
	raw := n * 16
	enc := len(c.Bytes())
	t.Logf("compression: %d samples, raw %d bytes, chunk %d bytes, ratio %.2fx", n, raw, enc, float64(raw)/float64(enc))
	if enc >= raw {
		t.Fatalf("chunk %d bytes is not smaller than raw %d", enc, raw)
	}
}

func FuzzChunkRoundTrip(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	f.Fuzz(func(t *testing.T, data []byte) {
		c := NewChunk()
		var prev int64
		for i := 0; i+16 <= len(data); i += 16 {
			prev += int64(binary.LittleEndian.Uint64(data[i:])%1000000) + 1
			v := math.Float64frombits(binary.LittleEndian.Uint64(data[i+8:]))
			c.Append(prev, v)
		}
		d, err := DecodeChunk(c.Bytes())
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		src, dst := c.Iterator(), d.Iterator()
		for {
			a, b := src.Next(), dst.Next()
			if a != b {
				t.Fatalf("length mismatch")
			}
			if !a {
				break
			}
			ts1, v1 := src.At()
			ts2, v2 := dst.At()
			if ts1 != ts2 || math.Float64bits(v1) != math.Float64bits(v2) {
				t.Fatalf("sample mismatch (%d,%v) vs (%d,%v)", ts1, v1, ts2, v2)
			}
		}
	})
}
