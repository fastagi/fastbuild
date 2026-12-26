package bootstrap

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	infraMiddleware "github.com/fastagi/fastbuild/api/internal/infra/middleware"
	"github.com/fastagi/fastbuild/api/pkg/handler"
)

func TestHTTPServerShutdownEndsOpenStreams(t *testing.T) {
	engine := gin.New()
	engine.GET("/stream", infraMiddleware.Streaming(time.Minute, handler.Wrap(func(c *gin.Context) (any, error) {
		return nil, handler.StreamSSE(c, handler.SSEOptions{}, func(stream *handler.SSEStream) error {
			if err := stream.Send("ready", nil); err != nil {
				return err
			}
			<-stream.Context().Done()
			return context.Cause(stream.Context())
		})
	})))

	server := newHTTPServer(testHTTPConfig(), engine)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	resp, err := http.Get("http://" + listener.Addr().String() + "/stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	if line, err := reader.ReadString('\n'); err != nil || line != "event: ready\n" {
		t.Fatalf("first line = %q, %v, want the ready event", line, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error = %v, want the one-minute stream to end so shutdown can finish", err)
	}

	rest := new(strings.Builder)
	if _, err := reader.WriteTo(rest); err != nil {
		t.Fatalf("read rest of stream: %v", err)
	}
	if !strings.Contains(rest.String(), "event: error\ndata: {\"error_code\":\"COMMON.SERVICE_UNAVAILABLE\"") {
		t.Fatalf("stream ended with %q, want the terminal service-unavailable event", rest.String())
	}
}
