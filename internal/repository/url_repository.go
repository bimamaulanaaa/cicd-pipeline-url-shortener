package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/user/url_shortener/internal/model"
	"github.com/user/url_shortener/internal/tracing"
)

// tracer scopes spans to this package so Tempo can filter by
// `name =~ "repo\\."` and group every DB hop under one scope.
var tracer = otel.Tracer("github.com/user/url_shortener/internal/repository")

const attrDBRowFound = "db.row_found"

// dbAttrs are the static OTel semconv attrs attached to every DB span so
// Grafana's "trace to logs" works with the same db.system filter.
func dbAttrs(op, table, stmt string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", op),
		attribute.String("db.sql.table", table),
		attribute.String("db.statement", stmt),
	}
}

func nullableString(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

var ErrNotFound = errors.New("url not found")

type URLRepository struct {
	db *sql.DB
}

func NewURLRepository(db *sql.DB) *URLRepository {
	return &URLRepository{db: db}
}

func (r *URLRepository) Create(ctx context.Context, url *model.URL) (err error) {
	query := `
		INSERT INTO urls (short_code, original_url, qr_s3_key)
		VALUES ($1, $2, $3)
		RETURNING id, created_at`

	ctx, span := tracer.Start(ctx, "repo.URLRepository.Create",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(dbAttrs("INSERT", "urls", query)...),
		trace.WithAttributes(attribute.String("short_code", url.ShortCode)),
	)
	defer func() { tracing.EndSpan(span, err, ErrNotFound) }()

	err = r.db.QueryRowContext(ctx, query, url.ShortCode, url.OriginalURL, nullableString(url.QRS3Key)).
		Scan(&url.ID, &url.CreatedAt)
	return err
}

func (r *URLRepository) GetByShortCode(ctx context.Context, shortCode string) (_ *model.URL, err error) {
	query := `
		SELECT id, short_code, original_url, created_at, click_count, qr_s3_key
		FROM urls
		WHERE short_code = $1`

	ctx, span := tracer.Start(ctx, "repo.URLRepository.GetByShortCode",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(dbAttrs("SELECT", "urls", query)...),
		trace.WithAttributes(attribute.String("short_code", shortCode)),
	)
	defer func() { tracing.EndSpan(span, err, ErrNotFound) }()

	url := &model.URL{}
	var qrKey sql.NullString
	err = r.db.QueryRowContext(ctx, query, shortCode).Scan(
		&url.ID, &url.ShortCode, &url.OriginalURL, &url.CreatedAt, &url.ClickCount, &qrKey,
	)
	if errors.Is(err, sql.ErrNoRows) {
		span.SetAttributes(attribute.Bool(attrDBRowFound, false))
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get url by short code: %w", err)
	}
	span.SetAttributes(attribute.Bool(attrDBRowFound, true))
	if qrKey.Valid {
		url.QRS3Key = &qrKey.String
	}
	return url, nil
}

func (r *URLRepository) GetByOriginalURL(ctx context.Context, originalURL string) (_ *model.URL, err error) {
	query := `
		SELECT id, short_code, original_url, created_at, click_count, qr_s3_key
		FROM urls
		WHERE original_url = $1`

	ctx, span := tracer.Start(ctx, "repo.URLRepository.GetByOriginalURL",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(dbAttrs("SELECT", "urls", query)...),
	)
	defer func() { tracing.EndSpan(span, err, ErrNotFound) }()

	url := &model.URL{}
	var qrKey sql.NullString
	err = r.db.QueryRowContext(ctx, query, originalURL).Scan(
		&url.ID, &url.ShortCode, &url.OriginalURL, &url.CreatedAt, &url.ClickCount, &qrKey,
	)
	if errors.Is(err, sql.ErrNoRows) {
		span.SetAttributes(attribute.Bool(attrDBRowFound, false))
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get url by original url: %w", err)
	}
	span.SetAttributes(attribute.Bool(attrDBRowFound, true))
	if qrKey.Valid {
		url.QRS3Key = &qrKey.String
	}
	return url, nil
}

func (r *URLRepository) GetAnalytics(ctx context.Context, shortCode string) (_ []model.URLAnalytic, err error) {
	query := `
		SELECT id, short_code, ip_address, user_agent, clicked_at
		FROM url_analytics
		WHERE short_code = $1
		ORDER BY clicked_at DESC
		LIMIT 100`

	ctx, span := tracer.Start(ctx, "repo.URLRepository.GetAnalytics",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(dbAttrs("SELECT", "url_analytics", query)...),
		trace.WithAttributes(attribute.String("short_code", shortCode)),
	)
	defer func() { tracing.EndSpan(span, err, ErrNotFound) }()

	rows, err := r.db.QueryContext(ctx, query, shortCode)
	if err != nil {
		return nil, fmt.Errorf("failed to query analytics: %w", err)
	}
	defer rows.Close()

	var items []model.URLAnalytic
	for rows.Next() {
		var a model.URLAnalytic
		if scanErr := rows.Scan(&a.ID, &a.ShortCode, &a.IPAddress, &a.UserAgent, &a.ClickedAt); scanErr != nil {
			err = fmt.Errorf("failed to scan analytics row: %w", scanErr)
			return nil, err
		}
		items = append(items, a)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}
	span.SetAttributes(attribute.Int("db.rows_returned", len(items)))
	return items, nil
}

func (r *URLRepository) ShortCodeExists(ctx context.Context, shortCode string) (_ bool, err error) {
	const query = `SELECT EXISTS(SELECT 1 FROM urls WHERE short_code = $1)`

	ctx, span := tracer.Start(ctx, "repo.URLRepository.ShortCodeExists",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(dbAttrs("SELECT", "urls", query)...),
		trace.WithAttributes(attribute.String("short_code", shortCode)),
	)
	defer func() { tracing.EndSpan(span, err, ErrNotFound) }()

	var exists bool
	err = r.db.QueryRowContext(ctx, query, shortCode).Scan(&exists)
	return exists, err
}
