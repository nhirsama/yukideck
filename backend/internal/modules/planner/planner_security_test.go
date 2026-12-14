package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/messenger"
)

type selectiveSlowNotifier struct {
	slowUserID  int64
	slowDelay   time.Duration
	mu          sync.Mutex
	deliveredAt map[int64]time.Time
}

func (n *selectiveSlowNotifier) Send(ctx context.Context, userID int64, _ []int64, _ messenger.Message) ([]messenger.DeliveryResult, error) {
	if userID == n.slowUserID {
		select {
		case <-time.After(n.slowDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	n.mu.Lock()
	if n.deliveredAt == nil {
		n.deliveredAt = make(map[int64]time.Time)
	}
	n.deliveredAt[userID] = time.Now()
	n.mu.Unlock()
	return []messenger.DeliveryResult{{ChannelID: 1, OK: true}}, nil
}

func TestPlannerBlackBoxAbuseGuardrails(t *testing.T) {
	store := newMemStore()
	notifier := &selectiveSlowNotifier{}
	worker := NewWakeupWorker(store, notifier, nil)
	svc := NewService(store, notifier, worker)
	h := NewHandler(svc, 1<<20, nil)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	h.RegisterRoutes(r)

	t.Run("rejects_subminute_cron_descriptor_and_excessive_offsets", func(t *testing.T) {
		badCronBody := `{
			"title":"flood",
			"target_local":"2026-12-20T09:00",
			"repeat_type":"cron",
			"repeat_config":{"cron_expr":"@every 1s"}
		}`
		req := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(badCronBody))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for @every 1s cron, got %d %s", rec.Code, rec.Body.String())
		}

		// >10 distinct offsets must be rejected.
		offsets := make([]RemindOffset, 11)
		for i := range offsets {
			offsets[i] = RemindOffset{Value: i + 1, Unit: "minute"}
		}
		raw, _ := json.Marshal(map[string]any{
			"title":          "many-offsets",
			"target_local":   "2026-12-20T09:00",
			"remind_offsets": offsets,
		})
		req2 := httptest.NewRequest(http.MethodPost, "/items", bytes.NewReader(raw))
		req2.Header.Set("Content-Type", "application/json")
		rec2 := httptest.NewRecorder()
		r.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for >10 remind offsets, got %d %s", rec2.Code, rec2.Body.String())
		}

		// Equivalent offsets (60m + 1h) are deduplicated cleanly.
		rawDedup, _ := json.Marshal(map[string]any{
			"title":        "dedup-offsets",
			"target_local": "2026-12-20T09:00",
			"remind_offsets": []RemindOffset{
				{Value: 60, Unit: "minute"},
				{Value: 1, Unit: "hour"},
			},
		})
		req3 := httptest.NewRequest(http.MethodPost, "/items", bytes.NewReader(rawDedup))
		req3.Header.Set("Content-Type", "application/json")
		rec3 := httptest.NewRecorder()
		r.ServeHTTP(rec3, req3)
		if rec3.Code != http.StatusCreated {
			t.Fatalf("create dedup item: %d %s", rec3.Code, rec3.Body.String())
		}
		var created struct {
			Item ItemView `json:"item"`
		}
		_ = json.Unmarshal(rec3.Body.Bytes(), &created)
		if len(created.Item.RemindOffsets) != 1 {
			t.Fatalf("expected 60m and 1h deduplicated to 1 offset, got %+v", created.Item.RemindOffsets)
		}
	})

	t.Run("manual_test_endpoint_rate_limited_to_10_per_hour", func(t *testing.T) {
		createReq := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"title":"test-rl"}`))
		createReq.Header.Set("Content-Type", "application/json")
		createRec := httptest.NewRecorder()
		r.ServeHTTP(createRec, createReq)
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create item: %d %s", createRec.Code, createRec.Body.String())
		}
		var created struct {
			Item ItemView `json:"item"`
		}
		_ = json.Unmarshal(createRec.Body.Bytes(), &created)

		path := fmt.Sprintf("/items/%d/test", created.Item.ID)
		for i := 0; i < 10; i++ {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("manual test #%d failed: %d %s", i+1, rec.Code, rec.Body.String())
			}
		}
		rec11 := httptest.NewRecorder()
		r.ServeHTTP(rec11, httptest.NewRequest(http.MethodPost, path, nil))
		if rec11.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on 11th manual test, got %d %s", rec11.Code, rec11.Body.String())
		}
	})

	t.Run("wakeup_worker_isolates_slow_user_from_fast_user", func(t *testing.T) {
		isoStore := newMemStore()
		isoNotifier := &selectiveSlowNotifier{
			slowUserID: 100,
			slowDelay:  350 * time.Millisecond,
		}
		now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		due := now.Add(-time.Second)

		_, _ = isoStore.CreateItem(context.Background(), ItemRecord{
			UserID: 100, Title: "slow-user-reminder", Status: StatusPending, TargetAt: &due, NextTriggerAt: &due,
			RemindOffsets: []RemindOffset{{Value: 0, Unit: "minute"}},
			Timezone: "UTC", CalendarType: CalendarSolar, RepeatType: RepeatNone,
		})
		_, _ = isoStore.CreateItem(context.Background(), ItemRecord{
			UserID: 200, Title: "fast-user-reminder", Status: StatusPending, TargetAt: &due, NextTriggerAt: &due,
			RemindOffsets: []RemindOffset{{Value: 0, Unit: "minute"}},
			Timezone: "UTC", CalendarType: CalendarSolar, RepeatType: RepeatNone,
		})

		isoWorker := NewWakeupWorker(isoStore, isoNotifier, nil)
		isoWorker.nowFunc = func() time.Time { return now }

		start := time.Now()
		isoWorker.ProcessDueOnce(context.Background())

		isoNotifier.mu.Lock()
		fastDone := isoNotifier.deliveredAt[200]
		slowDone := isoNotifier.deliveredAt[100]
		isoNotifier.mu.Unlock()

		if fastDone.IsZero() || slowDone.IsZero() {
			t.Fatalf("expected both reminders delivered, fast=%v slow=%v", fastDone, slowDone)
		}
		// Fast user must complete well before slow user's 350ms delay finishes.
		if fastDone.Sub(start) >= 200*time.Millisecond {
			t.Fatalf("expected fast user delivered concurrently without head-of-line blocking, took %v", fastDone.Sub(start))
		}
	})
}
