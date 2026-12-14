package httpx

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDecodeJSONSizeGuardrail(t *testing.T) {
	body := append(append([]byte(`{"data":"`), bytes.Repeat([]byte("a"), 200)...), []byte(`"}`)...)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.ContentLength = -1 // simulate chunked streaming body to test MaxBytesReader path
	rec := httptest.NewRecorder()

	var dst map[string]any
	err := DecodeJSON(rec, req, 64, &dst)
	if err == nil {
		t.Fatalf("expected payload too large error")
	}
	appErr, ok := err.(*AppError)
	if !ok || appErr.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 AppError, got %#v", err)
	}
}

func TestCORSMiddleware(t *testing.T) {
	mw := CORSMiddleware([]string{"https://deck.example.com"})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		JSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	// Allowed origin preflight
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/meta", nil)
	req.Header.Set("Origin", "https://deck.example.com")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://deck.example.com" {
		t.Fatalf("unexpected ACAO header: %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("expected credentials=true, got %q", got)
	}

	// Disallowed origin must not receive ACAO
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
	req2.Header.Set("Origin", "https://evil.example.com")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if got := rec2.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected empty ACAO for disallowed origin, got %q", got)
	}

	var out map[string]bool
	if err := json.Unmarshal(rec2.Body.Bytes(), &out); err != nil || !out["ok"] {
		t.Fatalf("expected valid JSON response, got %q", rec2.Body.String())
	}

	// Cross-origin mutating request from disallowed origin must be blocked (CSRF guard)
	reqPostEvil := httptest.NewRequest(http.MethodPost, "/api/v1/meta", bytes.NewBufferString(`{}`))
	reqPostEvil.Host = "api.example.com"
	reqPostEvil.Header.Set("Origin", "https://evil.example.com")
	recPostEvil := httptest.NewRecorder()
	handler.ServeHTTP(recPostEvil, reqPostEvil)
	if recPostEvil.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST from disallowed origin, got %d", recPostEvil.Code)
	}

	// Same-origin POST (embedded deployment with empty allowlist) must be allowed
	sameOriginMW := CORSMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		JSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	reqSame := httptest.NewRequest(http.MethodPost, "/api/v1/meta", bytes.NewBufferString(`{}`))
	reqSame.Host = "deck.example.com"
	reqSame.Header.Set("Origin", "https://deck.example.com")
	recSame := httptest.NewRecorder()
	sameOriginMW.ServeHTTP(recSame, reqSame)
	if recSame.Code != http.StatusOK {
		t.Fatalf("expected 200 for same-origin POST, got %d", recSame.Code)
	}
}

func TestDecodeJSONRejectsFormCSRFContentType(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"a":1}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	var dst map[string]any
	err := DecodeJSON(rec, req, 1024, &dst)
	if err == nil {
		t.Fatalf("expected text/plain to be rejected by DecodeJSON")
	}
}

func TestSlidingWindowLimiter(t *testing.T) {
	lim := NewSlidingWindowLimiter(2)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	lim.SetClock(func() time.Time { return now })

	if !lim.Allow("u1", 2, time.Minute) || !lim.Allow("u1", 2, time.Minute) {
		t.Fatalf("expected first 2 calls allowed")
	}
	if lim.Allow("u1", 2, time.Minute) {
		t.Fatalf("expected 3rd call within window blocked")
	}
	now = now.Add(61 * time.Second)
	if !lim.Allow("u1", 2, time.Minute) {
		t.Fatalf("expected call allowed after window expiry")
	}
}
