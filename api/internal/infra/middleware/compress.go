package middleware

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/pkg/handler"
)

// CompressConfig holds Compress middleware configuration
type CompressConfig struct {
	// Level is the compression level (1-9, where 9 is best compression)
	// Default: gzip.DefaultCompression
	Level int

	// MinLength is the minimum response size to compress
	// Default: 1024 bytes
	MinLength int

	// ExcludedExtensions are file extensions to skip compression
	// Default: [".png", ".gif", ".jpeg", ".jpg", ".webp", ".ico"]
	ExcludedExtensions []string

	// ExcludedPaths are paths to skip compression
	ExcludedPaths []string
}

// DefaultCompressConfig returns default compression configuration
func DefaultCompressConfig() CompressConfig {
	return CompressConfig{
		Level:              gzip.DefaultCompression,
		MinLength:          1024,
		ExcludedExtensions: []string{".png", ".gif", ".jpeg", ".jpg", ".webp", ".ico", ".woff", ".woff2"},
		ExcludedPaths:      []string{},
	}
}

// gzipWriter wraps http.ResponseWriter with gzip compression. It decides on the first write, so
// a handler can still opt out: a streaming route, an event stream, and a response that already
// names its own Content-Encoding (see NoCompress) pass through untouched.
type gzipWriter struct {
	gin.ResponseWriter
	writer  *gzip.Writer
	skip    func() bool
	decided bool
	bypass  bool
}

func (g *gzipWriter) decide() {
	if g.decided {
		return
	}
	g.decided = true
	header := g.Header()
	if g.skip() || header.Get("Content-Encoding") != "" ||
		strings.HasPrefix(header.Get("Content-Type"), "text/event-stream") {
		g.bypass = true
		return
	}
	header.Set("Content-Encoding", "gzip")
	header.Add("Vary", "Accept-Encoding")
	// The compressed size differs from whatever the handler announced.
	header.Del("Content-Length")
}

func (g *gzipWriter) WriteHeader(code int) {
	g.decide()
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) WriteHeaderNow() {
	g.decide()
	g.ResponseWriter.WriteHeaderNow()
}

func (g *gzipWriter) Write(data []byte) (int, error) {
	g.decide()
	if g.bypass {
		return g.ResponseWriter.Write(data)
	}
	return g.writer.Write(data)
}

func (g *gzipWriter) WriteString(s string) (int, error) {
	return g.Write([]byte(s))
}

// Flush sends what was written so far, including data still held by the compressor.
func (g *gzipWriter) Flush() {
	g.decide()
	if !g.bypass {
		_ = g.writer.Flush()
	}
	g.ResponseWriter.Flush()
}

// Unwrap lets http.ResponseController reach the connection for deadlines.
func (g *gzipWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

// gzip writer pool
var gzipWriterPool = sync.Pool{
	New: func() interface{} {
		// gzip.NewWriterLevel only errors when the level is out of range;
		// DefaultCompression is in range, so this cannot fail.
		w, err := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		if err != nil {
			panic(fmt.Sprintf("middleware: gzip writer init: %v", err))
		}
		return w
	},
}

// Compress returns Compress middleware with default config
func Compress() gin.HandlerFunc {
	return CompressWithConfig(DefaultCompressConfig())
}

// CompressWithConfig returns Compress middleware with custom config
func CompressWithConfig(cfg CompressConfig) gin.HandlerFunc {
	// Build excluded extensions map
	excludedExt := make(map[string]bool)
	for _, ext := range cfg.ExcludedExtensions {
		excludedExt[ext] = true
	}

	return func(c *gin.Context) {
		// Check if client accepts gzip
		if !strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") {
			c.Next()
			return
		}

		// Check excluded paths
		path := c.Request.URL.Path
		for _, excluded := range cfg.ExcludedPaths {
			if strings.HasPrefix(path, excluded) {
				c.Next()
				return
			}
		}

		// Check excluded extensions
		for ext := range excludedExt {
			if strings.HasSuffix(path, ext) {
				c.Next()
				return
			}
		}

		// Get gzip writer from pool. The pool's New always returns
		// *gzip.Writer (see gzipWriterPool above), so the assertion is safe.
		gz, ok := gzipWriterPool.Get().(*gzip.Writer)
		if !ok {
			panic("middleware: gzip writer pool returned wrong type")
		}
		gz.Reset(c.Writer)

		// Create wrapped writer
		gzw := &gzipWriter{
			ResponseWriter: c.Writer,
			writer:         gz,
			skip:           func() bool { return handler.IsStreaming(c) },
		}

		// Replace writer
		c.Writer = gzw

		defer func() {
			// Closing writes the gzip trailer, which must not follow an uncompressed body.
			if gzw.decided && !gzw.bypass {
				_ = gz.Close()
			}
			gz.Reset(io.Discard)
			gzipWriterPool.Put(gz)
		}()

		c.Next()
	}
}

// NoCompress skips compression for a specific handler. Use it as route middleware, or call it
// before the handler writes.
func NoCompress(c *gin.Context) {
	c.Header("Content-Encoding", "identity")
}

// compressedResponseWriter implements http.ResponseWriter
var _ http.ResponseWriter = (*gzipWriter)(nil)
