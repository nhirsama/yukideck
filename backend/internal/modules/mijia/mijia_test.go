package mijia

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yukideck/internal/core/crypto"
	"yukideck/internal/core/messenger"
)

// --- In-memory Store & Fake CloudClient for deterministic unit tests ---

type memStore struct {
	mu       sync.Mutex
	accounts map[int64]AccountRecord
	devices  map[int64]map[string]DeviceRecord
	samples  map[int64][]SampleRecord
	rollups  map[int64][]RollupRecord
}

func newMemStore() *memStore {
	return &memStore{
		accounts: make(map[int64]AccountRecord),
		devices:  make(map[int64]map[string]DeviceRecord),
		samples:  make(map[int64][]SampleRecord),
		rollups:  make(map[int64][]RollupRecord),
	}
}

func (m *memStore) GetAccount(_ context.Context, userID int64) (*AccountRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.accounts[userID]
	if !ok {
		return nil, nil
	}
	cp := rec
	return &cp, nil
}

func (m *memStore) UpsertAccount(_ context.Context, rec AccountRecord) (*AccountRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.accounts[rec.UserID] = rec
	cp := rec
	return &cp, nil
}

func (m *memStore) ListActiveAccounts(_ context.Context) ([]AccountRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AccountRecord
	for _, a := range m.accounts {
		if a.CredentialsEnc != "" && (a.Status == "active" || a.Status == "error") {
			a.Timezone = "Asia/Shanghai"
			out = append(out, a)
		}
	}
	return out, nil
}

func (m *memStore) DisconnectAccount(_ context.Context, userID int64, purgeData bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !purgeData {
		if acc, ok := m.accounts[userID]; ok {
			acc.CredentialsEnc = ""
			acc.Status = "disconnected"
			acc.LastError = ""
			m.accounts[userID] = acc
		}
		return nil
	}
	delete(m.accounts, userID)
	delete(m.devices, userID)
	delete(m.samples, userID)
	delete(m.rollups, userID)
	return nil
}

func (m *memStore) CountUserHistory(_ context.Context, userID int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.devices[userID]) + len(m.samples[userID]) + len(m.rollups[userID])), nil
}

func (m *memStore) ListDevices(_ context.Context, userID int64) ([]DeviceRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DeviceRecord
	for _, d := range m.devices[userID] {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DID < out[j].DID })
	return out, nil
}

func (m *memStore) GetDevice(_ context.Context, userID int64, did string) (*DeviceRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if dm, ok := m.devices[userID]; ok {
		if d, ok2 := dm[did]; ok2 {
			cp := d
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memStore) UpsertDevice(_ context.Context, rec DeviceRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.devices[rec.UserID] == nil {
		m.devices[rec.UserID] = make(map[string]DeviceRecord)
	}
	m.devices[rec.UserID][rec.DID] = rec
	return nil
}

func (m *memStore) UpdateDevicePollMetrics(_ context.Context, userID int64, did string, metrics []PollMetricConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if dm, ok := m.devices[userID]; ok {
		if d, ok2 := dm[did]; ok2 {
			d.PollMetrics = metrics
			dm[did] = d
		}
	}
	return nil
}

func (m *memStore) FindDeviceIconURLByModel(_ context.Context, userID int64, model string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices[userID] {
		if d.Model == model && d.IconURL != "" {
			return d.IconURL, nil
		}
	}
	return "", nil
}

func (m *memStore) UpsertMetricSamples(_ context.Context, samples []SampleRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range samples {
		list := m.samples[s.UserID]
		replaced := false
		for i := range list {
			if list[i].DID == s.DID && list[i].MetricKey == s.MetricKey && list[i].SampledAt.Equal(s.SampledAt) {
				list[i] = s
				replaced = true
				break
			}
		}
		if !replaced {
			m.samples[s.UserID] = append(list, s)
		}
	}
	return nil
}

func (m *memStore) ListMetricSamples(_ context.Context, userID int64, did, metricKey string, start, end time.Time) ([]SampleRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []SampleRecord
	for _, s := range m.samples[userID] {
		if s.DID == did && s.MetricKey == metricKey && !s.SampledAt.Before(start) && !s.SampledAt.After(end) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SampledAt.Before(out[j].SampledAt) })
	return out, nil
}

func (m *memStore) GetLatestMetricSample(_ context.Context, userID int64, did, metricKey string) (*SampleRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var latest *SampleRecord
	for i := range m.samples[userID] {
		s := m.samples[userID][i]
		if s.DID == did && s.MetricKey == metricKey {
			if latest == nil || s.SampledAt.After(latest.SampledAt) {
				cp := s
				latest = &cp
			}
		}
	}
	return latest, nil
}

func (m *memStore) UpsertMetricRollups(_ context.Context, rollups []RollupRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rollups {
		list := m.rollups[r.UserID]
		replaced := false
		for i := range list {
			if list[i].DID == r.DID && list[i].MetricKey == r.MetricKey && list[i].Granularity == r.Granularity && list[i].BucketAt.Equal(r.BucketAt) {
				list[i] = r
				replaced = true
				break
			}
		}
		if !replaced {
			m.rollups[r.UserID] = append(list, r)
		}
	}
	return nil
}

func (m *memStore) ListMetricRollups(_ context.Context, userID int64, did, metricKey, granularity string, start, end time.Time) ([]RollupRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RollupRecord
	for _, r := range m.rollups[userID] {
		if r.DID == did && r.MetricKey == metricKey && r.Granularity == granularity && !r.BucketAt.Before(start) && !r.BucketAt.After(end) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BucketAt.Before(out[j].BucketAt) })
	return out, nil
}

func (m *memStore) ListAllMetricRollups(_ context.Context, userID int64, did, metricKey, granularity string) ([]RollupRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RollupRecord
	for _, r := range m.rollups[userID] {
		if r.DID == did && r.MetricKey == metricKey && r.Granularity == granularity {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BucketAt.Before(out[j].BucketAt) })
	return out, nil
}

func (m *memStore) RollupSamplesToHourly(_ context.Context, userID int64, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	type groupKey struct {
		did    string
		metric string
		hour   int64
	}
	groups := make(map[groupKey][]float64)
	for _, s := range m.samples[userID] {
		if !s.SampledAt.Before(before) {
			continue
		}
		mk := s.MetricKey
		if mk == MetricEnergyPulseKWh {
			mk = MetricEnergyKWh
		}
		k := groupKey{did: s.DID, metric: mk, hour: s.SampledAt.UTC().Truncate(time.Hour).Unix()}
		groups[k] = append(groups[k], s.ValueNum)
	}
	for k, vals := range groups {
		sort.Float64s(vals)
		sum := 0.0
		for _, v := range vals {
			sum += v
		}
		avg := sum / float64(len(vals))
		minV := vals[0]
		maxV := vals[len(vals)-1]
		p95 := percentileCont(vals, 0.95)
		rec := RollupRecord{
			UserID:      userID,
			DID:         k.did,
			MetricKey:   k.metric,
			Granularity: "hour",
			BucketAt:    time.Unix(k.hour, 0).UTC(),
			SumVal:      &sum,
			AvgVal:      &avg,
			MinVal:      &minV,
			MaxVal:      &maxV,
			P95Val:      &p95,
			SampleCount: len(vals),
			Source:      "rollup",
		}
		list := m.rollups[userID]
		replaced := false
		for i := range list {
			if list[i].DID == rec.DID && list[i].MetricKey == rec.MetricKey && list[i].Granularity == "hour" && list[i].BucketAt.Equal(rec.BucketAt) {
				list[i] = rec
				replaced = true
				break
			}
		}
		if !replaced {
			m.rollups[userID] = append(list, rec)
		}
	}
	return nil
}

func (m *memStore) PruneOldSamples(_ context.Context, userID int64, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var kept []SampleRecord
	var removed int64
	for _, s := range m.samples[userID] {
		if s.SampledAt.Before(before) {
			removed++
		} else {
			kept = append(kept, s)
		}
	}
	m.samples[userID] = kept
	return removed, nil
}

type fakeNotifier struct {
	mu   sync.Mutex
	sent []messenger.Message
}

func (f *fakeNotifier) Send(_ context.Context, _ int64, _ []int64, msg messenger.Message) ([]messenger.DeliveryResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, msg)
	return nil, nil
}

type fakeCloudClient struct {
	mu              sync.Mutex
	waitQRCh        chan *PassportLoginResult
	renewErr        error
	renewCalls      atomic.Int32
	failFirstToken  string
	propsErr        error
	propsCalls      atomic.Int32
	eventsErr       error
	eventsCalls     atomic.Int32
	statsErr        error
	statsCalls      atomic.Int32
	homes           []CloudHome
	devices         []CloudDevice
	specs           map[string]*MIoTSpecDoc
	props           map[string]MIoTPropResult
	statsPages      map[string][][]CloudStatPoint // key: did|dataType|propKey
	eventPages      map[string][][]CloudDataPoint
	statPageCursor  map[string]int
	eventPageCursor map[string]int
}

func (f *fakeCloudClient) StartQRLogin(_ context.Context) (*QRLoginInit, error) {
	return &QRLoginInit{
		LoginURL: "https://account.xiaomi.com/lp/login?ticket=t1",
		QRURL:    "https://account.xiaomi.com/pass/qr/login?ticket=t1",
		LPURL:    "https://c3.lp.account.xiaomi.com/lp/s?k=t1",
		Timeout:  300,
	}, nil
}

func (f *fakeCloudClient) DownloadQRImage(_ context.Context, _ string) ([]byte, error) {
	return []byte("PNGDATA"), nil
}

func (f *fakeCloudClient) WaitQRLogin(ctx context.Context, _ string, _ time.Duration) (*PassportLoginResult, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-f.waitQRCh:
		return res, nil
	}
}

func (f *fakeCloudClient) CompleteServiceLogin(_ context.Context, _ *StoredCredentials, _ string, _ int64) (string, error) {
	return "svc_token_fresh", nil
}

func (f *fakeCloudClient) RenewSession(_ context.Context, creds StoredCredentials) (StoredCredentials, error) {
	f.renewCalls.Add(1)
	if f.renewErr != nil {
		return creds, f.renewErr
	}
	creds.ServiceToken = "svc_token_renewed"
	return creds, nil
}

func (f *fakeCloudClient) checkAuth(creds StoredCredentials) error {
	if f.failFirstToken != "" && creds.ServiceToken == f.failFirstToken {
		return ErrUnauthorized
	}
	return nil
}

func (f *fakeCloudClient) GetHomes(_ context.Context, _ string, creds StoredCredentials) ([]CloudHome, error) {
	if err := f.checkAuth(creds); err != nil {
		return nil, err
	}
	return f.homes, nil
}

func (f *fakeCloudClient) GetDeviceListPage(_ context.Context, _ string, creds StoredCredentials) ([]CloudDevice, error) {
	if err := f.checkAuth(creds); err != nil {
		return nil, err
	}
	return f.devices, nil
}

func (f *fakeCloudClient) GetConsumables(_ context.Context, _ string, creds StoredCredentials, _, _ int64) ([]ConsumableItem, error) {
	if err := f.checkAuth(creds); err != nil {
		return nil, err
	}
	return nil, nil
}

func (f *fakeCloudClient) GetMIoTProps(_ context.Context, _ string, creds StoredCredentials, reqs []MIoTPropRequest) ([]MIoTPropResult, error) {
	f.propsCalls.Add(1)
	if err := f.checkAuth(creds); err != nil {
		return nil, err
	}
	f.mu.Lock()
	pErr := f.propsErr
	f.mu.Unlock()
	if pErr != nil {
		return nil, pErr
	}
	var out []MIoTPropResult
	for _, r := range reqs {
		k := fmt.Sprintf("%s:%d.%d", r.DID, r.SIID, r.PIID)
		if res, ok := f.props[k]; ok {
			out = append(out, res)
		}
	}
	return out, nil
}

func (f *fakeCloudClient) GetUserDeviceData(_ context.Context, _ string, creds StoredCredentials, did, key string, _, _ int64, _ int) ([]CloudDataPoint, error) {
	f.eventsCalls.Add(1)
	if err := f.checkAuth(creds); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.eventsErr != nil {
		return nil, f.eventsErr
	}
	k := did + "|" + key
	pages := f.eventPages[k]
	idx := f.eventPageCursor[k]
	if idx >= len(pages) {
		return nil, nil
	}
	f.eventPageCursor[k] = idx + 1
	return pages[idx], nil
}

func (f *fakeCloudClient) GetUserStatistics(_ context.Context, _ string, creds StoredCredentials, did, dataType, key string, _, _ int64, _ int) ([]CloudStatPoint, error) {
	f.statsCalls.Add(1)
	if err := f.checkAuth(creds); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statsErr != nil {
		return nil, f.statsErr
	}
	k := did + "|" + dataType + "|" + key
	pages := f.statsPages[k]
	idx := f.statPageCursor[k]
	if idx >= len(pages) {
		return nil, nil
	}
	f.statPageCursor[k] = idx + 1
	return pages[idx], nil
}

func (f *fakeCloudClient) FetchMIoTSpec(_ context.Context, specType string) (*MIoTSpecDoc, error) {
	return f.specs[specType], nil
}

func (f *fakeCloudClient) FetchProductIconURL(_ context.Context, _ string) (string, error) {
	return "", nil
}

func (f *fakeCloudClient) DownloadIcon(_ context.Context, _ string) ([]byte, string, error) {
	return nil, "", errors.New("not found")
}

// --- Protocol Primitive Tests ---

func TestProtocolPrimitives(t *testing.T) {
	if got := string(stripJSONPrefix([]byte("&&&START&&&{\"code\":0}"))); got != `{"code":0}` {
		t.Fatalf("stripJSONPrefix = %q", got)
	}
	if got := computeClientSign(123, "abc"); got != "ehDduSM16SqOGc9aZjJ7lp3PGUk=" {
		t.Fatalf("computeClientSign = %q", got)
	}
	s := base64.StdEncoding.EncodeToString([]byte("sec"))
	n := base64.StdEncoding.EncodeToString([]byte("nonce"))
	sn, err := computeSignedNonce(s, n)
	if err != nil || sn != "iSOSqEeyQWq90sjoJ3/x0/6qMFVFDeEh+styz+JWj+I=" {
		t.Fatalf("computeSignedNonce = %q, %v", sn, err)
	}
	ct, err := rc4Drop1024([]byte("key"), []byte("payload"))
	if err != nil || base64.StdEncoding.EncodeToString(ct) != "FqU0weS2dg==" {
		t.Fatalf("rc4Drop1024 enc = %q, %v", base64.StdEncoding.EncodeToString(ct), err)
	}
	pt, err := rc4Drop1024([]byte("key"), ct)
	if err != nil || !bytes.Equal(pt, []byte("payload")) {
		t.Fatalf("rc4Drop1024 dec = %q, %v", pt, err)
	}
	if sig := computeEncSignature("/home/device_list", "POST", "n", map[string]string{"data": "x", "a": "b"}); sig != "E+zQabMf3RXNSv5KX9xbo3e0G58=" {
		t.Fatalf("computeEncSignature = %q", sig)
	}

	m, err := parseRawJSONMap([]byte(`&&&START&&&{"userId":2800451590,"nonce":99}`))
	if err != nil || jsonMapString(m, "userId") != "2800451590" || jsonMapInt64(m, "nonce") != 99 {
		t.Fatalf("parseRawJSONMap numeric userId failed: %v %v", m, err)
	}
	vals := parseNumericArrayString("[108,178]")
	if len(vals) != 2 || vals[0] != 108 || vals[1] != 178 {
		t.Fatalf("parseNumericArrayString = %v", vals)
	}
}

// --- Service Lifecycle, Auto-Renew, Circuit Breaker, Offline Safety, History & Unbind Tests ---

func TestQRLoginScopedCryptoAndAutoRenew(t *testing.T) {
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x42}, 32))
	store := newMemStore()
	notifier := &fakeNotifier{}
	cloud := &fakeCloudClient{
		waitQRCh:       make(chan *PassportLoginResult, 1),
		failFirstToken: "svc_token_old",
		homes: []CloudHome{
			{ID: "1", UID: 2800451590, Name: "home", DIDs: []string{"plug1", "ra81"}},
		},
		devices: []CloudDevice{
			{DID: "plug1", Name: "米家智能插座3", Model: "cuco.plug.v3", SpecType: "spec:plug", IsOnline: true},
			{DID: "ra81", Name: "宿舍", Model: "xiaomi.router.ra81", SpecType: "spec:ra81", IsOnline: true},
		},
		specs: map[string]*MIoTSpecDoc{
			"spec:plug": {
				Type: "spec:plug",
				Properties: []MIoTSpecProperty{
					{SIID: 11, PIID: 1, PropType: "urn:miot-spec-v2:property:power-consumption:0000002F:cuco-v3:1", PropDesc: "Power Consumption", Format: "uint16", Access: []string{"read"}},
					{SIID: 11, PIID: 2, PropType: "urn:miot-spec-v2:property:electric-power:00000066:cuco-v3:1", PropDesc: "Electric Power", Format: "float", Unit: "watt", Access: []string{"read"}},
					{SIID: 12, PIID: 2, PropType: "urn:cuco-spec:property:temperature:00000002:cuco-v3:1", PropDesc: "temperature", Format: "uint8", Unit: "celsius", Access: []string{"read"}},
				},
			},
			"spec:ra81": {
				Type: "spec:ra81",
				Properties: []MIoTSpecProperty{
					{SIID: 2, PIID: 1, PropType: "urn:miot-spec-v2:property:download-speed:0000009E:xiaomi-ra81:1", PropDesc: "Download Speed", Format: "float", Access: []string{"read"}},
				},
			},
		},
		props: map[string]MIoTPropResult{
			"plug1:11.1": {DID: "plug1", SIID: 11, PIID: 1, Code: 0, Value: float64(1)},
			"plug1:11.2": {DID: "plug1", SIID: 11, PIID: 2, Code: 0, Value: float64(114)},
			"plug1:12.2": {DID: "plug1", SIID: 12, PIID: 2, Code: 0, Value: float64(41)},
			"ra81:2.1":   {DID: "ra81", SIID: 2, PIID: 1, Code: -704002000, Value: nil},
		},
		statsPages:      map[string][][]CloudStatPoint{},
		eventPages:      map[string][][]CloudDataPoint{},
		statPageCursor:  map[string]int{},
		eventPageCursor: map[string]int{},
	}

	svc := NewService(store, box, cloud, notifier, nil)
	ctx := context.Background()

	// 1. Start QR login -> deliver passport result -> wait for success.
	qrRes, err := svc.StartQRLogin(ctx, 10, StartQRLoginRequest{Country: "cn"})
	if err != nil || qrRes.SessionID == "" {
		t.Fatalf("StartQRLogin: %v", err)
	}
	cloud.waitQRCh <- &PassportLoginResult{
		UserID:    "2800451590",
		PassToken: "pt_123",
		Ssecurity: "c2Vj",
		Location:  "https://sts.api.io.mi.com/sts?d=1",
		Nonce:     42,
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, err := svc.GetQRLoginStatus(10, qrRes.SessionID)
		if err == nil && st.Status == "success" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	acc, _ := store.GetAccount(ctx, 10)
	if acc == nil || acc.Status != "active" {
		t.Fatalf("expected active bound account after QR login, got %+v", acc)
	}
	// Verify credentials are AAD-bound to user 10 (user 99 MUST fail to decrypt).
	if _, err := svc.decryptCreds(99, acc.CredentialsEnc); err == nil {
		t.Fatalf("expected cross-user AAD decrypt to fail")
	}

	// 2. Test automatic singleflight renewal when serviceToken is expired.
	oldCreds, _ := svc.decryptCreds(10, acc.CredentialsEnc)
	oldCreds.ServiceToken = "svc_token_old"
	acc.CredentialsEnc, _ = svc.encryptCreds(10, oldCreds)
	_, _ = store.UpsertAccount(ctx, *acc)

	n, err := svc.syncDeviceCatalogLocked(ctx, acc)
	if err != nil || n != 2 {
		t.Fatalf("syncDeviceCatalogLocked with auto-renew: n=%d err=%v", n, err)
	}
	if cloud.renewCalls.Load() != 1 {
		t.Fatalf("expected 1 renew call, got %d", cloud.renewCalls.Load())
	}

	// 3. Offline / code -704002000 must NOT record 0 samples.
	_, err = svc.pollAccountMetricsLocked(ctx, acc)
	if err != nil {
		t.Fatalf("pollAccountMetricsLocked: %v", err)
	}
	raSamples, _ := store.ListMetricSamples(ctx, 10, "ra81", MetricDownloadSpeedBps, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if len(raSamples) != 0 {
		t.Fatalf("expected 0 samples for rejected router property, got %d", len(raSamples))
	}
	plugSamples, _ := store.ListMetricSamples(ctx, 10, "plug1", MetricElectricPowerW, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if len(plugSamples) < 1 || len(plugSamples) > 2 {
		t.Fatalf("expected 1..2 plug power samples (initial QR poll + explicit poll), got %+v", plugSamples)
	}
	for _, s := range plugSamples {
		if s.ValueNum != 114 {
			t.Fatalf("expected plug power sample 114W, got %+v", plugSamples)
		}
	}

	// 4. Auth expiry circuit breaker + messenger notification.
	cloud.renewErr = ErrSessionExpired
	oldCreds.ServiceToken = "svc_token_old"
	acc.CredentialsEnc, _ = svc.encryptCreds(10, oldCreds)
	_, _ = store.UpsertAccount(ctx, *acc)
	if _, err := svc.pollAccountMetricsLocked(ctx, acc); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expected ErrSessionExpired, got %v", err)
	}
	accAfter, _ := store.GetAccount(ctx, 10)
	if accAfter.Status != "auth_error" {
		t.Fatalf("expected auth_error status, got %s", accAfter.Status)
	}

	// 5. Unbind keeping history vs purging history.
	if _, err := svc.UnbindAccount(ctx, 10, false); err != nil {
		t.Fatalf("UnbindAccount keep: %v", err)
	}
	accKeep, _ := svc.GetAccount(ctx, 10)
	if accKeep.Account.Bound || !accKeep.Account.HasHistory {
		t.Fatalf("expected unbound with preserved history, got %+v", accKeep.Account)
	}
	if _, err := svc.UnbindAccount(ctx, 10, true); err != nil {
		t.Fatalf("UnbindAccount purge: %v", err)
	}
	accPurged, _ := svc.GetAccount(ctx, 10)
	if accPurged.Account.Bound || accPurged.Account.HasHistory {
		t.Fatalf("expected purged account and history, got %+v", accPurged.Account)
	}
}

func TestUnlimitedHistoryImportAndHourlyP95(t *testing.T) {
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x77}, 32))
	store := newMemStore()

	// Seed 2 pages of monthly stats spanning > 3 years to verify backward pagination without 1-year limit.
	y2026 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Unix()
	y2023 := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	page1 := make([]CloudStatPoint, historyPageLimit)
	for i := 0; i < historyPageLimit; i++ {
		page1[i] = CloudStatPoint{Time: y2026 - int64(i)*86400, Values: []float64{250}}
	}
	page2 := []CloudStatPoint{
		{Time: y2023, Values: []float64{1000}}, // 10.00 kWh in 2023
	}

	// Seed raw power events in one past hour to check exact hourly P95 calculation.
	hourBase := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	powerEvents := make([]CloudDataPoint, 0, 20)
	for i := 0; i < 20; i++ {
		w := 100.0 + float64(i)*10.0 // 100..290 W
		powerEvents = append(powerEvents, CloudDataPoint{
			Time:   hourBase.Add(time.Duration(i) * time.Minute).Unix(),
			Values: []float64{w},
		})
	}

	cloud := &fakeCloudClient{
		homes:   []CloudHome{{ID: "1", UID: 1, Name: "home", DIDs: []string{"plug1"}}},
		devices: []CloudDevice{{DID: "plug1", Name: "插座3", Model: "cuco.plug.v3", SpecType: "spec:plug", IsOnline: true}},
		specs: map[string]*MIoTSpecDoc{
			"spec:plug": {
				Type: "spec:plug",
				Properties: []MIoTSpecProperty{
					{SIID: 11, PIID: 1, PropType: "urn:miot-spec-v2:property:power-consumption:0000002F:cuco-v3:1", Format: "uint16", Access: []string{"read"}},
					{SIID: 11, PIID: 2, PropType: "urn:miot-spec-v2:property:electric-power:00000066:cuco-v3:1", Format: "float", Unit: "watt", Access: []string{"read"}},
				},
			},
		},
		props: map[string]MIoTPropResult{
			"plug1:11.1": {DID: "plug1", SIID: 11, PIID: 1, Code: 0, Value: float64(1)},
			"plug1:11.2": {DID: "plug1", SIID: 11, PIID: 2, Code: 0, Value: float64(120)},
		},
		statsPages: map[string][][]CloudStatPoint{
			"plug1|stat_month_v3|11.1": {page1, page2},
		},
		eventPages: map[string][][]CloudDataPoint{
			"plug1|11.2": {powerEvents},
		},
		statPageCursor:  map[string]int{},
		eventPageCursor: map[string]int{},
	}

	svc := NewService(store, box, cloud, nil, nil)
	svc.now = func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

	ctx := context.Background()
	enc, _ := svc.encryptCreds(1, StoredCredentials{UserID: "1", PassToken: "pt", Ssecurity: "c2Vj", ServiceToken: "st", DeviceID: "DEV1"})
	_, _ = store.UpsertAccount(ctx, AccountRecord{
		UserID:              1,
		XiaomiUID:           "1",
		Country:             "cn",
		CredentialsEnc:      enc,
		PollIntervalSeconds: 120,
		RawRetentionDays:    30,
		Status:              "active",
	})

	if _, err := svc.StartHistoryImport(ctx, 1); err != nil {
		t.Fatalf("StartHistoryImport: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.GetHistoryImportStatus(1)
		if !st.Running && st.Stage == "completed" {
			break
		}
		if st.Stage == "failed" {
			t.Fatalf("history import failed: %s", st.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}

	st := svc.GetHistoryImportStatus(1)
	if st.Stage != "completed" || st.EarliestDate != "2023-01-01" {
		t.Fatalf("expected multi-year import reaching 2023-01-01, got %+v", st)
	}

	// Verify hourly P95 rollup for 2026-11-20 10:00Z was materialized accurately.
	rollups, _ := store.ListMetricRollups(ctx, 1, "plug1", MetricElectricPowerW, "hour", hourBase.Add(-time.Hour), hourBase.Add(time.Hour))
	if len(rollups) != 1 || rollups[0].P95Val == nil || *rollups[0].P95Val < 280 || *rollups[0].P95Val > 282 {
		t.Fatalf("expected hourly P95 ~280.5W, got %+v", rollups)
	}
}

func TestDownsampleRawPointsPreservesZeroAndGaps(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pts := make([]SeriesPoint, 0, 1200)
	// 500 active points (~120 W) every 5 seconds
	for i := 0; i < 500; i++ {
		v := 115.0 + float64(i%15)
		pts = append(pts, SeriesPoint{Timestamp: base.Add(time.Duration(i*5) * time.Second), Value: &v})
	}
	// Single 0 W point followed by an 8-hour silent idle period
	zero := 0.0
	zeroAt := base.Add(1 * time.Hour)
	pts = append(pts, SeriesPoint{Timestamp: zeroAt, Value: &zero})

	// 500 active points after wake-up 8 hours later
	wakeAt := base.Add(9 * time.Hour)
	for i := 0; i < 500; i++ {
		v := 130.0 + float64(i%20)
		pts = append(pts, SeriesPoint{Timestamp: wakeAt.Add(time.Duration(i*5) * time.Second), Value: &v})
	}

	out := downsampleRawPoints(pts, 200)
	if len(out) > 200 {
		t.Fatalf("expected <= 200 points, got %d", len(out))
	}
	var sawZero, sawWake bool
	for _, p := range out {
		if p.Timestamp.Equal(zeroAt) && p.Value != nil && *p.Value == 0 {
			sawZero = true
		}
		if p.Timestamp.Equal(wakeAt) {
			sawWake = true
		}
	}
	if !sawZero || !sawWake {
		t.Fatalf("expected 0 W transition and post-gap wake point to be preserved (sawZero=%v, sawWake=%v)", sawZero, sawWake)
	}
}

func TestOverviewAndConsumableOmitNilFloatFields(t *testing.T) {
	rawOverview, err := json.Marshal(OverviewResponse{})
	if err != nil {
		t.Fatalf("marshal overview: %v", err)
	}
	var ovMap map[string]any
	if err := json.Unmarshal(rawOverview, &ovMap); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	for _, key := range []string{
		"current_power_w",
		"peak_power_today_w",
		"today_energy_kwh",
		"yesterday_energy_kwh",
		"month_energy_kwh",
		"total_energy_kwh",
		"plug_temperature_c",
		"earliest_data_at",
	} {
		if _, exists := ovMap[key]; exists {
			t.Fatalf("expected %q to be omitted when nil, got JSON: %s", key, rawOverview)
		}
	}

	rawConsumable, err := json.Marshal(ConsumableItem{DID: "d1"})
	if err != nil {
		t.Fatalf("marshal consumable: %v", err)
	}
	var cMap map[string]any
	if err := json.Unmarshal(rawConsumable, &cMap); err != nil {
		t.Fatalf("unmarshal consumable: %v", err)
	}
	if _, exists := cMap["remaining_pct"]; exists {
		t.Fatalf("expected remaining_pct to be omitted when nil, got JSON: %s", rawConsumable)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	if got := parseRetryAfter("120", now); got != 120*time.Second {
		t.Fatalf("expected 120s, got %s", got)
	}
	httpDate := now.Add(90 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(httpDate, now); got != 90*time.Second {
		t.Fatalf("expected 90s from HTTP-date, got %s", got)
	}
	if got := parseRetryAfter("invalid", now); got != 0 {
		t.Fatalf("expected 0 for invalid header, got %s", got)
	}
}

func TestRunCollectJobRateLimitBackoffAndLogging(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	box, err := crypto.NewBox(bytes.Repeat([]byte{0x55}, 32))
	if err != nil {
		t.Fatalf("new box: %v", err)
	}
	cloud := &fakeCloudClient{
		propsErr: &CloudRateLimitError{RetryAfter: 10 * time.Minute},
		props: map[string]MIoTPropResult{
			"plug1:3.1": {DID: "plug1", SIID: 3, PIID: 1, Code: 0, Value: 42.5},
		},
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	svc := NewService(store, box, cloud, &fakeNotifier{}, logger)

	cur := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return cur }

	enc, err := crypto.EncryptJSON(box, crypto.UserScope(1, "mijia"), StoredCredentials{
		UserID:       "12345",
		ServiceToken: "tok",
		Ssecurity:    base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")),
	})
	if err != nil {
		t.Fatalf("encrypt creds: %v", err)
	}
	_, _ = store.UpsertAccount(ctx, AccountRecord{
		UserID:              1,
		Country:             "cn",
		Status:              "active",
		PollIntervalSeconds: 120,
		CredentialsEnc:      enc,
	})
	_ = store.UpsertDevice(ctx, DeviceRecord{
		UserID:      1,
		DID:         "plug1",
		Model:       "cuco.plug.v3",
		PollMetrics: []PollMetricConfig{{MetricKey: MetricElectricPowerW, SIID: 3, PIID: 1, Unit: "W", Scale: 1, Kind: "gauge"}},
	})

	// First run hits 429, logs warning, records error, and sets backoff.
	if err := svc.RunCollectJob(ctx); err != nil {
		t.Fatalf("first collect job: %v", err)
	}
	if got := cloud.propsCalls.Load(); got != 1 {
		t.Fatalf("expected 1 cloud props call, got %d", got)
	}
	if !strings.Contains(logBuf.String(), "rate limited") {
		t.Fatalf("expected warning log mentioning rate limited, got: %s", logBuf.String())
	}
	acc, _ := store.GetAccount(ctx, 1)
	if acc.Status != "error" || !strings.Contains(acc.LastError, "429") {
		t.Fatalf("expected error status with 429 message, got status=%q last_error=%q", acc.Status, acc.LastError)
	}

	// 3 minutes later: still within 10m Retry-After backoff, must skip cloud call.
	cur = cur.Add(3 * time.Minute)
	if err := svc.RunCollectJob(ctx); err != nil {
		t.Fatalf("second collect job: %v", err)
	}
	if got := cloud.propsCalls.Load(); got != 1 {
		t.Fatalf("expected cloud props call to be skipped during backoff, got %d", got)
	}
	res, err := svc.SyncOnVisit(ctx, 1, "Asia/Shanghai", false)
	if err != nil || !res.Skipped || res.Reason != "rate_limited" {
		t.Fatalf("expected visit sync to skip with rate_limited, got %+v err=%v", res, err)
	}

	// After backoff expires and cloud recovers, job polls again and clears error.
	cloud.mu.Lock()
	cloud.propsErr = nil
	cloud.mu.Unlock()
	cur = cur.Add(8 * time.Minute)
	if err := svc.RunCollectJob(ctx); err != nil {
		t.Fatalf("third collect job: %v", err)
	}
	if got := cloud.propsCalls.Load(); got != 2 {
		t.Fatalf("expected 2nd cloud props call after backoff, got %d", got)
	}
	acc, _ = store.GetAccount(ctx, 1)
	if acc.Status != "active" || acc.LastError != "" {
		t.Fatalf("expected active status and cleared error after recovery, got status=%q last_error=%q", acc.Status, acc.LastError)
	}
}

func TestSyncRecentStatsAndEventsShortCircuitOn429(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	box, err := crypto.NewBox(bytes.Repeat([]byte{0x66}, 32))
	if err != nil {
		t.Fatalf("new box: %v", err)
	}
	cloud := &fakeCloudClient{
		statsErr:  &CloudRateLimitError{RetryAfter: 10 * time.Minute},
		eventsErr: &CloudRateLimitError{RetryAfter: 10 * time.Minute},
	}
	svc := NewService(store, box, cloud, &fakeNotifier{}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	enc, _ := crypto.EncryptJSON(box, crypto.UserScope(1, "mijia"), StoredCredentials{
		UserID:       "12345",
		ServiceToken: "tok",
		Ssecurity:    base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")),
	})
	acc, _ := store.UpsertAccount(ctx, AccountRecord{
		UserID:         1,
		Country:        "cn",
		Status:         "active",
		CredentialsEnc: enc,
	})
	// Two energy-capable devices -> multiple stat windows & event specs.
	for _, did := range []string{"plug1", "plug2"} {
		_ = store.UpsertDevice(ctx, DeviceRecord{
			UserID:   1,
			DID:      did,
			Model:    "cuco.plug.v3",
			SpecType: "urn:miot-spec-v2:device:outlet:0000A002:cuco-v3:1",
			LatestProperties: []DevicePropertyValue{
				{SIID: 11, PIID: 1, ServiceType: "urn:miot-spec-v2:service:power-consumption:0000780E:cuco-v3:1", PropType: "urn:miot-spec-v2:property:power-consumption:0000002F:cuco-v3:1"},
			},
		})
	}

	if _, err := svc.syncRecentStatisticsLocked(ctx, acc, "Asia/Shanghai"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited from syncRecentStatisticsLocked, got %v", err)
	}
	if got := cloud.statsCalls.Load(); got != 1 {
		t.Fatalf("expected stats sync to short-circuit after 1 call on 429, got %d", got)
	}

	if _, err := svc.syncCloudEventsLocked(ctx, acc, time.Hour); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited from syncCloudEventsLocked, got %v", err)
	}
	if got := cloud.eventsCalls.Load(); got != 1 {
		t.Fatalf("expected event sync to short-circuit after 1 call on 429, got %d", got)
	}
}

func TestRunDailySyncAndArchiveJobRateLimitBackoff(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	box, err := crypto.NewBox(bytes.Repeat([]byte{0x67}, 32))
	if err != nil {
		t.Fatalf("new box: %v", err)
	}
	cloud := &fakeCloudClient{
		statsErr: &CloudRateLimitError{RetryAfter: 15 * time.Minute},
		homes:    []CloudHome{{ID: "1", UID: 1, Name: "home", DIDs: []string{"plug1"}}},
		devices: []CloudDevice{
			{DID: "plug1", Name: "Plug 1", Model: "cuco.plug.v3", SpecType: "spec:plug", IsOnline: true},
		},
		specs: map[string]*MIoTSpecDoc{
			"spec:plug": {
				Type: "spec:plug",
				Properties: []MIoTSpecProperty{
					{SIID: 11, PIID: 1, ServiceType: "urn:miot-spec-v2:service:power-consumption:0000780E:cuco-v3:1", PropType: "urn:miot-spec-v2:property:power-consumption:0000002F:cuco-v3:1", Format: "uint16", Access: []string{"read"}},
				},
			},
		},
		props: map[string]MIoTPropResult{
			"plug1:11.1": {DID: "plug1", SIID: 11, PIID: 1, Code: 0, Value: float64(1)},
		},
	}

	var logBuf bytes.Buffer
	svc := NewService(store, box, cloud, &fakeNotifier{}, slog.New(slog.NewTextHandler(&logBuf, nil)))
	cur := time.Date(2026, 12, 19, 3, 15, 0, 0, time.UTC)
	svc.now = func() time.Time { return cur }

	enc, _ := crypto.EncryptJSON(box, crypto.UserScope(1, "mijia"), StoredCredentials{
		UserID:       "12345",
		ServiceToken: "tok",
		Ssecurity:    base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")),
	})
	_, _ = store.UpsertAccount(ctx, AccountRecord{
		UserID:         1,
		Country:        "cn",
		Status:         "active",
		CredentialsEnc: enc,
	})
	_ = store.UpsertDevice(ctx, DeviceRecord{
		UserID:   1,
		DID:      "plug1",
		Name:     "Plug 1",
		Model:    "cuco.plug.v3",
		SpecType: "spec:plug",
		LatestProperties: []DevicePropertyValue{
			{SIID: 11, PIID: 1, ServiceType: "urn:miot-spec-v2:service:power-consumption:0000780E:cuco-v3:1", PropType: "urn:miot-spec-v2:property:power-consumption:0000002F:cuco-v3:1"},
		},
	})
	// Seed a raw sample from the previous hour to verify local rollup still runs during 429.
	_ = store.UpsertMetricSamples(ctx, []SampleRecord{
		{UserID: 1, DID: "plug1", MetricKey: MetricElectricPowerW, SampledAt: cur.Add(-2 * time.Hour), ValueNum: 120, Source: "poll"},
	})

	if err := svc.RunDailySyncAndArchiveJob(ctx); err != nil {
		t.Fatalf("first daily sync: %v", err)
	}
	if got := cloud.statsCalls.Load(); got != 1 {
		t.Fatalf("expected 1 stats call before short-circuit, got %d", got)
	}
	if !strings.Contains(logBuf.String(), "daily statistics sync rate limited") {
		t.Fatalf("expected rate-limit warning log, got: %s", logBuf.String())
	}
	acc, _ := store.GetAccount(ctx, 1)
	if acc.Status != "error" || !strings.Contains(acc.LastError, "429") {
		t.Fatalf("expected error status with 429 message, got status=%q last_error=%q", acc.Status, acc.LastError)
	}
	if acc.LastStatSyncAt != nil {
		t.Fatalf("expected LastStatSyncAt to stay nil on 429, got %v", acc.LastStatSyncAt)
	}
	// Verify local archiving still happened even when cloud statistics hit 429.
	rollups, _ := store.ListAllMetricRollups(ctx, 1, "plug1", MetricElectricPowerW, "hour")
	if len(rollups) != 1 {
		t.Fatalf("expected local hourly rollup to still run during 429, got %d rollups", len(rollups))
	}

	// Re-run inside 15m backoff window: cloud stats call must be skipped.
	cur = cur.Add(5 * time.Minute)
	if err := svc.RunDailySyncAndArchiveJob(ctx); err != nil {
		t.Fatalf("second daily sync: %v", err)
	}
	if got := cloud.statsCalls.Load(); got != 1 {
		t.Fatalf("expected cloud stats call to be skipped during backoff, got %d", got)
	}

	// Advance past backoff and clear cloud error: daily sync recovers cleanly.
	cloud.mu.Lock()
	cloud.statsErr = nil
	cloud.mu.Unlock()
	cur = cur.Add(12 * time.Minute)
	if err := svc.RunDailySyncAndArchiveJob(ctx); err != nil {
		t.Fatalf("third daily sync: %v", err)
	}
	if got := cloud.statsCalls.Load(); got <= 1 {
		t.Fatalf("expected stats sync to resume after backoff, got %d calls", got)
	}
	acc, _ = store.GetAccount(ctx, 1)
	if acc.Status != "active" || acc.LastError != "" || acc.LastStatSyncAt == nil {
		t.Fatalf("expected recovered account state, got status=%q last_error=%q last_stat_sync_at=%v", acc.Status, acc.LastError, acc.LastStatSyncAt)
	}
}

func TestHistoryImportFailsFastOn429(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	box, err := crypto.NewBox(bytes.Repeat([]byte{0x68}, 32))
	if err != nil {
		t.Fatalf("new box: %v", err)
	}
	cloud := &fakeCloudClient{
		statsErr: &CloudRateLimitError{RetryAfter: 10 * time.Minute},
		homes:    []CloudHome{{ID: "1", UID: 1, Name: "home", DIDs: []string{"plug1"}}},
		devices: []CloudDevice{
			{DID: "plug1", Name: "Plug 1", Model: "cuco.plug.v3", SpecType: "spec:plug", IsOnline: true},
		},
		specs: map[string]*MIoTSpecDoc{
			"spec:plug": {
				Type: "spec:plug",
				Properties: []MIoTSpecProperty{
					{SIID: 11, PIID: 1, ServiceType: "urn:miot-spec-v2:service:power-consumption:0000780E:cuco-v3:1", PropType: "urn:miot-spec-v2:property:power-consumption:0000002F:cuco-v3:1", Format: "uint16", Access: []string{"read"}},
				},
			},
		},
		props: map[string]MIoTPropResult{
			"plug1:11.1": {DID: "plug1", SIID: 11, PIID: 1, Code: 0, Value: float64(1)},
		},
	}

	var logBuf bytes.Buffer
	svc := NewService(store, box, cloud, &fakeNotifier{}, slog.New(slog.NewTextHandler(&logBuf, nil)))
	enc, _ := crypto.EncryptJSON(box, crypto.UserScope(1, "mijia"), StoredCredentials{
		UserID:       "12345",
		ServiceToken: "tok",
		Ssecurity:    base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")),
	})
	_, _ = store.UpsertAccount(ctx, AccountRecord{
		UserID:         1,
		Country:        "cn",
		Status:         "active",
		CredentialsEnc: enc,
	})

	if _, err := svc.StartHistoryImport(ctx, 1); err != nil {
		t.Fatalf("start history import: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.GetHistoryImportStatus(1)
		if !st.Running && st.Stage != "idle" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	st := svc.GetHistoryImportStatus(1)
	if st.Stage != "failed" || !strings.Contains(st.Error, "429") {
		t.Fatalf("expected history import to fail with 429, got stage=%q err=%q", st.Stage, st.Error)
	}
	if got := cloud.statsCalls.Load(); got != 1 {
		t.Fatalf("expected history import to stop after 1 stats call on 429, got %d", got)
	}
	acc, _ := store.GetAccount(ctx, 1)
	if acc.Status != "error" || !strings.Contains(acc.LastError, "429") {
		t.Fatalf("expected account marked error with 429, got status=%q last_error=%q", acc.Status, acc.LastError)
	}
}

func TestMihomeUserAgentAndRateLimitBodyParsing(t *testing.T) {
	ua := mihomeUserAgentFor("ABCDEF0123456789")
	if ua == "APP/com.xiaomi.mihome APPV/10.5.201" {
		t.Fatalf("must not use bare blocked user agent: %q", ua)
	}
	if !strings.HasPrefix(ua, "Android-") || !strings.Contains(ua, "ABCDEF0123456789") || !strings.Contains(ua, "APP/com.xiaomi.mihome APPV/") {
		t.Fatalf("unexpected formatted user agent: %q", ua)
	}

	raw := []byte(`{"code":-127, "message":"client withdraw","result":{"wait_second":30,"toast_message":"","current_nice":0,"current_thresh":0}}`)
	rl := parseCloudRateLimitError("/v2/homeroom/gethome", "", raw, time.Now())
	if rl.Code != -127 || rl.Message != "client withdraw" || rl.RetryAfter != 30*time.Second || rl.URI != "/v2/homeroom/gethome" {
		t.Fatalf("unexpected parsed rate limit error: %+v", rl)
	}
	if !strings.Contains(rl.Error(), "client withdraw") || !strings.Contains(rl.Error(), "/v2/homeroom/gethome") {
		t.Fatalf("expected informative error string, got %q", rl.Error())
	}

	// Ensure short server wait_second (30s) does not undercut exponential backoff (5m).
	svc := NewService(newMemStore(), nil, &fakeCloudClient{}, &fakeNotifier{}, nil)
	wait := svc.recordRateLimit(42, rl)
	if wait != cloudRateLimitBaseBackoff {
		t.Fatalf("expected floor backoff %s for short wait_second, got %s", cloudRateLimitBaseBackoff, wait)
	}
	// Longer server Retry-After (15m) should still be respected.
	waitLong := svc.recordRateLimit(43, &CloudRateLimitError{RetryAfter: 15 * time.Minute})
	if waitLong != 15*time.Minute {
		t.Fatalf("expected server Retry-After 15m, got %s", waitLong)
	}
}
