package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
)

type infinitePaginatingBucket struct {
	pages int
}

func (b *infinitePaginatingBucket) TestConnection(context.Context) error { return nil }
func (b *infinitePaginatingBucket) List(_ context.Context, prefix, _, cursor string, _ int32) (*S3ListResult, error) {
	b.pages++
	return &S3ListResult{
		Objects:    []S3Object{{Key: fmt.Sprintf("%sfile-%d.png", prefix, b.pages), Size: 10}},
		Truncated:  true,
		NextCursor: fmt.Sprintf("cursor-%d", b.pages),
	}, nil
}
func (b *infinitePaginatingBucket) Head(context.Context, string) (*S3Object, error) { return nil, nil }
func (b *infinitePaginatingBucket) Put(context.Context, string, []byte, string, map[string]string) error {
	return nil
}
func (b *infinitePaginatingBucket) Copy(context.Context, string, string, string) error { return nil }
func (b *infinitePaginatingBucket) Delete(context.Context, []string) error             { return nil }
func (b *infinitePaginatingBucket) PresignPut(context.Context, string, string, map[string]string, time.Duration) (*PresignedPut, error) {
	return nil, nil
}

type blockingPutBucket struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingPutBucket) TestConnection(context.Context) error { return nil }
func (b *blockingPutBucket) List(context.Context, string, string, string, int32) (*S3ListResult, error) {
	return &S3ListResult{}, nil
}
func (b *blockingPutBucket) Head(context.Context, string) (*S3Object, error) { return nil, nil }
func (b *blockingPutBucket) Put(ctx context.Context, _ string, _ []byte, _ string, _ map[string]string) error {
	select {
	case b.started <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (b *blockingPutBucket) Copy(context.Context, string, string, string) error { return nil }
func (b *blockingPutBucket) Delete(context.Context, []string) error             { return nil }
func (b *blockingPutBucket) PresignPut(context.Context, string, string, map[string]string, time.Duration) (*PresignedPut, error) {
	return nil, nil
}

func newStorageBlackBoxRouter(t *testing.T, factory BucketFactory) http.Handler {
	t.Helper()
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x81}, 32))
	store := &memConfigStore{cfgs: map[int64]ConfigRecord{}}
	svc := NewService(store, box, factory, 20)
	h := NewHandler(svc, 1<<20, nil)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := auth.WithUser(req.Context(), &auth.User{ID: 1, Username: "yuki", Timezone: auth.DefaultTimezone})
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	h.RegisterRoutes(r)
	return r
}

func TestStorageBlackBoxSecurityGuardrails(t *testing.T) {
	t.Run("rejects_insecure_endpoint_and_javascript_public_url", func(t *testing.T) {
		r := newStorageBlackBoxRouter(t, func(PlainConfig) (Bucket, error) { return &infinitePaginatingBucket{}, nil })

		badConfigs := []map[string]any{
			{
				"endpoint": "http://127.0.0.1:9000", "bucket": "b",
				"access_key": "ak", "secret_key": "sk", "public_base_url": "https://cdn.example.com",
			},
			{
				"endpoint": "https://s3.example.com", "bucket": "b",
				"access_key": "ak", "secret_key": "sk", "public_base_url": "javascript:alert(1)",
			},
		}
		for _, cfg := range badConfigs {
			raw, _ := json.Marshal(cfg)
			req := httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for unsafe config %v, got %d %s", cfg, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("batch_cap_and_infinite_pagination_protection", func(t *testing.T) {
		infBucket := &infinitePaginatingBucket{}
		r := newStorageBlackBoxRouter(t, func(PlainConfig) (Bucket, error) { return infBucket, nil })

		// Save valid config first.
		cfgRaw, _ := json.Marshal(map[string]any{
			"endpoint": "https://s3.example.com", "bucket": "b",
			"access_key": "ak", "secret_key": "sk", "public_base_url": "https://cdn.example.com",
		})
		cfgReq := httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(cfgRaw))
		cfgReq.Header.Set("Content-Type", "application/json")
		cfgRec := httptest.NewRecorder()
		r.ServeHTTP(cfgRec, cfgReq)
		if cfgRec.Code != http.StatusOK {
			t.Fatalf("save valid config: %d %s", cfgRec.Code, cfgRec.Body.String())
		}

		// >200 items in delete/move rejected with 400.
		items := make([]PathItem, 201)
		for i := range items {
			items[i] = PathItem{Type: "file", Path: fmt.Sprintf("f-%d.png", i)}
		}
		delManyRaw, _ := json.Marshal(map[string]any{"items": items})
		delManyReq := httptest.NewRequest(http.MethodPost, "/delete", bytes.NewReader(delManyRaw))
		delManyReq.Header.Set("Content-Type", "application/json")
		delManyRec := httptest.NewRecorder()
		r.ServeHTTP(delManyRec, delManyReq)
		if delManyRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for >200 delete items, got %d", delManyRec.Code)
		}

		// Folder delete against an infinitely paginating upstream terminates at page cap.
		delFolderRaw, _ := json.Marshal(map[string]any{
			"items": []PathItem{{Type: "folder", Path: "loop/"}},
		})
		delFolderReq := httptest.NewRequest(http.MethodPost, "/delete", bytes.NewReader(delFolderRaw))
		delFolderReq.Header.Set("Content-Type", "application/json")
		delFolderRec := httptest.NewRecorder()
		r.ServeHTTP(delFolderRec, delFolderReq)
		if delFolderRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on infinite pagination folder delete, got %d %s", delFolderRec.Code, delFolderRec.Body.String())
		}
		if infBucket.pages > maxListPrefixPages {
			t.Fatalf("expected pagination capped at %d pages, ran %d", maxListPrefixPages, infBucket.pages)
		}
	})

	t.Run("proxy_upload_concurrency_cap_returns_429", func(t *testing.T) {
		blocker := &blockingPutBucket{
			started: make(chan struct{}, maxProxyUploadInFlight),
			release: make(chan struct{}),
		}
		r := newStorageBlackBoxRouter(t, func(PlainConfig) (Bucket, error) { return blocker, nil })

		cfgRaw, _ := json.Marshal(map[string]any{
			"endpoint": "https://s3.example.com", "bucket": "b",
			"access_key": "ak", "secret_key": "sk", "public_base_url": "https://cdn.example.com",
			"upload_mode": "proxy",
		})
		cfgReq := httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(cfgRaw))
		cfgReq.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(httptest.NewRecorder(), cfgReq)

		makeUploadReq := func() *http.Request {
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, _ := mw.CreateFormFile("file", "test.txt")
			_, _ = fw.Write([]byte("hello"))
			_ = mw.Close()
			req := httptest.NewRequest(http.MethodPost, "/upload", &body)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			return req
		}

		var wg sync.WaitGroup
		for i := 0; i < maxProxyUploadInFlight; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.ServeHTTP(httptest.NewRecorder(), makeUploadReq())
			}()
		}
		for i := 0; i < maxProxyUploadInFlight; i++ {
			<-blocker.started
		}

		// Next concurrent upload beyond cap must be rejected immediately with 429.
		overflowRec := httptest.NewRecorder()
		r.ServeHTTP(overflowRec, makeUploadReq())
		close(blocker.release)
		wg.Wait()

		if overflowRec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 when proxy upload concurrency limit reached, got %d %s", overflowRec.Code, overflowRec.Body.String())
		}
	})
}
