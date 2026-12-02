// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/swe-kristian/chronodb/internal/labels"
)

type tableRow struct {
	Name   string
	Last   string
	Min    string
	Max    string
	Mean   string
	Points int
}

type legendEntry struct {
	Name  string
	Color string
	Last  string
}

type labelGroup struct {
	Name   string
	Values []string
}

type dashData struct {
	Query     string
	Start     string
	End       string
	Step      string
	Error     string
	Chart     template.HTML
	Table     []tableRow
	Legend    []legendEntry
	Labels    []labelGroup
	Stats     map[string]string
	Version   string
	Retention string
	Quick     []string
	HasQuery  bool
	HasData   bool
}

var palette = []string{"#d9a441", "#4fa8a0", "#c96f5b", "#8fb36a", "#6fa8c9", "#c98fbf", "#b7a46a", "#7f9fc9"}

func defaultStep(span time.Duration) time.Duration {
	raw := span / 240
	if raw < time.Second {
		raw = time.Second
	}
	switch {
	case raw >= time.Hour:
		return raw.Round(time.Hour)
	case raw >= time.Minute:
		return raw.Round(time.Minute)
	default:
		return raw.Round(time.Second)
	}
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	partial := r.URL.Query().Get("partial") == "chart"
	now := time.Now()
	q := strings.TrimSpace(r.FormValue("query"))
	startStr := r.FormValue("start")
	if startStr == "" {
		startStr = "now-1h"
	}
	endStr := r.FormValue("end")
	if endStr == "" {
		endStr = "now"
	}
	stepStr := r.FormValue("step")

	data := dashData{
		Query:     q,
		Start:     startStr,
		End:       endStr,
		Step:      stepStr,
		Version:   s.version,
		Retention: s.cfg.Retention.D().String(),
		Stats:     dashboardStats(s.statusData()),
		Labels:    s.labelBrowser(),
		Quick:     []string{"15m", "1h", "6h", "24h"},
		HasQuery:  q != "",
	}
	start, errStart := parseTime(startStr, now)
	end, errEnd := parseTime(endStr, now)
	step := time.Duration(0)
	var errStep error
	if stepStr == "" {
		step = defaultStep(time.Duration(end-start) * time.Millisecond)
		data.Step = step.String()
	} else {
		step, errStep = parseDuration(stepStr)
	}
	switch {
	case q == "":
	case errStart != nil || errEnd != nil || errStep != nil:
		data.Error = "Invalid time range or step."
	case start > end:
		data.Error = "Start must be before end."
	case step <= 0:
		data.Error = "Step must be positive."
	default:
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.QueryTimeout.D())
		matrix, err := s.evalMatrix(ctx, q, start, end, step.Milliseconds())
		cancel()
		if err != nil {
			data.Error = err.Error()
		} else {
			data.HasData = len(matrix) > 0
			data.Chart = buildChart(matrix, start, end)
			data.Table, data.Legend = buildTable(matrix)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tmpl := dashboardTemplate()
	if partial {
		if err := tmpl.ExecuteTemplate(w, "chartRegion", data); err != nil {
			s.log.Error("dashboard render failed", "err", err)
		}
		return
	}
	if err := tmpl.ExecuteTemplate(w, "page", data); err != nil {
		s.log.Error("dashboard render failed", "err", err)
	}
}

func dashboardStats(st map[string]any) map[string]string {
	get := func(k string) string {
		switch v := st[k].(type) {
		case int:
			return strconv.Itoa(v)
		case uint64:
			return strconv.FormatUint(v, 10)
		case int64:
			return strconv.FormatInt(v, 10)
		case float64:
			return formatCount(v)
		default:
			return fmt.Sprint(v)
		}
	}
	return map[string]string{
		"Series":      get("series"),
		"SamplesIn":   get("samplesIn"),
		"Rate":        get("samplesPerSec"),
		"Blocks":      get("blocks"),
		"Deduped":     get("samplesDeduped"),
		"OutOfOrder":  get("samplesOutOfOrder"),
		"Rejected":    get("samplesRejected"),
		"WALBytes":    get("walBytes"),
		"BlockBytes":  get("blockBytes"),
		"BlocksTotal": get("blocksWritten"),
		"ChunksTotal": get("chunksFlushed"),
		"CacheHits":   get("queryCacheHits"),
		"Uptime":      get("uptimeSeconds") + "s",
	}
}

func (s *Server) labelBrowser() []labelGroup {
	ix := s.store.Index()
	names := ix.LabelNames(nil)
	out := make([]labelGroup, 0, len(names))
	for _, n := range names {
		vals := ix.LabelValues(n, nil)
		if len(vals) > 12 {
			vals = vals[:12]
		}
		out = append(out, labelGroup{Name: n, Values: vals})
	}
	return out
}

func seriesName(l labels.Labels) string {
	var b strings.Builder
	b.WriteString(l.Get("__name__"))
	b.WriteByte('{')
	first := true
	for _, lp := range l {
		if lp.Name == "__name__" {
			continue
		}
		if !first {
			b.WriteString(", ")
		}
		first = false
		fmt.Fprintf(&b, "%s=%q", lp.Name, lp.Value)
	}
	b.WriteByte('}')
	return b.String()
}

func buildTable(matrix []matrixSeries) ([]tableRow, []legendEntry) {
	rows := make([]tableRow, 0, len(matrix))
	legend := make([]legendEntry, 0, len(matrix))
	for i, ms := range matrix {
		if len(ms.Points) == 0 {
			continue
		}
		minV, maxV, sumV := math.Inf(1), math.Inf(-1), 0.0
		n := 0
		for _, p := range ms.Points {
			if math.IsNaN(p.V) {
				continue
			}
			if p.V < minV {
				minV = p.V
			}
			if p.V > maxV {
				maxV = p.V
			}
			sumV += p.V
			n++
		}
		last := ms.Points[len(ms.Points)-1].V
		name := seriesName(ms.Labels)
		color := palette[i%len(palette)]
		if n == 0 {
			rows = append(rows, tableRow{Name: name, Last: formatValue(last), Points: len(ms.Points)})
		} else {
			rows = append(rows, tableRow{Name: name, Last: formatValue(last), Min: formatValue(minV), Max: formatValue(maxV), Mean: formatValue(sumV / float64(n)), Points: len(ms.Points)})
		}
		legend = append(legend, legendEntry{Name: name, Color: color, Last: formatValue(last)})
	}
	return rows, legend
}

func niceStep(raw float64) float64 {
	if raw <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 1
	}
	exp := math.Floor(math.Log10(raw))
	f := raw / math.Pow(10, exp)
	var nf float64
	switch {
	case f < 1.5:
		nf = 1
	case f < 3:
		nf = 2
	case f < 7:
		nf = 5
	default:
		nf = 10
	}
	return nf * math.Pow(10, exp)
}

// buildChart renders one SVG with a polyline per series, a y grid and time
// labels. Rendering happens on the server so the page needs no client
// chart library.
func buildChart(matrix []matrixSeries, start, end int64) template.HTML {
	const W, H = 960, 360
	const padL, padR, padT, padB = 68.0, 16.0, 16.0, 40.0
	plotW, plotH := float64(W-padL-padR), float64(H-padT-padB)
	if len(matrix) == 0 || end <= start {
		return ""
	}
	minV, maxV := math.Inf(1), math.Inf(-1)
	for _, ms := range matrix {
		for _, p := range ms.Points {
			if math.IsNaN(p.V) {
				continue
			}
			if p.V < minV {
				minV = p.V
			}
			if p.V > maxV {
				maxV = p.V
			}
		}
	}
	if minV > maxV {
		minV, maxV = 0, 1
	}
	if maxV-minV < 1e-12 {
		maxV = minV + 1
	}
	step := niceStep((maxV - minV) / 5)
	lo := math.Floor(minV/step) * step
	hi := math.Ceil(maxV/step) * step
	if hi == lo {
		hi = lo + step
	}
	x := func(t int64) float64 { return padL + float64(t-start)/float64(end-start)*plotW }
	y := func(v float64) float64 { return padT + plotH - (v-lo)/(hi-lo)*plotH }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %d %d" role="img" aria-label="Query result">`, W, H)
	for tv := lo; tv <= hi+step/2; tv += step {
		yy := y(tv)
		fmt.Fprintf(&b, `<line class="grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f"/>`, padL, yy, padL+plotW, yy)
		fmt.Fprintf(&b, `<text class="axis" x="%.1f" y="%.1f" text-anchor="end">%s</text>`, padL-8, yy+4, strconv.FormatFloat(tv, 'g', 4, 64))
	}
	for i := 0; i <= 5; i++ {
		t := start + (end-start)*int64(i)/5
		xx := x(t)
		fmt.Fprintf(&b, `<line class="grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f"/>`, xx, padT, xx, padT+plotH)
		fmt.Fprintf(&b, `<text class="axis" x="%.1f" y="%.1f" text-anchor="middle">%s</text>`, xx, padT+plotH+22, time.UnixMilli(t).UTC().Format("15:04:05"))
	}
	for i, ms := range matrix {
		var pts strings.Builder
		for _, p := range ms.Points {
			if math.IsNaN(p.V) {
				continue
			}
			fmt.Fprintf(&pts, "%.1f,%.1f ", x(p.T), y(p.V))
		}
		if pts.Len() == 0 {
			continue
		}
		fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="1.6" stroke-linejoin="round" points="%s"/>`, palette[i%len(palette)], strings.TrimSpace(pts.String()))
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}
