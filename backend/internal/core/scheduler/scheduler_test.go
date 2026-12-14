package scheduler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineUpsertAndRemove(t *testing.T) {
	eng := New(5*time.Second, nil)
	eng.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = eng.Stop(ctx)
	}()

	if err := eng.Upsert("demo:1", "0 9 * * *", "Asia/Shanghai", func(ctx context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("Upsert valid job: %v", err)
	}
	if !eng.Has("demo:1") {
		t.Fatalf("expected job demo:1 to be registered")
	}

	// Replace existing key cleanly
	if err := eng.Upsert("demo:1", "*/5 * * * *", "UTC", func(ctx context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("Upsert replacement: %v", err)
	}

	// Invalid timezone fails cleanly
	if err := eng.Upsert("demo:bad", "0 9 * * *", "Mars/Phobos", func(ctx context.Context) error {
		return nil
	}); err == nil {
		t.Fatalf("expected error on invalid timezone")
	}

	eng.Remove("demo:1")
	if eng.Has("demo:1") {
		t.Fatalf("expected job demo:1 to be removed")
	}
}

func TestEnginePreventsOverlappingRuns(t *testing.T) {
	eng := New(2*time.Second, nil)
	eng.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = eng.Stop(ctx)
	}()

	var inFlight atomic.Int32
	var maxConcurrent atomic.Int32
	var started atomic.Int32

	if err := eng.Upsert("slow:job", "@every 50ms", "", func(_ context.Context) error {
		started.Add(1)
		cur := inFlight.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(180 * time.Millisecond)
		inFlight.Add(-1)
		return nil
	}); err != nil {
		t.Fatalf("Upsert slow job: %v", err)
	}

	time.Sleep(320 * time.Millisecond)
	if started.Load() == 0 {
		t.Fatalf("expected slow job to run at least once")
	}
	if maxConcurrent.Load() > 1 {
		t.Fatalf("expected non-overlapping execution (max 1 concurrent), got %d", maxConcurrent.Load())
	}
}
