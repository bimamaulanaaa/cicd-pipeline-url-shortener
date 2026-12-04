//go:build smoke

package smoke_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/testcontainers/testcontainers-go"
	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/modules/rabbitmq"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/user/url_shortener/internal/analytics"
	"github.com/user/url_shortener/internal/cache"
	"github.com/user/url_shortener/internal/database"
	"github.com/user/url_shortener/internal/handler"
	"github.com/user/url_shortener/internal/logger"
	"github.com/user/url_shortener/internal/monitoring"
	"github.com/user/url_shortener/internal/repository"
	"github.com/user/url_shortener/internal/service"
	"github.com/user/url_shortener/internal/storage"
	"github.com/user/url_shortener/web"
)

// ─── Infrastructure Setup ───────────────────────────────────────────────────────

type testInfra struct {
	db        *sql.DB
	cache     *cache.RedisCache
	publisher *analytics.Publisher
	consumer  *analytics.Consumer
	s3Client  *storage.S3Client
	server    *httptest.Server
	baseURL   string
	cleanups  []func()
}

func (ti *testInfra) Close() {
	if ti.server != nil {
		ti.server.Close()
	}
	for i := len(ti.cleanups) - 1; i >= 0; i-- {
		ti.cleanups[i]()
	}
}

func setupFullStack(t *testing.T) *testInfra {
	t.Helper()
	ctx := context.Background()
	infra := &testInfra{}

	// ── PostgreSQL ────────────────────────────────────────────────────────
	pgContainer, err := postgres.Run(ctx,
		"postgres:16-alpine",
		postgres.WithDatabase("smokedb"),
		postgres.WithUsername("smokeuser"),
		postgres.WithPassword("smokepass"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { pgContainer.Terminate(ctx) })

	pgConnStr, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("postgres conn string: %v", err)
	}

	infra.db, err = database.NewPostgresDB(pgConnStr)
	if err != nil {
		t.Fatalf("postgres connect: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { infra.db.Close() })

	if err := database.RunMigrations(infra.db); err != nil {
		t.Fatalf("postgres migrations: %v", err)
	}

	// ── Redis ─────────────────────────────────────────────────────────────
	redisContainer, err := tcredis.Run(ctx,
		"redis:7-alpine",
		testcontainers.WithWaitStrategy(
			wait.ForLog("Ready to accept connections").
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("redis: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { redisContainer.Terminate(ctx) })

	redisHost, _ := redisContainer.Host(ctx)
	redisPort, _ := redisContainer.MappedPort(ctx, "6379")
	redisAddr := redisHost + ":" + redisPort.Port()

	infra.cache, err = cache.NewRedisCache(redisAddr, "", 0, false)
	if err != nil {
		t.Fatalf("redis connect: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { infra.cache.Close() })

	// ── RabbitMQ ──────────────────────────────────────────────────────────
	rmqContainer, err := rabbitmq.Run(ctx,
		"rabbitmq:3.13-management-alpine",
		testcontainers.WithWaitStrategy(
			wait.ForLog("started TCP listener on").
				WithStartupTimeout(60*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("rabbitmq: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { rmqContainer.Terminate(ctx) })

	amqpURL, err := rmqContainer.AmqpURL(ctx)
	if err != nil {
		t.Fatalf("rabbitmq url: %v", err)
	}

	infra.publisher, err = analytics.NewPublisher(amqpURL)
	if err != nil {
		t.Fatalf("rabbitmq publisher: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { infra.publisher.Close() })

	log := logger.NewNop()
	infra.consumer, err = analytics.NewConsumer(amqpURL, infra.db, log)
	if err != nil {
		t.Fatalf("rabbitmq consumer: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { infra.consumer.Close() })

	consumerCtx, consumerCancel := context.WithCancel(ctx)
	infra.cleanups = append(infra.cleanups, consumerCancel)
	if err := infra.consumer.Start(consumerCtx); err != nil {
		t.Fatalf("rabbitmq consumer start: %v", err)
	}

	// ── MinIO (S3) ────────────────────────────────────────────────────────
	minioContainer, err := tcminio.Run(ctx,
		"minio/minio:latest",
		testcontainers.WithWaitStrategy(
			wait.ForHTTP("/minio/health/live").
				WithPort("9000/tcp").
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("minio: %v", err)
	}
	infra.cleanups = append(infra.cleanups, func() { minioContainer.Terminate(ctx) })

	minioHost, _ := minioContainer.Host(ctx)
	minioPort, _ := minioContainer.MappedPort(ctx, "9000")
	minioEndpoint := fmt.Sprintf("http://%s:%s", minioHost, minioPort.Port())

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			"minioadmin", "minioadmin", "",
		)),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	s3client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(minioEndpoint)
		o.UsePathStyle = true
	})

	infra.s3Client = &storage.S3Client{}
	// Use reflection-free approach: construct via exported fields isn't possible,
	// so we create a wrapper that satisfies the interface used by the service.
	// The service depends on QRStorage interface, so we create a MinIO-backed one.
	s3Wrapper := &minioS3Wrapper{
		client:  s3client,
		presign: s3.NewPresignClient(s3client),
		bucket:  "smoke-test-bucket",
	}

	// Create bucket
	_, err = s3client.CreateBucket(ctx, &s3.CreateBucketInput{
		Bucket: aws.String("smoke-test-bucket"),
	})
	if err != nil {
		t.Fatalf("create bucket: %v", err)
	}

	// ── Wire up the application ──────────────────────────────────────────
	repo := repository.NewURLRepository(infra.db)

	// httptest.Server provides a dynamic baseURL
	infra.baseURL = "http://localhost:9999" // placeholder, will be updated

	svc := service.NewURLService(repo, infra.cache, infra.publisher, s3Wrapper, infra.baseURL, log)
	h, err := handler.NewHandler(svc, web.Files, infra.baseURL, log)
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(monitoring.PrometheusMiddleware())
	h.RegisterRoutes(r)

	infra.server = httptest.NewServer(r)
	infra.baseURL = infra.server.URL

	// Re-wire service with the actual test server URL
	svc2 := service.NewURLService(repo, infra.cache, infra.publisher, s3Wrapper, infra.baseURL, log)
	h2, _ := handler.NewHandler(svc2, web.Files, infra.baseURL, log)

	r2 := gin.New()
	r2.Use(gin.Recovery())
	r2.Use(monitoring.PrometheusMiddleware())
	h2.RegisterRoutes(r2)

	infra.server.Close()
	infra.server = httptest.NewServer(r2)
	infra.baseURL = infra.server.URL

	return infra
}

// minioS3Wrapper implements the service.QRStorage interface backed by MinIO.
type minioS3Wrapper struct {
	client  *s3.Client
	presign *s3.PresignClient
	bucket  string
}

func (m *minioS3Wrapper) UploadQR(ctx context.Context, shortCode string, imageBytes []byte) (string, error) {
	key := fmt.Sprintf("qr/%s.png", shortCode)
	_, err := m.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(m.bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(imageBytes),
		ContentType: aws.String("image/png"),
	})
	if err != nil {
		return "", fmt.Errorf("failed to upload QR code: %w", err)
	}
	return key, nil
}

func (m *minioS3Wrapper) PresignQR(ctx context.Context, s3Key string) (string, error) {
	req, err := m.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(m.bucket),
		Key:    aws.String(s3Key),
	}, s3.WithPresignExpires(15*time.Minute))
	if err != nil {
		return "", fmt.Errorf("failed to presign: %w", err)
	}
	return req.URL, nil
}

// ─── Smoke Tests ────────────────────────────────────────────────────────────────

func TestSmoke_HealthCheck(t *testing.T) {
	infra := setupFullStack(t)
	defer infra.Close()

	resp, err := http.Get(infra.baseURL + "/health")
	if err != nil {
		t.Fatalf("health request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	var body map[string]string
	json.NewDecoder(resp.Body).Decode(&body)
	if body["status"] != "ok" {
		t.Errorf("expected status ok, got %q", body["status"])
	}
}

func TestSmoke_HomepageLoads(t *testing.T) {
	infra := setupFullStack(t)
	defer infra.Close()

	resp, err := http.Get(infra.baseURL + "/")
	if err != nil {
		t.Fatalf("homepage request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)
	if len(body) < 100 {
		t.Error("expected substantial HTML content")
	}
}

func TestSmoke_FullShortenRedirectFlow(t *testing.T) {
	infra := setupFullStack(t)
	defer infra.Close()

	// ── Step 1: Shorten a URL ─────────────────────────────────────────
	payload := `{"url": "https://www.google.com"}`
	resp, err := http.Post(
		infra.baseURL+"/shorten",
		"application/json",
		bytes.NewBufferString(payload),
	)
	if err != nil {
		t.Fatalf("shorten request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var shortenResp struct {
		ShortCode   string `json:"short_code"`
		ShortURL    string `json:"short_url"`
		OriginalURL string `json:"original_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&shortenResp); err != nil {
		t.Fatalf("failed to decode shorten response: %v", err)
	}

	if shortenResp.ShortCode == "" {
		t.Fatal("expected non-empty short code")
	}
	if shortenResp.OriginalURL != "https://www.google.com" {
		t.Errorf("expected original URL https://www.google.com, got %s", shortenResp.OriginalURL)
	}

	t.Logf("✅ Shortened: %s → %s", shortenResp.OriginalURL, shortenResp.ShortURL)

	// ── Step 2: Redirect via short URL ────────────────────────────────
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse // Don't follow redirects
		},
	}

	redirectResp, err := client.Get(infra.baseURL + "/" + shortenResp.ShortCode)
	if err != nil {
		t.Fatalf("redirect request failed: %v", err)
	}
	defer redirectResp.Body.Close()

	if redirectResp.StatusCode != http.StatusFound {
		t.Errorf("expected 302, got %d", redirectResp.StatusCode)
	}

	location := redirectResp.Header.Get("Location")
	if location != "https://www.google.com" {
		t.Errorf("expected redirect to https://www.google.com, got %s", location)
	}

	t.Logf("✅ Redirect: /%s → %s (302)", shortenResp.ShortCode, location)

	// ── Step 3: Deduplication — same URL returns same code ────────────
	resp2, err := http.Post(
		infra.baseURL+"/shorten",
		"application/json",
		bytes.NewBufferString(payload),
	)
	if err != nil {
		t.Fatalf("dedup shorten request failed: %v", err)
	}
	defer resp2.Body.Close()

	var dedup struct {
		ShortCode string `json:"short_code"`
	}
	json.NewDecoder(resp2.Body).Decode(&dedup)

	if dedup.ShortCode != shortenResp.ShortCode {
		t.Errorf("expected dedup code %s, got %s", shortenResp.ShortCode, dedup.ShortCode)
	}

	t.Logf("✅ Dedup: same URL returned same code %s", dedup.ShortCode)

	// ── Step 4: QR code presigned URL ─────────────────────────────────
	qrResp, err := client.Get(infra.baseURL + "/qr/" + shortenResp.ShortCode)
	if err != nil {
		t.Fatalf("qr request failed: %v", err)
	}
	defer qrResp.Body.Close()

	if qrResp.StatusCode != http.StatusFound {
		t.Errorf("expected 302 for QR redirect, got %d", qrResp.StatusCode)
	}

	qrLocation := qrResp.Header.Get("Location")
	if qrLocation == "" {
		t.Error("expected non-empty QR presigned URL")
	}

	t.Logf("✅ QR: presigned URL generated")

	// ── Step 5: Stats API ─────────────────────────────────────────────
	// Give the analytics consumer time to process the redirect click
	time.Sleep(2 * time.Second)

	statsResp, err := http.Get(infra.baseURL + "/api/stats/" + shortenResp.ShortCode)
	if err != nil {
		t.Fatalf("stats request failed: %v", err)
	}
	defer statsResp.Body.Close()

	if statsResp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 for stats, got %d", statsResp.StatusCode)
	}

	var stats struct {
		URL struct {
			ShortCode  string `json:"short_code"`
			ClickCount int64  `json:"click_count"`
		} `json:"url"`
		Analytics []interface{} `json:"analytics"`
	}
	json.NewDecoder(statsResp.Body).Decode(&stats)

	if stats.URL.ShortCode != shortenResp.ShortCode {
		t.Errorf("stats short code mismatch: expected %s, got %s", shortenResp.ShortCode, stats.URL.ShortCode)
	}

	t.Logf("✅ Stats: click_count=%d, analytics_events=%d", stats.URL.ClickCount, len(stats.Analytics))

	// ── Step 6: 404 for missing short code ────────────────────────────
	notFoundResp, err := client.Get(infra.baseURL + "/nonexistent")
	if err != nil {
		t.Fatalf("404 request failed: %v", err)
	}
	defer notFoundResp.Body.Close()

	if notFoundResp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for missing code, got %d", notFoundResp.StatusCode)
	}

	t.Logf("✅ 404: /nonexistent returns 404")
}

func TestSmoke_ShortenBadRequest(t *testing.T) {
	infra := setupFullStack(t)
	defer infra.Close()

	// Empty body
	resp, err := http.Post(
		infra.baseURL+"/shorten",
		"application/json",
		bytes.NewBufferString(`{}`),
	)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", resp.StatusCode)
	}

	t.Logf("✅ Bad request: empty URL returns 400")
}

func TestSmoke_QRCodeNotFound(t *testing.T) {
	infra := setupFullStack(t)
	defer infra.Close()

	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	resp, err := client.Get(infra.baseURL + "/qr/nonexistent")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for missing QR, got %d", resp.StatusCode)
	}

	t.Logf("✅ QR 404: /qr/nonexistent returns 404")
}

func TestSmoke_StatsNotFound(t *testing.T) {
	infra := setupFullStack(t)
	defer infra.Close()

	resp, err := http.Get(infra.baseURL + "/api/stats/nonexistent")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for missing stats, got %d", resp.StatusCode)
	}

	t.Logf("✅ Stats 404: /api/stats/nonexistent returns 404")
}
