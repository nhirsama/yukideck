package assets

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
)

func TestAssetsBlackBoxAbuseGuardrails(t *testing.T) {
	t.Run("rejects_out_of_range_dates_preventing_292yr_overflow_spin", func(t *testing.T) {
		svc, _ := newTestService(t, 0.14, 0.13)
		h := NewHandler(svc, 1<<20, nil)
		r := chi.NewRouter()
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		h.RegisterRoutes(r)

		badPayloads := []string{
			`{"name":"ancient","item_type":"recurring","purchased_at":"2026-01-01","billing_anchor_date":"0001-01-01","billing_interval":1,"billing_unit":"day","price":10,"currency":"CNY"}`,
			`{"name":"far-future","item_type":"recurring","purchased_at":"9999-12-31","billing_anchor_date":"2026-01-01","billing_interval":1,"billing_unit":"day","price":10,"currency":"CNY"}`,
		}
		for _, body := range badPayloads {
			req := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for extreme date payload, got %d %s", rec.Code, rec.Body.String())
			}
		}

		// Also reject extreme future `today` parameter on list.
		listReq := httptest.NewRequest(http.MethodGet, "/items?today=9999-12-31", nil)
		listRec := httptest.NewRecorder()
		r.ServeHTTP(listRec, listReq)
		if listRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for today=9999-12-31, got %d %s", listRec.Code, listRec.Body.String())
		}
	})

	t.Run("rates_force_refresh_respects_cooldown_even_on_upstream_failure", func(t *testing.T) {
		var upstreamCalls atomic.Int32
		badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer badSrv.Close()

		store := newMemStore()
		rates := NewRatesProvider(store, time.Second, nil)
		rates.endpoint = badSrv.URL
		svc := NewService(store, rates, nil)
		h := NewHandler(svc, 1<<20, nil)

		r := chi.NewRouter()
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		h.RegisterRoutes(r)

		for i := 0; i < 5; i++ {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rates?refresh=true", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("rates call #%d failed: %d %s", i+1, rec.Code, rec.Body.String())
			}
			var out map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
		}
		if got := upstreamCalls.Load(); got != 1 {
			t.Fatalf("expected upstream called once during cooldown despite refresh=true fallback, got %d", got)
		}
	})
}
