package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"

	"github.com/user/url_shortener/internal/analytics"
	"github.com/user/url_shortener/internal/cache"
	"github.com/user/url_shortener/internal/config"
	"github.com/user/url_shortener/internal/database"
	"github.com/user/url_shortener/internal/handler"
	"github.com/user/url_shortener/internal/health"
	"github.com/user/url_shortener/internal/logger"
	"github.com/user/url_shortener/internal/monitoring"
	"github.com/user/url_shortener/internal/repository"
	"github.com/user/url_shortener/internal/service"
	"github.com/user/url_shortener/internal/storage"
	"github.com/user/url_shortener/internal/tracing"
	"github.com/user/url_shortener/web"
)

const (
	serviceName     = "url-shortener"
	shutdownTimeout = 10 * time.Second

	// maxRequestBodyBytes caps the request body on all routes. 8 KiB is well
	// above any legitimate shorten payload (URL ≤ 2048 chars + JSON overhead)
	// while still rejecting abuse attempts that fill buffers before validators run.
	maxRequestBodyBytes = 8 * 1024

	// shortenRateLimit / shortenBurst control the global token-bucket on
	// POST /shorten. 20 req/s with a burst of 40 prevents short-code namespace
	// exhaustion attacks while being invisible to legitimate single-user traffic.
	shortenRateLimit = 20
	shortenBurst     = 40
)

// BuildVersion is overridden at link time via -ldflags "-X main.BuildVersion=…".
// Threaded into the OTel resource so Grafana can split metrics/traces by deploy.
var BuildVersion = "dev"

func main() {
	log := logger.New()
	defer log.Close()

	if err := run(log); err != nil {
		log.Error("startup: %v", err)
		os.Exit(1)
	}
}

// run orchestrates the boot phases. Each phase is in its own helper so the
// orchestrator stays readable and Sonar's cognitive-complexity budget is
// nowhere near the limit.
func run(log *logger.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tracerShutdown, err := initTracing(ctx, log)
	if err != nil {
		return err
	}
	defer flushTracer(log, tracerShutdown)

	deps, err := initDeps(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer deps.Close()

	if err := deps.consumer.Start(ctx); err != nil {
		return fmt.Errorf("rabbitmq consumer start: %w", err)
	}

	h, err := buildHandler(deps, cfg, log)
	if err != nil {
		return err
	}

	return serveHTTP(ctx, cancel, cfg, deps.db, h, log)
}

// ── Boot phase helpers ────────────────────────────────────────────────────────

func loadConfig() (*config.Config, error) {
	if err := config.LoadFromSecretsManager(); err != nil {
		return nil, fmt.Errorf("secrets manager: %w", err)
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return cfg, nil
}

func initTracing(ctx context.Context, log *logger.Logger) (tracing.ShutdownFn, error) {
	shutdown, enabled, err := tracing.Init(ctx, serviceName, BuildVersion, deploymentEnv())
	if err != nil {
		return nil, fmt.Errorf("tracing: %w", err)
	}
	if enabled {
		log.Info("tracing: OTLP exporter enabled (endpoint=%s, version=%s)",
			os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), BuildVersion)
	} else {
		log.Info("tracing: disabled (set OTEL_EXPORTER_OTLP_ENDPOINT to enable)")
	}
	return shutdown, nil
}

func flushTracer(log *logger.Logger, shutdown tracing.ShutdownFn) {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		log.Error("tracing: shutdown: %v", err)
	}
}

// appDeps bundles the stateful clients the service depends on so they can be
// torn down in one place if any later boot step fails.
type appDeps struct {
	db        *sql.DB
	cache     *cache.RedisCache
	publisher *analytics.Publisher
	consumer  *analytics.Consumer
	s3        *storage.S3Client
}

// Close tears down clients in reverse dependency order. Safe to call on a
// partially-initialised appDeps (nil fields are skipped).
func (d *appDeps) Close() {
	if d.consumer != nil {
		d.consumer.Close()
	}
	if d.publisher != nil {
		d.publisher.Close()
	}
	if d.cache != nil {
		_ = d.cache.Close()
	}
	if d.db != nil {
		_ = d.db.Close()
	}
}

func initDeps(ctx context.Context, cfg *config.Config, log *logger.Logger) (*appDeps, error) {
	d := &appDeps{}

	var err error
	d.db, err = database.NewPostgresDB(cfg.PostgresDSN())
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	log.Info("postgres: connected")

	if err := database.RunMigrations(d.db); err != nil {
		d.Close()
		return nil, fmt.Errorf("postgres migrations: %w", err)
	}
	log.Info("postgres: migrations applied")

	d.cache, err = cache.NewRedisCache(cfg.RedisAddr(), cfg.RedisPassword, cfg.RedisDB, cfg.RedisTLSEnabled)
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("redis: %w", err)
	}
	log.Info("redis: connected")

	d.publisher, err = analytics.NewPublisher(cfg.RabbitMQURL())
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("rabbitmq publisher: %w", err)
	}
	log.Info("rabbitmq: publisher connected")

	d.consumer, err = analytics.NewConsumer(cfg.RabbitMQURL(), d.db, log)
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("rabbitmq consumer: %w", err)
	}

	d.s3, err = storage.NewS3Client(ctx, cfg)
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("s3: %w", err)
	}
	if err := d.s3.EnsureBucket(ctx); err != nil {
		d.Close()
		return nil, fmt.Errorf("s3 bucket: %w", err)
	}
	log.Info("s3: bucket %q ready", cfg.S3Bucket)

	return d, nil
}

func buildHandler(d *appDeps, cfg *config.Config, log *logger.Logger) (*handler.Handler, error) {
	repo := repository.NewURLRepository(d.db)
	svc := service.NewURLService(repo, d.cache, d.publisher, d.s3, cfg.BaseURL, log)
	checker := health.New(d.db, d.cache.Client(), d.consumer.AMQPConn())
	h, err := handler.NewHandler(svc, checker, web.Files, cfg.BaseURL, log)
	if err != nil {
		return nil, fmt.Errorf("handler: %w", err)
	}
	return h, nil
}

// ── HTTP serve + shutdown ─────────────────────────────────────────────────────

func serveHTTP(ctx context.Context, cancel context.CancelFunc, cfg *config.Config, db *sql.DB, h *handler.Handler, log *logger.Logger) error {
	metricsErr := startMetricsServer(db, log)
	srv := newHTTPServer(cfg, h)
	serverErr := startHTTPServer(srv, cfg, log)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	if err := waitForShutdown(quit, metricsErr, serverErr, log); err != nil {
		return err
	}

	// Stop the analytics consumer before tearing down the HTTP server.
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("server: forced shutdown: %v", err)
	}

	log.Info("server: stopped")
	return nil
}

func startMetricsServer(db *sql.DB, log *logger.Logger) <-chan error {
	monitoring.RegisterDBStats(db)
	prom := monitoring.NewPrometheus(
		monitoring.WithPromHTTP(),
		monitoring.WithHostEnv(),
	)
	errCh := make(chan error, 1)
	go func() {
		log.Info("metrics: listening")
		errCh <- prom.Serve()
	}()
	return errCh
}

func newHTTPServer(cfg *config.Config, h *handler.Handler) *http.Server {
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(otelgin.Middleware(serviceName))
	r.Use(maxBodyMiddleware(maxRequestBodyBytes))

	// Rate-limit POST /shorten globally. A stdlib token bucket at 20 req/s
	// with a burst of 40 prevents short-code namespace exhaustion attacks
	// while being invisible to normal single-user traffic.
	limiter := newTokenBucket(shortenRateLimit, shortenBurst)
	r.Use(shortenRateLimitMiddleware(limiter))

	h.RegisterRoutes(r)

	return &http.Server{
		Addr:              fmt.Sprintf(":%s", cfg.ServerPort),
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// maxBodyMiddleware rejects requests whose Content-Length header exceeds limit
// bytes, and wraps the body in an http.MaxBytesReader so oversized streaming
// bodies are also rejected during parsing.
func maxBodyMiddleware(limit int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength > limit {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			c.Abort()
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// tokenBucket is a minimal stdlib token-bucket rate limiter with no external
// dependencies. Tokens are replenished at `ratePerSec` per second up to `burst`.
// Allow() is safe for concurrent use.
type tokenBucket struct {
	mu       sync.Mutex
	tokens   float64
	burst    float64
	rate     float64 // tokens per second
	lastTime time.Time
}

func newTokenBucket(ratePerSec, burst int) *tokenBucket {
	return &tokenBucket{
		tokens:   float64(burst),
		burst:    float64(burst),
		rate:     float64(ratePerSec),
		lastTime: time.Now(),
	}
}

// Allow returns true and consumes one token when a token is available,
// or false when the bucket is empty (caller should return HTTP 429).
func (tb *tokenBucket) Allow() bool {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	now := time.Now()
	elapsed := now.Sub(tb.lastTime).Seconds()
	tb.lastTime = now

	tb.tokens += elapsed * tb.rate
	if tb.tokens > tb.burst {
		tb.tokens = tb.burst
	}

	if tb.tokens < 1 {
		return false
	}
	tb.tokens--
	return true
}

// shortenRateLimitMiddleware applies the global token-bucket rate limit to
// POST /shorten only. All other routes are unaffected.
func shortenRateLimitMiddleware(limiter *tokenBucket) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && c.FullPath() == "/shorten" {
			if !limiter.Allow() {
				c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate limit exceeded, please slow down"})
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

func startHTTPServer(srv *http.Server, cfg *config.Config, log *logger.Logger) <-chan error {
	errCh := make(chan error, 1)
	go func() {
		log.Info("server: listening on :%s", cfg.ServerPort)
		err := srv.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()
	return errCh
}

// waitForShutdown blocks until one of: a SIGINT/SIGTERM, the metrics server
// errors, or the HTTP server errors. Returns nil on signal-driven shutdown.
func waitForShutdown(quit <-chan os.Signal, metricsErr, serverErr <-chan error, log *logger.Logger) error {
	select {
	case <-quit:
		log.Info("server: shutting down gracefully…")
		return nil
	case err := <-metricsErr:
		if err != nil {
			return fmt.Errorf("metrics server: %w", err)
		}
		return nil
	case err := <-serverErr:
		if err != nil {
			return fmt.Errorf("server: %w", err)
		}
		return nil
	}
}

// deploymentEnv reads BITBUCKET_DEPLOYMENT_ENVIRONMENT (CI), falling back to
// DEPLOYMENT_ENV, then "unknown". Used as the OTel resource attribute so
// Tempo/Grafana can split traces by env.
func deploymentEnv() string {
	for _, key := range []string{"BITBUCKET_DEPLOYMENT_ENVIRONMENT", "DEPLOYMENT_ENV"} {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}
	return "unknown"
}
