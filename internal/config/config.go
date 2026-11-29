package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration is a time.Duration that unmarshals from YAML strings such as "30s".
type Duration struct {
	time.Duration
}

func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var raw string
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("duration must be a string like \"30s\": %w", err)
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	d.Duration = parsed
	return nil
}

// Config is the full application configuration. YAML is the file format; every
// field can also be overridden by an RDB_* environment variable.
type Config struct {
	Server     ServerConfig     `yaml:"server"`
	Redis      RedisConfig      `yaml:"redis"`
	ClickHouse ClickHouseConfig `yaml:"clickhouse"`
	Warehouse  WarehouseConfig  `yaml:"warehouse"`
	Flush      FlushConfig      `yaml:"flush"`
	Buffer     BufferConfig     `yaml:"buffer"`
	Analytics  AnalyticsConfig  `yaml:"analytics"`
	Log        LogConfig        `yaml:"log"`
}

type ServerConfig struct {
	Addr              string   `yaml:"addr"`
	ReadHeaderTimeout Duration `yaml:"read_header_timeout"`
	ReadTimeout       Duration `yaml:"read_timeout"`
	WriteTimeout      Duration `yaml:"write_timeout"`
	IdleTimeout       Duration `yaml:"idle_timeout"`
	ShutdownTimeout   Duration `yaml:"shutdown_timeout"`
	MaxBodyBytes      int64    `yaml:"max_body_bytes"`
	APIKeys           []string `yaml:"api_keys"`
	CORSOrigins       []string `yaml:"cors_origins"`
}

type RedisConfig struct {
	Addr         string   `yaml:"addr"`
	Username     string   `yaml:"username"`
	Password     string   `yaml:"password"`
	DB           int      `yaml:"db"`
	Prefix       string   `yaml:"prefix"`
	DialTimeout  Duration `yaml:"dial_timeout"`
	ReadTimeout  Duration `yaml:"read_timeout"`
	WriteTimeout Duration `yaml:"write_timeout"`
	PoolSize     int      `yaml:"pool_size"`
	MinIdleConns int      `yaml:"min_idle_conns"`
}

type ClickHouseConfig struct {
	URL        string   `yaml:"url"`
	Database   string   `yaml:"database"`
	Table      string   `yaml:"table"`
	Username   string   `yaml:"username"`
	Password   string   `yaml:"password"`
	Timeout    Duration `yaml:"timeout"`
	AutoCreate bool     `yaml:"auto_create"`
	TTLDays    int      `yaml:"ttl_days"`
	UseFinal   bool     `yaml:"use_final"`
}

type WarehouseConfig struct {
	// Type is "clickhouse" or "memory". The memory warehouse is intended for
	// local demos and tests: data is lost on restart.
	Type string `yaml:"type"`
}

type FlushConfig struct {
	Interval   Duration `yaml:"interval"`
	BatchSize  int      `yaml:"batch_size"`
	MaxBatches int      `yaml:"max_batches"`
	Startup    bool     `yaml:"startup"`
	Shutdown   bool     `yaml:"shutdown"`
	LockTTL    Duration `yaml:"lock_ttl"`
	MaxBackoff Duration `yaml:"max_backoff"`
}

type BufferConfig struct {
	HotRetention    Duration `yaml:"hot_retention"`
	CleanupInterval Duration `yaml:"cleanup_interval"`
	CleanupBatch    int      `yaml:"cleanup_batch"`
	MaxEventBytes   int      `yaml:"max_event_bytes"`
	MaxBatchSize    int      `yaml:"max_batch_size"`
	MaxClockSkew    Duration `yaml:"max_clock_skew"`
	MaxScan         int      `yaml:"max_scan"`
}

type AnalyticsConfig struct {
	DefaultRange     Duration `yaml:"default_range"`
	MaxRange         Duration `yaml:"max_range"`
	MaxLimit         int      `yaml:"max_limit"`
	MaxDirtyOverlay  int      `yaml:"max_dirty_overlay"`
	DefaultGroupBy   string   `yaml:"default_group_by"`
	DefaultListLimit int      `yaml:"default_list_limit"`
}

type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// Default returns a production-reasonable configuration. Credentials are empty:
// set RDB_API_KEYS and RDB_CLICKHOUSE_PASSWORD before exposing the service.
func Default() Config {
	return Config{
		Server: ServerConfig{
			Addr:              ":8080",
			ReadHeaderTimeout: Duration{10 * time.Second},
			ReadTimeout:       Duration{15 * time.Second},
			WriteTimeout:      Duration{30 * time.Second},
			IdleTimeout:       Duration{60 * time.Second},
			ShutdownTimeout:   Duration{15 * time.Second},
			MaxBodyBytes:      32 << 20,
		},
		Redis: RedisConfig{
			Addr:         "127.0.0.1:6379",
			DB:           0,
			Prefix:       "rdb",
			DialTimeout:  Duration{5 * time.Second},
			ReadTimeout:  Duration{3 * time.Second},
			WriteTimeout: Duration{3 * time.Second},
			PoolSize:     20,
			MinIdleConns: 2,
		},
		ClickHouse: ClickHouseConfig{
			URL:        "http://127.0.0.1:8123",
			Database:   "rdatabase",
			Table:      "events",
			Username:   "default",
			Timeout:    Duration{15 * time.Second},
			AutoCreate: true,
			TTLDays:    90,
			UseFinal:   true,
		},
		Warehouse: WarehouseConfig{Type: "clickhouse"},
		Flush: FlushConfig{
			Interval:   Duration{30 * time.Second},
			BatchSize:  500,
			MaxBatches: 20,
			Startup:    true,
			Shutdown:   true,
			LockTTL:    Duration{2 * time.Minute},
			MaxBackoff: Duration{5 * time.Minute},
		},
		Buffer: BufferConfig{
			HotRetention:    Duration{24 * time.Hour},
			CleanupInterval: Duration{10 * time.Minute},
			CleanupBatch:    500,
			MaxEventBytes:   64 << 10,
			MaxBatchSize:    500,
			MaxClockSkew:    Duration{5 * time.Minute},
			MaxScan:         10_000,
		},
		Analytics: AnalyticsConfig{
			DefaultRange:     Duration{24 * time.Hour},
			MaxRange:         Duration{90 * 24 * time.Hour},
			MaxLimit:         1000,
			MaxDirtyOverlay:  50_000,
			DefaultGroupBy:   "type",
			DefaultListLimit: 50,
		},
		Log: LogConfig{Level: "info", Format: "text"},
	}
}

// Load reads an optional YAML file, applies RDB_* environment overrides and
// validates the result. If path is empty it checks RDB_CONFIG and config.yaml.
func Load(path string) (Config, error) {
	cfg := Default()

	if path == "" {
		path = os.Getenv("RDB_CONFIG")
	}
	explicit := path != ""
	if path == "" {
		if _, err := os.Stat("config.yaml"); err == nil {
			path = "config.yaml"
		}
	}
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			if explicit || !errors.Is(err, os.ErrNotExist) {
				return cfg, fmt.Errorf("open config %q: %w", path, err)
			}
		} else {
			defer f.Close()
			dec := yaml.NewDecoder(f)
			dec.KnownFields(true)
			if err := dec.Decode(&cfg); err != nil {
				return cfg, fmt.Errorf("parse config %q: %w", path, err)
			}
		}
	}

	if err := applyEnv(&cfg); err != nil {
		return cfg, err
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c *Config) normalize() {
	c.Server.Addr = strings.TrimSpace(c.Server.Addr)
	c.Server.APIKeys = cleanList(c.Server.APIKeys)
	c.Server.CORSOrigins = cleanList(c.Server.CORSOrigins)
	c.Redis.Prefix = strings.Trim(strings.TrimSpace(c.Redis.Prefix), ":")
	c.ClickHouse.URL = strings.TrimRight(strings.TrimSpace(c.ClickHouse.URL), "/")
	c.ClickHouse.Database = strings.TrimSpace(c.ClickHouse.Database)
	c.ClickHouse.Table = strings.TrimSpace(c.ClickHouse.Table)
	c.Warehouse.Type = strings.ToLower(strings.TrimSpace(c.Warehouse.Type))
	c.Log.Level = strings.ToLower(strings.TrimSpace(c.Log.Level))
	c.Log.Format = strings.ToLower(strings.TrimSpace(c.Log.Format))
	if c.Redis.DB < 0 {
		c.Redis.DB = 0
	}
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Validate checks cross-field constraints before any connection is attempted.
func (c Config) Validate() error {
	var errs []error
	if c.Server.Addr == "" {
		errs = append(errs, errors.New("server.addr must not be empty"))
	}
	if c.Server.MaxBodyBytes <= 0 {
		errs = append(errs, errors.New("server.max_body_bytes must be positive"))
	}
	if c.Server.ShutdownTimeout.Duration <= 0 {
		errs = append(errs, errors.New("server.shutdown_timeout must be positive"))
	}
	if c.Redis.Addr == "" {
		errs = append(errs, errors.New("redis.addr must not be empty"))
	}
	if c.Redis.Prefix == "" {
		errs = append(errs, errors.New("redis.prefix must not be empty"))
	}
	if c.Redis.PoolSize <= 0 {
		errs = append(errs, errors.New("redis.pool_size must be positive"))
	}
	if c.Redis.DialTimeout.Duration <= 0 || c.Redis.ReadTimeout.Duration <= 0 || c.Redis.WriteTimeout.Duration <= 0 {
		errs = append(errs, errors.New("redis timeouts must be positive"))
	}
	switch c.Warehouse.Type {
	case "clickhouse":
		u, err := url.Parse(c.ClickHouse.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("clickhouse.url %q must be an absolute http(s) URL", c.ClickHouse.URL))
		}
		if !identRe.MatchString(c.ClickHouse.Database) {
			errs = append(errs, fmt.Errorf("clickhouse.database %q is not a valid identifier", c.ClickHouse.Database))
		}
		if !identRe.MatchString(c.ClickHouse.Table) {
			errs = append(errs, fmt.Errorf("clickhouse.table %q is not a valid identifier", c.ClickHouse.Table))
		}
		if c.ClickHouse.TTLDays < 0 {
			errs = append(errs, errors.New("clickhouse.ttl_days must be >= 0"))
		}
		if c.ClickHouse.Timeout.Duration <= 0 {
			errs = append(errs, errors.New("clickhouse.timeout must be positive"))
		}
	case "memory":
	default:
		errs = append(errs, fmt.Errorf("warehouse.type must be clickhouse or memory, got %q", c.Warehouse.Type))
	}
	if c.Flush.Interval.Duration <= 0 {
		errs = append(errs, errors.New("flush.interval must be positive"))
	}
	if c.Flush.BatchSize <= 0 || c.Flush.BatchSize > 50_000 {
		errs = append(errs, errors.New("flush.batch_size must be between 1 and 50000"))
	}
	if c.Flush.MaxBatches <= 0 {
		errs = append(errs, errors.New("flush.max_batches must be positive"))
	}
	if c.Flush.LockTTL.Duration < 0 {
		errs = append(errs, errors.New("flush.lock_ttl must be >= 0"))
	}
	if c.Flush.MaxBackoff.Duration <= 0 {
		errs = append(errs, errors.New("flush.max_backoff must be positive"))
	}
	if c.Buffer.HotRetention.Duration <= 0 {
		errs = append(errs, errors.New("buffer.hot_retention must be positive"))
	}
	if c.Buffer.CleanupInterval.Duration <= 0 {
		errs = append(errs, errors.New("buffer.cleanup_interval must be positive"))
	}
	if c.Buffer.CleanupBatch <= 0 {
		errs = append(errs, errors.New("buffer.cleanup_batch must be positive"))
	}
	if c.Buffer.MaxEventBytes <= 0 {
		errs = append(errs, errors.New("buffer.max_event_bytes must be positive"))
	}
	if c.Buffer.MaxBatchSize <= 0 || c.Buffer.MaxBatchSize > 10_000 {
		errs = append(errs, errors.New("buffer.max_batch_size must be between 1 and 10000"))
	}
	if c.Buffer.MaxScan <= 0 {
		errs = append(errs, errors.New("buffer.max_scan must be positive"))
	}
	if c.Buffer.MaxClockSkew.Duration < 0 {
		errs = append(errs, errors.New("buffer.max_clock_skew must be >= 0"))
	}
	if c.Analytics.MaxDirtyOverlay <= 0 {
		errs = append(errs, errors.New("analytics.max_dirty_overlay must be positive"))
	}
	if c.Analytics.MaxLimit <= 0 || c.Analytics.DefaultListLimit <= 0 {
		errs = append(errs, errors.New("analytics limits must be positive"))
	}
	if c.Analytics.DefaultListLimit > c.Analytics.MaxLimit {
		errs = append(errs, errors.New("analytics.default_list_limit must be <= analytics.max_limit"))
	}
	if c.Analytics.DefaultRange.Duration <= 0 || c.Analytics.MaxRange.Duration <= 0 {
		errs = append(errs, errors.New("analytics ranges must be positive"))
	}
	if !domainGroupBy(c.Analytics.DefaultGroupBy) {
		errs = append(errs, fmt.Errorf("analytics.default_group_by %q must be type, namespace or user_id", c.Analytics.DefaultGroupBy))
	}
	switch c.Log.Format {
	case "text", "json":
	default:
		errs = append(errs, errors.New("log.format must be text or json"))
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, errors.New("log.level must be debug, info, warn or error"))
	}
	return errors.Join(errs...)
}

func domainGroupBy(s string) bool {
	return s == "type" || s == "namespace" || s == "user_id"
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func applyEnv(c *Config) error {
	var errs []error
	setString := func(key string, dst *string) {
		if v, ok := os.LookupEnv(key); ok {
			*dst = v
		}
	}
	setInt := func(key string, dst *int) {
		if v, ok := os.LookupEnv(key); ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", key, err))
				return
			}
			*dst = n
		}
	}
	setInt64 := func(key string, dst *int64) {
		if v, ok := os.LookupEnv(key); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", key, err))
				return
			}
			*dst = n
		}
	}
	setBool := func(key string, dst *bool) {
		if v, ok := os.LookupEnv(key); ok {
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", key, err))
				return
			}
			*dst = b
		}
	}
	setDuration := func(key string, dst *Duration) {
		if v, ok := os.LookupEnv(key); ok {
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", key, err))
				return
			}
			dst.Duration = d
		}
	}
	setList := func(key string, dst *[]string) {
		if v, ok := os.LookupEnv(key); ok {
			*dst = strings.Split(v, ",")
		}
	}

	setString("RDB_SERVER_ADDR", &c.Server.Addr)
	setInt64("RDB_SERVER_MAX_BODY_BYTES", &c.Server.MaxBodyBytes)
	setList("RDB_API_KEYS", &c.Server.APIKeys)
	setList("RDB_CORS_ORIGINS", &c.Server.CORSOrigins)
	setDuration("RDB_SERVER_SHUTDOWN_TIMEOUT", &c.Server.ShutdownTimeout)

	setString("RDB_REDIS_ADDR", &c.Redis.Addr)
	setString("RDB_REDIS_USERNAME", &c.Redis.Username)
	setString("RDB_REDIS_PASSWORD", &c.Redis.Password)
	setInt("RDB_REDIS_DB", &c.Redis.DB)
	setString("RDB_REDIS_PREFIX", &c.Redis.Prefix)
	setInt("RDB_REDIS_POOL_SIZE", &c.Redis.PoolSize)

	setString("RDB_WAREHOUSE_TYPE", &c.Warehouse.Type)
	setString("RDB_CLICKHOUSE_URL", &c.ClickHouse.URL)
	setString("RDB_CLICKHOUSE_DATABASE", &c.ClickHouse.Database)
	setString("RDB_CLICKHOUSE_TABLE", &c.ClickHouse.Table)
	setString("RDB_CLICKHOUSE_USERNAME", &c.ClickHouse.Username)
	setString("RDB_CLICKHOUSE_PASSWORD", &c.ClickHouse.Password)
	setBool("RDB_CLICKHOUSE_AUTO_CREATE", &c.ClickHouse.AutoCreate)
	setBool("RDB_CLICKHOUSE_USE_FINAL", &c.ClickHouse.UseFinal)
	setInt("RDB_CLICKHOUSE_TTL_DAYS", &c.ClickHouse.TTLDays)
	setDuration("RDB_CLICKHOUSE_TIMEOUT", &c.ClickHouse.Timeout)

	setDuration("RDB_FLUSH_INTERVAL", &c.Flush.Interval)
	setInt("RDB_FLUSH_BATCH_SIZE", &c.Flush.BatchSize)
	setInt("RDB_FLUSH_MAX_BATCHES", &c.Flush.MaxBatches)
	setBool("RDB_FLUSH_STARTUP", &c.Flush.Startup)
	setBool("RDB_FLUSH_SHUTDOWN", &c.Flush.Shutdown)
	setDuration("RDB_FLUSH_LOCK_TTL", &c.Flush.LockTTL)
	setDuration("RDB_FLUSH_MAX_BACKOFF", &c.Flush.MaxBackoff)

	setDuration("RDB_BUFFER_HOT_RETENTION", &c.Buffer.HotRetention)
	setDuration("RDB_BUFFER_CLEANUP_INTERVAL", &c.Buffer.CleanupInterval)
	setInt("RDB_BUFFER_CLEANUP_BATCH", &c.Buffer.CleanupBatch)
	setInt("RDB_BUFFER_MAX_EVENT_BYTES", &c.Buffer.MaxEventBytes)
	setInt("RDB_BUFFER_MAX_BATCH_SIZE", &c.Buffer.MaxBatchSize)
	setDuration("RDB_BUFFER_MAX_CLOCK_SKEW", &c.Buffer.MaxClockSkew)
	setInt("RDB_BUFFER_MAX_SCAN", &c.Buffer.MaxScan)

	setDuration("RDB_ANALYTICS_DEFAULT_RANGE", &c.Analytics.DefaultRange)
	setDuration("RDB_ANALYTICS_MAX_RANGE", &c.Analytics.MaxRange)
	setInt("RDB_ANALYTICS_MAX_LIMIT", &c.Analytics.MaxLimit)
	setInt("RDB_ANALYTICS_MAX_DIRTY_OVERLAY", &c.Analytics.MaxDirtyOverlay)
	setString("RDB_ANALYTICS_DEFAULT_GROUP_BY", &c.Analytics.DefaultGroupBy)
	setInt("RDB_ANALYTICS_DEFAULT_LIST_LIMIT", &c.Analytics.DefaultListLimit)

	setString("RDB_LOG_LEVEL", &c.Log.Level)
	setString("RDB_LOG_FORMAT", &c.Log.Format)

	return errors.Join(errs...)
}
