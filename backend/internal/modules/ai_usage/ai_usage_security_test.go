package ai_usage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
)

func TestAIUsageBlackBoxAbuseGuardrails(t *testing.T) {
	store := newMemStore()
	svc := NewService(store)
	h := NewHandler(svc, 1<<20, nil)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	h.RegisterRoutes(r)

	// 1. Over-5-year query range rejected with 400.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/summary?start=2015-01-01&end=2030-01-01", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 15-year query span, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Single ingest slice with >100 tool_calls keys is capped cleanly without error or unbounded JSONB growth.
	tools := make(map[string]int32, 150)
	for i := 0; i < 150; i++ {
		tools[fmt.Sprintf("tool_%03d", i)] = 1
	}
	payload, _ := json.Marshal(map[string]any{
		"device": map[string]any{"device_id": "dev-1", "name": "dev-1"},
		"slices": []map[string]any{{
			"agent":       "claude-code",
			"session_id":  "sess-1",
			"hour_bucket": "2026-12-14T10:00:00Z",
			"model":       "claude-sonnet-4-5",
			"tool_calls":  tools,
		}},
	})
	ingReq := httptest.NewRequest(http.MethodPost, "/ingest", bytes.NewReader(payload))
	ingReq.Header.Set("Content-Type", "application/json")
	ingRec := httptest.NewRecorder()
	r.ServeHTTP(ingRec, ingReq)
	if ingRec.Code != http.StatusOK {
		t.Fatalf("ingest failed: %d %s", ingRec.Code, ingRec.Body.String())
	}

	toolsRec := httptest.NewRecorder()
	r.ServeHTTP(toolsRec, httptest.NewRequest(http.MethodGet, "/tools?start=2026-12-14&end=2026-12-14", nil))
	if toolsRec.Code != http.StatusOK {
		t.Fatalf("GET /tools failed: %d %s", toolsRec.Code, toolsRec.Body.String())
	}
	var out struct {
		Tools []any `json:"tools"`
	}
	_ = json.Unmarshal(toolsRec.Body.Bytes(), &out)
	if len(out.Tools) > 100 {
		t.Fatalf("expected stored tool_calls capped at <=100 distinct keys, got %d", len(out.Tools))
	}
}
