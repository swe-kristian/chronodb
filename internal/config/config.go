// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package config holds the server configuration loaded from JSON or flags.
package config

import (
	"encoding/json"
	"os"
	"time"

	"github.com/swe-kristian/chronodb/internal/storage"
)

// Duration is a time.Duration that unmarshals from strings like "720h".
type Duration time.Duration

// D returns the underlying duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// UnmarshalJSON implements json.Unmarshaler.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON implements json.Marshaler.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// Config is the complete server configuration.
type Config struct {
	Listen               string   `json:"listen"`
	StoragePath          string   `json:"storage_path"`
	Retention            Duration `json:"retention"`
	BlockWindow          Duration `json:"block_window"`
	MaxSamplesPerChunk   int      `json:"max_samples_per_chunk"`
	MaxSeriesPerTenant   int      `json:"max_series_per_tenant"`
	MaxSamplesPerRequest int      `json:"max_samples_per_request"`
	MaxSamplesPerQuery   int      `json:"max_samples_per_query"`
	MaxPointsPerRange    int      `json:"max_points_per_range"`
	QueryTimeout         Duration `json:"query_timeout"`
	LookbackDelta        Duration `json:"lookback_delta"`
	QueryCacheSize       int      `json:"query_cache_size"`
	QueryCacheTTL        Duration `json:"query_cache_ttl"`
	FlushInterval        Duration `json:"flush_interval"`
	MaxBodyBytes         int64    `json:"max_body_bytes"`
}

// Default returns the documented defaults.
func Default() Config {
	return Config{
		Listen:               ":8080",
		StoragePath:          "data",
		Retention:            Duration(15 * 24 * time.Hour),
		BlockWindow:          Duration(2 * time.Hour),
		MaxSamplesPerChunk:   120,
		MaxSeriesPerTenant:   0,
		MaxSamplesPerRequest: 100000,
		MaxSamplesPerQuery:   10_000_000,
		MaxPointsPerRange:    11000,
		QueryTimeout:         Duration(30 * time.Second),
		LookbackDelta:        Duration(5 * time.Minute),
		QueryCacheSize:       256,
		QueryCacheTTL:        Duration(15 * time.Second),
		FlushInterval:        Duration(30 * time.Second),
		MaxBodyBytes:         64 << 20,
	}
}

// Load reads a JSON config over the defaults.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// StorageConfig projects the storage related settings.
func (c Config) StorageConfig() storage.Config {
	return storage.Config{
		Path:               c.StoragePath,
		Retention:          c.Retention.D(),
		BlockWindow:        c.BlockWindow.D(),
		MaxSamplesPerChunk: c.MaxSamplesPerChunk,
		MaxSeriesPerTenant: c.MaxSeriesPerTenant,
		FlushInterval:      c.FlushInterval.D(),
	}
}
