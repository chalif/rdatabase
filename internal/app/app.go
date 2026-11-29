// Package app wires configuration, storage, the flusher and the HTTP server.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/rdatabase/rdatabase/internal/api"
	"github.com/rdatabase/rdatabase/internal/buffer"
	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/flusher"
	"github.com/rdatabase/rdatabase/internal/service"
	"github.com/rdatabase/rdatabase/internal/version"
	"github.com/rdatabase/rdatabase/internal/warehouse"
	"github.com/rdatabase/rdatabase/internal/warehouse/clickhouse"
	"github.com/rdatabase/rdatabase/internal/warehouse/memory"
)

// App owns all long-lived resources. Create it with New, run it with Run.
type App struct {
	cfg  config.Config
	log  *slog.Logger
	buf  *buffer.Store
	wh   warehouse.Warehouse
	svc  *service.Service
	fl   *flusher.Flusher
	http *http.Server

	runCancel context.CancelFunc
	wg        sync.WaitGroup
	once      sync.Once
}

// New connects to Redis, builds the warehouse and constructs the HTTP handler.
// Redis is required; the warehouse is allowed to be down at startup so that
// events keep buffering and are flushed when it recovers.
func New(ctx context.Context, cfg config.Config, log *slog.Logger) (*App, error) {
	if log == nil {
		log = slog.Default()
	}
	buf := buffer.New(cfg.Redis, cfg.Buffer.MaxScan)
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := buf.Ping(pingCtx); err != nil {
		_ = buf.Close()
		return nil, fmt.Errorf("connect to Redis at %s: %w", cfg.Redis.Addr, err)
	}

	var wh warehouse.Warehouse
	switch cfg.Warehouse.Type {
	case "memory":
		log.Warn("using in-memory warehouse; data will NOT survive a restart")
		wh = memory.New()
	case "clickhouse":
		ch, err := clickhouse.New(cfg.ClickHouse)
		if err != nil {
			_ = buf.Close()
			return nil, err
		}
		wh = ch
		if err := ch.Ping(pingCtx); err != nil {
			log.Warn("ClickHouse is not reachable at startup; writes will buffer in Redis", "error", err)
		}
	default:
		_ = buf.Close()
		return nil, fmt.Errorf("unknown warehouse type %q", cfg.Warehouse.Type)
	}

	svc := service.New(buf, wh, cfg, log)
	fl := flusher.New(buf, wh, cfg.Flush, log)
	handler := api.New(svc, fl, cfg, log).Handler()

	srv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           handler,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout.Duration,
		ReadTimeout:       cfg.Server.ReadTimeout.Duration,
		WriteTimeout:      cfg.Server.WriteTimeout.Duration,
		IdleTimeout:       cfg.Server.IdleTimeout.Duration,
		MaxHeaderBytes:    1 << 20,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext:       func(_ net.Listener) context.Context { return context.Background() },
	}

	if len(cfg.Server.APIKeys) == 0 {
		log.Warn("no API keys configured: authentication is disabled")
	}
	return &App{
		cfg:  cfg,
		log:  log,
		buf:  buf,
		wh:   wh,
		svc:  svc,
		fl:   fl,
		http: srv,
	}, nil
}

// Run starts the HTTP server and the flusher, then blocks until ctx is canceled
// or the server fails. It always attempts a graceful shutdown.
func (a *App) Run(ctx context.Context) error {
	a.log.Info("starting rdatabase",
		"version", version.Version,
		"addr", a.cfg.Server.Addr,
		"warehouse", a.cfg.Warehouse.Type,
		"flush_interval", a.cfg.Flush.Interval.Duration.String(),
	)

	runCtx, cancel := context.WithCancel(context.Background())
	a.runCancel = cancel

	if ch, ok := a.wh.(*clickhouse.Warehouse); ok && a.cfg.ClickHouse.AutoCreate {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.ensureSchema(runCtx, ch)
		}()
	}

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.fl.Run(runCtx)
	}()

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.cleanupLoop(runCtx)
	}()

	errCh := make(chan error, 1)
	go func() {
		a.log.Info("http server listening", "addr", a.cfg.Server.Addr)
		errCh <- a.http.ListenAndServe()
	}()

	var runErr error
	select {
	case <-ctx.Done():
		a.log.Info("shutdown signal received")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			runErr = err
			a.log.Error("http server stopped unexpectedly", "error", err)
		}
	}

	if err := a.shutdown(); err != nil {
		a.log.Error("shutdown error", "error", err)
		if runErr == nil {
			runErr = err
		}
	}
	return runErr
}

// cleanupLoop evicts clean events older than the hot retention window. Dirty
// events are never removed, so a warehouse outage cannot cause data loss.
func (a *App) cleanupLoop(ctx context.Context) {
	interval := a.cfg.Buffer.CleanupInterval.Duration
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			total := 0
			for pass := 0; pass < 10; pass++ {
				removed, err := a.buf.Cleanup(cleanupCtx, a.cfg.Buffer.HotRetention.Duration, a.cfg.Buffer.CleanupBatch)
				if err != nil {
					a.log.Warn("buffer cleanup failed", "error", err)
					break
				}
				total += removed
				if removed < a.cfg.Buffer.CleanupBatch {
					break
				}
			}
			cancel()
			if total > 0 {
				a.log.Debug("buffer cleanup evicted events", "removed", total)
			}
		}
	}
}

func (a *App) ensureSchema(ctx context.Context, ch *clickhouse.Warehouse) {
	delay := 2 * time.Second
	for {
		attemptCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := ch.EnsureSchema(attemptCtx)
		cancel()
		if err == nil {
			a.log.Info("ClickHouse schema is ready")
			return
		}
		a.log.Warn("ensure ClickHouse schema failed; will retry", "error", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < time.Minute {
			delay *= 2
			if delay > time.Minute {
				delay = time.Minute
			}
		}
	}
}

func (a *App) shutdown() error {
	var result error
	a.once.Do(func() {
		timeout := a.cfg.Server.ShutdownTimeout.Duration
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		// 1. Stop accepting requests and drain in-flight handlers.
		if err := a.http.Shutdown(ctx); err != nil {
			result = errors.Join(result, fmt.Errorf("http shutdown: %w", err))
		}
		// 2. Stop background loops before closing their dependencies.
		if a.runCancel != nil {
			a.runCancel()
		}
		a.wg.Wait()
		// 3. Last chance to drain the dirty queue.
		if a.cfg.Flush.Shutdown {
			flushCtx, flushCancel := context.WithTimeout(context.Background(), 30*time.Second)
			if err := a.fl.Flush(flushCtx); err != nil {
				result = errors.Join(result, fmt.Errorf("final flush: %w", err))
			}
			flushCancel()
		}
		// 4. Close connections.
		if err := a.buf.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("close redis: %w", err))
		}
		if err := a.wh.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("close warehouse: %w", err))
		}
		a.log.Info("shutdown complete")
	})
	return result
}
