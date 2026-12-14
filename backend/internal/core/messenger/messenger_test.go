package messenger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/config"
	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
	"yukideck/internal/core/httpx"
	"yukideck/internal/core/messenger"
	"yukideck/internal/core/messenger/drivers"
)

type memStore struct {
	mu              sync.Mutex
	nextChID        int64
	nextEpID        int64
	channels        map[int64]messenger.ChannelRecord
	endpoints       map[int64]messenger.PushEndpointRecord
	inboundSettings map[int64]messenger.InboundSettingsRecord
}

func newMemStore() *memStore {
	return &memStore{
		channels:        make(map[int64]messenger.ChannelRecord),
		endpoints:       make(map[int64]messenger.PushEndpointRecord),
		inboundSettings: make(map[int64]messenger.InboundSettingsRecord),
	}
}

func (m *memStore) ListChannels(_ context.Context, userID int64) ([]messenger.ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []messenger.ChannelRecord
	for _, r := range m.channels {
		if r.UserID == userID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memStore) GetChannel(_ context.Context, userID, id int64) (*messenger.ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.channels[id]
	if !ok || r.UserID != userID {
		return nil, nil
	}
	return &r, nil
}

func (m *memStore) GetChannelByID(_ context.Context, id int64) (*messenger.ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.channels[id]
	if !ok {
		return nil, nil
	}
	return &r, nil
}

func (m *memStore) CreateChannel(_ context.Context, rec messenger.ChannelRecord) (*messenger.ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextChID++
	rec.ID = m.nextChID
	rec.CreatedAt = time.Now()
	rec.UpdatedAt = rec.CreatedAt
	m.channels[rec.ID] = rec
	return &rec, nil
}

func (m *memStore) UpdateChannel(_ context.Context, rec messenger.ChannelRecord) (*messenger.ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.channels[rec.ID]
	if !ok || old.UserID != rec.UserID {
		return nil, nil
	}
	rec.CreatedAt = old.CreatedAt
	rec.UpdatedAt = time.Now()
	m.channels[rec.ID] = rec
	return &rec, nil
}

func (m *memStore) DeleteChannel(_ context.Context, userID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.channels[id]; ok && r.UserID == userID {
		delete(m.channels, id)
	}
	return nil
}

func (m *memStore) ListPushEndpoints(_ context.Context, userID int64) ([]messenger.PushEndpointRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []messenger.PushEndpointRecord
	for _, r := range m.endpoints {
		if r.UserID == userID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memStore) GetPushEndpoint(_ context.Context, userID, id int64) (*messenger.PushEndpointRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.endpoints[id]
	if !ok || r.UserID != userID {
		return nil, nil
	}
	return &r, nil
}

func (m *memStore) GetPushEndpointBySlug(_ context.Context, userID int64, slug string) (*messenger.PushEndpointRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.endpoints {
		if r.UserID == userID && r.Slug == slug {
			cp := r
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memStore) CreatePushEndpoint(_ context.Context, rec messenger.PushEndpointRecord) (*messenger.PushEndpointRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextEpID++
	rec.ID = m.nextEpID
	rec.CreatedAt = time.Now()
	rec.UpdatedAt = rec.CreatedAt
	m.endpoints[rec.ID] = rec
	return &rec, nil
}

func (m *memStore) UpdatePushEndpoint(_ context.Context, rec messenger.PushEndpointRecord) (*messenger.PushEndpointRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.endpoints[rec.ID]
	if !ok || old.UserID != rec.UserID {
		return nil, nil
	}
	rec.CreatedAt = old.CreatedAt
	rec.UpdatedAt = time.Now()
	m.endpoints[rec.ID] = rec
	return &rec, nil
}

func (m *memStore) TouchPushEndpointCalled(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.endpoints[id]; ok {
		now := time.Now()
		r.LastCalledAt = &now
		m.endpoints[id] = r
	}
	return nil
}

func (m *memStore) DeletePushEndpoint(_ context.Context, userID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.endpoints[id]; ok && r.UserID == userID {
		delete(m.endpoints, id)
	}
	return nil
}

func (m *memStore) GetInboundSettings(_ context.Context, userID int64) (*messenger.InboundSettingsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.inboundSettings[userID]
	if !ok {
		return nil, nil
	}
	cp := r
	return &cp, nil
}

func (m *memStore) UpsertInboundSettings(_ context.Context, rec messenger.InboundSettingsRecord) (*messenger.InboundSettingsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.UpdatedAt = time.Now()
	m.inboundSettings[rec.UserID] = rec
	cp := rec
	return &cp, nil
}

type outboundOnlyDriver struct {
	mu   sync.Mutex
	sent []messenger.Message
	fail bool
}

func (d *outboundOnlyDriver) Info() messenger.DriverInfo {
	return messenger.DriverInfo{
		Type:         "bark_stub",
		DisplayName:  "Bark Stub",
		Capabilities: []messenger.Capability{messenger.CapOutbound},
	}
}

func (d *outboundOnlyDriver) ValidateAndMergeConfig(_, in map[string]any) (map[string]any, error) {
	return in, nil
}
func (d *outboundOnlyDriver) MaskConfig(plain map[string]any) map[string]any { return plain }
func (d *outboundOnlyDriver) Send(_ context.Context, _ map[string]any, msg messenger.Message) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fail {
		return errors.New("simulated outbound failure")
	}
	d.sent = append(d.sent, msg)
	return nil
}
func (d *outboundOnlyDriver) SetupInbound(context.Context, map[string]any, string, string) error {
	return messenger.ErrCapabilityUnsupported
}
func (d *outboundOnlyDriver) TeardownInbound(context.Context, map[string]any) error {
	return messenger.ErrCapabilityUnsupported
}
func (d *outboundOnlyDriver) ParseInbound(context.Context, *http.Request, map[string]any, string) (*messenger.IncomingEvent, error) {
	return nil, messenger.ErrCapabilityUnsupported
}

type stubUserStore struct{}

func (stubUserStore) UpsertByOIDCSub(_ context.Context, sub, u, e, a string) (*auth.User, error) {
	return &auth.User{ID: 1, OIDCSub: sub, Username: u, Email: e, AvatarURL: a}, nil
}
func (stubUserStore) FindByID(_ context.Context, id int64) (*auth.User, error) {
	return &auth.User{ID: id, Username: "yuki", Timezone: auth.DefaultTimezone, DisabledModules: []string{}}, nil
}
func (stubUserStore) UpdatePreferences(_ context.Context, id int64, tz string, disabled []string) (*auth.User, error) {
	return &auth.User{ID: id, Username: "yuki", Timezone: tz, DisabledModules: disabled}, nil
}

type stubAPIKeyStore struct {
	mu     sync.Mutex
	nextID int64
	keys   map[int64]auth.APIKeyRecord
}

func (s *stubAPIKeyStore) List(_ context.Context, uid int64) ([]auth.APIKeyRecord, error) {
	return nil, nil
}
func (s *stubAPIKeyStore) Get(_ context.Context, uid, id int64) (*auth.APIKeyRecord, error) {
	return nil, nil
}
func (s *stubAPIKeyStore) FindByHash(_ context.Context, hash string) (*auth.APIKeyRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.keys {
		if r.KeyHash == hash {
			cp := r
			return &cp, nil
		}
	}
	return nil, nil
}
func (s *stubAPIKeyStore) Create(_ context.Context, rec auth.APIKeyRecord) (*auth.APIKeyRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	rec.ID = s.nextID
	s.keys[rec.ID] = rec
	return &rec, nil
}
func (s *stubAPIKeyStore) Update(_ context.Context, rec auth.APIKeyRecord) (*auth.APIKeyRecord, error) {
	return &rec, nil
}
func (s *stubAPIKeyStore) Rotate(_ context.Context, uid, id int64, p, h string) (*auth.APIKeyRecord, error) {
	return nil, nil
}
func (s *stubAPIKeyStore) TouchUsed(_ context.Context, id int64) error        { return nil }
func (s *stubAPIKeyStore) Delete(_ context.Context, uid, id int64) error      { return nil }

func TestSymmetricCapabilitiesAndCustomPushEndpoint(t *testing.T) {
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x55}, 32))
	store := newMemStore()

	var tgMu sync.Mutex
	var tgSent []string
	var registeredSecret string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tgMu.Lock()
		defer tgMu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/setWebhook"):
			registeredSecret, _ = body["secret_token"].(string)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			txt, _ := body["text"].(string)
			tgSent = append(tgSent, txt)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}))
	defer tgSrv.Close()

	tgDriver := drivers.NewTelegramDriver(5 * time.Second)
	tgDriver.APIBaseURL = tgSrv.URL
	barkDriver := &outboundOnlyDriver{}

	reg := messenger.NewRegistry()
	reg.Register(tgDriver)
	reg.Register(barkDriver)

	bus := messenger.NewCommandBus()
	bus.RegisterCommand(messenger.CommandSpec{
		Command:     "echo",
		Usage:       "/echo <text>",
		Description: "原样回复",
		ModuleID:    "test",
		Handler: func(_ context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return &messenger.Message{Content: "ECHO:" + ev.Args}, nil
		},
	})

	svc := messenger.NewService(store, reg, bus, box, "https://deck.example.com", 5*time.Second, nil)
	authSvc := auth.NewTestService(&config.Config{}, box, stubUserStore{}, &stubAPIKeyStore{keys: map[int64]auth.APIKeyRecord{}}, nil)
	svc.RegisterPermissions(authSvc.Permissions())
	ctx := context.Background()

	// 1. Outbound-only driver rejects enabling inbound
	_, err := svc.CreateChannel(ctx, 1, messenger.UpsertChannelInput{
		Type:           "bark_stub",
		Name:           "My Bark",
		EnableOutbound: true,
		EnableInbound:  true,
		Enabled:        true,
		Config:         map[string]any{},
	})
	if err == nil {
		t.Fatalf("expected error enabling inbound on outbound-only driver")
	}

	// 2. Create Bark (outbound only) and Telegram (outbound + inbound)
	barkCh, err := svc.CreateChannel(ctx, 1, messenger.UpsertChannelInput{
		Type:           "bark_stub",
		Name:           "My Bark",
		EnableOutbound: true,
		EnableInbound:  false,
		Enabled:        true,
		Config:         map[string]any{},
	})
	if err != nil {
		t.Fatalf("CreateChannel bark: %v", err)
	}

	tgCh, err := svc.CreateChannel(ctx, 1, messenger.UpsertChannelInput{
		Type:              "telegram",
		Name:              "My TG",
		EnableOutbound:    true,
		EnableInbound:     true,
		IsDefaultOutbound: true,
		Enabled:           true,
		Config:            map[string]any{"bot_token": "123456:TESTTOKEN", "chat_id": "999001"},
	})
	if err != nil {
		t.Fatalf("CreateChannel telegram: %v", err)
	}
	if registeredSecret == "" {
		t.Fatalf("expected Telegram setWebhook to register a secret token")
	}

	// 3. Symmetric capability filtering
	outboundList, err := svc.ListChannels(ctx, 1, messenger.CapOutbound)
	if err != nil || len(outboundList) != 2 {
		t.Fatalf("expected 2 outbound channels, got %d (err=%v)", len(outboundList), err)
	}
	inboundList, err := svc.ListChannels(ctx, 1, messenger.CapInbound)
	if err != nil || len(inboundList) != 1 || inboundList[0].ID != tgCh.ID {
		t.Fatalf("expected 1 inbound channel (TG), got %+v (err=%v)", inboundList, err)
	}

	// 4. Custom Push Endpoint with slug + duplicate slug rejection
	ep, err := svc.CreatePushEndpoint(ctx, 1, messenger.UpsertPushEndpointInput{
		Name:             "Server Alerts",
		Slug:             "alerts",
		TargetMode:       "selected",
		TargetChannelIDs: []int64{barkCh.ID, tgCh.ID},
		Enabled:          true,
	})
	if err != nil {
		t.Fatalf("CreatePushEndpoint: %v", err)
	}
	if ep.PushURL != "https://deck.example.com/api/v1/messenger/push/1/alerts" {
		t.Fatalf("unexpected push_url: %s", ep.PushURL)
	}
	if _, err := svc.CreatePushEndpoint(ctx, 1, messenger.UpsertPushEndpointInput{
		Name:       "Dup",
		Slug:       "alerts",
		TargetMode: "default",
		Enabled:    true,
	}); err == nil {
		t.Fatalf("expected duplicate slug error")
	}
	if _, err := svc.CreatePushEndpoint(ctx, 1, messenger.UpsertPushEndpointInput{
		Name:       "NAS",
		Slug:       "nas",
		TargetMode: "default",
		Enabled:    true,
	}); err != nil {
		t.Fatalf("CreatePushEndpoint nas: %v", err)
	}

	// Create API Key scoped only to "alerts"
	apiKeyResp, err := authSvc.CreateAPIKey(ctx, 1, auth.UpsertAPIKeyInput{
		Name:    "Alerts Only",
		Enabled: true,
		Policies: []auth.PolicyRule{
			{Permission: messenger.PermissionPush, Resources: []string{"alerts"}},
		},
	})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	h := messenger.NewHandler(svc, 1<<20, nil)
	r := chi.NewRouter()
	r.Route("/api/v1/messenger/push", func(pr chi.Router) {
		pr.Use(authSvc.RequireAuthWithQueryKey)
		h.RegisterPushRoutes(pr)
	})
	r.Route("/api/v1/messenger/webhook", h.RegisterPublicWebhookRoutes)

	// 4a. Push via ?key= query param succeeds and fans out 1-to-N
	pushReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/push/1/alerts?key="+apiKeyResp.PlainKey, strings.NewReader(`{"title":"CPU","msg":"95%"}`))
	pushReq.Header.Set("Content-Type", "application/json")
	pushRec := httptest.NewRecorder()
	r.ServeHTTP(pushRec, pushReq)
	if pushRec.Code != http.StatusOK {
		t.Fatalf("Custom Push Endpoint failed: %d %s", pushRec.Code, pushRec.Body.String())
	}
	if len(barkDriver.sent) != 1 || barkDriver.sent[0].Content != "95%" {
		t.Fatalf("expected Bark to receive fanout message, got %+v", barkDriver.sent)
	}
	tgMu.Lock()
	if len(tgSent) != 1 || !strings.Contains(tgSent[0], "CPU") {
		t.Fatalf("expected TG to receive fanout message, got %+v", tgSent)
	}
	tgMu.Unlock()

	// 4a-2. Standard endpoint rejects Feishu nested object JSON (no cross-protocol guessing)
	nestedReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/push/1/alerts?key="+apiKeyResp.PlainKey, strings.NewReader(`{"msg_type":"text","content":{"text":"Disk 90%"}}`))
	nestedReq.Header.Set("Content-Type", "application/json")
	nestedRec := httptest.NewRecorder()
	r.ServeHTTP(nestedRec, nestedReq)
	if nestedRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on standard endpoint for nested content object, got %d %s", nestedRec.Code, nestedRec.Body.String())
	}

	// 4a-3. Explicit Feishu / Discord / Slack compatibility endpoints follow native protocols & responses
	feishuEP, err := svc.CreatePushEndpoint(ctx, 1, messenger.UpsertPushEndpointInput{
		Name:             "Feishu Bridge",
		Slug:             "feishu-bridge",
		PayloadFormat:    messenger.PushFormatFeishu,
		TargetMode:       "selected",
		TargetChannelIDs: []int64{barkCh.ID},
		Enabled:          true,
	})
	if err != nil || feishuEP.PayloadFormat != messenger.PushFormatFeishu {
		t.Fatalf("CreatePushEndpoint feishu failed: ep=%+v err=%v", feishuEP, err)
	}
	discordEP, err := svc.CreatePushEndpoint(ctx, 1, messenger.UpsertPushEndpointInput{
		Name:             "Discord Bridge",
		Slug:             "discord-bridge",
		PayloadFormat:    messenger.PushFormatDiscord,
		TargetMode:       "selected",
		TargetChannelIDs: []int64{barkCh.ID},
		Enabled:          true,
	})
	if err != nil || discordEP.PayloadFormat != messenger.PushFormatDiscord {
		t.Fatalf("CreatePushEndpoint discord failed: ep=%+v err=%v", discordEP, err)
	}
	slackEP, err := svc.CreatePushEndpoint(ctx, 1, messenger.UpsertPushEndpointInput{
		Name:             "Slack Bridge",
		Slug:             "slack-bridge",
		PayloadFormat:    messenger.PushFormatSlack,
		TargetMode:       "selected",
		TargetChannelIDs: []int64{barkCh.ID},
		Enabled:          true,
	})
	if err != nil || slackEP.PayloadFormat != messenger.PushFormatSlack {
		t.Fatalf("CreatePushEndpoint slack failed: ep=%+v err=%v", slackEP, err)
	}

	compatKeyResp, err := authSvc.CreateAPIKey(ctx, 1, auth.UpsertAPIKeyInput{
		Name:    "Compat Bridges",
		Enabled: true,
		Policies: []auth.PolicyRule{
			{Permission: messenger.PermissionPush, Resources: []string{"feishu-bridge", "discord-bridge", "slack-bridge"}},
		},
	})
	if err != nil {
		t.Fatalf("CreateAPIKey compat: %v", err)
	}

	feishuReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/push/1/feishu-bridge?key="+compatKeyResp.PlainKey+"&title=Ignored", strings.NewReader(`{"msg_type":"text","content":{"text":"Disk 90%"}}`))
	feishuReq.Header.Set("Content-Type", "application/json")
	feishuRec := httptest.NewRecorder()
	r.ServeHTTP(feishuRec, feishuReq)
	if feishuRec.Code != http.StatusOK || !strings.Contains(feishuRec.Body.String(), `"code":0`) {
		t.Fatalf("Feishu endpoint failed: %d %s", feishuRec.Code, feishuRec.Body.String())
	}
	if len(barkDriver.sent) != 2 || barkDriver.sent[1].Title != "" || barkDriver.sent[1].Content != "Disk 90%" {
		t.Fatalf("expected Feishu message without query title, got %+v", barkDriver.sent)
	}

	discordReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/push/1/discord-bridge?key="+compatKeyResp.PlainKey, strings.NewReader(`{"embeds":[{"title":"Release","description":"v1.0"}]}`))
	discordReq.Header.Set("Content-Type", "application/json")
	discordRec := httptest.NewRecorder()
	r.ServeHTTP(discordRec, discordReq)
	if discordRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for native Discord webhook, got %d %s", discordRec.Code, discordRec.Body.String())
	}

	slackReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/push/1/slack-bridge?key="+compatKeyResp.PlainKey, strings.NewReader(`{"text":"Slack hello"}`))
	slackReq.Header.Set("Content-Type", "application/json")
	slackRec := httptest.NewRecorder()
	r.ServeHTTP(slackRec, slackReq)
	if slackRec.Code != http.StatusOK || slackRec.Body.String() != "ok" {
		t.Fatalf("expected 200 plain text 'ok' for Slack webhook, got %d %q", slackRec.Code, slackRec.Body.String())
	}

	// 4b. Same API key rejected on "nas" endpoint (403)
	deniedReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/push/1/nas", strings.NewReader(`{"content":"hi"}`))
	deniedReq.Header.Set("Authorization", "Bearer "+apiKeyResp.PlainKey)
	deniedRec := httptest.NewRecorder()
	r.ServeHTTP(deniedRec, deniedReq)
	if deniedRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed endpoint 'nas', got %d", deniedRec.Code)
	}

	// 4c. Path user_id mismatch rejected (403)
	wrongUserReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/push/2/alerts", strings.NewReader(`{"content":"hi"}`))
	wrongUserReq.Header.Set("Authorization", "Bearer "+apiKeyResp.PlainKey)
	wrongUserRec := httptest.NewRecorder()
	r.ServeHTTP(wrongUserRec, wrongUserReq)
	if wrongUserRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched path user_id, got %d", wrongUserRec.Code)
	}

	// 5. Inbound Telegram Webhook security checks
	badWebhookReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/webhook/telegram/2", strings.NewReader(`{"message":{"chat":{"id":999001},"text":"/echo hi"}}`))
	badWebhookReq.Header.Set("X-Telegram-Bot-Api-Secret-Token", "wrong-secret")
	badRec := httptest.NewRecorder()
	r.ServeHTTP(badRec, badWebhookReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong webhook secret, got %d", badRec.Code)
	}

	strangerReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/webhook/telegram/2", strings.NewReader(`{"message":{"chat":{"id":777777},"text":"/echo hi"}}`))
	strangerReq.Header.Set("X-Telegram-Bot-Api-Secret-Token", registeredSecret)
	strangerRec := httptest.NewRecorder()
	r.ServeHTTP(strangerRec, strangerReq)
	if strangerRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on stranger chat_id, got %d", strangerRec.Code)
	}

	goodReq := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/webhook/telegram/2", strings.NewReader(`{"message":{"chat":{"id":999001},"text":"/echo hello world"}}`))
	goodReq.Header.Set("X-Telegram-Bot-Api-Secret-Token", registeredSecret)
	goodRec := httptest.NewRecorder()
	r.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid webhook, got %d %s", goodRec.Code, goodRec.Body.String())
	}

	tgMu.Lock()
	defer tgMu.Unlock()
	if len(tgSent) != 2 || tgSent[1] != "ECHO:hello world" {
		t.Fatalf("expected CommandBus reply via TG, got %+v", tgSent)
	}
}

func TestTransportRetryTransientAndPermanentFastFail(t *testing.T) {
	var mu sync.Mutex
	var mode string
	var calls int

	tgServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		curCall := calls
		curMode := mode
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch curMode {
		case "flaky_502":
			if curCall <= 2 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"ok":false,"description":"bad gateway"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
		case "permanent_401":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"description":"Unauthorized"}`))
		case "rate_429":
			if curCall == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ok":false,"description":"Too Many Requests"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
		}
	}))
	defer tgServer.Close()

	box, err := crypto.NewBox([]byte("retry-test-secret-32-bytes-key!!"))
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	reg := messenger.NewRegistry()
	tgDriver := drivers.NewTelegramDriver(2 * time.Second)
	tgDriver.APIBaseURL = tgServer.URL
	reg.Register(tgDriver)

	store := newMemStore()
	svc := messenger.NewService(store, reg, messenger.NewCommandBus(), box, "https://example.com", 2*time.Second, nil)
	svc.SetRetryBackoffs([]time.Duration{time.Millisecond, 2 * time.Millisecond})

	ctx := context.Background()
	ch, err := svc.CreateChannel(ctx, 1, messenger.UpsertChannelInput{
		Type:              "telegram",
		Name:              "TG",
		EnableOutbound:    true,
		IsDefaultOutbound: true,
		Enabled:           true,
		Config:            map[string]any{"bot_token": "123456:ABC-DEF", "chat_id": "999001"},
	})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	// 1. Transient 502 recovers automatically on attempt 3 (2 retries)
	mu.Lock()
	mode = "flaky_502"
	calls = 0
	mu.Unlock()
	results, err := svc.Send(ctx, 1, []int64{ch.ID}, messenger.Message{Content: "hello"})
	if err != nil || len(results) != 1 || !results[0].OK {
		t.Fatalf("expected transient 502 to recover via short retry, got res=%+v err=%v", results, err)
	}
	mu.Lock()
	if calls != 3 {
		t.Fatalf("expected 3 attempts for flaky_502, got %d", calls)
	}
	mu.Unlock()

	// 2. Permanent 401 fails immediately on attempt 1 without retrying
	mu.Lock()
	mode = "permanent_401"
	calls = 0
	mu.Unlock()
	results, err = svc.Send(ctx, 1, []int64{ch.ID}, messenger.Message{Content: "hello"})
	if err != nil || len(results) != 1 || results[0].OK {
		t.Fatalf("expected permanent 401 failure result, got res=%+v err=%v", results, err)
	}
	mu.Lock()
	if calls != 1 {
		t.Fatalf("expected permanent 401 to fast-fail on attempt 1, got %d calls", calls)
	}
	mu.Unlock()

	// 3. HTTP 429 Too Many Requests IS retried and succeeds on attempt 2
	mu.Lock()
	mode = "rate_429"
	calls = 0
	mu.Unlock()
	results, err = svc.Send(ctx, 1, []int64{ch.ID}, messenger.Message{Content: "hello"})
	if err != nil || len(results) != 1 || !results[0].OK {
		t.Fatalf("expected 429 rate-limit to recover on retry, got res=%+v err=%v", results, err)
	}
	mu.Lock()
	if calls != 2 {
		t.Fatalf("expected 2 attempts for rate_429, got %d", calls)
	}
	mu.Unlock()
}

func TestInboundSettingsDefaultRoutingAndSilentMode(t *testing.T) {
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x66}, 32))
	store := newMemStore()

	var tgMu sync.Mutex
	var tgSent []string
	var registeredSecret string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tgMu.Lock()
		defer tgMu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/setWebhook"):
			registeredSecret, _ = body["secret_token"].(string)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			txt, _ := body["text"].(string)
			tgSent = append(tgSent, txt)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}))
	defer tgSrv.Close()

	tgDriver := drivers.NewTelegramDriver(5 * time.Second)
	tgDriver.APIBaseURL = tgSrv.URL
	reg := messenger.NewRegistry()
	reg.Register(tgDriver)

	bus := messenger.NewCommandBus()
	bus.RegisterCommand(messenger.CommandSpec{
		Command:     "clipboard",
		Usage:       "/clipboard <内容>",
		Description: "写入云剪切板",
		ModuleID:    "clipboard",
		ModuleName:  "剪切板",
		Handler: func(_ context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return &messenger.Message{Content: "CLIP:" + ev.Args}, nil
		},
	})
	bus.RegisterTextHandler(messenger.TextHandlerSpec{
		ModuleID:    "clipboard",
		ModuleName:  "剪切板",
		Description: "默认写入剪切板",
		Handler: func(_ context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return &messenger.Message{Content: "DEF_CLIP:" + ev.Text}, nil
		},
	})
	bus.RegisterCommand(messenger.CommandSpec{
		Command:     "planner",
		Usage:       "/planner <标题>",
		Description: "写入待办",
		ModuleID:    "planner",
		ModuleName:  "日程与提醒",
		Handler: func(_ context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return &messenger.Message{Content: "PLAN:" + ev.Args}, nil
		},
	})
	bus.RegisterMediaHandler(messenger.MediaHandlerSpec{
		ModuleID:    "storage",
		ModuleName:  "图床管理",
		MediaTypes:  []string{"image"},
		Description: "默认上传图片",
		Handler: func(_ context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return &messenger.Message{Content: "IMG:" + ev.Attachments[0].FileName}, nil
		},
	})

	var userMu sync.Mutex
	disabledModules := []string{}
	svc := messenger.NewService(store, reg, bus, box, "https://deck.example.com", 5*time.Second, nil)
	svc.SetUserLoader(func(_ context.Context, userID int64) (*auth.User, error) {
		userMu.Lock()
		defer userMu.Unlock()
		return &auth.User{
			ID:              userID,
			Username:        "yuki",
			Timezone:        auth.DefaultTimezone,
			DisabledModules: append([]string{}, disabledModules...),
		}, nil
	})

	ctx := context.Background()
	ch, err := svc.CreateChannel(ctx, 1, messenger.UpsertChannelInput{
		Type:              "telegram",
		Name:              "My TG",
		EnableOutbound:    true,
		EnableInbound:     true,
		IsDefaultOutbound: true,
		Enabled:           true,
		Config:            map[string]any{"bot_token": "123456:TESTTOKEN", "chat_id": "999001"},
	})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	h := messenger.NewHandler(svc, 1<<20, nil)
	r := chi.NewRouter()
	r.Route("/api/v1/messenger", func(mr chi.Router) {
		mr.Route("/webhook", h.RegisterPublicWebhookRoutes)
		mr.Group(func(pr chi.Router) {
			pr.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					userMu.Lock()
					u := &auth.User{
						ID:              1,
						Username:        "yuki",
						Timezone:        auth.DefaultTimezone,
						DisabledModules: append([]string{}, disabledModules...),
					}
					userMu.Unlock()
					next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), u)))
				})
			})
			h.RegisterProtectedRoutes(pr)
		})
	})

	postTG := func(payload string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/messenger/webhook/telegram/1", strings.NewReader(payload))
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", registeredSecret)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("webhook status %d: %s", rec.Code, rec.Body.String())
		}
	}
	_ = ch

	// 1. By default, no default modules are configured -> plain text and media are completely silent.
	postTG(`{"message":{"chat":{"id":999001},"text":"just chatting"}}`)
	postTG(`{"message":{"chat":{"id":999001},"photo":[{"file_id":"f1","file_size":100}]}}`)
	tgMu.Lock()
	if len(tgSent) != 0 {
		t.Fatalf("expected silent mode with no replies, got %+v", tgSent)
	}
	tgMu.Unlock()

	// 2. ParseSlashCommand supports multiline args cleanly.
	cmd, args := messenger.ParseSlashCommand("/planner\n第一行标题\n第二行备注")
	if cmd != "planner" || args != "第一行标题\n第二行备注" {
		t.Fatalf("ParseSlashCommand multiline = (%q, %q)", cmd, args)
	}

	// 3. Configure default_text_module=clipboard & default_media_module=storage via HTTP API.
	badPut := httptest.NewRequest(http.MethodPut, "/api/v1/messenger/inbound-settings", strings.NewReader(`{"default_text_module":"unknown"}`))
	badRec := httptest.NewRecorder()
	r.ServeHTTP(badRec, badPut)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown default_text_module, got %d", badRec.Code)
	}

	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/messenger/inbound-settings", strings.NewReader(`{"default_text_module":"clipboard","default_media_module":"storage"}`))
	putRec := httptest.NewRecorder()
	r.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid PUT inbound-settings, got %d %s", putRec.Code, putRec.Body.String())
	}

	// Now plain text & photo route to configured defaults.
	postTG(`{"message":{"chat":{"id":999001},"text":"save me"}}`)
	postTG(`{"message":{"chat":{"id":999001},"photo":[{"file_id":"f2","file_size":100}]}}`)
	tgMu.Lock()
	if len(tgSent) != 2 || tgSent[0] != "DEF_CLIP:save me" || tgSent[1] != "IMG:telegram-photo.jpg" {
		t.Fatalf("expected default routing replies, got %+v", tgSent)
	}
	tgSent = nil
	tgMu.Unlock()

	// 4. Disabling clipboard at user level hides it from /help, blocks /clipboard, and silences default text routing.
	userMu.Lock()
	disabledModules = []string{"clipboard"}
	userMu.Unlock()

	postTG(`{"message":{"chat":{"id":999001},"text":"/help"}}`)
	postTG(`{"message":{"chat":{"id":999001},"text":"/clipboard secret"}}`)
	postTG(`{"message":{"chat":{"id":999001},"text":"should stay silent"}}`)

	tgMu.Lock()
	if len(tgSent) != 2 {
		t.Fatalf("expected 2 replies (/help + disabled /clipboard) and 1 silent text, got %+v", tgSent)
	}
	if strings.Contains(tgSent[0], "/clipboard") || !strings.Contains(tgSent[0], "/planner") {
		t.Fatalf("expected /help to hide disabled clipboard and keep planner, got: %s", tgSent[0])
	}
	if !strings.Contains(tgSent[1], "已停用") {
		t.Fatalf("expected disabled module warning on /clipboard, got: %s", tgSent[1])
	}
	tgMu.Unlock()

	// 5. GET /inbound-settings filters out disabled modules from candidates and commands.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/messenger/inbound-settings", nil)
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET inbound-settings: %d %s", getRec.Code, getRec.Body.String())
	}
	var resp messenger.InboundSettingsResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode inbound-settings: %v", err)
	}
	if resp.Settings.DefaultTextModule != "clipboard" {
		t.Fatalf("expected saved setting preserved as clipboard, got %q", resp.Settings.DefaultTextModule)
	}
	if len(resp.TextCandidates) != 0 {
		t.Fatalf("expected disabled clipboard excluded from text_candidates, got %+v", resp.TextCandidates)
	}
	for _, c := range resp.Commands {
		if c.ModuleID == "clipboard" {
			t.Fatalf("expected disabled clipboard command hidden, got %+v", resp.Commands)
		}
	}
}

type stubAuthDriver struct {
	driverType string
	mu         sync.Mutex
	sendErr    error
}

func (d *stubAuthDriver) Info() messenger.DriverInfo {
	return messenger.DriverInfo{
		Type:         d.driverType,
		DisplayName:  d.driverType,
		Capabilities: []messenger.Capability{messenger.CapOutbound},
	}
}

func (d *stubAuthDriver) ValidateAndMergeConfig(_, incoming map[string]any) (map[string]any, error) {
	if incoming == nil {
		return map[string]any{}, nil
	}
	return incoming, nil
}

func (d *stubAuthDriver) MaskConfig(plain map[string]any) map[string]any { return plain }

func (d *stubAuthDriver) Send(_ context.Context, _ map[string]any, _ messenger.Message) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sendErr
}

func (d *stubAuthDriver) SetupInbound(_ context.Context, _ map[string]any, _, _ string) error {
	return messenger.ErrCapabilityUnsupported
}

func (d *stubAuthDriver) TeardownInbound(_ context.Context, _ map[string]any) error { return nil }

func (d *stubAuthDriver) ParseInbound(_ context.Context, _ *http.Request, _ map[string]any, _ string) (*messenger.IncomingEvent, error) {
	return nil, messenger.ErrCapabilityUnsupported
}

func TestChannelTestRateLimitAndAuthCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x44}, 32))
	store := newMemStore()

	smtpStub := &stubAuthDriver{driverType: "smtp"}
	webhookStub := &stubAuthDriver{driverType: "webhook"}

	reg := messenger.NewRegistry()
	reg.Register(smtpStub)
	reg.Register(webhookStub)

	svc := messenger.NewService(store, reg, messenger.NewCommandBus(), box, "https://deck.example.com", 5*time.Second, nil)
	svc.SetRetryBackoffs(nil)

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })

	smtpCh, err := svc.CreateChannel(ctx, 1, messenger.UpsertChannelInput{
		Type:              "smtp",
		Name:              "My SMTP",
		EnableOutbound:    true,
		IsDefaultOutbound: true,
		Enabled:           true,
		Config:            map[string]any{},
	})
	if err != nil {
		t.Fatalf("create smtp channel: %v", err)
	}
	webhookCh, err := svc.CreateChannel(ctx, 1, messenger.UpsertChannelInput{
		Type:           "webhook",
		Name:           "My Webhook",
		EnableOutbound: true,
		Enabled:        true,
		Config:         map[string]any{},
	})
	if err != nil {
		t.Fatalf("create webhook channel: %v", err)
	}

	// 1. Default SMTP test rate limit is 10/hour; 11th call returns 429 TooManyRequests.
	for i := 0; i < 10; i++ {
		if err := svc.TestChannel(ctx, 1, smtpCh.ID); err != nil {
			t.Fatalf("smtp test #%d unexpectedly failed: %v", i+1, err)
		}
	}
	err = svc.TestChannel(ctx, 1, smtpCh.ID)
	var appErr *httpx.AppError
	if !errors.As(err, &appErr) || appErr.Status != http.StatusTooManyRequests {
		t.Fatalf("expected 429 TooManyRequests on 11th SMTP test, got %v", err)
	}

	// Non-SMTP bucket is isolated from SMTP bucket.
	if err := svc.TestChannel(ctx, 1, webhookCh.ID); err != nil {
		t.Fatalf("webhook test should not be blocked by smtp limit: %v", err)
	}

	// Advancing clock past 1 hour restores SMTP test quota.
	now = now.Add(61 * time.Minute)
	if err := svc.TestChannel(ctx, 1, smtpCh.ID); err != nil {
		t.Fatalf("smtp test should succeed after window expires: %v", err)
	}

	// 2. Auth failure circuit breaker: 2 auth failures + 1 success resets counter;
	// 3 consecutive AuthErrors auto-disable the channel in storage.
	smtpStub.mu.Lock()
	smtpStub.sendErr = messenger.NewAuthError(errors.New("535 Authentication failed"))
	smtpStub.mu.Unlock()

	for i := 0; i < 2; i++ {
		res, sendErr := svc.Send(ctx, 1, []int64{smtpCh.ID}, messenger.Message{Content: "try"})
		if sendErr != nil || len(res) != 1 || res[0].OK {
			t.Fatalf("expected failed delivery #%d, got res=%+v err=%v", i+1, res, sendErr)
		}
	}
	rec, _ := store.GetChannel(ctx, 1, smtpCh.ID)
	if !rec.Enabled {
		t.Fatalf("channel should still be enabled after 2 auth failures")
	}

	// A successful delivery resets the consecutive auth failure count.
	smtpStub.mu.Lock()
	smtpStub.sendErr = nil
	smtpStub.mu.Unlock()
	if res, sendErr := svc.Send(ctx, 1, []int64{smtpCh.ID}, messenger.Message{Content: "ok"}); sendErr != nil || !res[0].OK {
		t.Fatalf("expected success to reset counter, got res=%+v err=%v", res, sendErr)
	}

	// Non-auth errors must never trip the auth circuit breaker.
	smtpStub.mu.Lock()
	smtpStub.sendErr = errors.New("454 Temporary failure")
	smtpStub.mu.Unlock()
	for i := 0; i < 4; i++ {
		_, _ = svc.Send(ctx, 1, []int64{smtpCh.ID}, messenger.Message{Content: "transient"})
	}
	rec, _ = store.GetChannel(ctx, 1, smtpCh.ID)
	if !rec.Enabled {
		t.Fatalf("transient errors must not trip auth circuit breaker")
	}

	// 3 consecutive AuthErrors trip the breaker and disable the channel.
	smtpStub.mu.Lock()
	smtpStub.sendErr = messenger.NewAuthError(errors.New("535 Authentication failed"))
	smtpStub.mu.Unlock()
	for i := 0; i < 3; i++ {
		res, sendErr := svc.Send(ctx, 1, []int64{smtpCh.ID}, messenger.Message{Content: "bad auth"})
		if sendErr != nil || len(res) != 1 || res[0].OK {
			t.Fatalf("expected auth failure #%d, got res=%+v err=%v", i+1, res, sendErr)
		}
		if i == 2 && !strings.Contains(res[0].Error, "已自动停用") {
			t.Fatalf("expected auto-disabled notice on 3rd auth failure, got %q", res[0].Error)
		}
	}
	rec, _ = store.GetChannel(ctx, 1, smtpCh.ID)
	if rec.Enabled {
		t.Fatalf("expected channel to be auto-disabled after 3 consecutive auth failures")
	}
}
