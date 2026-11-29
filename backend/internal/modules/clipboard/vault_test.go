package clipboard

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"yukideck/internal/core/auth"
	"yukideck/internal/core/db"
	"yukideck/internal/modules/clipboard/sqlcgen"
)

const testVaultID = "00000000-0000-4000-8000-000000000001"
const testItemID = "00000000-0000-4000-8000-000000000002"

func TestVaultWireLimits(t *testing.T) {
	for _, n := range []int{0, 27, 28, 28 + 256, 28 + 257} {
		_, err := decodeSealed(base64.StdEncoding.EncodeToString(make([]byte, n)), 256)
		if (err == nil) != (n >= 28 && n <= 284) {
			t.Fatalf("length %d: %v", n, err)
		}
	}
	if _, err := decodeSealed("ordinary plaintext", 256); err == nil {
		t.Fatal("expected invalid base64")
	}
}

func TestVaultSessionRequired(t *testing.T) {
	r := chi.NewRouter()
	h := new(Handler)
	h.RegisterRoutes(r)
	h.registerVault(r, vaultAPI{})
	for _, kind := range []auth.PrincipalKind{"", auth.PrincipalAPIKey} {
		for _, path := range []string{"/vault", "/vault/" + testVaultID + "/items", "/vault/" + testVaultID + "/items/" + testItemID} {
			req := httptest.NewRequest("GET", path, nil)
			if kind != "" {
				req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{User: &auth.User{ID: 1}, Kind: kind, Authorized: true}))
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != 401 && w.Code != 403 {
				t.Fatalf("%s %s: %d", kind, path, w.Code)
			}
		}
	}
}

// Set CLIPBOARD_TEST_DATABASE_URL to opt in. All DDL and requests run on the
// same transaction, with search_path restricted to a random, rolled-back schema.
func TestVaultPostgres(t *testing.T) {
	dsn := os.Getenv("CLIPBOARD_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("CLIPBOARD_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("cannot connect to test PostgreSQL")
	}
	defer conn.Close(context.Background())
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	schema := pgx.Identifier{fmt.Sprintf("yd_vault_test_%x", []byte(rand.Text())[:10])}.Sanitize()
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec("CREATE TABLE users (id bigint primary key); INSERT INTO users VALUES (1),(2)")
	ms, err := db.ParseMigrations("clipboard", migrationsFS)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		exec(m.SQL)
	}
	q := sqlcgen.New(tx)
	h := new(Handler)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	h.registerVault(r, vaultAPI{q, 256, 4096})
	call := func(uid int64, method, path string, payload any, want int) []byte {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req = req.WithContext(auth.WithPrincipal(ctx, &auth.Principal{User: &auth.User{ID: uid}, Kind: auth.PrincipalSession, Authorized: true}))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	b64 := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	env := VaultEnvelope{VaultID: testVaultID, Format: 1, Salt: b64(16), WrappedKey: b64(60), KeyDigest: b64(32)}
	call(1, "POST", "/vault", env, 200)
	call(1, "POST", "/vault", env, 409)
	if !strings.Contains(string(call(2, "GET", "/vault", nil, 200)), `"vault":null`) {
		t.Fatal("foreign envelope visible")
	}
	env.Revision = 1
	call(2, "PUT", "/vault", env, 409)
	call(1, "PUT", "/vault", env, 200)
	call(1, "PUT", "/vault", env, 409)
	items := "/vault/" + testVaultID + "/items"
	path := items + "/" + testItemID
	decodeItem := func(b []byte) VaultItem {
		t.Helper()
		var i VaultItem
		if err := json.Unmarshal(b, &i); err != nil {
			t.Fatal(err)
		}
		return i
	}
	payload := VaultWrite{Sealed: b64(256 + 28)}
	call(2, "PUT", path, payload, 409)
	i := decodeItem(call(1, "PUT", path, payload, 200))
	if delta := i.ExpiresAt.Sub(i.CreatedAt) - vaultTTL; delta < -time.Second || delta > time.Minute {
		t.Fatalf("unexpected default TTL %s", delta)
	}
	call(1, "PUT", path, payload, 409)
	call(2, "GET", path, nil, 404)
	call(2, "DELETE", path, nil, 404)
	call(2, "PATCH", path, map[string]any{"starred": true}, 404)
	if strings.Contains(string(call(2, "GET", items, nil, 200)), testItemID) {
		t.Fatal("foreign item visible")
	}
	payload.ExpectedVersion = 1
	i2 := decodeItem(call(1, "PUT", path, payload, 200))
	if i2.Version != 2 || !i2.ExpiresAt.Equal(i.ExpiresAt) {
		t.Fatal("edit extended TTL or failed to increment version")
	}
	call(1, "PUT", path, payload, 409)
	call(1, "PUT", path, VaultWrite{Sealed: b64(285), ExpectedVersion: 2}, 413)
	call(1, "PATCH", path, map[string]bool{"starred": true}, 200)
	call(1, "POST", items+"/reorder", VaultOrder{IDs: []string{testItemID}}, 200)
	call(2, "POST", items+"/reorder", VaultOrder{IDs: []string{"00000000-0000-4000-8000-000000000003", testItemID}}, 200)
	if i := decodeItem(call(1, "GET", path, nil, 200)); !i.Starred || i.SortOrder != 1 || i.Version != 2 {
		t.Fatal("unexpected item metadata")
	}
	call(1, "PATCH", path, map[string]string{"expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339)}, 200)
	if strings.Contains(string(call(1, "GET", items+"?after="+testItemID, nil, 200)), testItemID) {
		t.Fatal("pagination cursor repeated item")
	}
	exec("UPDATE clipboard_vault_items SET expires_at=now()-interval '1 second'")
	call(1, "GET", path, nil, 404)
	call(1, "PATCH", path, map[string]bool{"starred": false}, 404)
	if strings.Contains(string(call(1, "GET", items, nil, 200)), testItemID) {
		t.Fatal("expired item visible")
	}
	n, err := q.PurgeVaultItems(ctx, time.Now().UTC())
	if err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if _, err = q.GetVault(ctx, 1); err != nil {
		t.Fatal("purge removed envelope", err)
	}
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM clipboard_items").Scan(&count); err != nil || count != 0 {
		t.Fatal("ordinary clipboard changed", err)
	}
	call(1, "PUT", path, VaultWrite{Sealed: b64(28)}, 200)
	call(2, "DELETE", "/vault/"+testVaultID+"?revision=2", nil, 409)
	call(1, "DELETE", "/vault/"+testVaultID+"?revision=1", nil, 409)
	call(1, "DELETE", "/vault/"+testVaultID+"?revision=2", nil, 200)
	call(1, "GET", path, nil, 404)
	if !strings.Contains(string(call(1, "GET", "/vault", nil, 200)), `"vault":null`) {
		t.Fatal("reset did not clear envelope")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
}
