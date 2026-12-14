package screen_time

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
)

type failingWakaClient struct {
	mockWakaClient
	err error
}

func (f *failingWakaClient) GetCurrentUser(context.Context, string, string) (*WakaUser, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &WakaUser{Username: "yuki", Timezone: "Asia/Shanghai", Plan: "free", Timeout: 15}, nil
}

func TestScreenTimeBlackBoxAbuseGuardrails(t *testing.T) {
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x82}, 32))
	store := newMemStore()
	client := &failingWakaClient{}
	svc := NewService(store, box, client, nil)
	svc.asyncInitSync = false
	h := NewHandler(svc, 1<<20, nil)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	h.RegisterRoutes(r)

	t.Run("rejects_http_base_url_and_huge_date_range", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]any{
			"api_base_url": "http://127.0.0.1:8080/api/v1",
			"api_key":      "waka_test_key",
		})
		req := httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for http:// api_base_url, got %d %s", rec.Code, rec.Body.String())
		}

		trendReq := httptest.NewRequest(http.MethodGet, "/trends?start=0001-01-01&end=9999-12-31&granularity=day", nil)
		trendRec := httptest.NewRecorder()
		r.ServeHTTP(trendRec, trendReq)
		if trendRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for 9999-year trends query, got %d %s", trendRec.Code, trendRec.Body.String())
		}
	})

	t.Run("test_config_rate_limited_after_15_calls_per_hour", func(t *testing.T) {
		body := `{"api_base_url":"https://wakatime.com/api/v1","api_key":"waka_secret_123"}`
		for i := 0; i < 15; i++ {
			req := httptest.NewRequest(http.MethodPost, "/config/test", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("test call #%d unexpectedly failed: %d %s", i+1, rec.Code, rec.Body.String())
			}
		}
		req16 := httptest.NewRequest(http.MethodPost, "/config/test", bytes.NewBufferString(body))
		req16.Header.Set("Content-Type", "application/json")
		rec16 := httptest.NewRecorder()
		r.ServeHTTP(rec16, req16)
		if rec16.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on 16th TestConfig call, got %d %s", rec16.Code, rec16.Body.String())
		}
	})

	t.Run("failed_scheduled_sync_backs_off_next_run", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		svc.nowFunc = func() time.Time { return now }

		// Save valid config first (client succeeds during UpdateConfig).
		if _, err := svc.UpdateConfig(context.Background(), 2, "Asia/Shanghai", UpdateConfigInput{
			APIBaseURL: "https://wakatime.com/api/v1",
			APIKey:     "waka_user2_key",
		}); err != nil {
			t.Fatalf("UpdateConfig: %v", err)
		}

		// Force failure on scheduled sync and ensure next_scheduled_sync_at moves forward.
		client.err = errors.New("upstream timeout")
		past := now.Add(-time.Hour)
		cfgRec, _ := store.GetConfig(context.Background(), 2)
		cfgRec.NextScheduledSyncAt = &past
		_, _ = store.UpdateSyncOutcome(context.Background(), *cfgRec)

		if err := svc.RunScheduledSyncs(context.Background()); err != nil {
			t.Fatalf("RunScheduledSyncs: %v", err)
		}
		after, _ := store.GetConfig(context.Background(), 2)
		if after.NextScheduledSyncAt == nil || !after.NextScheduledSyncAt.After(now) {
			t.Fatalf("expected failed scheduled sync to back off NextScheduledSyncAt past %v, got %v", now, after.NextScheduledSyncAt)
		}
	})
}
