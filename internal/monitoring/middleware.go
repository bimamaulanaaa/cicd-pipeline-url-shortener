package monitoring

import (
	"time"

	"github.com/gin-gonic/gin"
)

// pathsSkippedFromMetrics never have their requests recorded. Health and
// metrics endpoints are hit on a tight schedule by Kubernetes / Alloy and
// would drown out real traffic in the latency histograms.
var pathsSkippedFromMetrics = map[string]struct{}{
	"/health":  {},
	"/metrics": {},
}

// PrometheusMiddleware records the RED triplet for every request. It must be
// installed before route handlers run so c.FullPath() resolves to the matched
// pattern (low cardinality) rather than the raw URL.
func PrometheusMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		path := c.FullPath()
		if _, skip := pathsSkippedFromMetrics[path]; skip {
			return
		}
		if path == "" {
			path = "unknown"
		}

		RecordRequest(path, c.Request.Method, c.Writer.Status(), time.Since(start).Seconds())
	}
}
