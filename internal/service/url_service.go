package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/skip2/go-qrcode"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/user/url_shortener/internal/logger"
	"github.com/user/url_shortener/internal/model"
	"github.com/user/url_shortener/internal/repository"
	"github.com/user/url_shortener/internal/tracing"
)

// tracer scopes spans to this package. Each public method emits one span so a
// Tempo trace clearly shows Shorten/Resolve/GetStats as the request's business
// step, parent to the repo/cache/s3 client spans underneath.
var tracer = otel.Tracer("github.com/user/url_shortener/internal/service")

const (
	shortCodeLength = 7
	charset         = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	maxRetries      = 10
	publishTimeout  = 5 * time.Second
)

// URLRepository defines the data-access methods required by the service.
type URLRepository interface {
	Create(ctx context.Context, url *model.URL) error
	GetByShortCode(ctx context.Context, shortCode string) (*model.URL, error)
	GetByOriginalURL(ctx context.Context, originalURL string) (*model.URL, error)
	GetAnalytics(ctx context.Context, shortCode string) ([]model.URLAnalytic, error)
	ShortCodeExists(ctx context.Context, shortCode string) (bool, error)
}

// Cache defines the caching operations required by the service.
type Cache interface {
	Set(ctx context.Context, key, value string) error
	Get(ctx context.Context, key string) (string, error)
	IsNotFound(err error) bool
}

// AnalyticsPublisher defines the method for publishing click events.
type AnalyticsPublisher interface {
	Publish(ctx context.Context, shortCode, ipAddress, userAgent string) error
}

// QRStorage defines the methods for uploading and presigning QR code images.
type QRStorage interface {
	UploadQR(ctx context.Context, shortCode string, imageBytes []byte) (string, error)
	PresignQR(ctx context.Context, s3Key string) (string, error)
}

type URLService struct {
	repo      URLRepository
	cache     Cache
	publisher AnalyticsPublisher
	s3        QRStorage
	baseURL   string
	log       *logger.Logger
}

func NewURLService(
	repo URLRepository,
	cache Cache,
	publisher AnalyticsPublisher,
	s3 QRStorage,
	baseURL string,
	log *logger.Logger,
) *URLService {
	return &URLService{
		repo:      repo,
		cache:     cache,
		publisher: publisher,
		s3:        s3,
		baseURL:   baseURL,
		log:       log,
	}
}

// Shorten returns an existing short URL if the original has been seen before,
// otherwise creates a new one.
func (s *URLService) Shorten(ctx context.Context, originalURL string) (_ *model.ShortenResponse, err error) {
	ctx, span := tracer.Start(ctx, "service.URLService.Shorten",
		trace.WithAttributes(attribute.Int("url.original.length", len(originalURL))),
	)
	defer func() { tracing.EndSpan(span, err, repository.ErrNotFound, ErrQRNotFound) }()

	existing, err := s.repo.GetByOriginalURL(ctx, originalURL)
	if err == nil {
		span.SetAttributes(attribute.Bool("dedup", true), attribute.String("short_code", existing.ShortCode))
		s.log.Info("service: dedup short code %s for %s", existing.ShortCode, originalURL)
		return &model.ShortenResponse{
			ShortCode:   existing.ShortCode,
			ShortURL:    s.fullURL(existing.ShortCode),
			OriginalURL: existing.OriginalURL,
		}, nil
	}
	if !errors.Is(err, repository.ErrNotFound) {
		return nil, fmt.Errorf("failed to check for existing url: %w", err)
	}
	// ErrNotFound here is the normal "fresh URL" path — clear it so the
	// deferred endSpan does not see a leftover error from the lookup miss.
	err = nil

	shortCode, err := s.generateUniqueCode(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to generate short code: %w", err)
	}
	span.SetAttributes(attribute.String("short_code", shortCode))

	url := &model.URL{ShortCode: shortCode, OriginalURL: originalURL}

	qrBytes, qrErr := qrcode.Encode(s.fullURL(shortCode), qrcode.Medium, 256)
	if qrErr != nil {
		span.AddEvent("qr.encode.failed", trace.WithAttributes(attribute.String("err", qrErr.Error())))
		s.log.Error("warning: failed to generate QR code for %q: %v", shortCode, qrErr)
	} else {
		s3Key, uploadErr := s.s3.UploadQR(ctx, shortCode, qrBytes)
		if uploadErr != nil {
			span.AddEvent("qr.upload.failed", trace.WithAttributes(attribute.String("err", uploadErr.Error())))
			s.log.Error("warning: failed to upload QR code for %q: %v", shortCode, uploadErr)
		} else {
			url.QRS3Key = &s3Key
		}
	}

	if err = s.repo.Create(ctx, url); err != nil {
		return nil, fmt.Errorf("failed to persist url: %w", err)
	}
	s.log.Info("service: created short code %s for %s", shortCode, originalURL)

	if cacheErr := s.cache.Set(ctx, shortCode, originalURL); cacheErr != nil {
		span.AddEvent("cache.set.failed", trace.WithAttributes(attribute.String("err", cacheErr.Error())))
		s.log.Error("warning: failed to cache new url %q: %v", shortCode, cacheErr)
	}

	return &model.ShortenResponse{
		ShortCode:   shortCode,
		ShortURL:    s.fullURL(shortCode),
		OriginalURL: originalURL,
	}, nil
}

// GetQRPresignURL returns a presigned S3 URL for the QR code of the given short code.
func (s *URLService) GetQRPresignURL(ctx context.Context, shortCode string) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "service.URLService.GetQRPresignURL",
		trace.WithAttributes(attribute.String("short_code", shortCode)),
	)
	defer func() { tracing.EndSpan(span, err, repository.ErrNotFound, ErrQRNotFound) }()

	url, err := s.repo.GetByShortCode(ctx, shortCode)
	if err != nil {
		return "", err
	}
	if url.QRS3Key == nil {
		err = ErrQRNotFound
		return "", err
	}
	return s.s3.PresignQR(ctx, *url.QRS3Key)
}

var ErrQRNotFound = errors.New("qr code not found for this short url")

// Resolve returns the original URL for the given short code and asynchronously
// publishes an analytics event.
func (s *URLService) Resolve(ctx context.Context, shortCode, ipAddress, userAgent string) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "service.URLService.Resolve",
		trace.WithAttributes(attribute.String("short_code", shortCode)),
	)
	defer func() { tracing.EndSpan(span, err, repository.ErrNotFound, ErrQRNotFound) }()

	originalURL, cacheErr := s.cache.Get(ctx, shortCode)
	if cacheErr == nil {
		span.SetAttributes(attribute.String("resolve.source", "cache"))
		s.log.Info("service: resolved %s (cache=hit)", shortCode)
		s.publishClickAsync(ctx, shortCode, ipAddress, userAgent)
		return originalURL, nil
	}
	if !s.cache.IsNotFound(cacheErr) {
		span.AddEvent("cache.error", trace.WithAttributes(attribute.String("err", cacheErr.Error())))
		s.log.Error("warning: cache error for %q: %v", shortCode, cacheErr)
	}

	url, err := s.repo.GetByShortCode(ctx, shortCode)
	if errors.Is(err, repository.ErrNotFound) {
		return "", repository.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("failed to resolve url: %w", err)
	}

	span.SetAttributes(attribute.String("resolve.source", "db"))
	if setErr := s.cache.Set(ctx, shortCode, url.OriginalURL); setErr != nil {
		span.AddEvent("cache.repopulate.failed", trace.WithAttributes(attribute.String("err", setErr.Error())))
		s.log.Error("warning: failed to repopulate cache for %q: %v", shortCode, setErr)
	}

	s.log.Info("service: resolved %s (cache=miss)", shortCode)
	s.publishClickAsync(ctx, shortCode, ipAddress, userAgent)
	return url.OriginalURL, nil
}

// GetStats returns the URL record and the last 100 analytics events.
func (s *URLService) GetStats(ctx context.Context, shortCode string) (_ *model.URL, _ []model.URLAnalytic, err error) {
	ctx, span := tracer.Start(ctx, "service.URLService.GetStats",
		trace.WithAttributes(attribute.String("short_code", shortCode)),
	)
	defer func() { tracing.EndSpan(span, err, repository.ErrNotFound, ErrQRNotFound) }()

	url, err := s.repo.GetByShortCode(ctx, shortCode)
	if err != nil {
		return nil, nil, err
	}

	events, err := s.repo.GetAnalytics(ctx, shortCode)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch analytics: %w", err)
	}

	span.SetAttributes(attribute.Int("analytics.count", len(events)))
	return url, events, nil
}

// publishClickAsync fires off a click event without blocking the redirect path.
// Uses context.WithoutCancel so the publish survives request cancellation but
// inherits the parent span for trace correlation. Bounded by publishTimeout to
// avoid leaking goroutines against a stalled broker.
func (s *URLService) publishClickAsync(parent context.Context, shortCode, ipAddress, userAgent string) {
	go s.publishClick(parent, shortCode, ipAddress, userAgent)
}

func (s *URLService) publishClick(parent context.Context, shortCode, ipAddress, userAgent string) {
	// WithoutCancel detaches from request cancellation but keeps the parent span,
	// so the async publish appears under the resolve trace in Tempo.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), publishTimeout)
	defer cancel()
	if err := s.publisher.Publish(ctx, shortCode, ipAddress, userAgent); err != nil {
		s.log.Error("warning: failed to publish analytics for %q: %v", shortCode, err)
	}
}

func (s *URLService) fullURL(shortCode string) string {
	return fmt.Sprintf("%s/%s", s.baseURL, shortCode)
}

func (s *URLService) generateUniqueCode(ctx context.Context) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "service.URLService.generateUniqueCode")
	defer func() { tracing.EndSpan(span, err, repository.ErrNotFound, ErrQRNotFound) }()

	for attempt := 1; attempt <= maxRetries; attempt++ {
		code := randomString(shortCodeLength)
		exists, existsErr := s.repo.ShortCodeExists(ctx, code)
		if existsErr != nil {
			err = fmt.Errorf("failed to check short code uniqueness: %w", existsErr)
			return "", err
		}
		if !exists {
			span.SetAttributes(attribute.Int("attempts", attempt))
			return code, nil
		}
	}
	span.SetAttributes(attribute.Int("attempts", maxRetries))
	err = fmt.Errorf("failed to generate a unique code after %d attempts", maxRetries)
	return "", err
}

// randomString returns a securely-seeded random string of length n using the
// service charset. math/rand/v2 is safe for concurrent use.
func randomString(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = charset[rand.IntN(len(charset))]
	}
	return string(b)
}
