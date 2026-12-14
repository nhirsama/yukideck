package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/config"
	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
	"yukideck/internal/core/httpx"
	"yukideck/internal/core/messenger"
	"yukideck/internal/core/module"
	"yukideck/internal/core/scheduler"
)

type countingAPIKeyStore struct {
	stubAPIKeyStore
	touchCalls atomic.Int32
}

func (s *countingAPIKeyStore) TouchUsed(_ context.Context, id int64) error {
	s.touchCalls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.keys[id]; ok {
		now := time.Now()
		rec.LastUsedAt = &now
		s.keys[id] = rec
	}
	return nil
}

type writeDemoModule struct {
	module.BaseModule
}

func (writeDemoModule) Meta() module.Meta {
	return module.Meta{ID: "demo", Name: "Demo", Description: "black-box security test module"}
}

func (writeDemoModule) RegisterPermissions(reg *auth.PermissionRegistry) {
	reg.Register(auth.PermissionDef{
		Key:        "demo:write",
		ModuleID:   "demo",
		ModuleName: "Demo",
		Label:      "写入",
	}, nil)
}

func (writeDemoModule) RegisterRoutes(r chi.Router) {
	r.With(auth.RequirePermission("demo:write", nil)).Post("/echo", httpx.Handle(nil, func(w http.ResponseWriter, req *http.Request) error {
		var payload map[string]any
		if err := httpx.DecodeJSON(w, req, 1<<20, &payload); err != nil {
			return err
		}
		httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
		return nil
	}))
}

func TestAppBlackBoxSecurityBoundaries(t *testing.T) {
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x61}, 32))
	cfg := &config.Config{
		UIEnabled:           true,
		CORSAllowedOrigins:  []string{"https://trusted.example.com"},
		RequestMaxBodyBytes: 1 << 20,
		ExternalHTTPTimeout: 5 * time.Second,
	}

	apiKeyStore := &countingAPIKeyStore{
		stubAPIKeyStore: stubAPIKeyStore{keys: map[int64]auth.APIKeyRecord{}},
	}
	authSvc := auth.NewTestService(cfg, box, stubUserStore{}, apiKeyStore, nil)
	msgSvc := messenger.NewService(nil, messenger.NewRegistry(), messenger.NewCommandBus(), box, "https://deck.example.com", 5*time.Second, nil)
	sched := scheduler.New(5*time.Second, nil)

	a := newWithDeps(cfg, nil, nil, authSvc, msgSvc, sched, []module.Module{writeDemoModule{}}, fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html>UI</html>")},
	})

	sessionTok, err := authSvc.IssueSessionToken(1)
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}

	t.Run("cross_origin_csrf_mutation_blocked", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/demo/echo", bytes.NewBufferString(`{"x":1}`))
		req.Host = "api.example.com"
		req.Header.Set("Origin", "https://attacker.example.com")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "yukideck_session", Value: sessionTok})
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for untrusted cross-origin POST, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("simple_form_text_plain_csrf_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/demo/echo", bytes.NewBufferString(`{"x":1}`))
		req.Host = "api.example.com"
		req.Header.Set("Origin", "https://trusted.example.com")
		req.Header.Set("Content-Type", "text/plain")
		req.AddCookie(&http.Cookie{Name: "yukideck_session", Value: sessionTok})
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for text/plain JSON endpoint CSRF attempt, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("same_origin_and_trusted_origin_json_allowed", func(t *testing.T) {
		for _, tc := range []struct {
			host   string
			origin string
		}{
			{"deck.example.com", "https://deck.example.com"},
			{"api.example.com", "https://trusted.example.com"},
		} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/demo/echo", bytes.NewBufferString(`{"x":1}`))
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(&http.Cookie{Name: "yukideck_session", Value: sessionTok})
			rec := httptest.NewRecorder()
			a.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 for (%s, %s), got %d %s", tc.host, tc.origin, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("api_key_touch_used_is_throttled_under_burst", func(t *testing.T) {
		created, err := authSvc.CreateAPIKey(context.Background(), 1, auth.UpsertAPIKeyInput{
			Name:     "Burst Key",
			Enabled:  true,
			Policies: []auth.PolicyRule{{Permission: "demo:write", Resources: []string{"*"}}},
		})
		if err != nil {
			t.Fatalf("CreateAPIKey: %v", err)
		}

		for i := 0; i < 8; i++ {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/demo/echo", bytes.NewBufferString(`{"i":1}`))
			req.Header.Set("Authorization", "Bearer "+created.PlainKey)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			a.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("request #%d failed: %d %s", i+1, rec.Code, rec.Body.String())
			}
		}
		if got := apiKeyStore.touchCalls.Load(); got != 1 {
			t.Fatalf("expected TouchUsed throttled to 1 DB write within 1 minute, got %d", got)
		}
	})
}
