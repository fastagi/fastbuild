// Package localserver runs an HTTP server on the loopback interface. It keeps
// serving while the window is closed, independent of the webview.
package localserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Server is a loopback HTTP server.
type Server struct {
	http *http.Server
	log  *slog.Logger
	port int

	mu   sync.Mutex
	addr string
}

// New returns a server for handler. GET /healthz is always available.
func New(port int, handler http.Handler, log *slog.Logger) *Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	})
	if handler != nil {
		mux.Handle("/", handler)
	}
	return &Server{
		// No write timeout: streaming responses may stay open for minutes.
		http: &http.Server{Handler: loopbackOnly(mux), ReadHeaderTimeout: 10 * time.Second},
		log:  log,
		port: port,
	}
}

// Start listens and serves in the background.
func (s *Server) Start() error {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port)))
	if err != nil {
		return fmt.Errorf("start the local server: %w", err)
	}
	s.mu.Lock()
	s.addr = listener.Addr().String()
	s.mu.Unlock()
	go func() {
		if err := s.http.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("local server stopped", "error", err)
			s.mu.Lock()
			s.addr = ""
			s.mu.Unlock()
		}
	}()
	return nil
}

// Addr returns host:port, or "" when the server is not running.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Stop waits for open requests until ctx ends, then closes them.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.addr = ""
	s.mu.Unlock()
	if err := s.http.Shutdown(ctx); err != nil {
		return s.http.Close()
	}
	return nil
}

// loopbackOnly rejects requests whose Host is not loopback. Without it a web
// page could reach this server by rebinding its own domain to 127.0.0.1.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if host != "localhost" && host != "127.0.0.1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
