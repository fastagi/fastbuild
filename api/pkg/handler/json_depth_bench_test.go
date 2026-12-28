package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// orderBody builds a realistic request: a list of line items with nested options, about size bytes.
func orderBody(size int) []byte {
	var b strings.Builder
	b.WriteString(`{"customer":{"id":"cus_123","name":"Ada \"The Count\" Lovelace"},"items":[`)
	item := `{"sku":"SKU-000123","qty":2,"price":"19.90","options":{"color":"blue","tags":["a","b","c"]},"note":"leave at {front} [door]"}`
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(item)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func TestDepthLimitLeavesALargeRealisticBodyUntouched(t *testing.T) {
	body := orderBody(1 << 20)
	got, err := io.ReadAll(LimitJSONDepth(io.NopCloser(bytes.NewReader(body)), 0))
	if err != nil {
		t.Fatalf("a 1 MiB order with braces inside strings was rejected: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatal("the depth limit changed the body")
	}
}

func benchmarkDecode(b *testing.B, size int, limited bool) {
	body := orderBody(size)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var reader io.Reader = bytes.NewReader(body)
		if limited {
			reader = LimitJSONDepth(io.NopCloser(reader), 0)
		}
		var out map[string]any
		if err := json.NewDecoder(reader).Decode(&out); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecode2KiBPlain(b *testing.B)   { benchmarkDecode(b, 2<<10, false) }
func BenchmarkDecode2KiBLimited(b *testing.B) { benchmarkDecode(b, 2<<10, true) }
func BenchmarkDecode1MiBPlain(b *testing.B)   { benchmarkDecode(b, 1<<20, false) }
func BenchmarkDecode1MiBLimited(b *testing.B) { benchmarkDecode(b, 1<<20, true) }

// The attack the limit exists for: a body that is nothing but opening brackets.
func benchmarkHostile(b *testing.B, limited bool) {
	body := bytes.Repeat([]byte("["), 1<<20)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var reader io.Reader = bytes.NewReader(body)
		if limited {
			reader = LimitJSONDepth(io.NopCloser(reader), 0)
		}
		var out any
		if err := json.NewDecoder(reader).Decode(&out); err == nil {
			b.Fatal("a hostile body decoded")
		}
	}
}

func BenchmarkHostile1MiBPlain(b *testing.B)   { benchmarkHostile(b, false) }
func BenchmarkHostile1MiBLimited(b *testing.B) { benchmarkHostile(b, true) }
