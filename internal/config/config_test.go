// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadJSON(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, []byte(`{"listen":":9090","retention":"720h","max_series_per_tenant":500}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":9090" || cfg.Retention.D() != 720*time.Hour || cfg.MaxSeriesPerTenant != 500 || cfg.StoragePath != "data" {
		t.Fatalf("%+v", cfg)
	}
	sc := cfg.StorageConfig()
	if sc.Retention != 720*time.Hour || sc.MaxSeriesPerTenant != 500 {
		t.Fatalf("%+v", sc)
	}
	if err := os.WriteFile(p, []byte(`{"retention":"forever"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("invalid duration must fail")
	}
}
