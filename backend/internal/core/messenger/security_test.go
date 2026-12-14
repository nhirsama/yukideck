package messenger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
	"yukideck/internal/core/messenger"
	"yukideck/internal/core/messenger/drivers"
)

func newMessengerBlackBoxRouter(t *testing.T, extraDrivers ...messenger.Driver) (http.Handler, *messenger.Service, *memStore) {
	t.Helper()
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x72}, 32))
	store := newMemStore()

	reg := messenger.NewRegistry()
	reg.Register(drivers.NewTelegramDriver(2 * time.Second))
	reg.Register(drivers.NewWebhookDriver(2 * time.Second))
	reg.Register(drivers.NewSMTPDriver(2 * time.Second))
	for _, d := range extraDrivers {
		reg.Register(d)
	}

	svc := messenger.NewService(store, reg, messenger.NewCommandBus(), box, "https://deck.example.com", 2*time.Second, nil)
	svc.SetRetryBackoffs(nil)
	h := messenger.NewHandler(svc, 1<<20, nil)

	r := chi.NewRouter()
	// Mount management routes with an authenticated user session context.
	r.Route("/api/v1/messenger", func(mr chi.Router) {
		mr.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		h.RegisterProtectedRoutes(mr)
	})
	// Mount PushURL routes with an authorized API principal for user 1.
	r.Route("/api/v1/messenger/push", func(pr chi.Router) {
		pr.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		h.RegisterPushRoutes(pr)
	})
	// Mount public webhook routes without auth.
	r.Route("/api/v1/messenger/webhook", h.RegisterPublicWebhookRoutes)

	return r, svc, store
}

func doJSONReq(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode json: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestMessengerBlackBoxSecurityAndAbuseGuardrails(t *testing.T) {
	t.Run("channel_validation_blocks_unsafe_configs", func(t *testing.T) {
		r, _, _ := newMessengerBlackBoxRouter(t)

		tooManyRecipients := make([]string, 25)
		for i := range tooManyRecipients {
			tooManyRecipients[i] = fmt.Sprintf("u%d@example.com", i)
		}

		badChannels := []struct {
			name    string
			payload map[string]any
		}{
			{
				name: "webhook_http_rejected",
				payload: map[string]any{
					"type": "webhook", "name": "bad-http", "enable_outbound": true, "enabled": true,
					"config": map[string]any{"url": "http://example.com/hook", "method": "POST"},
				},
			},
			{
				name: "smtp_unencrypted_rejected",
				payload: map[string]any{
					"type": "smtp", "name": "bad-smtp-none", "enable_outbound": true, "enabled": true,
					"config": map[string]any{
						"host": "smtp.example.com", "encryption": "none",
						"username": "u", "password": "p", "from": "a@example.com", "to": "b@example.com",
					},
				},
			},
			{
				name: "smtp_too_many_recipients_rejected",
				payload: map[string]any{
					"type": "smtp", "name": "bad-smtp-rcpt", "enable_outbound": true, "enabled": true,
					"config": map[string]any{
						"host": "smtp.example.com", "encryption": "tls",
						"username": "u", "password": "p", "from": "a@example.com", "to": strings.Join(tooManyRecipients, ","),
					},
				},
			},
			{
				name: "telegram_path_injection_token_rejected",
				payload: map[string]any{
					"type": "telegram", "name": "bad-tg-token", "enable_outbound": true, "enabled": true,
					"config": map[string]any{"bot_token": "123456:abc/../../getMe", "chat_id": "999"},
				},
			},
		}

		for _, tc := range badChannels {
			rec := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/channels", tc.payload)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s: expected 400, got %d %s", tc.name, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("webhook_template_runtime_expansion_bounded_on_push", func(t *testing.T) {
		r, _, _ := newMessengerBlackBoxRouter(t)

		// 30 placeholders passes config validation (<=32), but multiplying a 15KB message => 450KB > 256KB limit.
		tmpl := `{"a":"` + strings.Repeat("{{content}}", 30) + `"}`
		rec := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/channels", map[string]any{
			"type": "webhook", "name": "amp", "enable_outbound": true, "is_default_outbound": true, "enabled": true,
			"config": map[string]any{
				"url":           "https://example.com/hook",
				"method":        "POST",
				"body_template": tmpl,
			},
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create webhook channel: %d %s", rec.Code, rec.Body.String())
		}

		recEp := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/push-endpoints", map[string]any{
			"name": "default", "slug": "default", "target_mode": "default", "enabled": true,
		})
		if recEp.Code != http.StatusCreated {
			t.Fatalf("create endpoint: %d %s", recEp.Code, recEp.Body.String())
		}

		pushRec := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/push/1/default", map[string]any{
			"content": strings.Repeat("x", 15000),
		})
		if pushRec.Code != http.StatusOK {
			t.Fatalf("expected 200 delivery report, got %d %s", pushRec.Code, pushRec.Body.String())
		}
		var out struct {
			Deliveries []messenger.DeliveryResult `json:"deliveries"`
		}
		if err := json.Unmarshal(pushRec.Body.Bytes(), &out); err != nil || len(out.Deliveries) != 1 {
			t.Fatalf("unexpected delivery payload: %s", pushRec.Body.String())
		}
		if out.Deliveries[0].OK || !strings.Contains(out.Deliveries[0].Error, "上限") {
			t.Fatalf("expected template expansion guardrail failure, got %+v", out.Deliveries[0])
		}
	})

	t.Run("channel_cap_target_cap_and_push_rate_limit", func(t *testing.T) {
		okDriver := &stubAuthDriver{driverType: "stub_ok"}
		r, svc, _ := newMessengerBlackBoxRouter(t, okDriver)
		svc.SetPushRateLimit(5)

		var ids []int64
		for i := 0; i < 30; i++ {
			rec := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/channels", map[string]any{
				"type": "stub_ok", "name": fmt.Sprintf("ch-%d", i),
				"enable_outbound": true, "is_default_outbound": i == 0, "enabled": true,
				"config": map[string]any{},
			})
			if rec.Code != http.StatusCreated {
				t.Fatalf("create channel #%d: %d %s", i+1, rec.Code, rec.Body.String())
			}
			var resp struct {
				Channel messenger.ChannelView `json:"channel"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			ids = append(ids, resp.Channel.ID)
		}

		// 31st channel must be rejected.
		rec31 := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/channels", map[string]any{
			"type": "stub_ok", "name": "ch-31", "enable_outbound": true, "enabled": true, "config": map[string]any{},
		})
		if rec31.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on 31st channel, got %d %s", rec31.Code, rec31.Body.String())
		}

		// Push endpoint with >20 target channels must be rejected.
		recMany := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/push-endpoints", map[string]any{
			"name": "fanout", "slug": "fanout", "target_mode": "selected", "target_channel_ids": ids[:21], "enabled": true,
		})
		if recMany.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for >20 target channels, got %d %s", recMany.Code, recMany.Body.String())
		}

		// Valid push endpoint enforces PushURL rate limit (configured to 5/min).
		recEp := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/push-endpoints", map[string]any{
			"name": "rl", "slug": "rl", "target_mode": "default", "enabled": true,
		})
		if recEp.Code != http.StatusCreated {
			t.Fatalf("create push endpoint: %d %s", recEp.Code, recEp.Body.String())
		}
		for i := 0; i < 5; i++ {
			p := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/push/1/rl", map[string]any{"content": "ping"})
			if p.Code != http.StatusOK {
				t.Fatalf("push #%d failed: %d %s", i+1, p.Code, p.Body.String())
			}
		}
		p6 := doJSONReq(t, r, http.MethodPost, "/api/v1/messenger/push/1/rl", map[string]any{"content": "ping"})
		if p6.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on 6th push within window, got %d %s", p6.Code, p6.Body.String())
		}
	})

	t.Run("telegram_webhook_fail_closed_when_secret_empty", func(t *testing.T) {
		r, _, store := newMessengerBlackBoxRouter(t)
		// Directly insert a legacy inbound channel record with an empty webhook_secret.
		box, _ := crypto.NewBox(bytes.Repeat([]byte{0x72}, 32))
		enc, _ := crypto.EncryptJSON(box, "", map[string]any{"bot_token": "123456:ABCDEF", "chat_id": "999"})
		ch, _ := store.CreateChannel(context.Background(), messenger.ChannelRecord{
			UserID:        1,
			Type:          "telegram",
			Name:          "Legacy TG",
			EnableInbound: true,
			Enabled:       true,
			WebhookSecret: "",
			ConfigEnc:     enc,
		})

		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/messenger/webhook/telegram/%d", ch.ID),
			bytes.NewBufferString(`{"message":{"chat":{"id":999},"text":"/ping"}}`))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected fail-closed 401 when webhook_secret is empty, got %d %s", rec.Code, rec.Body.String())
		}
	})
}
