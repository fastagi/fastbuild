package ratelimit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// These tests run business traffic shapes through the real middleware. They pin down what the
// client-network key does for an attacker, for ordinary users, and for users who share a network.

func scenarioRouter(t testing.TB, limit gin.HandlerFunc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatalf("SetTrustedProxies: %v", err)
	}
	router.POST("/login", limit, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	return router
}

func send(router *gin.Engine, remoteAddr string) int {
	req := httptest.NewRequest(http.MethodPost, "/login", http.NoBody)
	req.RemoteAddr = remoteAddr
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code
}

func v6(prefix string, host int) string {
	return fmt.Sprintf("[%s:%x:%x]:443", prefix, host>>16, host&0xffff)
}

func TestScenarioLoginFloodFromOneIPv6AllocationGetsOneBudget(t *testing.T) {
	const budget = 5
	router := scenarioRouter(t, PerMinute(budget))

	allowed := 0
	for host := 1; host <= 10_000; host++ {
		// A new source address on every attempt, all inside one customer's /64.
		if send(router, v6("2001:db8:aa:1:0:0", host)) == http.StatusNoContent {
			allowed++
		}
	}
	if allowed != budget {
		t.Fatalf("10,000 attempts from one /64 got %d through, want the single budget of %d", allowed, budget)
	}
}

func TestScenarioSeparateIPv6CustomersKeepSeparateBudgets(t *testing.T) {
	const budget = 5
	router := scenarioRouter(t, PerMinute(budget))

	for customer := 1; customer <= 2_000; customer++ {
		prefix := fmt.Sprintf("2001:db8:%x:%x:0:0", customer>>8, customer&0xff)
		for attempt := 1; attempt <= budget; attempt++ {
			if code := send(router, v6(prefix, attempt)); code != http.StatusNoContent {
				t.Fatalf("customer %d attempt %d: status %d; one customer's use must not spend another's budget", customer, attempt, code)
			}
		}
		if code := send(router, v6(prefix, 99)); code != http.StatusTooManyRequests {
			t.Fatalf("customer %d: attempt past the budget got %d, want 429", customer, code)
		}
	}
}

func TestScenarioIPv4ClientsAreStillCountedPerAddress(t *testing.T) {
	const budget = 5
	router := scenarioRouter(t, PerMinute(budget))

	for host := 1; host <= 250; host++ {
		for attempt := 1; attempt <= budget; attempt++ {
			if code := send(router, fmt.Sprintf("198.51.100.%d:443", host)); code != http.StatusNoContent {
				t.Fatalf("198.51.100.%d attempt %d: status %d; neighboring IPv4 addresses must not share a budget", host, attempt, code)
			}
		}
	}
}

// The cost of the /64 key: people behind one shared IPv6 network draw on one budget, exactly as
// people behind one IPv4 NAT address always have. Per-network limits must be sized for that.
func TestScenarioUsersSharingOneIPv6NetworkShareOneBudget(t *testing.T) {
	const budget = 60
	router := scenarioRouter(t, PerMinute(budget))

	rejected := 0
	for employee := 1; employee <= 200; employee++ {
		if send(router, v6("2001:db8:cafe:1:0:0", employee)) == http.StatusTooManyRequests {
			rejected++
		}
	}
	if rejected != 200-budget {
		t.Fatalf("200 users on one /64 with a budget of %d: %d rejected, want %d", budget, rejected, 200-budget)
	}
}

// An attacker who controls more /64 networks than the store holds buckets still cannot make it
// grow: memory stays bounded however many distinct clients arrive.
func TestScenarioManyDistinctNetworksKeepTheStoreBounded(t *testing.T) {
	store := NewMemoryStore(5, time.Minute)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	const networks = 1_000_000
	for i := 0; i < networks; i++ {
		store.Take(context.Background(), NetworkOf(fmt.Sprintf("2001:db8:%x:%x::1", i>>16, i&0xffff)))
	}
	runtime.GC()
	runtime.ReadMemStats(&after)

	if len(store.entries) > DefaultMaxBuckets {
		t.Fatalf("store holds %d buckets, want at most %d", len(store.entries), DefaultMaxBuckets)
	}
	grown := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("%d distinct networks -> %d buckets, heap grew %d KiB", networks, len(store.entries), grown/1024)
	if grown > 16<<20 {
		t.Fatalf("heap grew %d bytes for a store capped at %d buckets", grown, DefaultMaxBuckets)
	}
}

func BenchmarkNetworkOfIPv4(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NetworkOf("198.51.100.23")
	}
}

func BenchmarkNetworkOfIPv6(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NetworkOf("2001:db8:aa:1:1234:5678:9abc:def0")
	}
}

func BenchmarkRateLimitedRequestParallel(b *testing.B) {
	router := scenarioRouter(b, PerMinute(1<<30))
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			i++
			send(router, "[2001:db8:aa:"+strconv.FormatInt(int64(i%5000), 16)+"::1]:443")
		}
	})
}
