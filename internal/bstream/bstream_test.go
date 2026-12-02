// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package bstream

import (
	"math/rand"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	w := NewWriter()
	w.WriteBit(1)
	w.WriteBits(0xdeadbeef, 32)
	w.WriteBits(1<<63, 64)
	w.WriteBits(5, 3)
	w.WriteBit(0)
	w.WriteBits(0, 0)
	r := NewReader(w.Bytes())
	if b, _ := r.ReadBit(); b != 1 {
		t.Fatalf("bit %d", b)
	}
	if v, err := r.ReadBits(32); err != nil || v != 0xdeadbeef {
		t.Fatalf("32 bits: %x %v", v, err)
	}
	if v, err := r.ReadBits(64); err != nil || v != 1<<63 {
		t.Fatalf("64 bits: %x %v", v, err)
	}
	if v, err := r.ReadBits(3); err != nil || v != 5 {
		t.Fatalf("3 bits: %x %v", v, err)
	}
	if b, _ := r.ReadBit(); b != 0 {
		t.Fatalf("final bit %d", b)
	}
	// The writer pads the final byte. The padding bits read as zero; the
	// next bit after them must be EOF.
	for i := 0; i < 8; i++ {
		_, err := r.ReadBit()
		if err == ErrEOF {
			return
		}
		if err != nil {
			t.Fatalf("padding read: %v", err)
		}
	}
	t.Fatal("reader did not reach EOF within the padding byte")
}

func TestRandomRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for round := 0; round < 50; round++ {
		w := NewWriter()
		type pair struct {
			v uint64
			n int
		}
		var pairs []pair
		for i := 0; i < 200; i++ {
			n := rng.Intn(65)
			var v uint64
			if n > 0 {
				v = rng.Uint64() & (uint64(1)<<uint(n) - 1)
				if n == 64 {
					v = rng.Uint64()
				}
			}
			pairs = append(pairs, pair{v, n})
			w.WriteBits(v, n)
		}
		r := NewReader(w.Bytes())
		for _, p := range pairs {
			got, err := r.ReadBits(p.n)
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
			if p.n == 64 && got != p.v || p.n < 64 && got != p.v {
				t.Fatalf("round %d: got %x want %x (%d bits)", round, got, p.v, p.n)
			}
		}
	}
}
