package mijia

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
)

func TestMijiaBlackBoxAbuseGuardrails(t *testing.T) {
	t.Run("qr_login_and_icon_proxy_rate_limited_and_headers_hardened", func(t *testing.T) {
		box, _ := crypto.NewBox(bytes.Repeat([]byte{0x91}, 32))
		store := newMemStore()
		cloud := &fakeCloudClient{
			waitQRCh:   make(chan *PassportLoginResult, 32),
			specs:      map[string]*MIoTSpecDoc{},
			props:      map[string]MIoTPropResult{},
			statsPages: map[string][][]CloudStatPoint{},
			eventPages: map[string][][]CloudDataPoint{},
		}
		svc := NewService(store, box, cloud, nil, nil)
		h := NewHandler(svc, 1<<20, nil)

		r := chi.NewRouter()
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		h.RegisterRoutes(r)

		// 15 QR login attempts succeed; 16th hits 429.
		for i := 0; i < 15; i++ {
			req := httptest.NewRequest(http.MethodPost, "/auth/qr", bytes.NewBufferString(`{"country":"cn"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("qr start #%d failed: %d %s", i+1, rec.Code, rec.Body.String())
			}
		}
		req16 := httptest.NewRequest(http.MethodPost, "/auth/qr", bytes.NewBufferString(`{"country":"cn"}`))
		req16.Header.Set("Content-Type", "application/json")
		rec16 := httptest.NewRecorder()
		r.ServeHTTP(rec16, req16)
		if rec16.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on 16th QR login within an hour, got %d %s", rec16.Code, rec16.Body.String())
		}

		// Icon proxy sets nosniff and enforces 60/min rate limit.
		for i := 0; i < 60; i++ {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/icon/cuco.plug.v2eur", nil))
			if rec.Code == http.StatusTooManyRequests {
				t.Fatalf("icon proxy unexpectedly rate limited at call #%d", i+1)
			}
			if rec.Code == http.StatusOK && rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("expected X-Content-Type-Options: nosniff on icon response")
			}
		}
		rec61 := httptest.NewRecorder()
		r.ServeHTTP(rec61, httptest.NewRequest(http.MethodGet, "/icon/cuco.plug.v2eur", nil))
		if rec61.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on 61st icon proxy call within a minute, got %d", rec61.Code)
		}
	})

	t.Run("collect_job_skips_busy_user_without_blocking_other_users", func(t *testing.T) {
		box, _ := crypto.NewBox(bytes.Repeat([]byte{0x92}, 32))
		store := newMemStore()
		cloud := &fakeCloudClient{
			specs:      map[string]*MIoTSpecDoc{},
			props:      map[string]MIoTPropResult{},
			statsPages: map[string][][]CloudStatPoint{},
			eventPages: map[string][][]CloudDataPoint{},
		}
		svc := NewService(store, box, cloud, nil, nil)

		enc1, _ := crypto.EncryptJSON(box, crypto.UserScope(10, "mijia"), StoredCredentials{UserID: "u1", Ssecurity: "c2Vj", ServiceToken: "t1"})
		enc2, _ := crypto.EncryptJSON(box, crypto.UserScope(20, "mijia"), StoredCredentials{UserID: "u2", Ssecurity: "c2Vj", ServiceToken: "t2"})
		_, _ = store.UpsertAccount(context.Background(), AccountRecord{UserID: 10, Country: "cn", Status: "active", PollIntervalSeconds: 60, CredentialsEnc: enc1})
		_, _ = store.UpsertAccount(context.Background(), AccountRecord{UserID: 20, Country: "cn", Status: "active", PollIntervalSeconds: 60, CredentialsEnc: enc2})

		// Simulate user 10 holding their per-user lock (e.g. during a 20m history import).
		unlockBusy := svc.lockUser(10)
		defer unlockBusy()

		done := make(chan error, 1)
		go func() {
			done <- svc.RunCollectJob(context.Background())
		}()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("RunCollectJob failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("RunCollectJob blocked on busy user 10 instead of skipping cleanly")
		}

		acc20, _ := store.GetAccount(context.Background(), 20)
		if acc20 == nil || acc20.LastPollAt == nil {
			t.Fatalf("expected non-busy user 20 to still be polled cleanly")
		}
	})
}
