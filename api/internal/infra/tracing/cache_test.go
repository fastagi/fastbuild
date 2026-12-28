package tracing

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/fastagi/fastbuild/api/internal/infra/cache"
)

type failingStore struct{ cache.Store }

func (failingStore) Get(context.Context, string) ([]byte, error) {
	return nil, errors.New("dial tcp 10.0.0.5:6379: secret-host unreachable")
}

func recordCacheSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	return recorder
}

func spanAttributes(span sdktrace.ReadOnlySpan) map[attribute.Key]attribute.Value {
	out := make(map[attribute.Key]attribute.Value)
	for _, kv := range span.Attributes() {
		out[kv.Key] = kv.Value
	}
	return out
}

func TestTraceCacheRecordsOneSpanPerOperationWithoutKeysOrValues(t *testing.T) {
	recorder := recordCacheSpans(t)
	memory, err := cache.NewMemoryStore(cache.MemoryConfig{MaxEntries: 8})
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	store := TraceCache(memory, "fastbuild", "memory")
	ctx := context.Background()
	const key, value = "user:42:profile", "s3cret-payload"

	if err := store.Set(ctx, key, []byte(value), time.Minute); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if _, err := store.Get(ctx, key); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if _, err := store.Get(ctx, "absent"); !errors.Is(err, cache.ErrCacheMiss) {
		t.Fatalf("Get(absent) = %v, want ErrCacheMiss", err)
	}
	if added, err := store.Add(ctx, key, []byte(value), time.Minute); err != nil || added {
		t.Fatalf("Add = %v, %v; want false, nil", added, err)
	}
	if _, err := store.Take(ctx, key); err != nil {
		t.Fatalf("Take: %v", err)
	}
	if err := store.SetForever(ctx, key, []byte(value)); err != nil {
		t.Fatalf("SetForever: %v", err)
	}
	if err := store.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	spans := recorder.Ended()
	wantNames := []string{"cache.set", "cache.get", "cache.get", "cache.add", "cache.take", "cache.set_forever", "cache.delete"}
	if len(spans) != len(wantNames) {
		t.Fatalf("got %d spans, want %d", len(spans), len(wantNames))
	}
	for i, span := range spans {
		if span.Name() != wantNames[i] {
			t.Errorf("span %d name = %q, want %q", i, span.Name(), wantNames[i])
		}
		if span.SpanKind() != trace.SpanKindClient {
			t.Errorf("span %q kind = %v, want client", span.Name(), span.SpanKind())
		}
		if span.Status().Code == codes.Error {
			t.Errorf("span %q is an error; a miss or a normal result must not be", span.Name())
		}
		attrs := spanAttributes(span)
		if got := attrs["cache.system"].AsString(); got != "memory" {
			t.Errorf("span %q cache.system = %q, want memory", span.Name(), got)
		}
		for k, v := range attrs {
			if s := v.String(); s == key || s == value {
				t.Errorf("span %q exports the key or value in %q", span.Name(), k)
			}
		}
	}
	if hit := spanAttributes(spans[1])["cache.hit"]; !hit.AsBool() {
		t.Error("found key: cache.hit should be true")
	}
	if hit, ok := spanAttributes(spans[2])["cache.hit"]; !ok || hit.AsBool() {
		t.Error("missing key: cache.hit should be present and false")
	}
	if added, ok := spanAttributes(spans[3])["cache.added"]; !ok || added.AsBool() {
		t.Error("Add on an existing key: cache.added should be present and false")
	}
}

func TestTraceCacheMarksBackendFailuresWithoutTheMessage(t *testing.T) {
	recorder := recordCacheSpans(t)
	store := TraceCache(failingStore{}, "fastbuild", "redis")

	if _, err := store.Get(context.Background(), "k"); err == nil {
		t.Fatal("Get should return the backend error")
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	span := spans[0]
	if span.Status().Code != codes.Error {
		t.Fatalf("status = %v, want error", span.Status().Code)
	}
	if _, ok := spanAttributes(span)["cache.hit"]; ok {
		t.Error("a backend failure is neither a hit nor a miss")
	}
	for _, kv := range span.Attributes() {
		if v := kv.Value.String(); len(v) > 0 && (strings.Contains(v, "secret-host") || strings.Contains(v, "10.0.0.5")) {
			t.Errorf("attribute %q leaks the backend error message: %q", kv.Key, v)
		}
	}
	if strings.Contains(span.Status().Description, "secret-host") {
		t.Errorf("status description leaks the backend error message: %q", span.Status().Description)
	}
	for _, event := range span.Events() {
		for _, kv := range event.Attributes {
			if strings.Contains(kv.Value.String(), "secret-host") {
				t.Errorf("event %q leaks the backend error message", event.Name)
			}
		}
	}
}

func TestTraceCachePassesANilContextThrough(t *testing.T) {
	memory, err := cache.NewMemoryStore(cache.MemoryConfig{MaxEntries: 1})
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	store := TraceCache(memory, "fastbuild", "memory")
	//nolint:staticcheck // The store contract defines the nil-context result; the decorator must keep it.
	if _, err := store.Get(nil, "k"); !errors.Is(err, cache.ErrNilDependency) {
		t.Fatalf("Get(nil ctx) = %v, want ErrNilDependency", err)
	}
	if TraceCache(nil, "fastbuild", "memory") != nil {
		t.Fatal("TraceCache(nil) should stay nil")
	}
}
