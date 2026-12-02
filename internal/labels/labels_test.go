// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package labels

import "testing"

func TestKeyIsOrderIndependent(t *testing.T) {
	a := Labels{{Name: "b", Value: "2"}, {Name: "a", Value: "1"}}
	b := Labels{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}}
	if New(a).Key() != New(b).Key() {
		t.Fatal("sorted copies must share a key")
	}
	if a[0].Name != "b" {
		t.Fatal("New must not reorder the caller's slice")
	}
}

func TestEncodeDecode(t *testing.T) {
	l := New(Labels{{Name: "__name__", Value: "x"}, {Name: "job", Value: "api"}})
	enc := Encode(l)
	got, n, err := Decode(append(append([]byte{}, enc...), 0xff, 0xff))
	if err != nil || n != len(enc) {
		t.Fatalf("decode: %v consumed %d of %d", err, n, len(enc))
	}
	if got.Key() != l.Key() {
		t.Fatalf("round trip mismatch %v", got)
	}
	if _, _, err := Decode([]byte{5, 0}); err == nil {
		t.Fatal("expected truncated error")
	}
}

func TestString(t *testing.T) {
	l := Labels{{Name: "__name__", Value: "m"}, {Name: "a", Value: "v"}}
	if got, want := l.String(), `{__name__="m", a="v"}`; got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}
