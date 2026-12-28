package tracing

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/fastagi/fastbuild/api/internal/infra/cache"
)

func benchStore(b *testing.B) cache.Store {
	b.Helper()
	store, err := cache.NewMemoryStore(cache.MemoryConfig{})
	if err != nil {
		b.Fatal(err)
	}
	if err = store.Set(context.Background(), "session:42", []byte("payload"), time.Minute); err != nil {
		b.Fatal(err)
	}
	return store
}

func benchGet(b *testing.B, store cache.Store) {
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := store.Get(ctx, "session:42"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkCacheGetUntraced(b *testing.B) { benchGet(b, benchStore(b)) }

// Tracing switched off: the production default when no exporter is configured.
func BenchmarkCacheGetTracingOff(b *testing.B) {
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(noop.NewTracerProvider())
	b.Cleanup(func() { otel.SetTracerProvider(previous) })
	benchGet(b, TraceCache(benchStore(b), "bench", "memory"))
}

// Tracing on and every span recorded: the most expensive setting.
func BenchmarkCacheGetTracingSampled(b *testing.B) {
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample())))
	b.Cleanup(func() { otel.SetTracerProvider(previous) })
	benchGet(b, TraceCache(benchStore(b), "bench", "memory"))
}

// Tracing on with 1% sampling: a common production setting.
func BenchmarkCacheGetTracingSampled1Percent(b *testing.B) {
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.TraceIDRatioBased(0.01))))
	b.Cleanup(func() { otel.SetTracerProvider(previous) })
	benchGet(b, TraceCache(benchStore(b), "bench", "memory"))
}
