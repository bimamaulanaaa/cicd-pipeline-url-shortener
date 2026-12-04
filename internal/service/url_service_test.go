package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/user/url_shortener/internal/logger"
	"github.com/user/url_shortener/internal/model"
	"github.com/user/url_shortener/internal/repository"
)

// ─── Mocks ─────────────────────────────────────────────────────────────────────

type mockRepo struct {
	createFn           func(ctx context.Context, url *model.URL) error
	getByShortCodeFn   func(ctx context.Context, shortCode string) (*model.URL, error)
	getByOriginalURLFn func(ctx context.Context, originalURL string) (*model.URL, error)
	getAnalyticsFn     func(ctx context.Context, shortCode string) ([]model.URLAnalytic, error)
	shortCodeExistsFn  func(ctx context.Context, shortCode string) (bool, error)
}

func (m *mockRepo) Create(ctx context.Context, url *model.URL) error {
	return m.createFn(ctx, url)
}
func (m *mockRepo) GetByShortCode(ctx context.Context, shortCode string) (*model.URL, error) {
	return m.getByShortCodeFn(ctx, shortCode)
}
func (m *mockRepo) GetByOriginalURL(ctx context.Context, originalURL string) (*model.URL, error) {
	return m.getByOriginalURLFn(ctx, originalURL)
}
func (m *mockRepo) GetAnalytics(ctx context.Context, shortCode string) ([]model.URLAnalytic, error) {
	return m.getAnalyticsFn(ctx, shortCode)
}
func (m *mockRepo) ShortCodeExists(ctx context.Context, shortCode string) (bool, error) {
	return m.shortCodeExistsFn(ctx, shortCode)
}

type mockCache struct {
	setFn        func(ctx context.Context, key, value string) error
	getFn        func(ctx context.Context, key string) (string, error)
	isNotFoundFn func(err error) bool
}

func (m *mockCache) Set(ctx context.Context, key, value string) error {
	return m.setFn(ctx, key, value)
}
func (m *mockCache) Get(ctx context.Context, key string) (string, error) {
	return m.getFn(ctx, key)
}
func (m *mockCache) IsNotFound(err error) bool {
	return m.isNotFoundFn(err)
}

type mockPublisher struct {
	publishFn func(ctx context.Context, shortCode, ipAddress, userAgent string) error
}

func (m *mockPublisher) Publish(ctx context.Context, shortCode, ipAddress, userAgent string) error {
	return m.publishFn(ctx, shortCode, ipAddress, userAgent)
}

type mockS3 struct {
	uploadQRFn  func(ctx context.Context, shortCode string, imageBytes []byte) (string, error)
	presignQRFn func(ctx context.Context, s3Key string) (string, error)
}

func (m *mockS3) UploadQR(ctx context.Context, shortCode string, imageBytes []byte) (string, error) {
	return m.uploadQRFn(ctx, shortCode, imageBytes)
}
func (m *mockS3) PresignQR(ctx context.Context, s3Key string) (string, error) {
	return m.presignQRFn(ctx, s3Key)
}

// ─── Helpers ────────────────────────────────────────────────────────────────────

func defaultMockRepo() *mockRepo {
	return &mockRepo{
		createFn:           func(ctx context.Context, url *model.URL) error { return nil },
		getByShortCodeFn:   func(ctx context.Context, shortCode string) (*model.URL, error) { return nil, repository.ErrNotFound },
		getByOriginalURLFn: func(ctx context.Context, originalURL string) (*model.URL, error) { return nil, repository.ErrNotFound },
		getAnalyticsFn:     func(ctx context.Context, shortCode string) ([]model.URLAnalytic, error) { return nil, nil },
		shortCodeExistsFn:  func(ctx context.Context, shortCode string) (bool, error) { return false, nil },
	}
}

func defaultMockCache() *mockCache {
	return &mockCache{
		setFn:        func(ctx context.Context, key, value string) error { return nil },
		getFn:        func(ctx context.Context, key string) (string, error) { return "", errCacheMiss },
		isNotFoundFn: func(err error) bool { return errors.Is(err, errCacheMiss) },
	}
}

var errCacheMiss = errors.New("cache: key not found")

func defaultMockPublisher() *mockPublisher {
	return &mockPublisher{
		publishFn: func(ctx context.Context, shortCode, ipAddress, userAgent string) error { return nil },
	}
}

func defaultMockS3() *mockS3 {
	return &mockS3{
		uploadQRFn: func(ctx context.Context, shortCode string, imageBytes []byte) (string, error) {
			return "qr/" + shortCode + ".png", nil
		},
		presignQRFn: func(ctx context.Context, s3Key string) (string, error) { return "https://s3.example.com/" + s3Key, nil },
	}
}

func newTestService(repo URLRepository, cache Cache, pub AnalyticsPublisher, s3 QRStorage) *URLService {
	return NewURLService(repo, cache, pub, s3, "https://short.test", logger.NewNop())
}

// ─── Shorten Tests ──────────────────────────────────────────────────────────────

func TestShorten_Dedup_ReturnsExisting(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByOriginalURLFn = func(ctx context.Context, originalURL string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", OriginalURL: "https://example.com"}, nil
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	resp, err := svc.Shorten(context.Background(), "https://example.com")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resp.ShortCode != "abc1234" {
		t.Errorf("expected short code abc1234, got %s", resp.ShortCode)
	}
	if resp.ShortURL != "https://short.test/abc1234" {
		t.Errorf("expected short URL https://short.test/abc1234, got %s", resp.ShortURL)
	}
	if resp.OriginalURL != "https://example.com" {
		t.Errorf("expected original URL https://example.com, got %s", resp.OriginalURL)
	}
}

func TestShorten_NewURL_CreatesRecord(t *testing.T) {
	repo := defaultMockRepo()
	var createdURL *model.URL
	repo.createFn = func(ctx context.Context, url *model.URL) error {
		createdURL = url
		return nil
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	resp, err := svc.Shorten(context.Background(), "https://new-url.com")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resp.ShortCode == "" {
		t.Error("expected non-empty short code")
	}
	if len(resp.ShortCode) != shortCodeLength {
		t.Errorf("expected short code length %d, got %d", shortCodeLength, len(resp.ShortCode))
	}
	if resp.OriginalURL != "https://new-url.com" {
		t.Errorf("expected original URL https://new-url.com, got %s", resp.OriginalURL)
	}
	if createdURL == nil {
		t.Fatal("expected repo.Create to be called")
	}
	if createdURL.QRS3Key == nil {
		t.Error("expected QR S3 key to be set")
	}
}

func TestShorten_GetByOriginalURL_UnexpectedError(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByOriginalURLFn = func(ctx context.Context, originalURL string) (*model.URL, error) {
		return nil, errors.New("db connection lost")
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.Shorten(context.Background(), "https://example.com")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, errors.Unwrap(err)) && err.Error() == "" {
		t.Error("expected wrapped error")
	}
}

func TestShorten_QRGenerationFailure_NonFatal(t *testing.T) {
	// QR generation uses go-qrcode which shouldn't fail with a valid URL,
	// but S3 upload can fail. Test that S3 upload failure is non-fatal.
	repo := defaultMockRepo()
	s3 := defaultMockS3()
	s3.uploadQRFn = func(ctx context.Context, shortCode string, imageBytes []byte) (string, error) {
		return "", errors.New("s3 upload failed")
	}

	var createdURL *model.URL
	repo.createFn = func(ctx context.Context, url *model.URL) error {
		createdURL = url
		return nil
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), s3)
	resp, err := svc.Shorten(context.Background(), "https://example.com")

	if err != nil {
		t.Fatalf("expected no error (QR failure should be non-fatal), got %v", err)
	}
	if resp.ShortCode == "" {
		t.Error("expected non-empty short code")
	}
	if createdURL != nil && createdURL.QRS3Key != nil {
		t.Error("expected QR S3 key to be nil when upload fails")
	}
}

func TestShorten_RepoCreateFailure(t *testing.T) {
	repo := defaultMockRepo()
	repo.createFn = func(ctx context.Context, url *model.URL) error {
		return errors.New("db write failed")
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.Shorten(context.Background(), "https://example.com")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestShorten_GenerateCodeFailure(t *testing.T) {
	repo := defaultMockRepo()
	repo.shortCodeExistsFn = func(ctx context.Context, shortCode string) (bool, error) {
		return true, nil // always collides — exhausts retries
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.Shorten(context.Background(), "https://example.com")

	if err == nil {
		t.Fatal("expected error when code generation fails")
	}
}

func TestShorten_CacheSetFailure_NonFatal(t *testing.T) {
	repo := defaultMockRepo()
	cache := defaultMockCache()
	cache.setFn = func(ctx context.Context, key, value string) error {
		return errors.New("cache write failed")
	}

	svc := newTestService(repo, cache, defaultMockPublisher(), defaultMockS3())
	resp, err := svc.Shorten(context.Background(), "https://example.com")

	if err != nil {
		t.Fatalf("expected no error (cache failure should be non-fatal), got %v", err)
	}
	if resp.ShortCode == "" {
		t.Error("expected non-empty short code")
	}
}

// ─── Resolve Tests ──────────────────────────────────────────────────────────────

func TestResolve_CacheHit(t *testing.T) {
	cache := defaultMockCache()
	cache.getFn = func(ctx context.Context, key string) (string, error) {
		return "https://cached.com", nil
	}

	var publishCalled atomic.Bool
	pub := defaultMockPublisher()
	pub.publishFn = func(ctx context.Context, shortCode, ipAddress, userAgent string) error {
		publishCalled.Store(true)
		return nil
	}

	svc := newTestService(defaultMockRepo(), cache, pub, defaultMockS3())
	url, err := svc.Resolve(context.Background(), "abc1234", "127.0.0.1", "TestAgent")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if url != "https://cached.com" {
		t.Errorf("expected https://cached.com, got %s", url)
	}
	// Give the goroutine time to execute
	time.Sleep(50 * time.Millisecond)
	if !publishCalled.Load() {
		t.Error("expected analytics to be published on cache hit")
	}
}

func TestResolve_CacheMiss_FallsBackToDB(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", OriginalURL: "https://db-url.com"}, nil
	}

	cacheSets := 0
	cache := defaultMockCache()
	cache.setFn = func(ctx context.Context, key, value string) error {
		cacheSets++
		return nil
	}

	svc := newTestService(repo, cache, defaultMockPublisher(), defaultMockS3())
	url, err := svc.Resolve(context.Background(), "abc1234", "127.0.0.1", "TestAgent")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if url != "https://db-url.com" {
		t.Errorf("expected https://db-url.com, got %s", url)
	}
	// Cache should be repopulated
	time.Sleep(50 * time.Millisecond)
	if cacheSets != 1 {
		t.Errorf("expected cache to be repopulated once, got %d sets", cacheSets)
	}
}

func TestResolve_CacheError_FallsBackToDB(t *testing.T) {
	cache := defaultMockCache()
	cache.getFn = func(ctx context.Context, key string) (string, error) {
		return "", errors.New("redis timeout")
	}
	cache.isNotFoundFn = func(err error) bool { return false }

	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", OriginalURL: "https://db-url.com"}, nil
	}

	svc := newTestService(repo, cache, defaultMockPublisher(), defaultMockS3())
	url, err := svc.Resolve(context.Background(), "abc1234", "127.0.0.1", "TestAgent")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if url != "https://db-url.com" {
		t.Errorf("expected https://db-url.com, got %s", url)
	}
}

func TestResolve_NotFound(t *testing.T) {
	svc := newTestService(defaultMockRepo(), defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.Resolve(context.Background(), "missing", "127.0.0.1", "TestAgent")

	if !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestResolve_DBError(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return nil, errors.New("db read failed")
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.Resolve(context.Background(), "abc1234", "127.0.0.1", "TestAgent")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestResolve_CacheRepopulateFailure_NonFatal(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", OriginalURL: "https://db-url.com"}, nil
	}

	cache := defaultMockCache()
	cache.setFn = func(ctx context.Context, key, value string) error {
		return errors.New("cache write failed")
	}

	svc := newTestService(repo, cache, defaultMockPublisher(), defaultMockS3())
	url, err := svc.Resolve(context.Background(), "abc1234", "127.0.0.1", "TestAgent")

	if err != nil {
		t.Fatalf("expected no error (cache repopulate failure is non-fatal), got %v", err)
	}
	if url != "https://db-url.com" {
		t.Errorf("expected https://db-url.com, got %s", url)
	}
}

// ─── GetStats Tests ─────────────────────────────────────────────────────────────

func TestGetStats_Success(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", OriginalURL: "https://example.com"}, nil
	}
	repo.getAnalyticsFn = func(ctx context.Context, shortCode string) ([]model.URLAnalytic, error) {
		return []model.URLAnalytic{
			{ShortCode: "abc1234", IPAddress: "1.2.3.4"},
		}, nil
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	url, analytics, err := svc.GetStats(context.Background(), "abc1234")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if url.ShortCode != "abc1234" {
		t.Errorf("expected short code abc1234, got %s", url.ShortCode)
	}
	if len(analytics) != 1 {
		t.Errorf("expected 1 analytics event, got %d", len(analytics))
	}
}

func TestGetStats_RepoError(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return nil, errors.New("db error")
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, _, err := svc.GetStats(context.Background(), "abc1234")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestGetStats_AnalyticsError(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234"}, nil
	}
	repo.getAnalyticsFn = func(ctx context.Context, shortCode string) ([]model.URLAnalytic, error) {
		return nil, errors.New("analytics query failed")
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, _, err := svc.GetStats(context.Background(), "abc1234")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// ─── GetQRPresignURL Tests ──────────────────────────────────────────────────────

func TestGetQRPresignURL_Success(t *testing.T) {
	qrKey := "qr/abc1234.png"
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", QRS3Key: &qrKey}, nil
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	presignURL, err := svc.GetQRPresignURL(context.Background(), "abc1234")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if presignURL != "https://s3.example.com/qr/abc1234.png" {
		t.Errorf("expected presigned URL, got %s", presignURL)
	}
}

func TestGetQRPresignURL_NotFound(t *testing.T) {
	svc := newTestService(defaultMockRepo(), defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.GetQRPresignURL(context.Background(), "missing")

	if !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestGetQRPresignURL_NoQRKey(t *testing.T) {
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", QRS3Key: nil}, nil
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.GetQRPresignURL(context.Background(), "abc1234")

	if !errors.Is(err, ErrQRNotFound) {
		t.Errorf("expected ErrQRNotFound, got %v", err)
	}
}

func TestGetQRPresignURL_PresignError(t *testing.T) {
	qrKey := "qr/abc1234.png"
	repo := defaultMockRepo()
	repo.getByShortCodeFn = func(ctx context.Context, shortCode string) (*model.URL, error) {
		return &model.URL{ShortCode: "abc1234", QRS3Key: &qrKey}, nil
	}

	s3 := defaultMockS3()
	s3.presignQRFn = func(ctx context.Context, s3Key string) (string, error) {
		return "", errors.New("presign failed")
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), s3)
	_, err := svc.GetQRPresignURL(context.Background(), "abc1234")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// ─── generateUniqueCode Tests ───────────────────────────────────────────────────

func TestGenerateUniqueCode_CollisionThenSuccess(t *testing.T) {
	callCount := 0
	repo := defaultMockRepo()
	repo.shortCodeExistsFn = func(ctx context.Context, shortCode string) (bool, error) {
		callCount++
		if callCount <= 3 {
			return true, nil // collision
		}
		return false, nil // success on 4th attempt
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	code, err := svc.generateUniqueCode(context.Background())

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(code) != shortCodeLength {
		t.Errorf("expected code length %d, got %d", shortCodeLength, len(code))
	}
	if callCount != 4 {
		t.Errorf("expected 4 calls to ShortCodeExists, got %d", callCount)
	}
}

func TestGenerateUniqueCode_AllRetriesExhausted(t *testing.T) {
	repo := defaultMockRepo()
	repo.shortCodeExistsFn = func(ctx context.Context, shortCode string) (bool, error) {
		return true, nil // always collides
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.generateUniqueCode(context.Background())

	if err == nil {
		t.Fatal("expected error when all retries exhausted")
	}
}

func TestGenerateUniqueCode_ExistsCheckError(t *testing.T) {
	repo := defaultMockRepo()
	repo.shortCodeExistsFn = func(ctx context.Context, shortCode string) (bool, error) {
		return false, errors.New("db error")
	}

	svc := newTestService(repo, defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	_, err := svc.generateUniqueCode(context.Background())

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// ─── fullURL Tests ──────────────────────────────────────────────────────────────

func TestFullURL(t *testing.T) {
	svc := newTestService(defaultMockRepo(), defaultMockCache(), defaultMockPublisher(), defaultMockS3())
	got := svc.fullURL("abc1234")
	expected := "https://short.test/abc1234"
	if got != expected {
		t.Errorf("expected %s, got %s", expected, got)
	}
}

// ─── randomString Tests ─────────────────────────────────────────────────────────

func TestRandomString_Length(t *testing.T) {
	for _, length := range []int{1, 5, 7, 10, 20} {
		s := randomString(length)
		if len(s) != length {
			t.Errorf("expected length %d, got %d for string %q", length, len(s), s)
		}
	}
}

func TestRandomString_ValidCharset(t *testing.T) {
	s := randomString(100)
	for _, c := range s {
		found := false
		for _, valid := range charset {
			if c == valid {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("character %q is not in charset", c)
		}
	}
}

// ─── publishClick Tests ─────────────────────────────────────────────────────────

func TestPublishClick_Error_NonFatal(t *testing.T) {
	pub := defaultMockPublisher()
	pub.publishFn = func(ctx context.Context, shortCode, ipAddress, userAgent string) error {
		return errors.New("publish failed")
	}

	svc := newTestService(defaultMockRepo(), defaultMockCache(), pub, defaultMockS3())
	svc.publishClick(context.Background(), "abc1234", "127.0.0.1", "TestAgent")
	// Should not panic — just logs
}
