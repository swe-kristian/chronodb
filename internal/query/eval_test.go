// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package query

import (
	"context"
	"errors"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/swe-kristian/chronodb/internal/index"
	"github.com/swe-kristian/chronodb/internal/labels"
)

type fakeStorage struct {
	series []Series
}

func (f *fakeStorage) Query(_ context.Context, mint, maxt int64, ms []index.Matcher) ([]Series, error) {
	var out []Series
	for _, s := range f.series {
		if !index.Matches(s.Labels, ms) {
			continue
		}
		var pts []Sample
		for _, p := range s.Samples {
			if p.T >= mint && p.T <= maxt {
				pts = append(pts, p)
			}
		}
		if len(pts) > 0 {
			out = append(out, Series{Labels: s.Labels, Samples: pts})
		}
	}
	return out, nil
}

type cancelStorage struct{ fakeStorage }

func (c *cancelStorage) Query(ctx context.Context, _, _ int64, _ []index.Matcher) ([]Series, error) {
	return nil, ctx.Err()
}

func l(name, job, inst string) labels.Labels {
	out := labels.Labels{{Name: "__name__", Value: name}, {Name: "job", Value: job}}
	if inst != "" {
		out = append(out, labels.Label{Name: "instance", Value: inst})
	}
	return labels.New(out)
}

func counter(name, job, inst string, fn func(step int) float64) Series {
	var s Series
	s.Labels = l(name, job, inst)
	for i := 0; i <= 10; i++ {
		s.Samples = append(s.Samples, Sample{T: int64(i) * 60000, V: fn(i)})
	}
	return s
}

func newFake() *fakeStorage {
	return &fakeStorage{series: []Series{
		counter("http", "api", "1", func(i int) float64 { return float64(i * i) }),
		counter("http", "web", "2", func(i int) float64 { return float64(i) }),
		counter("cpu", "api", "", func(i int) float64 { return float64(i) / 2.0 }),
	}}
}

const evalTs = 600000

type want struct {
	labels string
	v      float64
}

func eval(t *testing.T, st Storage, q string) Result {
	t.Helper()
	eng := NewEngine(st, 5*time.Minute, 0)
	res, err := eng.Evaluate(context.Background(), q, evalTs)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return res
}

func checkVector(t *testing.T, res Result, want []want) {
	t.Helper()
	if res.Type != ResultVector {
		t.Fatalf("type %s", res.Type)
	}
	got := make([]string, 0, len(res.Vector))
	for _, vs := range res.Vector {
		got = append(got, vs.Labels.String()+"="+format(vs.V))
	}
	exp := make([]string, 0, len(want))
	for _, w := range want {
		exp = append(exp, w.labels+"="+format(w.v))
	}
	sort.Strings(exp)
	if len(got) != len(exp) {
		t.Fatalf("got %v want %v", got, exp)
	}
	for i := range got {
		if got[i] != exp[i] {
			t.Fatalf("got %v want %v", got, exp)
		}
	}
}

func format(v float64) string {
	if math.IsNaN(v) {
		return "NaN"
	}
	return trim(math.Float64bits(v))
}

func trim(bits uint64) string {
	f := math.Float64frombits(bits)
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return itoa(int64(f))
	}
	return ftoa(f)
}

func itoa(i int64) string { return trimFloat(i) }

func trimFloat(i int64) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b [24]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		b[pos] = '-'
	}
	return string(b[pos:])
}

func ftoa(f float64) string {
	// Compare through a rounded decimal so golden values stay readable.
	return trimFloat(int64(math.Round(f*1e6))) + "e-6"
}

func TestGoldenPromQL(t *testing.T) {
	st := newFake()
	cases := []struct {
		q    string
		want []want
	}{
		{"http", []want{{`{__name__="http", instance="1", job="api"}`, 100}, {`{__name__="http", instance="2", job="web"}`, 10}}},
		{"http{job=\"api\"}", []want{{`{__name__="http", instance="1", job="api"}`, 100}}},
		{"http{job=~\"a.*\",instance!=\"2\"}", []want{{`{__name__="http", instance="1", job="api"}`, 100}}},
		{"{__name__=\"cpu\"}", []want{{`{__name__="cpu", job="api"}`, 5}}},
		{"sum(http)", []want{{`{}`, 110}}},
		{"sum by (job) (http)", []want{{`{job="api"}`, 100}, {`{job="web"}`, 10}}},
		{"sum without (instance) (http)", []want{{`{job="api"}`, 100}, {`{job="web"}`, 10}}},
		{"avg by (job) (http)", []want{{`{job="api"}`, 100}, {`{job="web"}`, 10}}},
		{"count(http)", []want{{`{}`, 2}}},
		{"max by (job) (http)", []want{{`{job="api"}`, 100}, {`{job="web"}`, 10}}},
		{"min(http)", []want{{`{}`, 10}}},
		{"http * 2", []want{{`{instance="1", job="api"}`, 200}, {`{instance="2", job="web"}`, 20}}},
		{"1 + 2 * 3", nil},
		{"-http", []want{{`{instance="1", job="api"}`, -100}, {`{instance="2", job="web"}`, -10}}},
		{"http > 50", []want{{`{__name__="http", instance="1", job="api"}`, 100}}},
		{"http > bool 50", []want{{`{instance="1", job="api"}`, 1}, {`{instance="2", job="web"}`, 0}}},
		{"http / 0", []want{{`{instance="1", job="api"}`, math.Inf(1)}, {`{instance="2", job="web"}`, math.Inf(1)}}},
		{"http + on(job) cpu", []want{{`{job="api"}`, 105}}},
		{"http + ignoring(instance) group_left() cpu", []want{{`{instance="1", job="api"}`, 105}}},
		{"topk(1, http)", []want{{`{__name__="http", instance="1", job="api"}`, 100}}},
		{"bottomk(1, http)", []want{{`{__name__="http", instance="2", job="web"}`, 10}}},
		{"absent(nonexistent{job=\"x\"})", []want{{`{job="x"}`, 1}}},
		{"absent(http)", []want{}},
		{"rate(http[5m])", []want{{`{instance="1", job="api"}`, 0.25}, {`{instance="2", job="web"}`, 1.0 / 60}}},
		{"irate(http[5m])", []want{{`{instance="1", job="api"}`, 19.0 / 60}, {`{instance="2", job="web"}`, 1.0 / 60}}},
		{"increase(http[5m])", []want{{`{instance="1", job="api"}`, 75}, {`{instance="2", job="web"}`, 5}}},
		{"histogram_quantile(0.9, http)", []want{}},
		{"sum(rate(http[5m])) by (job)", []want{{`{job="api"}`, 0.25}, {`{job="web"}`, 1.0 / 60}}},
	}
	for _, c := range cases {
		t.Run(c.q, func(t *testing.T) {
			if c.q == "1 + 2 * 3" {
				res := eval(t, st, c.q)
				if res.Type != ResultScalar || res.Scalar != 7 {
					t.Fatalf("got %+v", res)
				}
				return
			}
			checkVector(t, eval(t, st, c.q), c.want)
		})
	}
}

func TestScalarAndPrecedence(t *testing.T) {
	st := newFake()
	for q, want := range map[string]float64{"1 + 2 * 3": 7, "(1 + 2) * 3": 9, "2 ^ 3 ^ 2": 512, "7 % 3": 1, "1 < 2": 1, "1 > 2": 0, "1e3": 1000} {
		if res := eval(t, st, q); res.Type != ResultScalar || res.Scalar != want {
			t.Errorf("%s = %+v want %v", q, res, want)
		}
	}
	if res := eval(t, st, "sum(http) > 100"); res.Type != ResultVector || len(res.Vector) != 1 || res.Vector[0].V != 110 {
		t.Fatalf("vector comparison %+v", res)
	}
}

func TestHistogramQuantile(t *testing.T) {
	mk := func(le string, v float64) Series {
		return Series{Labels: labels.Labels{{Name: "__name__", Value: "hb"}, {Name: "le", Value: le}}, Samples: []Sample{{T: evalTs, V: v}}}
	}
	st := &fakeStorage{series: []Series{mk("0.1", 2), mk("0.5", 6), mk("1", 8), mk("+Inf", 8)}}
	res := eval(t, st, "histogram_quantile(0.5, hb)")
	checkVector(t, res, []want{{`{}`, 0.3}})
	res = eval(t, st, "histogram_quantile(1, hb)")
	checkVector(t, res, []want{{`{}`, 1}})
}

func TestParser(t *testing.T) {
	vs, err := ParseSelector(`metric{a="b", c!="d", e=~"f.*", g!~"h"}[5m]`)
	if err != nil {
		t.Fatal(err)
	}
	if vs.Name != "metric" || len(vs.Matchers) != 4 || vs.Range != 5*time.Minute {
		t.Fatalf("%+v", vs)
	}
	vs, err = ParseSelector(`{__name__="x"}`)
	if err != nil || vs.Name != "" || len(vs.Matchers) != 1 {
		t.Fatalf("brace-only selector: %v %+v", err, vs)
	}
	if _, err := Parse("sum by (job) (rate(x[1h30m]))"); err == nil {
		t.Fatal("composite durations are unsupported and must fail")
	}
	n, err := Parse(`topk(3, sum by (a, b) (x{y="z"}[1d]) / 2)`)
	if err != nil {
		t.Fatal(err)
	}
	call, ok := n.(*Call)
	if !ok || call.Func != "topk" || len(call.Args) != 2 {
		t.Fatalf("%T", n)
	}
}

func TestParseErrors(t *testing.T) {
	for _, q := range []string{
		"", "http and cpu", "http or cpu", "http unless cpu", "http offset 5m", "rate(http)", "unknown(http[5m])",
		"http[5]", "http[", "http{a=}", "{a=\"b\"}(", "sum by (http)", "1 +", "foo(", `"str"`, "http @ 5", "a ! b",
	} {
		if _, err := Parse(q); err == nil {
			t.Errorf("%q should fail to parse", q)
		}
	}
}

func TestEvaluateErrors(t *testing.T) {
	st := newFake()
	eng := NewEngine(st, 5*time.Minute, 0)
	ctx := context.Background()
	for _, q := range []string{"rate(http)", "sum(rate(http[5m])[5m])", "http + on(job) on(instance) cpu", "topk(http, http)", "histogram_quantile(http, http)"} {
		if _, err := eng.Evaluate(ctx, q, evalTs); err == nil {
			t.Errorf("%q should fail", q)
		}
	}
	// Many-to-many with duplicate groups must be rejected.
	st.series = append(st.series, counter("http", "api", "3", func(i int) float64 { return 1 }))
	if _, err := eng.Evaluate(ctx, "http + on(job) cpu", evalTs); err == nil {
		t.Fatal("duplicate match groups must fail")
	}
	limited := NewEngine(st, 5*time.Minute, 3)
	if _, err := limited.Evaluate(ctx, "http", evalTs); err == nil {
		t.Fatal("sample budget must be enforced")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewEngine(&cancelStorage{}, time.Minute, 0).Evaluate(canceled, "http", evalTs); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add("http{job=\"api\"}")
	f.Add("sum by (job) (rate(x[5m]))")
	f.Add("topk(1, x) > bool 1")
	f.Fuzz(func(t *testing.T, s string) {
		node, err := Parse(s)
		if err != nil {
			return
		}
		eng := NewEngine(newFake(), time.Minute, 0)
		_, _ = eng.Evaluate(context.Background(), s, evalTs)
		_ = node
	})
}
