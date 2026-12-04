package cache

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/user/url_shortener/internal/tracing"
)

const (
	defaultTTL = 24 * time.Hour

	attrDBSystem    = "db.system"
	attrDBOperation = "db.operation"
	attrCacheKey    = "cache.key"
)

// tracer scopes spans to this package so Tempo queries can pick them out as
// the Redis hop in a redirect trace.
var tracer = otel.Tracer("github.com/user/url_shortener/internal/cache")

type RedisCache struct {
	client *redis.Client
}

func NewRedisCache(addr, password string, db int, tlsEnabled bool) (*RedisCache, error) {
	opts := &redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	}
	if tlsEnabled {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	client := redis.NewClient(opts)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("failed to connect to Redis: %w", err)
	}

	return &RedisCache{client: client}, nil
}

func (r *RedisCache) Set(ctx context.Context, key, value string) (err error) {
	ctx, span := tracer.Start(ctx, "cache.Redis.Set",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String(attrDBSystem, "redis"),
			attribute.String(attrDBOperation, "SET"),
			attribute.String(attrCacheKey, key),
		),
	)
	defer func() { tracing.EndSpan(span, err, redis.Nil) }()

	err = r.client.Set(ctx, key, value, defaultTTL).Err()
	return err
}

func (r *RedisCache) Get(ctx context.Context, key string) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "cache.Redis.Get",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String(attrDBSystem, "redis"),
			attribute.String(attrDBOperation, "GET"),
			attribute.String(attrCacheKey, key),
		),
	)
	defer func() { tracing.EndSpan(span, err, redis.Nil) }()

	val, err := r.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		span.SetAttributes(attribute.Bool("cache.hit", false))
		return "", err
	}
	if err != nil {
		return "", err
	}
	span.SetAttributes(attribute.Bool("cache.hit", true))
	return val, nil
}

func (r *RedisCache) Delete(ctx context.Context, key string) (err error) {
	ctx, span := tracer.Start(ctx, "cache.Redis.Delete",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String(attrDBSystem, "redis"),
			attribute.String(attrDBOperation, "DEL"),
			attribute.String(attrCacheKey, key),
		),
	)
	defer func() { tracing.EndSpan(span, err, redis.Nil) }()

	err = r.client.Del(ctx, key).Err()
	return err
}

func (r *RedisCache) IsNotFound(err error) bool {
	return err == redis.Nil
}

func (r *RedisCache) Close() error {
	return r.client.Close()
}

// Client returns the underlying go-redis client. Used by the health checker
// to probe Redis reachability without duplicating connection logic.
func (r *RedisCache) Client() *redis.Client {
	return r.client
}
