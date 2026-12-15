package localserver

import (
	"context"
	"log/slog"
	"net/http"
	"testing"
)

func TestServesLoopbackHostsOnly(t *testing.T) {
	server := New(0, nil, slog.New(slog.DiscardHandler))
	if server.Addr() != "" {
		t.Fatal("a server that has not started must report no address")
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	addr := server.Addr()
	for host, want := range map[string]int{addr: 200, "localhost": 200, "attacker.example": 403} {
		request, err := http.NewRequest(http.MethodGet, "http://"+addr+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Errorf("host %q: got %d, want %d", host, response.StatusCode, want)
		}
	}
	if err := server.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if server.Addr() != "" {
		t.Fatal("a stopped server must report no address")
	}
}
