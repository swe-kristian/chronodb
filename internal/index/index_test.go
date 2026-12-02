// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package index

import (
	"testing"

	"github.com/swe-kristian/chronodb/internal/labels"
)

func mustMatcher(t *testing.T, mt MatchType, name, value string) Matcher {
	t.Helper()
	m, err := NewMatcher(mt, name, value)
	if err != nil {
		t.Fatal(err)
	}
	return *m
}

func newTestIndex(t *testing.T) *Index {
	t.Helper()
	ix := New()
	for _, l := range []labels.Labels{
		{{Name: "__name__", Value: "http"}, {Name: "job", Value: "api"}, {Name: "instance", Value: "a"}},
		{{Name: "__name__", Value: "http"}, {Name: "job", Value: "web"}, {Name: "instance", Value: "b"}},
		{{Name: "__name__", Value: "cpu"}, {Name: "job", Value: "api"}},
	} {
		ix.CreateOrGet(l)
	}
	return ix
}

func TestCreateOrGetIsIdempotent(t *testing.T) {
	ix := newTestIndex(t)
	l := labels.Labels{{Name: "__name__", Value: "http"}, {Name: "job", Value: "api"}, {Name: "instance", Value: "a"}}
	a, c1 := ix.CreateOrGet(l)
	b, c2 := ix.CreateOrGet(labels.Labels{{Name: "instance", Value: "a"}, {Name: "job", Value: "api"}, {Name: "__name__", Value: "http"}})
	if a != b || c1 || c2 {
		t.Fatalf("refs %d/%d created %v/%v", a, b, c1, c2)
	}
	if ix.SeriesCount() != 3 {
		t.Fatalf("series %d", ix.SeriesCount())
	}
}

func TestRefsExactAndRegex(t *testing.T) {
	ix := newTestIndex(t)
	cases := []struct {
		name string
		ms   []Matcher
		want int
	}{
		{"name", []Matcher{mustMatcher(t, MatchEqual, "__name__", "http")}, 2},
		{"two labels", []Matcher{mustMatcher(t, MatchEqual, "job", "api"), mustMatcher(t, MatchEqual, "instance", "a")}, 1},
		{"regex anchored", []Matcher{mustMatcher(t, MatchRegexp, "job", "^(api|web)$")}, 3},
		{"regex partial", []Matcher{mustMatcher(t, MatchRegexp, "__name__", "^ht")}, 2},
		{"not regex", []Matcher{mustMatcher(t, MatchNotRegexp, "job", "^api$")}, 1},
		{"not equal", []Matcher{mustMatcher(t, MatchNotEqual, "job", "api")}, 1},
		{"empty matches absent", []Matcher{mustMatcher(t, MatchEqual, "instance", "")}, 1},
		{"no match", []Matcher{mustMatcher(t, MatchEqual, "job", "db")}, 0},
		{"regex on absent label", []Matcher{mustMatcher(t, MatchRegexp, "instance", ".*")}, 3},
	}
	for _, c := range cases {
		if got := len(ix.Refs(c.ms)); got != c.want {
			t.Errorf("%s: got %d refs want %d", c.name, got, c.want)
		}
	}
	if _, err := NewMatcher(MatchRegexp, "job", "("); err == nil {
		t.Fatal("invalid regex must fail")
	}
}

func TestLabelNamesAndValues(t *testing.T) {
	ix := newTestIndex(t)
	names := ix.LabelNames(nil)
	if len(names) != 3 || names[0] != "__name__" || names[2] != "job" {
		t.Fatalf("names %v", names)
		vals := ix.LabelValues("job", nil)
		if len(vals) != 2 || vals[0] != "api" {
			t.Fatalf("values %v", vals)
		}
	}
	refs := ix.Refs([]Matcher{mustMatcher(t, MatchEqual, "__name__", "cpu")})
	set := map[uint64]struct{}{refs[0]: {}}
	if got := ix.LabelNames(set); len(got) != 2 {
		t.Fatalf("restricted names %v", got)
	}
	if got := ix.LabelValues("instance", set); len(got) != 0 {
		t.Fatalf("cpu has no instance: %v", got)
	}
}

func TestAddWithRefConflicts(t *testing.T) {
	ix := New()
	l := labels.Labels{{Name: "__name__", Value: "x"}}
	if err := ix.AddWithRef(10, l); err != nil {
		t.Fatal(err)
	}
	if err := ix.AddWithRef(10, l); err != nil {
		t.Fatalf("idempotent add failed: %v", err)
	}
	if err := ix.AddWithRef(11, l); err == nil {
		t.Fatal("same labels with another ref must fail")
	}
	if err := ix.AddWithRef(10, labels.Labels{{Name: "__name__", Value: "y"}}); err == nil {
		t.Fatal("ref reuse must fail")
	}
	ref, _ := ix.CreateOrGet(labels.Labels{{Name: "__name__", Value: "z"}})
	if ref != 11 {
		t.Fatalf("next ref %d want 11", ref)
	}
}
