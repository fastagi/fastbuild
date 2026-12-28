package clocktest

import (
	"sync"
	"testing"
	"time"
)

func TestClockStartsAtEpochAndOnlyMovesWhenTold(t *testing.T) {
	clock := New()
	if !clock.Now().Equal(Epoch) {
		t.Fatalf("Now() = %v, want %v", clock.Now(), Epoch)
	}
	if got := clock.Advance(90 * time.Second); !got.Equal(Epoch.Add(90 * time.Second)) {
		t.Fatalf("Advance() = %v", got)
	}
	if !clock.Now().Equal(Epoch.Add(90 * time.Second)) {
		t.Fatalf("Now() after Advance = %v", clock.Now())
	}
	target := time.Unix(1_700_000_000, 0)
	clock.Set(target)
	if !clock.Now().Equal(target) {
		t.Fatalf("Now() after Set = %v, want %v", clock.Now(), target)
	}
}

func TestClockIsSafeForConcurrentUse(t *testing.T) {
	clock := NewAt(time.Unix(0, 0))
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			clock.Advance(time.Second)
			_ = clock.Now()
		}()
	}
	wg.Wait()
	if want := time.Unix(50, 0); !clock.Now().Equal(want) {
		t.Fatalf("Now() = %v, want %v", clock.Now(), want)
	}
}
