package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFileAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	data := `
server:
  addr: ":19090"
  api_keys: ["file-key"]
redis:
  addr: "redis:6379"
  db: 2
warehouse:
  type: memory
flush:
  interval: 5s
  batch_size: 10
clickhouse:
  url: "http://clickhouse:8123"
  database: "analytics"
  table: "events"
  ttl_days: 7
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RDB_FLUSH_INTERVAL", "250ms")
	t.Setenv("RDB_SERVER_ADDR", "127.0.0.1:19091")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Addr != "127.0.0.1:19091" {
		t.Fatalf("env override failed: %s", cfg.Server.Addr)
	}
	if cfg.Flush.Interval.Duration != 250*time.Millisecond {
		t.Fatalf("interval: %s", cfg.Flush.Interval.Duration)
	}
	if cfg.Flush.BatchSize != 10 || cfg.Redis.DB != 2 || cfg.Warehouse.Type != "memory" {
		t.Fatalf("file values lost: %+v", cfg)
	}
	if len(cfg.Server.APIKeys) != 1 || cfg.Server.APIKeys[0] != "file-key" {
		t.Fatalf("api keys: %+v", cfg.Server.APIKeys)
	}
	if cfg.ClickHouse.TTLDays != 7 {
		t.Fatalf("ttl: %d", cfg.ClickHouse.TTLDays)
	}
}

func TestLoadInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(path, []byte("flush:\n  interval: not-a-duration\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected parse error")
	}

	path2 := filepath.Join(dir, "bad2.yaml")
	if err := os.WriteFile(path2, []byte("warehouse:\n  type: sqlite\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path2); err == nil {
		t.Fatal("expected validation error")
	}

	if _, err := Load(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("expected missing explicit file error")
	}
}

func TestEnvOnly(t *testing.T) {
	t.Setenv("RDB_WAREHOUSE_TYPE", "memory")
	t.Setenv("RDB_API_KEYS", "a, b, a")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Warehouse.Type != "memory" {
		t.Fatalf("warehouse: %s", cfg.Warehouse.Type)
	}
	if len(cfg.Server.APIKeys) != 2 {
		t.Fatalf("keys not deduplicated: %+v", cfg.Server.APIKeys)
	}
}
