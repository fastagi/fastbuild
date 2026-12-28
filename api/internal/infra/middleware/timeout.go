package middleware

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// TimeoutConfig holds timeout middleware configuration
type TimeoutConfig struct {
	// Timeout is the maximum duration for request processing
	// Default: 3 minutes (for AI/LLM calls)
	Timeout time.Duration

	// ErrorMessage is the message returned when timeout occurs
	// Default: "Request timeout"
	ErrorMessage string

	// ErrorHandler is a custom handler for timeout errors
	// If nil, returns 503 Service Unavailable with ErrorMessage
	ErrorHandler func(c *gin.Context)
}

// DefaultTimeoutConfig returns default timeout configuration
func DefaultTimeoutConfig() TimeoutConfig {
	return TimeoutConfig{
		Timeout:      time.Duration(config.DefaultMiddlewareRequestTimeoutSeconds) * time.Second,
		ErrorMessage: "Request timeout",
	}
}

// TimeoutFromConfig returns timeout middleware using global config
// Uses MIDDLEWARE_REQUEST_TIMEOUT env var (in seconds)
func TimeoutFromConfig() gin.HandlerFunc {
	timeout := time.Duration(config.DefaultMiddlewareRequestTimeoutSeconds) * time.Second
	if config.GlobalConfig != nil && config.GlobalConfig.Middleware.RequestTimeout > 0 {
		timeout = time.Duration(config.GlobalConfig.Middleware.RequestTimeout) * time.Second
	}
	return Timeout(timeout)
}

// Timeout returns timeout middleware with specified duration
func Timeout(timeout time.Duration) gin.HandlerFunc {
	return TimeoutWithConfig(TimeoutConfig{
		Timeout:      timeout,
		ErrorMessage: "Request timeout",
	})
}

// TimeoutWithConfig returns cooperative timeout middleware with custom config.
//
// The middleware sets a deadline on the request context and runs the remaining
// Gin chain synchronously. Handlers and downstream calls should observe
// c.Request.Context().Done(). If the chain returns after the deadline without
// writing a response, the middleware emits the standard timeout error.
//
// A route declared with Streaming replaces this deadline with its own longer one and answers its
// own timeout, so this middleware leaves such a request alone.
func TimeoutWithConfig(cfg TimeoutConfig) gin.HandlerFunc {
	defaults := DefaultTimeoutConfig()
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaults.Timeout
	}
	if cfg.ErrorMessage == "" {
		cfg.ErrorMessage = defaults.ErrorMessage
	}

	return func(c *gin.Context) {
		base := c.Request.Context()
		ctx, cancel := context.WithTimeout(base, cfg.Timeout)
		defer cancel()

		// Streaming needs the context from before this deadline: a deadline cannot be extended.
		c.Set(requestBaseContextKey, base)
		c.Request = c.Request.WithContext(ctx)

		c.Next()

		if handler.IsStreaming(c) || ctx.Err() != context.DeadlineExceeded || c.Writer.Written() {
			return
		}

		if cfg.ErrorHandler != nil {
			cfg.ErrorHandler(c)
			return
		}

		response.AbortWithCode(c, http.StatusServiceUnavailable, response.ErrorCodeTimeout, cfg.ErrorMessage)
	}
}
