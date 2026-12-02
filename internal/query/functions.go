// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package query

import (
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/swe-kristian/chronodb/internal/index"
	"github.com/swe-kristian/chronodb/internal/labels"
)

type arity struct{ min, max int }

var functions = map[string]arity{
	"rate": {1, 1}, "irate": {1, 1}, "increase": {1, 1},
	"topk": {2, 2}, "bottomk": {2, 2}, "absent": {1, 1},
	"histogram_quantile": {2, 2},
}

func isFunction(name string) bool {
	_, ok := functions[name]
	return ok
}

func (ev *evaluator) evalCall(c *Call, ts int64) (any, error) {
	a, ok := functions[c.Func]
	if !ok {
		return nil, fmt.Errorf("query: unknown function %q", c.Func)
	}
	if len(c.Args) < a.min || len(c.Args) > a.max {
		return nil, fmt.Errorf("query: %s expects %d argument(s), got %d", c.Func, a.min, len(c.Args))
	}
	switch c.Func {
	case "rate", "irate", "increase":
		rv, err := ev.rangeArg(c.Args[0], ts, c.Func)
		if err != nil {
			return nil, err
		}
		return windowFunc(rv, c.Func), nil
	case "topk", "bottomk":
		k, err := ev.scalarArg(c.Args[0], ts, c.Func)
		if err != nil {
			return nil, err
		}
		vec, err := ev.vectorArg(c.Args[1], ts, c.Func)
		if err != nil {
			return nil, err
		}
		return topk(int(k), vec, c.Func == "topk"), nil
	case "absent":
		v, err := ev.eval(c.Args[0], ts)
		if err != nil {
			return nil, err
		}
		vec, ok := v.(vector)
		if !ok {
			return nil, fmt.Errorf("query: absent() requires an instant vector")
		}
		if len(vec) > 0 {
			return vector{}, nil
		}
		var l labels.Labels
		if vs, ok := c.Args[0].(*VectorSelector); ok {
			for _, m := range vs.Matchers {
				if m.Type == index.MatchEqual && m.Name != "__name__" {
					l = append(l, labels.Label{Name: m.Name, Value: m.Value})
				}
			}
		}
		return vector{{Labels: labels.New(l), V: 1}}, nil
	case "histogram_quantile":
		phi, err := ev.scalarArg(c.Args[0], ts, c.Func)
		if err != nil {
			return nil, err
		}
		vec, err := ev.vectorArg(c.Args[1], ts, c.Func)
		if err != nil {
			return nil, err
		}
		return histogramQuantile(phi, vec), nil
	}
	return nil, fmt.Errorf("query: unknown function %q", c.Func)
}

func (ev *evaluator) rangeArg(n Node, ts int64, fn string) (rangeVector, error) {
	v, err := ev.eval(n, ts)
	if err != nil {
		return nil, err
	}
	rv, ok := v.(rangeVector)
	if !ok {
		return nil, fmt.Errorf("query: %s() requires a range vector such as metric[5m]", fn)
	}
	return rv, nil
}

func (ev *evaluator) vectorArg(n Node, ts int64, fn string) (vector, error) {
	v, err := ev.eval(n, ts)
	if err != nil {
		return nil, err
	}
	vec, ok := v.(vector)
	if !ok {
		return nil, fmt.Errorf("query: %s() requires an instant vector", fn)
	}
	return vec, nil
}

func (ev *evaluator) scalarArg(n Node, ts int64, fn string) (float64, error) {
	v, err := ev.eval(n, ts)
	if err != nil {
		return 0, err
	}
	s, ok := v.(scalar)
	if !ok {
		return 0, fmt.Errorf("query: %s() requires a scalar argument", fn)
	}
	return float64(s), nil
}

// windowFunc computes rate, irate and increase without Prometheus's
// extrapolation to the window edges: the slope between the first and last
// sample is used as-is.
func windowFunc(rv rangeVector, fn string) vector {
	out := make(vector, 0, len(rv))
	for _, en := range rv {
		n := len(en.Samples)
		var v float64
		switch fn {
		case "rate":
			if n < 2 {
				continue
			}
			first, last := en.Samples[0], en.Samples[n-1]
			dt := float64(last.T-first.T) / 1000
			if dt <= 0 {
				continue
			}
			v = (last.V - first.V) / dt
		case "irate":
			if n < 2 {
				continue
			}
			a, b := en.Samples[n-2], en.Samples[n-1]
			dt := float64(b.T-a.T) / 1000
			if dt <= 0 {
				continue
			}
			v = (b.V - a.V) / dt
		case "increase":
			if n < 2 {
				continue
			}
			v = en.Samples[n-1].V - en.Samples[0].V
		}
		out = append(out, vectorEntry{Labels: dropName(en.Labels), V: v})
	}
	sortVector(out)
	return out
}

func topk(k int, v vector, top bool) vector {
	if k <= 0 || len(v) == 0 {
		return vector{}
	}
	idx := make([]int, len(v))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		x, y := v[idx[a]].V, v[idx[b]].V
		if math.IsNaN(x) {
			return false
		}
		if math.IsNaN(y) {
			return true
		}
		if top {
			return x > y
		}
		return x < y
	})
	if k > len(idx) {
		k = len(idx)
	}
	out := make(vector, 0, k)
	for i := 0; i < k; i++ {
		if math.IsNaN(v[idx[i]].V) {
			break
		}
		out = append(out, v[idx[i]])
	}
	return out
}

type leBucket struct {
	le float64
	v  float64
}

func histogramQuantile(phi float64, v vector) vector {
	type group struct {
		l       labels.Labels
		buckets []leBucket
	}
	groups := map[string]*group{}
	for _, en := range v {
		le, err := strconv.ParseFloat(en.Labels.Get("le"), 64)
		if err != nil {
			continue
		}
		var l labels.Labels
		for _, lp := range en.Labels {
			if lp.Name != "le" && lp.Name != "__name__" {
				l = append(l, lp)
			}
		}
		l = labels.New(l)
		k := l.Key()
		g := groups[k]
		if g == nil {
			g = &group{l: l}
			groups[k] = g
		}
		g.buckets = append(g.buckets, leBucket{le: le, v: en.V})
	}
	out := make(vector, 0, len(groups))
	for _, g := range groups {
		out = append(out, vectorEntry{Labels: g.l, V: bucketQuantile(phi, g.buckets)})
	}
	sortVector(out)
	return out
}

func bucketQuantile(phi float64, bs []leBucket) float64 {
	if phi < 0 || phi > 1 || len(bs) == 0 {
		return math.NaN()
	}
	sort.Slice(bs, func(i, j int) bool { return bs[i].le < bs[j].le })
	maxV := bs[len(bs)-1].v
	if maxV == 0 {
		return math.NaN()
	}
	p := phi * maxV
	for i, b := range bs {
		if b.v < p {
			continue
		}
		if i == 0 {
			if math.IsInf(b.le, 1) {
				return b.le
			}
			return b.le * (p / b.v)
		}
		prev := bs[i-1]
		count := b.v - prev.v
		if count == 0 {
			return b.le
		}
		p -= prev.v
		return prev.le + (b.le-prev.le)*(p/count)
	}
	return bs[len(bs)-1].le
}
