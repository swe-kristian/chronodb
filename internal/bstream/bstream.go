// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package bstream implements the MSB-first bit stream used by the Gorilla
// style chunk encoders.
package bstream

import "errors"

// ErrEOF is returned when a read runs past the end of the stream.
var ErrEOF = errors.New("bstream: unexpected end of stream")

// Writer appends bits to an in-memory byte slice.
type Writer struct {
	buf   []byte
	count int
}

// NewWriter returns an empty writer.
func NewWriter() *Writer { return &Writer{} }

// Reset empties the writer while keeping its buffer.
func (w *Writer) Reset() {
	w.buf = w.buf[:0]
	w.count = 0
}

// Bits reports the number of bits written so far.
func (w *Writer) Bits() int { return w.count }

// Bytes returns the written bytes. The final byte may hold unwritten low bits.
func (w *Writer) Bytes() []byte { return w.buf }

// WriteBit appends one bit.
func (w *Writer) WriteBit(bit uint64) {
	if w.count%8 == 0 {
		w.buf = append(w.buf, 0)
	}
	if bit != 0 {
		w.buf[len(w.buf)-1] |= 1 << (7 - uint(w.count%8))
	}
	w.count++
}

// WriteBits appends the low nbits of u, most significant bit first.
// nbits must be in [0, 64].
func (w *Writer) WriteBits(u uint64, nbits int) {
	if nbits <= 0 {
		return
	}
	if nbits > 64 {
		nbits = 64
	}
	u = u << (64 - nbits)
	for nbits > 0 && w.count%8 != 0 {
		w.WriteBit(u >> 63)
		u <<= 1
		nbits--
	}
	for nbits >= 8 {
		w.buf = append(w.buf, byte(u>>56))
		w.count += 8
		u <<= 8
		nbits -= 8
	}
	for nbits > 0 {
		w.WriteBit(u >> 63)
		u <<= 1
		nbits--
	}
}

// Reader consumes bits from a byte slice.
type Reader struct {
	buf []byte
	pos int
}

// NewReader wraps buf.
func NewReader(buf []byte) *Reader { return &Reader{buf: buf} }

// ReadBit returns the next bit.
func (r *Reader) ReadBit() (uint64, error) {
	i := r.pos / 8
	if i >= len(r.buf) {
		return 0, ErrEOF
	}
	bit := (r.buf[i] >> (7 - uint(r.pos%8))) & 1
	r.pos++
	return uint64(bit), nil
}

// ReadBits returns the next nbits as a uint64, most significant bit first.
func (r *Reader) ReadBits(nbits int) (uint64, error) {
	if nbits < 0 || nbits > 64 {
		return 0, ErrEOF
	}
	var v uint64
	for nbits > 0 && r.pos%8 != 0 {
		bit, err := r.ReadBit()
		if err != nil {
			return 0, err
		}
		v = v<<1 | bit
		nbits--
	}
	for nbits >= 8 {
		i := r.pos / 8
		if i >= len(r.buf) {
			return 0, ErrEOF
		}
		v = v<<8 | uint64(r.buf[i])
		r.pos += 8
		nbits -= 8
	}
	for nbits > 0 {
		bit, err := r.ReadBit()
		if err != nil {
			return 0, err
		}
		v = v<<1 | bit
		nbits--
	}
	return v, nil
}
