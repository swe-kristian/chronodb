// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package query

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/swe-kristian/chronodb/internal/index"
	"github.com/swe-kristian/chronodb/internal/labels"
)

const (
	ResultVector = "vector"
	ResultScalar = "scalar"
)

// Sample is one timestamp (ms) and value.
type Sample struct {
	T int64
	V float64
}

// Series is a label set with its samples in a queried range.
type Series struct {
	Labels  labels.Labels
	Samples []Sample
}

// Storage is what the evaluator needs from the storage layer.
type Storage interface {
	Query(ctx context.Context, mint, maxt int64, ms []index.Matcher) ([]Series, error)
}

// VectorSample is one instant vector element.
type VectorSample struct {
	Labels labels.Labels
	V      float64
}

// Result is the outcome of an instant query.
type Result struct {
	Type   string
	Vector []VectorSample
	Scalar float64
}

// Engine parses and evaluates expressions against a Storage.
type Engine struct {
	storage       Storage
	LookbackDelta time.Duration
	MaxSamples    int

	mu     sync.Mutex
	parsed map[string]Node
}

// NewEngine builds an engine. lookback is how far back an instant selector
// searches for a sample; maxSamples caps samples touched per evaluation
// (0 disables the cap).
func NewEngine(st Storage, lookback time.Duration, maxSamples int) *Engine {
	if lookback <= 0 {
		lookback = 5 * time.Minute
	}
	return &Engine{storage: st, LookbackDelta: lookback, MaxSamples: maxSamples, parsed: map[string]Node{}}
}

func (e *Engine) parse(qs string) (Node, error) {
	e.mu.Lock()
	n, ok := e.parsed[qs]
	e.mu.Unlock()
	if ok {
		return n, nil
	}
	n, err := Parse(qs)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if len(e.parsed) >= 512 {
		e.parsed = map[string]Node{}
	}
	e.parsed[qs] = n
	e.mu.Unlock()
	return n, nil
}

// Evaluate runs an instant query at ts (ms).
func (e *Engine) Evaluate(ctx context.Context, qs string, ts int64) (Result, error) {
	n, err := e.parse(qs)
	if err != nil {
		return Result{}, err
	}
	ev := &evaluator{eng: e, ctx: ctx}
	v, err := ev.eval(n, ts)
	if err != nil {
		return Result{}, err
	}
	switch x := v.(type) {
	case scalar:
		return Result{Type: ResultScalar, Scalar: float64(x)}, nil
	case vector:
		out := make([]VectorSample, 0, len(x))
		for _, en := range x {
			out = append(out, VectorSample{Labels: en.Labels, V: en.V})
		}
		return Result{Type: ResultVector, Vector: out}, nil
	}
	return Result{}, errors.New("query: expression evaluates to a range vector, which is only valid inside a function")
}

// ParseSelector parses q and returns it as a top-level series selector.
func ParseSelector(q string) (*VectorSelector, error) {
	n, err := Parse(q)
	if err != nil {
		return nil, err
	}
	vs, ok := n.(*VectorSelector)
	if !ok {
		return nil, fmt.Errorf("query: expected a series selector like metric{label=\"value\"}")
	}
	return vs, nil
}

type scalar float64

type vectorEntry struct {
	Labels labels.Labels
	V      float64
}
type vector []vectorEntry

type rangeEntry struct {
	Labels  labels.Labels
	Samples []Sample
}
type rangeVector []rangeEntry

type evaluator struct {
	eng     *Engine
	ctx     context.Context
	samples int
}

func (ev *evaluator) eval(n Node, ts int64) (any, error) {
	if err := ev.ctx.Err(); err != nil {
		return nil, err
	}
	switch x := n.(type) {
	case *NumberLiteral:
		return scalar(x.Val), nil
	case *UnaryExpr:
		return ev.evalUnary(x, ts)
	case *VectorSelector:
		return ev.evalSelector(x, ts)
	case *BinaryExpr:
		return ev.evalBinary(x, ts)
	case *AggregateExpr:
		return ev.evalAggregate(x, ts)
	case *Call:
		return ev.evalCall(x, ts)
	}
	return nil, fmt.Errorf("query: cannot evaluate node %T", n)
}

func (ev *evaluator) evalUnary(u *UnaryExpr, ts int64) (any, error) {
	v, err := ev.eval(u.Expr, ts)
	if err != nil {
		return nil, err
	}
	switch x := v.(type) {
	case scalar:
		if u.Op == ItemSub {
			return -x, nil
		}
		return x, nil
	case vector:
		out := make(vector, 0, len(x))
		for _, en := range x {
			val := en.V
			if u.Op == ItemSub {
				val = -val
			}
			out = append(out, vectorEntry{Labels: dropName(en.Labels), V: val})
		}
		return out, nil
	}
	return nil, errors.New("query: unary operator needs an instant vector or scalar")
}

func (ev *evaluator) evalSelector(vs *VectorSelector, ts int64) (any, error) {
	ms := vs.AllMatchers()
	if vs.Range > 0 {
		mint := ts - vs.Range.Milliseconds()
		data, err := ev.query(mint, ts, ms)
		if err != nil {
			return nil, err
		}
		out := make(rangeVector, 0, len(data))
		for _, s := range data {
			pts := make([]Sample, 0, len(s.Samples))
			for _, p := range s.Samples {
				if p.T >= mint && p.T <= ts {
					pts = append(pts, p)
				}
			}
			if len(pts) > 0 {
				out = append(out, rangeEntry{Labels: s.Labels, Samples: pts})
			}
		}
		return out, nil
	}
	mint := ts - ev.eng.LookbackDelta.Milliseconds()
	data, err := ev.query(mint, ts, ms)
	if err != nil {
		return nil, err
	}
	out := make(vector, 0, len(data))
	for _, s := range data {
		if len(s.Samples) == 0 {
			continue
		}
		last := s.Samples[len(s.Samples)-1]
		if last.T > ts {
			continue
		}
		out = append(out, vectorEntry{Labels: s.Labels, V: last.V})
	}
	sortVector(out)
	return out, nil
}

func (ev *evaluator) query(mint, maxt int64, ms []index.Matcher) ([]Series, error) {
	data, err := ev.eng.storage.Query(ev.ctx, mint, maxt, ms)
	if err != nil {
		return nil, err
	}
	for _, s := range data {
		ev.samples += len(s.Samples)
	}
	if ev.eng.MaxSamples > 0 && ev.samples > ev.eng.MaxSamples {
		return nil, fmt.Errorf("query: exceeded limit of %d samples touched per evaluation", ev.eng.MaxSamples)
	}
	return data, nil
}

// AllMatchers returns the selector's matchers with an __name__ matcher
// prepended when a metric name is given and not already constrained.
func (vs *VectorSelector) AllMatchers() []index.Matcher {
	if vs.Name == "" || hasNameMatcher(vs.Matchers) {
		return vs.Matchers
	}
	m, err := index.NewMatcher(index.MatchEqual, "__name__", vs.Name)
	if err != nil {
		return vs.Matchers
	}
	return append([]index.Matcher{*m}, vs.Matchers...)
}

func hasNameMatcher(ms []index.Matcher) bool {
	for _, m := range ms {
		if m.Name == "__name__" {
			return true
		}
	}
	return false
}

func dropName(l labels.Labels) labels.Labels {
	if !l.Has("__name__") {
		return l
	}
	out := make(labels.Labels, 0, len(l))
	for _, lp := range l {
		if lp.Name != "__name__" {
			out = append(out, lp)
		}
	}
	return out
}

func sortVector(v vector) {
	sort.Slice(v, func(i, j int) bool { return v[i].Labels.Key() < v[j].Labels.Key() })
}

func scalarBinop(op ItemType, a, b float64) (val float64, cmp bool, err error) {
	switch op {
	case ItemAdd:
		return a + b, true, nil
	case ItemSub:
		return a - b, true, nil
	case ItemMul:
		return a * b, true, nil
	case ItemDiv:
		return a / b, true, nil
	case ItemMod:
		return math.Mod(a, b), true, nil
	case ItemPow:
		return math.Pow(a, b), true, nil
	case ItemEQL:
		return a, a == b, nil
	case ItemNEQ:
		return a, a != b, nil
	case ItemGTR:
		return a, a > b, nil
	case ItemLSS:
		return a, a < b, nil
	case ItemGTE:
		return a, a >= b, nil
	case ItemLTE:
		return a, a <= b, nil
	}
	return 0, false, fmt.Errorf("query: unsupported operator %v", op)
}

func (ev *evaluator) evalBinary(be *BinaryExpr, ts int64) (any, error) {
	lhs, err := ev.eval(be.LHS, ts)
	if err != nil {
		return nil, err
	}
	rhs, err := ev.eval(be.RHS, ts)
	if err != nil {
		return nil, err
	}
	ls, lok := lhs.(scalar)
	rs, rok := rhs.(scalar)
	lv, lokv := lhs.(vector)
	rv, rokv := rhs.(vector)
	switch {
	case lok && rok:
		v, cmp, err := scalarBinop(be.Op, float64(ls), float64(rs))
		if err != nil {
			return nil, err
		}
		if isComparison(be.Op) {
			if cmp {
				return scalar(1), nil
			}
			return scalar(0), nil
		}
		return scalar(v), nil
	case lok && rokv:
		return ev.vectorScalar(be, rv, float64(ls), true)
	case lokv && rok:
		return ev.vectorScalar(be, lv, float64(rs), false)
	case lokv && rokv:
		return ev.vectorVector(be, lv, rv)
	}
	return nil, errors.New("query: binary operands must be instant vectors or scalars")
}

func (ev *evaluator) vectorScalar(be *BinaryExpr, v vector, s float64, scalarLeft bool) (any, error) {
	out := make(vector, 0, len(v))
	for _, en := range v {
		a, b := en.V, s
		if scalarLeft {
			a, b = s, en.V
		}
		val, cmp, err := scalarBinop(be.Op, a, b)
		if err != nil {
			return nil, err
		}
		if isComparison(be.Op) {
			if !be.ReturnBool {
				if cmp {
					out = append(out, en)
				}
				continue
			}
			if cmp {
				val = 1
			} else {
				val = 0
			}
		}
		out = append(out, vectorEntry{Labels: dropName(en.Labels), V: val})
	}
	return out, nil
}

func matchSignature(l labels.Labels, m *VectorMatching) string {
	var b []byte
	if m != nil && m.On {
		for _, n := range m.MatchingLabels {
			b = append(b, n...)
			b = append(b, 0xff)
			b = append(b, l.Get(n)...)
			b = append(b, 0xfe)
		}
		return string(b)
	}
	ignore := map[string]struct{}{}
	if m != nil {
		for _, n := range m.MatchingLabels {
			ignore[n] = struct{}{}
		}
	}
	for _, lp := range l {
		if lp.Name == "__name__" {
			continue
		}
		if _, ok := ignore[lp.Name]; ok {
			continue
		}
		b = append(b, lp.Name...)
		b = append(b, 0xff)
		b = append(b, lp.Value...)
		b = append(b, 0xfe)
	}
	return string(b)
}

func oneToOneLabels(l labels.Labels, m *VectorMatching) labels.Labels {
	var out labels.Labels
	if m != nil && m.On {
		for _, n := range m.MatchingLabels {
			if l.Has(n) {
				out = append(out, labels.Label{Name: n, Value: l.Get(n)})
			}
		}
		labels.Sort(out)
		return out
	}
	ignore := map[string]struct{}{}
	if m != nil {
		for _, n := range m.MatchingLabels {
			ignore[n] = struct{}{}
		}
	}
	for _, lp := range l {
		if lp.Name == "__name__" {
			continue
		}
		if _, ok := ignore[lp.Name]; ok {
			continue
		}
		out = append(out, lp)
	}
	return out
}

func groupLeftLabels(many, one labels.Labels, include []string) labels.Labels {
	out := dropName(many)
	for _, n := range include {
		if n == "__name__" {
			continue
		}
		out = append(out, labels.Label{Name: n, Value: one.Get(n)})
	}
	labels.Sort(out)
	return out
}

func (ev *evaluator) vectorVector(be *BinaryExpr, lv, rv vector) (any, error) {
	m := be.Matching
	if m == nil {
		m = &VectorMatching{}
	}
	left, right := lv, rv
	if m.Card == CardOneToMany {
		left, right = rv, lv
	}
	rightSigs := make(map[string]vectorEntry, len(right))
	for _, en := range right {
		sig := matchSignature(en.Labels, m)
		if _, dup := rightSigs[sig]; dup {
			return nil, fmt.Errorf("query: multiple series match the same group on the %s side of %s", sideName(m.Card, false), opName(be.Op))
		}
		rightSigs[sig] = en
	}
	seen := map[string]struct{}{}
	out := make(vector, 0, len(left))
	for _, le := range left {
		sig := matchSignature(le.Labels, m)
		if m.Card == CardOneToOne {
			if _, dup := seen[sig]; dup {
				return nil, fmt.Errorf("query: multiple series match the same group on the left side of %s", opName(be.Op))
			}
			seen[sig] = struct{}{}
		}
		re, ok := rightSigs[sig]
		if !ok {
			continue
		}
		a, b := le.V, re.V
		if m.Card == CardOneToMany {
			a, b = re.V, le.V
		}
		val, cmp, err := scalarBinop(be.Op, a, b)
		if err != nil {
			return nil, err
		}
		var lbls labels.Labels
		if m.Card == CardOneToOne {
			lbls = oneToOneLabels(le.Labels, m)
		} else {
			lbls = groupLeftLabels(le.Labels, re.Labels, m.Include)
		}
		if isComparison(be.Op) {
			if !be.ReturnBool {
				if !cmp {
					continue
				}
				val = a
			} else if cmp {
				val = 1
			} else {
				val = 0
			}
		}
		out = append(out, vectorEntry{Labels: lbls, V: val})
	}
	sortVector(out)
	return out, nil
}

func sideName(card MatchCard, _ bool) string {
	if card == CardOneToMany {
		return "left"
	}
	return "right"
}

func opName(op ItemType) string {
	return map[ItemType]string{
		ItemAdd: "+", ItemSub: "-", ItemMul: "*", ItemDiv: "/", ItemMod: "%", ItemPow: "^",
		ItemEQL: "==", ItemNEQ: "!=", ItemGTR: ">", ItemLSS: "<", ItemGTE: ">=", ItemLTE: "<=",
	}[op]
}

func groupLabels(l labels.Labels, without bool, grouping []string) labels.Labels {
	if without {
		drop := map[string]struct{}{"__name__": {}}
		for _, n := range grouping {
			drop[n] = struct{}{}
		}
		out := make(labels.Labels, 0, len(l))
		for _, lp := range l {
			if _, ok := drop[lp.Name]; !ok {
				out = append(out, lp)
			}
		}
		return out
	}
	out := make(labels.Labels, 0, len(grouping))
	for _, n := range grouping {
		if l.Has(n) {
			out = append(out, labels.Label{Name: n, Value: l.Get(n)})
		}
	}
	labels.Sort(out)
	return out
}

func (ev *evaluator) evalAggregate(ae *AggregateExpr, ts int64) (any, error) {
	v, err := ev.eval(ae.Expr, ts)
	if err != nil {
		return nil, err
	}
	vec, ok := v.(vector)
	if !ok {
		return nil, fmt.Errorf("query: %s() requires an instant vector", ae.Op)
	}
	type group struct {
		l    labels.Labels
		vals []float64
	}
	groups := map[string]*group{}
	for _, en := range vec {
		l := groupLabels(en.Labels, ae.Without, ae.Grouping)
		k := l.Key()
		g := groups[k]
		if g == nil {
			g = &group{l: l}
			groups[k] = g
		}
		g.vals = append(g.vals, en.V)
	}
	out := make(vector, 0, len(groups))
	for _, g := range groups {
		out = append(out, vectorEntry{Labels: g.l, V: aggregate(ae.Op, g.vals)})
	}
	sortVector(out)
	return out, nil
}

func aggregate(op string, vals []float64) float64 {
	switch op {
	case "count":
		n := 0
		for _, v := range vals {
			if !math.IsNaN(v) {
				n++
			}
		}
		return float64(n)
	case "sum":
		var s float64
		for _, v := range vals {
			if !math.IsNaN(v) {
				s += v
			}
		}
		return s
	case "avg":
		var s float64
		n := 0
		for _, v := range vals {
			if !math.IsNaN(v) {
				s += v
				n++
			}
		}
		if n == 0 {
			return math.NaN()
		}
		return s / float64(n)
	case "min", "max":
		best := math.NaN()
		for _, v := range vals {
			if math.IsNaN(v) {
				continue
			}
			if math.IsNaN(best) || (op == "min" && v < best) || (op == "max" && v > best) {
				best = v
			}
		}
		return best
	}
	return math.NaN()
}
