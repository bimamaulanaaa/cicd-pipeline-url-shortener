package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/user/url_shortener/internal/health"
	"github.com/user/url_shortener/internal/logger"
	"github.com/user/url_shortener/internal/model"
	"github.com/user/url_shortener/internal/repository"
	"github.com/user/url_shortener/internal/service"
	"github.com/user/url_shortener/web"
)

// ─── Mock Service ───────────────────────────────────────────────────────────────

type mockService struct {
	shortenFn         func(ctx context.Context, originalURL string) (*model.ShortenResponse, error)
	resolveFn         func(ctx context.Context, shortCode, ipAddress, userAgent string) (string, error)
	getStatsFn        func(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error)
	getQRPresignURLFn func(ctx context.Context, shortCode string) (string, error)
}

func (m *mockService) Shorten(ctx context.Context, originalURL string) (*model.ShortenResponse, error) {
	return m.shortenFn(ctx, originalURL)
}
func (m *mockService) Resolve(ctx context.Context, shortCode, ipAddress, userAgent string) (string, error) {
	return m.resolveFn(ctx, shortCode, ipAddress, userAgent)
}
func (m *mockService) GetStats(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error) {
	return m.getStatsFn(ctx, shortCode)
}
func (m *mockService) GetQRPresignURL(ctx context.Context, shortCode string) (string, error) {
	return m.getQRPresignURLFn(ctx, shortCode)
}

func defaultMockService() *mockService {
	return &mockService{
		shortenFn: func(ctx context.Context, originalURL string) (*model.ShortenResponse, error) {
			return &model.ShortenResponse{
				ShortCode:   "abc1234",
				ShortURL:    "https://short.test/abc1234",
				OriginalURL: originalURL,
			}, nil
		},
		resolveFn: func(ctx context.Context, shortCode, ipAddress, userAgent string) (string, error) {
			return "https://example.com", nil
		},
		getStatsFn: func(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error) {
			return &model.URL{
				ShortCode:   shortCode,
				OriginalURL: "https://example.com",
				CreatedAt:   time.Now(),
			}, []model.URLAnalytic{}, nil
		},
		getQRPresignURLFn: func(ctx context.Context, shortCode string) (string, error) {
			return "https://s3.example.com/qr/" + shortCode + ".png", nil
		},
	}
}

// newTestHandler creates a handler with a mock service and minimal template FS.
// We skip templates for JSON API tests and use a separate test for HTML rendering.
func newTestHandler(svc URLServiceInterface) *Handler {
	return &Handler{
		svc:     svc,
		checker: health.NewNop(),
		baseURL: "https://short.test",
		log:     logger.NewNop(),
	}
}

func setupRouter(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()

	// JSON API routes
	r.GET("/health", h.Health)
	r.POST("/shorten", h.Shorten)
	r.GET("/qr/:code", h.QRCode)
	r.GET("/api/stats/:code", h.GetStatsJSON)
	r.GET("/:code", h.Redirect)
	return r
}

// ─── Health Tests ───────────────────────────────────────────────────────────────

func TestHealth_AllHealthy(t *testing.T) {
	h := newTestHandler(defaultMockService()) // uses health.NewNop() — always ok
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/health", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}

	var body struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to parse body: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("expected status ok, got %s", body.Status)
	}
	for comp, status := range body.Checks {
		if status != "ok" {
			t.Errorf("expected check %q=ok, got %q", comp, status)
		}
	}
}

// degradedChecker simulates a checker where one component is unhealthy.
type degradedChecker struct{}

func (d *degradedChecker) Check(_ context.Context) map[string]string {
	return map[string]string{
		"db":       "ok",
		"redis":    "connection refused",
		"rabbitmq": "ok",
	}
}

func (d *degradedChecker) Ready(_ context.Context) bool { return false }

func TestHealth_Degraded(t *testing.T) {
	h := &Handler{
		svc:     defaultMockService(),
		checker: &degradedChecker{},
		baseURL: "https://short.test",
		log:     logger.NewNop(),
	}
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/health", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", w.Code)
	}

	var body struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to parse body: %v", err)
	}
	if body.Status != "degraded" {
		t.Errorf("expected status degraded, got %s", body.Status)
	}
	if body.Checks["redis"] == "ok" {
		t.Error("expected redis to be reported unhealthy")
	}
}

// ─── Shorten Tests ──────────────────────────────────────────────────────────────

func TestShorten_ValidRequest(t *testing.T) {
	h := newTestHandler(defaultMockService())
	r := setupRouter(h)

	body := `{"url": "https://example.com"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/shorten", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Errorf("expected 201, got %d", w.Code)
	}

	var resp model.ShortenResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to parse body: %v", err)
	}
	if resp.ShortCode != "abc1234" {
		t.Errorf("expected short code abc1234, got %s", resp.ShortCode)
	}
}

func TestShorten_InvalidBody(t *testing.T) {
	h := newTestHandler(defaultMockService())
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/shorten", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestShorten_MalformedJSON(t *testing.T) {
	h := newTestHandler(defaultMockService())
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/shorten", strings.NewReader(`not json`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestShorten_ServiceError(t *testing.T) {
	svc := defaultMockService()
	svc.shortenFn = func(ctx context.Context, originalURL string) (*model.ShortenResponse, error) {
		return nil, errors.New("service failure")
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	body := `{"url": "https://example.com"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/shorten", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}

// ─── Redirect Tests ─────────────────────────────────────────────────────────────

func TestRedirect_Found(t *testing.T) {
	h := newTestHandler(defaultMockService())
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Errorf("expected 302, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "https://example.com" {
		t.Errorf("expected redirect to https://example.com, got %s", loc)
	}
}

func TestRedirect_NotFound(t *testing.T) {
	svc := defaultMockService()
	svc.resolveFn = func(ctx context.Context, shortCode, ipAddress, userAgent string) (string, error) {
		return "", repository.ErrNotFound
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/missing", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestRedirect_ServiceError(t *testing.T) {
	svc := defaultMockService()
	svc.resolveFn = func(ctx context.Context, shortCode, ipAddress, userAgent string) (string, error) {
		return "", errors.New("resolve error")
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}

// ─── QRCode Tests ───────────────────────────────────────────────────────────────

func TestQRCode_Found(t *testing.T) {
	h := newTestHandler(defaultMockService())
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/qr/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Errorf("expected 302, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "s3.example.com") {
		t.Errorf("expected redirect to S3 presigned URL, got %s", loc)
	}
}

func TestQRCode_ShortCodeNotFound(t *testing.T) {
	svc := defaultMockService()
	svc.getQRPresignURLFn = func(ctx context.Context, shortCode string) (string, error) {
		return "", repository.ErrNotFound
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/qr/missing", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestQRCode_QRNotAvailable(t *testing.T) {
	svc := defaultMockService()
	svc.getQRPresignURLFn = func(ctx context.Context, shortCode string) (string, error) {
		return "", service.ErrQRNotFound
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/qr/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestQRCode_ServiceError(t *testing.T) {
	svc := defaultMockService()
	svc.getQRPresignURLFn = func(ctx context.Context, shortCode string) (string, error) {
		return "", errors.New("presign error")
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/qr/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}

// ─── GetStatsJSON Tests ─────────────────────────────────────────────────────────

func TestGetStatsJSON_Found(t *testing.T) {
	h := newTestHandler(defaultMockService())
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/stats/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to parse body: %v", err)
	}
	if body["url"] == nil {
		t.Error("expected url in response")
	}
	if body["analytics"] == nil {
		t.Error("expected analytics in response")
	}
}

func TestGetStatsJSON_NotFound(t *testing.T) {
	svc := defaultMockService()
	svc.getStatsFn = func(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error) {
		return nil, nil, repository.ErrNotFound
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/stats/missing", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestGetStatsJSON_ServiceError(t *testing.T) {
	svc := defaultMockService()
	svc.getStatsFn = func(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error) {
		return nil, nil, errors.New("db error")
	}

	h := newTestHandler(svc)
	r := setupRouter(h)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/stats/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}

// ─── NewHandler & Template Tests ────────────────────────────────────────────────

func newFullHandler(t *testing.T, svc URLServiceInterface) *Handler {
	t.Helper()
	h, err := NewHandler(svc, health.NewNop(), web.Files, "https://short.test", logger.NewNop())
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}
	return h
}

func TestNewHandler_Success(t *testing.T) {
	h := newFullHandler(t, defaultMockService())
	if h.tmpl == nil {
		t.Error("expected templates to be parsed")
	}
	if h.staticFS == nil {
		t.Error("expected static FS to be set")
	}
}

func TestNewHandler_InvalidTemplateFS(t *testing.T) {
	// An empty FS has no templates/*.html, so ParseFS should fail
	emptyFS := fstest.MapFS{}
	_, err := NewHandler(defaultMockService(), health.NewNop(), emptyFS, "https://short.test", logger.NewNop())
	if err == nil {
		t.Fatal("expected error for FS with no templates")
	}
}

func TestNewHandler_MissingStaticDir(t *testing.T) {
	// Provide templates but no "static" directory — fs.Sub should fail
	fakeFS := fstest.MapFS{
		"templates/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
		"templates/stats.html": &fstest.MapFile{Data: []byte("<html></html>")},
	}
	_, err := NewHandler(defaultMockService(), health.NewNop(), fakeFS, "https://short.test", logger.NewNop())
	// fs.Sub with a MapFS returns successfully even if dir doesn't exist (it's valid but empty).
	// So this should succeed — NewHandler doesn't validate the static dir exists.
	if err != nil {
		t.Errorf("expected no error (empty static dir is valid), got %v", err)
	}
}

func TestRegisterRoutes_FullWiring(t *testing.T) {
	h := newFullHandler(t, defaultMockService())

	gin.SetMode(gin.TestMode)
	r := gin.New()
	h.RegisterRoutes(r)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/health", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200 from wired health route, got %d", w.Code)
	}
}

func TestHome_RendersHTML(t *testing.T) {
	h := newFullHandler(t, defaultMockService())

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/", h.Home)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "<html") && !strings.Contains(w.Body.String(), "<!DOCTYPE") {
		t.Error("expected HTML response body")
	}
}

func TestStatsPage_Success(t *testing.T) {
	h := newFullHandler(t, defaultMockService())

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/stats/:code", h.StatsPage)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/stats/abc1234", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

func TestStatsPage_NotFound(t *testing.T) {
	svc := defaultMockService()
	svc.getStatsFn = func(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error) {
		return nil, nil, repository.ErrNotFound
	}

	h := newFullHandler(t, svc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/stats/:code", h.StatsPage)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/stats/missing", nil)
	r.ServeHTTP(w, req)

	// Handler now returns a JSON 404 instead of panicking with c.HTML("", nil).
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestStatsPage_ServiceError(t *testing.T) {
	svc := defaultMockService()
	svc.getStatsFn = func(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error) {
		return nil, nil, errors.New("db error")
	}

	h := newFullHandler(t, svc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/stats/:code", h.StatsPage)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/stats/abc1234", nil)
	r.ServeHTTP(w, req)

	// AbortWithError sets the status but doesn't write a body for HTML endpoints
	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}
