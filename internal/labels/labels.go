// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package labels defines the label set type shared by the index, WAL,
// storage and query layers.
package labels

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// Label is a single name/value pair.
type Label struct {
	Name  string
	Value string
}

// Labels is a label set. Map keys derived from it (see Key) are canonical
// only when the slice is sorted by name.
type Labels []Label

// New returns a sorted copy of l.
func New(l Labels) Labels {
	out := make(Labels, len(l))
	copy(out, l)
	Sort(out)
	return out
}

// Sort orders l by label name.
func Sort(l Labels) {
	sort.Slice(l, func(i, j int) bool { return l[i].Name < l[j].Name })
}

// Get returns the value of the named label or "" when absent.
func (l Labels) Get(name string) string {
	for _, lp := range l {
		if lp.Name == name {
			return lp.Value
		}
	}
	return ""
}

// Has reports whether the named label is present.
func (l Labels) Has(name string) bool {
	for _, lp := range l {
		if lp.Name == name {
			return true
		}
	}
	return false
}

// Key returns a canonical string key for a sorted label set.
func (l Labels) Key() string {
	n := 2
	for _, lp := range l {
		n += len(lp.Name) + len(lp.Value) + 2
	}
	var b strings.Builder
	b.Grow(n)
	for _, lp := range l {
		b.WriteString(lp.Name)
		b.WriteByte(0xff)
		b.WriteString(lp.Value)
		b.WriteByte(0xfe)
	}
	return b.String()
}

// String renders the set in PromQL selector syntax.
func (l Labels) String() string {
	var b strings.Builder
	b.WriteByte('{')
	for i, lp := range l {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(lp.Name)
		b.WriteString(`="`)
		b.WriteString(lp.Value)
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// Encode serializes l with a u16 count prefix and length-prefixed strings.
func Encode(l Labels) []byte {
	n := 2
	for _, lp := range l {
		n += 1 + len(lp.Name) + 2 + len(lp.Value)
	}
	buf := make([]byte, 0, n)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(l)))
	for _, lp := range l {
		buf = append(buf, byte(len(lp.Name)))
		buf = append(buf, lp.Name...)
		buf = binary.LittleEndian.AppendUint16(buf, uint16(len(lp.Value)))
		buf = append(buf, lp.Value...)
	}
	return buf
}

// Decode parses a label set from the front of b and reports the bytes consumed.
func Decode(b []byte) (Labels, int, error) {
	if len(b) < 2 {
		return nil, 0, fmt.Errorf("labels: truncated label count")
	}
	count := int(binary.LittleEndian.Uint16(b))
	off := 2
	out := make(Labels, 0, count)
	for i := 0; i < count; i++ {
		if off >= len(b) {
			return nil, 0, fmt.Errorf("labels: truncated label name length")
		}
		nameLen := int(b[off])
		off++
		if off+nameLen > len(b) {
			return nil, 0, fmt.Errorf("labels: truncated label name")
		}
		name := string(b[off : off+nameLen])
		off += nameLen
		if off+2 > len(b) {
			return nil, 0, fmt.Errorf("labels: truncated value length")
		}
		valLen := int(binary.LittleEndian.Uint16(b[off:]))
		off += 2
		if off+valLen > len(b) {
			return nil, 0, fmt.Errorf("labels: truncated label value")
		}
		out = append(out, Label{Name: name, Value: string(b[off : off+valLen])})
		off += valLen
	}
	return out, off, nil
}
