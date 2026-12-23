package tracing

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/fastagi/fastbuild/api/internal/infra/cache"
)

// cacheStore decorates a cache.Store with one client span per operation.
type cacheStore struct {
	next   cache.Store
	tracer trace.Tracer
	system attribute.KeyValue
}

// TraceCache wraps store so every operation records a client span named `cache.<operation>`.
// system is a code-owned adapter label such as "redis" or "memory". Spans carry the label and, for
// reads, whether the key was found. Keys and values are never exported: keys routinely embed user,
// organization, or token identifiers. A cache miss is an expected outcome and is not an error.
// A nil store is returned unchanged.
func TraceCache(store cache.Store, serviceName, system string) cache.Store {
	if store == nil {
		return nil
	}
	return &cacheStore{
		next:   store,
		tracer: otel.Tracer(serviceName + "/cache"),
		system: attribute.String("cache.system", system),
	}
}

func (s *cacheStore) start(ctx context.Context, operation string) (context.Context, trace.Span) {
	if ctx == nil {
		// The wrapped store rejects a nil context; give it the chance to report that.
		return nil, trace.SpanFromContext(context.Background())
	}
	return s.tracer.Start(ctx, "cache."+operation,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(s.system),
	)
}

func finishCacheSpan(span trace.Span, err error) {
	if err != nil && !errors.Is(err, cache.ErrCacheMiss) {
		recordErrorType(span, err)
	}
	span.End()
}

func (s *cacheStore) Get(ctx context.Context, key string) ([]byte, error) {
	spanCtx, span := s.start(ctx, "get")
	value, err := s.next.Get(spanCtx, key)
	recordCacheHit(span, err)
	finishCacheSpan(span, err)
	return value, err
}

func (s *cacheStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	spanCtx, span := s.start(ctx, "set")
	err := s.next.Set(spanCtx, key, value, ttl)
	finishCacheSpan(span, err)
	return err
}

func (s *cacheStore) SetForever(ctx context.Context, key string, value []byte) error {
	spanCtx, span := s.start(ctx, "set_forever")
	err := s.next.SetForever(spanCtx, key, value)
	finishCacheSpan(span, err)
	return err
}

func (s *cacheStore) Add(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	spanCtx, span := s.start(ctx, "add")
	added, err := s.next.Add(spanCtx, key, value, ttl)
	if err == nil {
		span.SetAttributes(attribute.Bool("cache.added", added))
	}
	finishCacheSpan(span, err)
	return added, err
}

func (s *cacheStore) Take(ctx context.Context, key string) ([]byte, error) {
	spanCtx, span := s.start(ctx, "take")
	value, err := s.next.Take(spanCtx, key)
	recordCacheHit(span, err)
	finishCacheSpan(span, err)
	return value, err
}

func (s *cacheStore) Delete(ctx context.Context, key string) error {
	spanCtx, span := s.start(ctx, "delete")
	err := s.next.Delete(spanCtx, key)
	finishCacheSpan(span, err)
	return err
}

func recordCacheHit(span trace.Span, err error) {
	switch {
	case err == nil:
		span.SetAttributes(attribute.Bool("cache.hit", true))
	case errors.Is(err, cache.ErrCacheMiss):
		span.SetAttributes(attribute.Bool("cache.hit", false))
	}
}
