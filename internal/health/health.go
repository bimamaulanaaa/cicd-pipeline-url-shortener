// Package health implements a dependency-probing readiness check for the
// url-shortener service. The handler at GET /health returns HTTP 200 only
// when every backing dependency (Postgres, Redis, RabbitMQ) is reachable;
// it returns HTTP 503 with a JSON body identifying the failing component(s)
// otherwise.
//
// Separation from the main handler package keeps the probe logic testable
// without pulling in Gin, and lets the probe be used by both the HTTP handler
// and future Kubernetes liveness/readiness probes.
package health

import (
	"context"
	"database/sql"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
)

const (
	probeTimeout = 3 * time.Second

	statusNotConnected = "not connected"
)

// Checker probes each dependency and returns a per-component status map.
// The map value is "ok" on success or a short error string on failure.
// Ready returns true only when all checks pass.
type Checker struct {
	db      *sql.DB
	redis   *redis.Client
	amqpCon *amqp.Connection
}

// Dependency is the interface the handler requires from the health package.
// The concrete Checker and the test NopChecker both satisfy it.
type Dependency interface {
	Check(ctx context.Context) map[string]string
	Ready(ctx context.Context) bool
}

// New constructs a Checker from live dependency handles. All three are
// required; a nil pointer is treated as "component not connected" and
// causes a permanent unhealthy result for that component.
func New(db *sql.DB, redisClient *redis.Client, amqpConn *amqp.Connection) Dependency {
	return &Checker{db: db, redis: redisClient, amqpCon: amqpConn}
}

// NewNop returns a Dependency that always reports every component as "ok".
// Intended for unit tests where real dependency handles are unavailable.
func NewNop() Dependency {
	return &nopChecker{}
}

type nopChecker struct{}

func (n *nopChecker) Check(_ context.Context) map[string]string {
	return map[string]string{"db": "ok", "redis": "ok", "rabbitmq": "ok"}
}

func (n *nopChecker) Ready(_ context.Context) bool { return true }

// Check probes every dependency and returns the component -> status map.
// Each probe is bounded by probeTimeout so a single slow component cannot
// stall the response beyond 3 seconds.
func (c *Checker) Check(parent context.Context) map[string]string {
	results := make(map[string]string, 3)

	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()

	// Postgres
	if c.db == nil {
		results["db"] = statusNotConnected
	} else if err := c.db.PingContext(ctx); err != nil {
		results["db"] = err.Error()
	} else {
		results["db"] = "ok"
	}

	// Redis
	if c.redis == nil {
		results["redis"] = statusNotConnected
	} else if err := c.redis.Ping(ctx).Err(); err != nil {
		results["redis"] = err.Error()
	} else {
		results["redis"] = "ok"
	}

	// RabbitMQ — IsClosed() is synchronous and does not need a context.
	if c.amqpCon == nil {
		results["rabbitmq"] = statusNotConnected
	} else if c.amqpCon.IsClosed() {
		results["rabbitmq"] = "connection closed"
	} else {
		results["rabbitmq"] = "ok"
	}

	return results
}

// Ready returns true only when all components report "ok".
func (c *Checker) Ready(parent context.Context) bool {
	for _, v := range c.Check(parent) {
		if v != "ok" {
			return false
		}
	}
	return true
}
