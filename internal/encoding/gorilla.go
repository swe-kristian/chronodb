// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package encoding

import (
	"math/bits"

	"github.com/swe-kristian/chronodb/internal/bstream"
)

// dodBits is the width of the small delta-of-delta window. Timestamps whose
// delta-of-delta falls in [-8192, 8191] cost 16 bits; larger jumps cost 66.
const dodBits = 14

// Bit flags for the delta-of-delta stream: a 0 bit means "same interval as
// before"; otherwise a second bit selects the 14-bit or 64-bit escape.
const (
	flagSame  = 0
	flagSized = 1
	sizeSmall = 0
	sizeLarge = 1
)

// tsEncoder writes timestamps as delta-of-delta. The first timestamp is a
// raw 64-bit value, later ones store the change in interval, so a series
// sampled at a fixed interval costs one bit per timestamp after the second.
type tsEncoder struct {
	w         bstream.Writer
	prevT     int64
	prevDelta int64
	count     int
}

func (e *tsEncoder) Write(t int64) {
	if e.count == 0 {
		e.w.WriteBits(uint64(t), 64)
		e.prevT = t
		e.count++
		return
	}
	d := t - e.prevT
	dod := d - e.prevDelta
	if e.count == 1 {
		dod = d
	}
	switch {
	case dod == 0:
		e.w.WriteBit(flagSame)
	case dod >= -(1<<13) && dod < (1<<13):
		e.w.WriteBit(flagSized)
		e.w.WriteBit(sizeSmall)
		e.w.WriteBits(uint64(dod)&0x3fff, dodBits)
	default:
		e.w.WriteBit(flagSized)
		e.w.WriteBit(sizeLarge)
		e.w.WriteBits(uint64(dod), 64)
	}
	e.prevDelta = d
	e.prevT = t
	e.count++
}

type tsDecoder struct {
	r         *bstream.Reader
	prevT     int64
	prevDelta int64
	count     int
}

func (d *tsDecoder) Next() (int64, error) {
	if d.count == 0 {
		v, err := d.r.ReadBits(64)
		if err != nil {
			return 0, err
		}
		d.prevT = int64(v)
		d.count++
		return d.prevT, nil
	}
	flag, err := d.r.ReadBit()
	if err != nil {
		return 0, err
	}
	var dod int64
	if flag != 0 {
		size, err := d.r.ReadBit()
		if err != nil {
			return 0, err
		}
		if size == sizeSmall {
			v, err := d.r.ReadBits(dodBits)
			if err != nil {
				return 0, err
			}
			if v&(1<<13) != 0 {
				v |= ^uint64(0x3fff)
			}
			dod = int64(v)
		} else {
			v, err := d.r.ReadBits(64)
			if err != nil {
				return 0, err
			}
			dod = int64(v)
		}
	}
	delta := d.prevDelta + dod
	d.prevT += delta
	d.prevDelta = delta
	d.count++
	return d.prevT, nil
}

// valEncoder writes float64 values as XOR against the previous value. A
// repeated value costs one bit; otherwise the leading and trailing zero runs
// of the XOR are elided, and a window can be reused for successive values.
type valEncoder struct {
	w            bstream.Writer
	prev         uint64
	prevLeading  uint8
	prevTrailing uint8
	count        int
}

func (e *valEncoder) Write(v float64) {
	x := float64bits(v)
	if e.count == 0 {
		e.w.WriteBits(x, 64)
		e.prev = x
		e.count++
		return
	}
	xor := e.prev ^ x
	if xor == 0 {
		e.w.WriteBit(0)
		e.count++
		return
	}
	e.w.WriteBit(1)
	leading := bits.LeadingZeros64(xor)
	trailing := bits.TrailingZeros64(xor)
	if leading >= 32 {
		leading = 31
	}
	if e.prevLeading != 0xff && uint8(leading) >= e.prevLeading && uint8(trailing) >= e.prevTrailing {
		e.w.WriteBit(0)
		e.w.WriteBits(xor>>e.prevTrailing, 64-int(e.prevLeading)-int(e.prevTrailing))
	} else {
		e.prevLeading, e.prevTrailing = uint8(leading), uint8(trailing)
		e.w.WriteBit(1)
		e.w.WriteBits(uint64(leading), 5)
		sigbits := 64 - leading - trailing
		// sigbits is in [1, 64]; storing sigbits-1 keeps it inside 6 bits.
		e.w.WriteBits(uint64(sigbits-1), 6)
		e.w.WriteBits(xor>>uint(trailing), sigbits)
	}
	e.prev = x
	e.count++
}

type valDecoder struct {
	r            *bstream.Reader
	prev         uint64
	prevLeading  uint8
	prevTrailing uint8
	count        int
}

func (d *valDecoder) Next() (float64, error) {
	if d.count == 0 {
		x, err := d.r.ReadBits(64)
		if err != nil {
			return 0, err
		}
		d.prev = x
		d.count++
		return float64frombits(x), nil
	}
	flag, err := d.r.ReadBit()
	if err != nil {
		return 0, err
	}
	if flag == 0 {
		d.count++
		return float64frombits(d.prev), nil
	}
	window, err := d.r.ReadBit()
	if err != nil {
		return 0, err
	}
	var xor uint64
	if window == 0 {
		n := 64 - int(d.prevLeading) - int(d.prevTrailing)
		v, err := d.r.ReadBits(n)
		if err != nil {
			return 0, err
		}
		xor = v << d.prevTrailing
	} else {
		lead, err := d.r.ReadBits(5)
		if err != nil {
			return 0, err
		}
		sig, err := d.r.ReadBits(6)
		if err != nil {
			return 0, err
		}
		sigbits := int(sig) + 1
		trailing := 64 - int(lead) - sigbits
		v, err := d.r.ReadBits(sigbits)
		if err != nil {
			return 0, err
		}
		xor = v << uint(trailing)
		d.prevLeading, d.prevTrailing = uint8(lead), uint8(trailing)
	}
	d.prev ^= xor
	d.count++
	return float64frombits(d.prev), nil
}
