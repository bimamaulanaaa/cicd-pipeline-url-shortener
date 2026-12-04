package handler

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/user/url_shortener/internal/health"
	"github.com/user/url_shortener/internal/logger"
	"github.com/user/url_shortener/internal/model"
	"github.com/user/url_shortener/internal/monitoring"
	"github.com/user/url_shortener/internal/repository"
	"github.com/user/url_shortener/internal/service"
)

// URLServiceInterface defines the business-logic methods required by the handler.
type URLServiceInterface interface {
	Shorten(ctx context.Context, originalURL string) (*model.ShortenResponse, error)
	Resolve(ctx context.Context, shortCode, ipAddress, userAgent string) (string, error)
	GetStats(ctx context.Context, shortCode string) (*model.URL, []model.URLAnalytic, error)
	GetQRPresignURL(ctx context.Context, shortCode string) (string, error)
}

// errShortURLNotFound is the JSON error message returned when a short code
// has no matching URL record. Centralised here so dashboards and the few
// 404 handlers below stay in sync.
const errShortURLNotFound = "short url not found"

type Handler struct {
	svc      URLServiceInterface
	checker  health.Dependency
	tmpl     *template.Template
	staticFS fs.FS
	baseURL  string
	log      *logger.Logger
}

func NewHandler(svc URLServiceInterface, checker health.Dependency, webFiles fs.FS, baseURL string, log *logger.Logger) (*Handler, error) {
	// Parse all templates from the embedded FS.
	tmpl, err := template.New("").Funcs(template.FuncMap{
		// inc is used in stats.html to print 1-based row numbers.
		"inc": func(i int) int { return i + 1 },
	}).ParseFS(webFiles, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("failed to parse templates: %w", err)
	}

	// Sub-tree the FS to the static directory for file serving.
	staticSub, err := fs.Sub(webFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("failed to open static sub-fs: %w", err)
	}

	return &Handler{
		svc:      svc,
		checker:  checker,
		tmpl:     tmpl,
		staticFS: staticSub,
		baseURL:  baseURL,
		log:      log,
	}, nil
}

func (h *Handler) RegisterRoutes(r *gin.Engine) {
	r.Use(monitoring.PrometheusMiddleware())

	// Static assets  (CSS, images, etc.)
	r.StaticFS("/static", http.FS(h.staticFS))

	// Pages
	r.GET("/", h.Home)
	r.GET("/stats/:code", h.StatsPage)

	// JSON API
	r.GET("/health", h.Health)
	r.POST("/shorten", h.Shorten)
	r.GET("/api/stats/:code", h.GetStatsJSON)
	r.GET("/qr/:code", h.QRCode)

	// Redirect — must be last so it does not shadow the routes above.
	r.GET("/:code", h.Redirect)
}

// ── Page handlers ──────────────────────────────────────────────────────────

// Home serves the URL-shortener landing page.
func (h *Handler) Home(c *gin.Context) {
	if err := h.tmpl.ExecuteTemplate(c.Writer, "index.html", nil); err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
	}
}

type statsPageData struct {
	URL       *model.URL
	Analytics []model.URLAnalytic
	ShortURL  string
}

// StatsPage renders the analytics HTML page for a short code.
func (h *Handler) StatsPage(c *gin.Context) {
	code := c.Param("code")

	url, analytics, err := h.svc.GetStats(c.Request.Context(), code)
	if errors.Is(err, repository.ErrNotFound) {
		// "" is not a registered template name and would panic; return JSON instead.
		c.JSON(http.StatusNotFound, gin.H{"error": errShortURLNotFound})
		return
	}
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	data := statsPageData{
		URL:       url,
		Analytics: analytics,
		ShortURL:  fmt.Sprintf("%s/%s", h.baseURL, code),
	}

	c.Status(http.StatusOK)
	if err := h.tmpl.ExecuteTemplate(c.Writer, "stats.html", data); err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
	}
}

// ── JSON API handlers ──────────────────────────────────────────────────────

// Health godoc  GET /health
//
// Returns HTTP 200 with {"status":"ok","checks":{...}} when all backing
// dependencies (Postgres, Redis, RabbitMQ) are reachable, or HTTP 503 with
// the failing component names when any dependency is unreachable.
//
// This endpoint is intentionally lightweight: each probe has a 3-second
// timeout and the total response time is bounded by that ceiling. It is
// suitable for use as a load-balancer health check and a post-deploy probe.
func (h *Handler) Health(c *gin.Context) {
	checks := h.checker.Check(c.Request.Context())

	allOK := true
	for _, v := range checks {
		if v != "ok" {
			allOK = false
			break
		}
	}

	status := "ok"
	code := http.StatusOK
	if !allOK {
		status = "degraded"
		code = http.StatusServiceUnavailable
	}

	c.JSON(code, gin.H{"status": status, "checks": checks})
}

// maxShortenBodyBytes caps the request body read for POST /shorten to prevent
// a trivially large body from exhausting memory before the validator runs.
const maxShortenBodyBytes = 4 * 1024 // 4 KiB; the model max URL is 2048 bytes

// Shorten godoc  POST /shorten
// Body: {"url": "https://example.com/very/long/path"}
func (h *Handler) Shorten(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxShortenBodyBytes)
	var req model.ShortenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	resp, err := h.svc.Shorten(c.Request.Context(), req.URL)
	if err != nil {
		h.log.Error("handler: shorten failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to shorten url"})
		return
	}

	c.JSON(http.StatusCreated, resp)
}

// Redirect godoc  GET /:code
func (h *Handler) Redirect(c *gin.Context) {
	code := c.Param("code")

	originalURL, err := h.svc.Resolve(c.Request.Context(), code, c.ClientIP(), c.Request.UserAgent())
	if errors.Is(err, repository.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": errShortURLNotFound})
		return
	}
	if err != nil {
		h.log.Error("handler: resolve failed for %q: %v", code, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to resolve url"})
		return
	}

	monitoring.RecordClick() // count successful redirects for cost-per-click
	c.Redirect(http.StatusFound, originalURL)
}

// QRCode godoc  GET /qr/:code
// Redirects to a presigned S3 URL serving the QR code PNG for the short link.
func (h *Handler) QRCode(c *gin.Context) {
	code := c.Param("code")

	presignURL, err := h.svc.GetQRPresignURL(c.Request.Context(), code)
	if errors.Is(err, repository.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": errShortURLNotFound})
		return
	}
	if errors.Is(err, service.ErrQRNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "qr code not available for this url"})
		return
	}
	if err != nil {
		h.log.Error("handler: qr presign failed for %q: %v", code, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to retrieve qr code"})
		return
	}

	c.Redirect(http.StatusFound, presignURL)
}

// GetStatsJSON godoc  GET /api/stats/:code  (JSON API)
func (h *Handler) GetStatsJSON(c *gin.Context) {
	code := c.Param("code")

	url, analytics, err := h.svc.GetStats(c.Request.Context(), code)
	if errors.Is(err, repository.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": errShortURLNotFound})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to retrieve stats"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"url": url, "analytics": analytics})
}
