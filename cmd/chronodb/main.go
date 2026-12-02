// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Command chronodb is the server, query client, ingest tool and benchmark
// driver for the chronodb time series database.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/swe-kristian/chronodb/internal/config"
	"github.com/swe-kristian/chronodb/internal/httpapi"
	"github.com/swe-kristian/chronodb/internal/labels"
	"github.com/swe-kristian/chronodb/internal/query"
	"github.com/swe-kristian/chronodb/internal/storage"
)

const version = "1.0.0"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serveCmd(os.Args[2:])
	case "query":
		err = queryCmd(os.Args[2:])
	case "ingest":
		err = ingestCmd(os.Args[2:])
	case "bench":
		err = benchCmd(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Printf("chronodb %s (%s %s/%s)\n", version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `chronodb `+version+`

Usage:
  chronodb serve  [--config file.json] [--listen addr] [--storage.path dir] [--retention 720h] ...
  chronodb query  --url http://localhost:8080 --query 'rate(x[5m])' [--time 2026-12-01T00:00:00Z]
  chronodb ingest --url http://localhost:8080 (--file samples.jsonl | --series 50 --samples 240)
  chronodb bench  --url http://localhost:8080 --series 500 --samples 1000 --workers 4 --batch 500
  chronodb bench local --storage.path /tmp/chronodb-bench --series 500 --samples 1000000 --procs 2
  chronodb version
`)
}

func newLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func loadConfig(fs *flag.FlagSet, cfgPath string, overrides func(f *flag.Flag, c *config.Config)) (config.Config, error) {
	cfg := config.Default()
	if cfgPath != "" {
		var err error
		cfg, err = config.Load(cfgPath)
		if err != nil {
			return cfg, err
		}
	}
	fs.Visit(func(f *flag.Flag) {
		overrides(f, &cfg)
	})
	return cfg, nil
}

func parseDur(f *flag.Flag, c *config.Config, set func(time.Duration)) {
	d, err := time.ParseDuration(f.Value.String())
	if err != nil {
		fmt.Fprintf(os.Stderr, "flag -%s: %v\n", f.Name, err)
		os.Exit(2)
	}
	set(d)
}

func serveCmd(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	var (
		cfgPath   = fs.String("config", "", "JSON config file; flags override it")
		maxTenant = fs.Int("max-series-per-tenant", 0, "maximum series per tenant_id (0 = unlimited)")
	)
	fs.String("listen", "", "HTTP listen address (default :8080)")
	fs.String("storage.path", "", "data directory")
	fs.String("retention", "", "retention duration, for example 720h")
	fs.String("block-window", "", "chunk time window, for example 2h")
	fs.String("flush-interval", "", "head to block flush interval, for example 30s")
	fs.String("query-timeout", "", "query timeout, for example 30s")
	fs.Parse(args)
	cfg, err := loadConfig(fs, *cfgPath, func(f *flag.Flag, c *config.Config) {
		switch f.Name {
		case "listen":
			c.Listen = f.Value.String()
		case "storage.path":
			c.StoragePath = f.Value.String()
		case "retention":
			parseDur(f, c, func(d time.Duration) { c.Retention = config.Duration(d) })
		case "block-window":
			parseDur(f, c, func(d time.Duration) { c.BlockWindow = config.Duration(d) })
		case "flush-interval":
			parseDur(f, c, func(d time.Duration) { c.FlushInterval = config.Duration(d) })
		case "query-timeout":
			parseDur(f, c, func(d time.Duration) { c.QueryTimeout = config.Duration(d) })
		case "max-series-per-tenant":
			c.MaxSeriesPerTenant = *maxTenant
		}
	})
	if err != nil {
		return err
	}
	log := newLogger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := storage.Open(ctx, cfg.StorageConfig(), log)
	if err != nil {
		return err
	}
	defer st.Close()
	eng := query.NewEngine(st, cfg.LookbackDelta.D(), cfg.MaxSamplesPerQuery)
	srv := httpapi.New(cfg, st, eng, log, version)
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.ListenAndServe() }()
	log.Info("chronodb listening", "addr", cfg.Listen, "storage", cfg.StoragePath, "retention", cfg.Retention.D(), "version", version)
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return nil
	}
}

func queryCmd(args []string) error {
	fs := flag.NewFlagSet("query", flag.ExitOnError)
	url := fs.String("url", "http://localhost:8080", "server base URL")
	q := fs.String("query", "", "PromQL expression")
	at := fs.String("time", "", "evaluation time: RFC3339, unix seconds, now or now-1h")
	rangeQ := fs.Bool("range", false, "run a range query instead of an instant query")
	start := fs.String("start", "now-1h", "range start")
	end := fs.String("end", "now", "range end")
	step := fs.String("step", "1m", "range step")
	fs.Parse(args)
	if *q == "" {
		return errors.New("--query is required")
	}
	path := "/api/v1/query?" + strings.Join([]string{"query=" + urlEscape(*q), "time=" + urlEscape(*at)}, "&")
	if *rangeQ {
		path = "/api/v1/query_range?query=" + urlEscape(*q) + "&start=" + urlEscape(*start) + "&end=" + urlEscape(*end) + "&step=" + urlEscape(*step)
	}
	body, code, err := httpGet(*url + path)
	if err != nil {
		return err
	}
	fmt.Println(prettyJSON(body))
	if code != http.StatusOK {
		return fmt.Errorf("server returned %d", code)
	}
	return nil
}

func ingestCmd(args []string) error {
	fs := flag.NewFlagSet("ingest", flag.ExitOnError)
	url := fs.String("url", "http://localhost:8080", "server base URL")
	file := fs.String("file", "", "JSON Lines file with {\"labels\":{...},\"value\":v,\"timestamp\":unixSeconds} objects")
	series := fs.Int("series", 50, "generated series count")
	samples := fs.Int("samples", 240, "samples per generated series")
	batch := fs.Int("batch", 500, "samples per HTTP request")
	interval := fs.Duration("interval", 15*time.Second, "interval between generated samples")
	fs.Parse(args)

	var batches [][]sample
	if *file != "" {
		b, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		batches = splitLines(string(b), *batch)
	} else {
		batches = generate(*series, *samples, *interval, *batch)
	}
	return runIngest(*url, batches, 1, true)
}

func benchCmd(args []string) error {
	if len(args) > 0 && args[0] == "local" {
		return benchLocalCmd(args[1:])
	}
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	url := fs.String("url", "http://localhost:8080", "server base URL")
	series := fs.Int("series", 500, "series count")
	samples := fs.Int("samples", 1000, "samples per series")
	workers := fs.Int("workers", 4, "concurrent HTTP writers")
	batch := fs.Int("batch", 500, "samples per HTTP request")
	interval := fs.Duration("interval", 15*time.Second, "interval between generated samples")
	fs.Parse(args)
	batches := generate(*series, *samples, *interval, *batch)
	return runIngest(*url, batches, *workers, false)
}

func benchLocalCmd(args []string) error {
	fs := flag.NewFlagSet("bench local", flag.ExitOnError)
	path := fs.String("storage.path", "", "data directory (removed unless --keep)")
	keep := fs.Bool("keep", false, "keep the data directory after the run")
	series := fs.Int("series", 500, "series count")
	samples := fs.Int("samples", 1_000_000, "total samples to append")
	procs := fs.Int("procs", 2, "GOMAXPROCS during the run")
	queries := fs.Int("queries", 20, "range queries to time after ingest")
	fs.Parse(args)
	if *path == "" {
		*path = os.TempDir() + "/chronodb-bench-" + fmt.Sprint(time.Now().UnixNano())
	}
	if !*keep {
		defer os.RemoveAll(*path)
	}
	prev := runtime.GOMAXPROCS(*procs)
	defer runtime.GOMAXPROCS(prev)
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	st, err := storage.Open(context.Background(), config.Config{
		StoragePath: *path, Retention: config.Duration(365 * 24 * time.Hour), BlockWindow: config.Duration(2 * time.Hour),
		MaxSamplesPerChunk: 120, FlushInterval: config.Duration(time.Hour),
	}.StorageConfig(), log)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	perSeries := *samples / *series
	labelSets := make([]labels.Labels, *series)
	for i := range labelSets {
		labelSets[i] = labels.Labels{{Name: "__name__", Value: "bench_requests_total"}, {Name: "instance", Value: fmt.Sprintf("host-%04d", i)}, {Name: "job", Value: "bench"}}
	}
	start := time.Now().Add(-time.Duration(perSeries*15) * time.Second).UnixMilli()
	ingestStart := time.Now()
	appended := 0
	for j := 0; j < perSeries; j++ {
		t := start + int64(j)*15000
		for i := range labelSets {
			if err := st.Append(ctx, labelSets[i], t, float64(j)+math.Sin(float64(i+j))); err != nil {
				return err
			}
			appended++
		}
	}
	elapsed := time.Since(ingestStart)
	snap := st.Snapshot()
	fmt.Printf("local ingest: %d samples in %s = %.0f samples/sec (GOMAXPROCS=%d, %d series)\n", appended, elapsed.Round(time.Millisecond), float64(appended)/elapsed.Seconds(), *procs, *series)
	fmt.Printf("head: %d series, WAL %d bytes, %d chunks flushed\n", snap.Series, snap.WALBytes, snap.ChunksFlushed)

	eng := query.NewEngine(st, 5*time.Minute, 0)
	q := "sum(rate(bench_requests_total[5m]))"
	lat := make([]time.Duration, 0, *queries)
	for i := 0; i < *queries; i++ {
		ts := start + int64(perSeries/2)*15000 + int64(i)*15000
		beg := time.Now()
		if _, err := eng.Evaluate(ctx, q, ts); err != nil {
			return err
		}
		lat = append(lat, time.Since(beg))
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	fmt.Printf("query %q over %d samples: p50=%s p95=%s (n=%d)\n", q, appended, percentile(lat, 50), percentile(lat, 95), len(lat))
	if err := st.Flush(); err != nil {
		return err
	}
	snap = st.Snapshot()
	fmt.Printf("compressed blocks: %d bytes for %d samples = %.2f bytes/sample\n", snap.BlockBytes, appended, float64(snap.BlockBytes)/float64(appended))
	return nil
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(sorted) {
		i = len(sorted) - 1
	}
	return sorted[i]
}

type sample struct {
	Labels    map[string]string `json:"labels"`
	Value     float64           `json:"value"`
	Timestamp float64           `json:"timestamp"`
}

func generate(series, perSeries int, interval time.Duration, batch int) [][]sample {
	var all []sample
	now := time.Now().UnixMilli()
	for i := 0; i < series; i++ {
		lbl := map[string]string{"__name__": "http_requests_total", "job": []string{"api", "web", "worker"}[i%3], "instance": fmt.Sprintf("host-%03d", i)}
		for j := 0; j < perSeries; j++ {
			t := now - int64(perSeries-j)*interval.Milliseconds()
			v := float64(j) * (1 + float64(i%7)/7.0)
			all = append(all, sample{Labels: lbl, Value: v, Timestamp: float64(t) / 1000})
		}
	}
	return splitSamples(all, batch)
}

func splitLines(s string, batch int) [][]sample {
	var all []sample
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var sp sample
		if err := jsonUnmarshalLine(line, &sp); err != nil {
			continue
		}
		all = append(all, sp)
	}
	return splitSamples(all, batch)
}

func splitSamples(all []sample, batch int) [][]sample {
	if batch <= 0 {
		batch = 500
	}
	var out [][]sample
	for i := 0; i < len(all); i += batch {
		end := i + batch
		if end > len(all) {
			end = len(all)
		}
		out = append(out, all[i:end])
	}
	return out
}

func runIngest(url string, batches [][]sample, workers int, quiet bool) error {
	if workers <= 0 {
		workers = 1
	}
	total := 0
	for _, b := range batches {
		total += len(b)
	}
	jobs := make(chan []sample)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var latencies []time.Duration
	sent, failed := 0, 0
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range jobs {
				beg := time.Now()
				err := postBatch(url, b)
				d := time.Since(beg)
				mu.Lock()
				latencies = append(latencies, d)
				if err != nil {
					failed += len(b)
				} else {
					sent += len(b)
				}
				mu.Unlock()
			}
		}()
	}
	beg := time.Now()
	for _, b := range batches {
		jobs <- b
	}
	close(jobs)
	wg.Wait()
	elapsed := time.Since(beg)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "ingest: %d samples failed\n", failed)
	}
	fmt.Printf("ingest: %d samples in %s = %.0f samples/sec (%d workers, batch %d, %d requests, batch latency p50=%s p95=%s)\n",
		sent, elapsed.Round(time.Millisecond), float64(sent)/elapsed.Seconds(), workers, batchOf(batches), len(batches), percentile(latencies, 50).Round(time.Microsecond*100), percentile(latencies, 95).Round(time.Microsecond*100))
	if failed > 0 {
		return fmt.Errorf("some batches failed")
	}
	return nil
}

func batchOf(batches [][]sample) int {
	if len(batches) == 0 {
		return 0
	}
	return len(batches[0])
}

func postBatch(url string, b []sample) error {
	body, err := jsonMarshalBatches(map[string]any{"samples": b})
	if err != nil {
		return err
	}
	resp, err := http.Post(url+"/api/v1/write", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := readAll(resp)
		return fmt.Errorf("write returned %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}
