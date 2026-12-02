// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package index implements an inverted label index: a catalog of series and
// postings lists (series reference sets) per label name and value.
package index

import (
	"fmt"
	"regexp"
	"sort"
	"sync"

	"github.com/swe-kristian/chronodb/internal/labels"
)

// MatchType enumerates supported label matcher operators.
type MatchType int

const (
	MatchEqual MatchType = iota
	MatchNotEqual
	MatchRegexp
	MatchNotRegexp
)

// Matcher is a single label selection rule.
type Matcher struct {
	Type  MatchType
	Name  string
	Value string
	re    *regexp.Regexp
}

// NewMatcher builds a matcher, compiling the regex for the regex types.
func NewMatcher(t MatchType, name, value string) (*Matcher, error) {
	m := &Matcher{Type: t, Name: name, Value: value}
	if t == MatchRegexp || t == MatchNotRegexp {
		re, err := regexp.Compile(value)
		if err != nil {
			return nil, fmt.Errorf("index: invalid regex %q for label %q: %w", value, name, err)
		}
		m.re = re
	}
	return m, nil
}

// MatchesValue reports whether the matcher accepts a label value. An absent
// label is presented as the empty string, so foo="" matches series without
// foo and foo!="bar" also does.
func (m *Matcher) MatchesValue(v string) bool {
	switch m.Type {
	case MatchEqual:
		return v == m.Value
	case MatchNotEqual:
		return v != m.Value
	case MatchRegexp:
		return m.re.MatchString(v)
	case MatchNotRegexp:
		return !m.re.MatchString(v)
	}
	return false
}

// Series is a catalog entry.
type Series struct {
	Ref    uint64
	Labels labels.Labels
}

// Index is safe for concurrent use.
type Index struct {
	mu      sync.RWMutex
	byKey   map[string]uint64
	byRef   map[uint64]*Series
	values  map[string]map[string]map[uint64]struct{}
	nextRef uint64
}

// New returns an empty index.
func New() *Index {
	return &Index{
		byKey:   map[string]uint64{},
		byRef:   map[uint64]*Series{},
		values:  map[string]map[string]map[uint64]struct{}{},
		nextRef: 1,
	}
}

// Get looks a series up by its canonical label key.
func (ix *Index) Get(key string) (uint64, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	ref, ok := ix.byKey[key]
	return ref, ok
}

// CreateOrGet returns the reference for the label set, creating a series
// when needed.
func (ix *Index) CreateOrGet(l labels.Labels) (ref uint64, created bool) {
	l = labels.New(l)
	key := l.Key()
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ref, ok := ix.byKey[key]; ok {
		return ref, false
	}
	ref = ix.nextRef
	ix.nextRef++
	ix.addLocked(ref, l, key)
	return ref, true
}

// AddWithRef registers a series under a specific reference, used when
// replaying WAL records and opening blocks.
func (ix *Index) AddWithRef(ref uint64, l labels.Labels) error {
	l = labels.New(l)
	key := l.Key()
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if existing, ok := ix.byKey[key]; ok {
		if existing == ref {
			return nil
		}
		return fmt.Errorf("index: series %q already has ref %d, cannot reuse %d", key, existing, ref)
	}
	if s, ok := ix.byRef[ref]; ok {
		return fmt.Errorf("index: ref %d already bound to %q", ref, s.Labels.String())
	}
	ix.addLocked(ref, l, key)
	if ref >= ix.nextRef {
		ix.nextRef = ref + 1
	}
	return nil
}

func (ix *Index) addLocked(ref uint64, l labels.Labels, key string) {
	ix.byKey[key] = ref
	ix.byRef[ref] = &Series{Ref: ref, Labels: l}
	for _, lp := range l {
		vm, ok := ix.values[lp.Name]
		if !ok {
			vm = map[string]map[uint64]struct{}{}
			ix.values[lp.Name] = vm
		}
		set, ok := vm[lp.Value]
		if !ok {
			set = map[uint64]struct{}{}
			vm[lp.Value] = set
		}
		set[ref] = struct{}{}
	}
}

// LabelsFor returns the labels of a series.
func (ix *Index) LabelsFor(ref uint64) (labels.Labels, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	s, ok := ix.byRef[ref]
	if !ok {
		return nil, false
	}
	return s.Labels, true
}

// SeriesCount reports the number of series in the catalog.
func (ix *Index) SeriesCount() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.byRef)
}

// Matches reports whether every matcher accepts the label set.
func Matches(l labels.Labels, ms []Matcher) bool {
	for i := range ms {
		if !ms[i].MatchesValue(l.Get(ms[i].Name)) {
			return false
		}
	}
	return true
}

// Refs returns the sorted series references selected by all matchers.
func (ix *Index) Refs(ms []Matcher) []uint64 {
	ix.mu.RLock()
	defer ix.mu.RUnlock()

	candidates := ix.allRefsLocked()
	best := -1
	for i := range ms {
		var p []uint64
		switch ms[i].Type {
		case MatchEqual:
			// Empty values match series without the label, which have no
			// postings, so they cannot narrow the candidate set.
			if ms[i].Value == "" {
				continue
			}
			if vm, ok := ix.values[ms[i].Name]; ok {
				for ref := range vm[ms[i].Value] {
					p = append(p, ref)
				}
			}
		case MatchRegexp:
			if ms[i].re.MatchString("") {
				continue
			}
			if vm, ok := ix.values[ms[i].Name]; ok {
				for v, set := range vm {
					if ms[i].re.MatchString(v) {
						for ref := range set {
							p = append(p, ref)
						}
					}
				}
			}
		default:
			continue
		}
		if best == -1 || len(p) < len(candidates) {
			candidates, best = p, i
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i] < candidates[j] })

	out := make([]uint64, 0, len(candidates))
	prev := uint64(0)
	for _, ref := range candidates {
		if ref == prev {
			continue
		}
		prev = ref
		s := ix.byRef[ref]
		if s == nil || !Matches(s.Labels, ms) {
			continue
		}
		out = append(out, ref)
	}
	return out
}

// AllRefs returns every series reference, sorted.
func (ix *Index) AllRefs() []uint64 {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.allRefsLocked()
}

func (ix *Index) allRefsLocked() []uint64 {
	out := make([]uint64, 0, len(ix.byRef))
	for ref := range ix.byRef {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// LabelNames returns sorted label names, optionally restricted to series in
// refs. A nil refs means all series.
func (ix *Index) LabelNames(refs map[uint64]struct{}) []string {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	out := make([]string, 0, len(ix.values))
	for name, vm := range ix.values {
		if refs == nil || anyRefIn(vm, refs) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// LabelValues returns sorted values of a label, optionally restricted to
// series in refs. A nil refs means all series.
func (ix *Index) LabelValues(name string, refs map[uint64]struct{}) []string {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	vm, ok := ix.values[name]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(vm))
	for v, set := range vm {
		if refs == nil || intersects(set, refs) {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func anyRefIn(vm map[string]map[uint64]struct{}, refs map[uint64]struct{}) bool {
	for _, set := range vm {
		if intersects(set, refs) {
			return true
		}
	}
	return false
}

func intersects(set, refs map[uint64]struct{}) bool {
	for ref := range set {
		if _, ok := refs[ref]; ok {
			return true
		}
	}
	return false
}
