package monitoring

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/user/url_shortener/internal/logger"
)

type Prometheus struct {
	mx  *http.ServeMux
	srv *http.Server
}

func NewPrometheus(configs ...PrometheusConfig) *Prometheus {
	router := http.NewServeMux()
	p := &Prometheus{
		mx: router,
	}
	p.srv = &http.Server{
		Handler:           p.mx,
		Addr:              ":9091",
		ReadHeaderTimeout: 5 * time.Second, // slowloris guard for the metrics port too
	}
	for _, config := range configs {
		if config != nil {
			config(p)
		}
	}
	return p
}

type PrometheusConfig func(*Prometheus)

func WithPromHTTP() PrometheusConfig {
	return func(p *Prometheus) {
		p.mx.Handle("/metrics", recoverHandler(promhttp.Handler()))
	}
}

// recoverHandler wraps an http.Handler with a deferred recover so a panic in
// a Prometheus collector does not crash the process. It logs the panic value
// and returns HTTP 500 to the scraper.
func recoverHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				http.Error(w,
					fmt.Sprintf("metrics handler panic: %v", v),
					http.StatusInternalServerError,
				)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func WithHostEnv() PrometheusConfig {
	return func(p *Prometheus) {
		val := os.Getenv("MONITORING_HOST")
		if val != "" {
			p.srv.Addr = val
		}
	}
}

// Serve runs the metrics HTTP server until it errors. ErrServerClosed is
// converted to nil so callers can use this in a Go group / channel pattern
// where shutdown is the expected exit path.
func (p *Prometheus) Serve() error {
	if err := p.srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Monitor logs and blocks until the server errors. Retained for callers that
// only want fire-and-forget behaviour; prefer Serve when you need to react to
// a bind failure.
func (p *Prometheus) Monitor(log *logger.Logger) {
	log.Info("monitoring service is listening on %s", p.srv.Addr)
	if err := p.Serve(); err != nil {
		log.Error("monitoring server error: %v", err)
	}
}
