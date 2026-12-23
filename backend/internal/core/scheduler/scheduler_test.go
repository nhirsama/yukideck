package scheduler

import (
	"context"
	"sync"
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
	eng := New(5*time.Second, nil)
	eng.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = eng.Stop(ctx)
	}()

	var inFlight atomic.Int32
	var maxConcurrent atomic.Int32
	var started atomic.Int32
	firstEntered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })

	// robfig/cron clamps @every durations below 1s to 1s, so use @every 1s to verify
	// real cron scheduling and drive overlapping triggers deterministically while the
	// first run is held in flight.
	if err := eng.Upsert("slow:job", "@every 1s", "", func(_ context.Context) error {
		runNum := started.Add(1)
		cur := inFlight.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		if runNum == 1 {
			firstEntered <- struct{}{}
			<-release
		}
		inFlight.Add(-1)
		return nil
	}); err != nil {
		t.Fatalf("Upsert slow job: %v", err)
	}

	select {
	case <-firstEntered:
	case <-time.After(2500 * time.Millisecond):
		t.Fatalf("expected slow job to be triggered by cron within 2.5s")
	}

	eng.mu.Lock()
	entryID := eng.entries["slow:job"]
	eng.mu.Unlock()
	job := eng.c.Entry(entryID).Job
	if job == nil {
		t.Fatalf("expected registered cron entry for slow:job")
	}

	// Simulate multiple overlapping triggers while the first run is still active.
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			job.Run()
		}()
	}
	wg.Wait()

	if got := started.Load(); got != 1 {
		t.Fatalf("expected overlapping triggers to be skipped while active (started=1), got %d", got)
	}
	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("expected non-overlapping execution (max 1 concurrent), got %d", got)
	}

	// Unblock the first run and wait for Stop so its defer running.Store(false) has completed.
	releaseOnce.Do(func() { close(release) })
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := eng.Stop(stopCtx); err != nil {
		t.Fatalf("Stop after releasing first run: %v", err)
	}

	// Once the first run finishes, subsequent triggers must be allowed to run.
	job.Run()
	if got := started.Load(); got != 2 {
		t.Fatalf("expected subsequent run after completion (started=2), got %d", got)
	}
	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("expected non-overlapping execution (max 1 concurrent), got %d", got)
	}
}
