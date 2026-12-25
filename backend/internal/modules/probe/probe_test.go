package probe

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
)

// --- In-memory test double for Store ---

type memStore struct {
	mu      sync.Mutex
	nodes   map[nodeKey]NodeRecord
	samples map[string]MetricSampleRecord
	hourly  map[string]MetricHourlyRecord
}

func newMemStore() *memStore {
	return &memStore{
		nodes:   make(map[nodeKey]NodeRecord),
		samples: make(map[string]MetricSampleRecord),
		hourly:  make(map[string]MetricHourlyRecord),
	}
}

func sampleKey(uid int64, nodeID string, ts time.Time) string {
	return nodeID + "|" + ts.UTC().Format(time.RFC3339Nano) + "|" + string(rune(uid))
}

func (m *memStore) ListNodesByUser(_ context.Context, userID int64) ([]NodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NodeRecord
	for k, v := range m.nodes {
		if k.UserID == userID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].NodeID < out[j].NodeID
	})
	return out, nil
}

func (m *memStore) GetNode(_ context.Context, userID int64, nodeID string) (*NodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.nodes[nodeKey{UserID: userID, NodeID: nodeID}]
	if !ok {
		return nil, ErrNotFound
	}
	cp := rec
	return &cp, nil
}

func (m *memStore) CountNodesByUser(_ context.Context, userID int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k := range m.nodes {
		if k.UserID == userID {
			n++
		}
	}
	return n, nil
}

func (m *memStore) InsertNode(_ context.Context, rec NodeRecord) (*NodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec.CreatedAt = now
	rec.UpdatedAt = now
	m.nodes[nodeKey{UserID: rec.UserID, NodeID: rec.NodeID}] = rec
	cp := rec
	return &cp, nil
}

func (m *memStore) UpsertNodeOnReport(_ context.Context, rec NodeRecord) (*NodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := nodeKey{UserID: rec.UserID, NodeID: rec.NodeID}
	if old, ok := m.nodes[k]; ok {
		rec.Name = old.Name
		rec.SortOrder = old.SortOrder
		rec.CustomRegion = old.CustomRegion
		rec.GeoIPResolved = old.GeoIPResolved
		rec.GeoRegion = old.GeoRegion
		rec.GeoASN = old.GeoASN
		rec.GeoUpdatedAt = old.GeoUpdatedAt
		rec.TrafficResetAt = old.TrafficResetAt
		rec.HasTempSensor = old.HasTempSensor || rec.HasTempSensor
		rec.HasPowerSensor = old.HasPowerSensor || rec.HasPowerSensor
		rec.HasDiskIO = old.HasDiskIO || rec.HasDiskIO
		rec.CreatedAt = old.CreatedAt
	} else {
		rec.CreatedAt = time.Now().UTC()
	}
	rec.UpdatedAt = time.Now().UTC()
	m.nodes[k] = rec
	cp := rec
	return &cp, nil
}

func (m *memStore) FlushNodeRuntimeState(_ context.Context, st FlushNodeState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := nodeKey{UserID: st.UserID, NodeID: st.NodeID}
	if rec, ok := m.nodes[k]; ok {
		rec.DiskTotalBytes = st.DiskTotalBytes
		rec.DiskUsedBytes = st.DiskUsedBytes
		rec.PhysicalDisks = st.PhysicalDisks
		rec.LastBootID = st.LastBootID
		rec.LastBootRxBytes = st.LastBootRxBytes
		rec.LastBootTxBytes = st.LastBootTxBytes
		rec.TotalRxBytes = st.TotalRxBytes
		rec.TotalTxBytes = st.TotalTxBytes
		rec.HasTempSensor = rec.HasTempSensor || st.HasTempSensor
		rec.HasPowerSensor = rec.HasPowerSensor || st.HasPowerSensor
		rec.HasDiskIO = rec.HasDiskIO || st.HasDiskIO
		ts := st.LastSeenAt
		rec.LastSeenAt = &ts
		m.nodes[k] = rec
	}
	return nil
}

func (m *memStore) UpdateNodeGeo(_ context.Context, userID int64, nodeID, resolvedIP, cc, region, asn string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := nodeKey{UserID: userID, NodeID: nodeID}
	if rec, ok := m.nodes[k]; ok {
		rec.GeoIPResolved = resolvedIP
		rec.GeoCountryCode = cc
		rec.GeoRegion = region
		rec.GeoASN = asn
		now := time.Now().UTC()
		rec.GeoUpdatedAt = &now
		m.nodes[k] = rec
	}
	return nil
}

func (m *memStore) UpdateNodeMeta(_ context.Context, userID int64, nodeID, name string, sortOrder int, customRegion string) (*NodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := nodeKey{UserID: userID, NodeID: nodeID}
	rec, ok := m.nodes[k]
	if !ok {
		return nil, ErrNotFound
	}
	rec.Name = name
	rec.SortOrder = sortOrder
	rec.CustomRegion = customRegion
	m.nodes[k] = rec
	cp := rec
	return &cp, nil
}

func (m *memStore) SetNodeTraffic(_ context.Context, userID int64, nodeID string, totalRx, totalTx int64, resetAt time.Time) (*NodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := nodeKey{UserID: userID, NodeID: nodeID}
	rec, ok := m.nodes[k]
	if !ok {
		return nil, ErrNotFound
	}
	rec.TotalRxBytes = totalRx
	rec.TotalTxBytes = totalTx
	ts := resetAt
	rec.TrafficResetAt = &ts
	m.nodes[k] = rec
	cp := rec
	return &cp, nil
}

func (m *memStore) ReorderNodes(_ context.Context, userID int64, nodeIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for idx, id := range nodeIDs {
		k := nodeKey{UserID: userID, NodeID: id}
		if rec, ok := m.nodes[k]; ok {
			rec.SortOrder = idx
			m.nodes[k] = rec
		}
	}
	return nil
}

func (m *memStore) DeleteNode(_ context.Context, userID int64, nodeID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := nodeKey{UserID: userID, NodeID: nodeID}
	if _, ok := m.nodes[k]; !ok {
		return false, nil
	}
	delete(m.nodes, k)
	for sk, s := range m.samples {
		if s.UserID == userID && s.NodeID == nodeID {
			delete(m.samples, sk)
		}
	}
	for hk, h := range m.hourly {
		if h.UserID == userID && h.NodeID == nodeID {
			delete(m.hourly, hk)
		}
	}
	return true, nil
}

func (m *memStore) UpsertMetricSample(_ context.Context, rec MetricSampleRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.samples[sampleKey(rec.UserID, rec.NodeID, rec.BucketAt)] = rec
	return nil
}

func (m *memStore) ListMetricSamples(_ context.Context, userID int64, nodeID string, start, end time.Time) ([]MetricSampleRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MetricSampleRecord
	for _, s := range m.samples {
		if s.UserID == userID && s.NodeID == nodeID && !s.BucketAt.Before(start) && !s.BucketAt.After(end) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BucketAt.Before(out[j].BucketAt) })
	return out, nil
}

func (m *memStore) ListSamplesForRollup(_ context.Context, start, end time.Time) ([]MetricSampleRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MetricSampleRecord
	for _, s := range m.samples {
		if !s.BucketAt.Before(start) && s.BucketAt.Before(end) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BucketAt.Before(out[j].BucketAt) })
	return out, nil
}

func (m *memStore) PurgeExpiredSamples(_ context.Context, cutoff time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k, s := range m.samples {
		if s.BucketAt.Before(cutoff) {
			delete(m.samples, k)
			n++
		}
	}
	return n, nil
}

func (m *memStore) UpsertMetricHourly(_ context.Context, rec MetricHourlyRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hourly[sampleKey(rec.UserID, rec.NodeID, rec.BucketAt)] = rec
	return nil
}

func (m *memStore) ListMetricHourly(_ context.Context, userID int64, nodeID string, start, end time.Time) ([]MetricHourlyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MetricHourlyRecord
	for _, h := range m.hourly {
		if h.UserID == userID && h.NodeID == nodeID && !h.BucketAt.Before(start) && !h.BucketAt.After(end) {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BucketAt.Before(out[j].BucketAt) })
	return out, nil
}

func (m *memStore) ListAllMetricHourly(_ context.Context, userID int64, nodeID string) ([]MetricHourlyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MetricHourlyRecord
	for _, h := range m.hourly {
		if h.UserID == userID && h.NodeID == nodeID {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BucketAt.Before(out[j].BucketAt) })
	return out, nil
}

type mockGeoResolver struct {
	mu    sync.Mutex
	calls int
	res   GeoResult
}

func (g *mockGeoResolver) Lookup(_ context.Context, _ string) (GeoResult, error) {
	g.mu.Lock()
	g.calls++
	res := g.res
	g.mu.Unlock()
	return res, nil
}

func (g *mockGeoResolver) Calls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

// --- Tests ---

type testClock struct {
	mu  sync.Mutex
	cur time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.cur = c.cur.Add(d)
	c.mu.Unlock()
}

func TestBootIDTrafficPersistenceAndCalibration(t *testing.T) {
	store := newMemStore()
	geo := &mockGeoResolver{res: GeoResult{Region: "中国香港", ASN: "AS13335 Cloudflare"}}
	svc := NewService(store, geo, nil)

	clk := &testClock{cur: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)}
	svc.nowFn = clk.Now

	ctx := auth.WithUser(context.Background(), &auth.User{ID: 1, Timezone: "Asia/Shanghai"})

	// 1. First heartbeat on boot-A with 1000 rx / 500 tx
	_, err := svc.Report(ctx, 1, "hk-1", true, "1.2.3.4", ReportRequest{
		System:  &ReportSystem{Hostname: "hk-vps", CPUCores: 2, MemTotalBytes: 2048},
		Memory:  ReportMemory{TotalBytes: 2048, UsedBytes: 512},
		Disk:    ReportDisk{TotalBytes: 10000, UsedBytes: 3000},
		Network: ReportNetwork{BootID: "boot-A", BootRxBytes: 1000, BootTxBytes: 500, RxBps: 100, TxBps: 50},
	})
	if err != nil {
		t.Fatalf("first report failed: %v", err)
	}

	// 2. Second heartbeat on same boot-A (+300 rx, +200 tx)
	clk.Advance(3 * time.Second)
	_, err = svc.Report(ctx, 1, "hk-1", true, "1.2.3.4", ReportRequest{
		Memory:  ReportMemory{TotalBytes: 2048, UsedBytes: 600},
		Disk:    ReportDisk{TotalBytes: 10000, UsedBytes: 3000},
		Network: ReportNetwork{BootID: "boot-A", BootRxBytes: 1300, BootTxBytes: 700, RxBps: 100, TxBps: 66},
	})
	if err != nil {
		t.Fatalf("second report failed: %v", err)
	}
	detail, err := svc.GetNodeDetail(ctx, 1, "hk-1", false)
	if err != nil {
		t.Fatalf("detail failed: %v", err)
	}
	if detail.Node.Stats.TotalRxBytes != 1300 || detail.Node.Stats.TotalTxBytes != 700 {
		t.Fatalf("expected 1300/700, got %d/%d", detail.Node.Stats.TotalRxBytes, detail.Node.Stats.TotalTxBytes)
	}

	// 3. Simulate host reboot -> new boot-B counter starts at 200 rx / 100 tx
	clk.Advance(30 * time.Second)
	_, err = svc.Report(ctx, 1, "hk-1", true, "1.2.3.4", ReportRequest{
		Memory:  ReportMemory{TotalBytes: 2048, UsedBytes: 500},
		Disk:    ReportDisk{TotalBytes: 10000, UsedBytes: 3000},
		Network: ReportNetwork{BootID: "boot-B", BootRxBytes: 200, BootTxBytes: 100},
	})
	if err != nil {
		t.Fatalf("reboot report failed: %v", err)
	}
	detail, _ = svc.GetNodeDetail(ctx, 1, "hk-1", false)
	if detail.Node.Stats.TotalRxBytes != 1500 || detail.Node.Stats.TotalTxBytes != 800 {
		t.Fatalf("after reboot expected 1500/800, got %d/%d", detail.Node.Stats.TotalRxBytes, detail.Node.Stats.TotalTxBytes)
	}

	// 4. Simulate server restart (flush + create fresh Service with empty memory hub!)
	svc.Flush(ctx, true)
	svc2 := NewService(store, geo, nil)
	svc2.nowFn = clk.Now

	// Host still on boot-B, kernel counter grew to 600 rx / 300 tx during server downtime (+400/+200)
	clk.Advance(15 * time.Second)
	_, err = svc2.Report(ctx, 1, "hk-1", true, "1.2.3.4", ReportRequest{
		Memory:  ReportMemory{TotalBytes: 2048, UsedBytes: 550},
		Disk:    ReportDisk{TotalBytes: 10000, UsedBytes: 3000},
		Network: ReportNetwork{BootID: "boot-B", BootRxBytes: 600, BootTxBytes: 300},
	})
	if err != nil {
		t.Fatalf("post-server-restart report failed: %v", err)
	}
	detail, _ = svc2.GetNodeDetail(ctx, 1, "hk-1", false)
	if detail.Node.Stats.TotalRxBytes != 1900 || detail.Node.Stats.TotalTxBytes != 1000 {
		t.Fatalf("after server restart expected 1900/1000, got %d/%d", detail.Node.Stats.TotalRxBytes, detail.Node.Stats.TotalTxBytes)
	}

	// 5. Manual traffic reset to 0 while host stays on boot-B (kernel counter at 600/300)
	_, err = svc2.SetTraffic(ctx, 1, "hk-1", SetTrafficInput{TotalRxBytes: 0, TotalTxBytes: 0})
	if err != nil {
		t.Fatalf("reset traffic failed: %v", err)
	}
	// Next heartbeat on boot-B with counter 650/320 must ONLY add +50/+20, NOT +650/+320!
	clk.Advance(3 * time.Second)
	_, err = svc2.Report(ctx, 1, "hk-1", true, "1.2.3.4", ReportRequest{
		Memory:  ReportMemory{TotalBytes: 2048, UsedBytes: 550},
		Disk:    ReportDisk{TotalBytes: 10000, UsedBytes: 3000},
		Network: ReportNetwork{BootID: "boot-B", BootRxBytes: 650, BootTxBytes: 320},
	})
	if err != nil {
		t.Fatalf("post-reset report failed: %v", err)
	}
	detail, _ = svc2.GetNodeDetail(ctx, 1, "hk-1", false)
	if detail.Node.Stats.TotalRxBytes != 50 || detail.Node.Stats.TotalTxBytes != 20 {
		t.Fatalf("after reset expected 50/20, got %d/%d", detail.Node.Stats.TotalRxBytes, detail.Node.Stats.TotalTxBytes)
	}
}

func TestIPMaskingRevealAndPermissions(t *testing.T) {
	store := newMemStore()
	geo := &mockGeoResolver{res: GeoResult{Region: "日本 · Tokyo", ASN: "AS20473 Vultr"}}
	svc := NewService(store, geo, nil)
	h := NewHandler(svc, 1<<20, nil)

	r := chi.NewRouter()
	h.RegisterRoutes(r)

	// Report via wildcard API Key using gzip body
	payload, _ := json.Marshal(ReportRequest{
		System: &ReportSystem{Hostname: "jp-edge", CPUCores: 4, MemTotalBytes: 4096},
		Endpoints: &ReportEndpoints{
			PublicIPv4: "45.76.12.34",
			PublicIPv6: "2001:19f0:7001:1234::56",
		},
		Memory:  ReportMemory{TotalBytes: 4096, UsedBytes: 1024},
		Disk:    ReportDisk{TotalBytes: 50000, UsedBytes: 12000},
		Network: ReportNetwork{BootID: "b1", BootRxBytes: 100, BootTxBytes: 50},
	})
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(payload)
	_ = gw.Close()

	req := httptest.NewRequest(http.MethodPost, "/nodes/jp-1/report", &gzBuf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
		User: &auth.User{ID: 7},
		Kind: auth.PrincipalAPIKey,
		Policies: []auth.PolicyRule{
			{Permission: PermissionReport, Resources: []string{"*"}},
		},
	}))
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on gzip report, got %d: %s", rr.Code, rr.Body.String())
	}

	// API Key with probe:read can read detail (masked IP) but gets 403 on ?reveal_ip=true
	readPrincipal := &auth.Principal{
		User: &auth.User{ID: 7},
		Kind: auth.PrincipalAPIKey,
		Policies: []auth.PolicyRule{
			{Permission: PermissionRead, Resources: []string{"*"}},
		},
	}

	reqMask := httptest.NewRequest(http.MethodGet, "/nodes/jp-1", nil)
	reqMask = reqMask.WithContext(auth.WithPrincipal(reqMask.Context(), readPrincipal))
	rrMask := httptest.NewRecorder()
	r.ServeHTTP(rrMask, reqMask)
	if rrMask.Code != http.StatusOK {
		t.Fatalf("expected 200 on masked detail, got %d", rrMask.Code)
	}
	var detailResp NodeDetailResponse
	_ = json.Unmarshal(rrMask.Body.Bytes(), &detailResp)
	if detailResp.Node.PublicIPv4 != "" || detailResp.Node.Location.IPv4Masked != "45.76.*.*" {
		t.Fatalf("expected masked ipv4 45.76.*.* and empty plaintext, got plain=%q masked=%q", detailResp.Node.PublicIPv4, detailResp.Node.Location.IPv4Masked)
	}

	reqRevealKey := httptest.NewRequest(http.MethodGet, "/nodes/jp-1?reveal_ip=true", nil)
	reqRevealKey = reqRevealKey.WithContext(auth.WithPrincipal(reqRevealKey.Context(), readPrincipal))
	rrRevealKey := httptest.NewRecorder()
	r.ServeHTTP(rrRevealKey, reqRevealKey)
	if rrRevealKey.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for reveal_ip via API key, got %d", rrRevealKey.Code)
	}

	// Browser OIDC session CAN reveal plaintext IP
	reqRevealSess := httptest.NewRequest(http.MethodGet, "/nodes/jp-1?reveal_ip=true", nil)
	reqRevealSess = reqRevealSess.WithContext(auth.WithUser(reqRevealSess.Context(), &auth.User{ID: 7}))
	rrRevealSess := httptest.NewRecorder()
	r.ServeHTTP(rrRevealSess, reqRevealSess)
	if rrRevealSess.Code != http.StatusOK {
		t.Fatalf("expected 200 for reveal_ip via session, got %d", rrRevealSess.Code)
	}
	var plainResp NodeDetailResponse
	_ = json.Unmarshal(rrRevealSess.Body.Bytes(), &plainResp)
	if plainResp.Node.PublicIPv4 != "45.76.12.34" || plainResp.Node.PublicIPv6 != "2001:19f0:7001:1234::56" {
		t.Fatalf("expected plaintext IPs, got v4=%q v6=%q", plainResp.Node.PublicIPv4, plainResp.Node.PublicIPv6)
	}

	// Another user (ID 99) cannot see user 7's node
	reqOther := httptest.NewRequest(http.MethodGet, "/nodes/jp-1", nil)
	reqOther = reqOther.WithContext(auth.WithUser(reqOther.Context(), &auth.User{ID: 99}))
	rrOther := httptest.NewRecorder()
	r.ServeHTTP(rrOther, reqOther)
	if rrOther.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-user access, got %d", rrOther.Code)
	}
}

func TestHistoryRollupAndStitching(t *testing.T) {
	store := newMemStore()
	svc := NewService(store, &mockGeoResolver{}, nil)

	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	cur := base
	svc.nowFn = func() time.Time { return cur }
	ctx := auth.WithUser(context.Background(), &auth.User{ID: 2, Timezone: "Asia/Shanghai"})

	temp := 45.5
	pwr := 28.0
	for i := 0; i < 3; i++ {
		cur = base.Add(time.Duration(i) * time.Minute)
		_, err := svc.Report(ctx, 2, "nas-1", true, "192.168.1.5", ReportRequest{
			CPU:     ReportCPU{UsagePct: float64(10 + i*10), Load1: 0.5},
			Memory:  ReportMemory{TotalBytes: 8192, UsedBytes: 2048},
			Disk:    ReportDisk{TotalBytes: 100000, UsedBytes: 40000},
			Network: ReportNetwork{BootID: "nas-boot", BootRxBytes: int64(1000 + i*500), BootTxBytes: int64(200 + i*100), RxBps: 500, TxBps: 100},
			Sensors: &SensorSnapshot{
				CPUTempC:    &temp,
				PowerTotalW: &pwr,
				Temps:       []SensorTempReading{{Key: "cpu_pkg", Label: "CPU", ValueC: temp}},
				Powers:      []SensorPowerReading{{Key: "cpu_rapl", Label: "CPU", ValueW: pwr}},
			},
		})
		if err != nil {
			t.Fatalf("report %d failed: %v", i, err)
		}
	}

	// Flush all minute buckets & run hourly rollup
	cur = base.Add(5 * time.Minute)
	svc.Flush(ctx, true)
	if err := svc.RollupAndPurge(ctx); err != nil {
		t.Fatalf("rollup failed: %v", err)
	}

	// Query 24h (minute granularity)
	hist24h, err := svc.GetNodeHistory(ctx, 2, "nas-1", HistoryQuery{Range: "24h"})
	if err != nil {
		t.Fatalf("history 24h failed: %v", err)
	}
	if hist24h.Granularity != "minute" || len(hist24h.Points) != 3 {
		t.Fatalf("expected 3 minute points, got gran=%s len=%d", hist24h.Granularity, len(hist24h.Points))
	}
	if hist24h.Totals.RxBytesDelta != 1000 || hist24h.Totals.TxBytesDelta != 200 {
		t.Fatalf("expected traffic delta 1000/200, got %d/%d", hist24h.Totals.RxBytesDelta, hist24h.Totals.TxBytesDelta)
	}
	if len(hist24h.SensorKeys.Temps) != 1 || hist24h.SensorKeys.Temps[0] != "cpu_pkg" {
		t.Fatalf("unexpected temp sensor keys: %+v", hist24h.SensorKeys.Temps)
	}

	// Query 30d (hour granularity)
	hist30d, err := svc.GetNodeHistory(ctx, 2, "nas-1", HistoryQuery{Range: "30d"})
	if err != nil {
		t.Fatalf("history 30d failed: %v", err)
	}
	if hist30d.Granularity != "hour" || len(hist30d.Points) != 1 {
		t.Fatalf("expected 1 hourly point, got gran=%s len=%d", hist30d.Granularity, len(hist30d.Points))
	}
	if hist30d.Points[0].NetRxBytesDelta != 1000 {
		t.Fatalf("expected hourly rx delta 1000, got %d", hist30d.Points[0].NetRxBytesDelta)
	}
}

func TestAutoGeneratedNodeIDAndResourceNameMapping(t *testing.T) {
	store := newMemStore()
	svc := NewService(store, &mockGeoResolver{}, nil)
	ctx := auth.WithUser(context.Background(), &auth.User{ID: 5})

	created, err := svc.CreateNode(ctx, 5, CreateNodeInput{
		Name:         "香港主力机",
		CustomRegion: "香港 BGP",
	})
	if err != nil {
		t.Fatalf("create node failed: %v", err)
	}
	if created.Node.NodeID == "" || !nodeIDPattern.MatchString(created.Node.NodeID) {
		t.Fatalf("expected valid auto-generated node_id, got %q", created.Node.NodeID)
	}
	if created.Node.Name != "香港主力机" || created.Node.Location.Region != "香港 BGP" {
		t.Fatalf("unexpected node fields: %+v", created.Node)
	}

	opts, err := svc.ListResourceOptions(ctx, 5)
	if err != nil {
		t.Fatalf("list resource options failed: %v", err)
	}
	if len(opts) != 1 || opts[0].ID != created.Node.NodeID || opts[0].Name != "香港主力机" {
		t.Fatalf("expected resource option mapping ID->Name, got %+v", opts)
	}
}

func TestInstallScriptEndpointAuth(t *testing.T) {
	store := newMemStore()
	svc := NewService(store, &mockGeoResolver{}, nil)
	h := NewHandler(svc, 1<<20, nil)

	r := chi.NewRouter()
	h.RegisterRoutes(r)

	// Single-node scoped probe:report API key can fetch install.sh
	reqOK := httptest.NewRequest(http.MethodGet, "/install.sh", nil)
	reqOK = reqOK.WithContext(auth.WithPrincipal(reqOK.Context(), &auth.Principal{
		User: &auth.User{ID: 3},
		Kind: auth.PrincipalAPIKey,
		Policies: []auth.PolicyRule{
			{Permission: PermissionReport, Resources: []string{"nd_abcdef1234"}},
		},
	}))
	rrOK := httptest.NewRecorder()
	r.ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusOK || !bytes.Contains(rrOK.Body.Bytes(), []byte("yukideck-probe")) {
		t.Fatalf("expected 200 install script, got %d", rrOK.Code)
	}

	// Read-only key without probe:report is rejected
	reqDeny := httptest.NewRequest(http.MethodGet, "/install.sh", nil)
	reqDeny = reqDeny.WithContext(auth.WithPrincipal(reqDeny.Context(), &auth.Principal{
		User: &auth.User{ID: 3},
		Kind: auth.PrincipalAPIKey,
		Policies: []auth.PolicyRule{
			{Permission: PermissionRead, Resources: []string{"*"}},
		},
	}))
	rrDeny := httptest.NewRecorder()
	r.ServeHTTP(rrDeny, reqDeny)
	if rrDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only key on install.sh, got %d", rrDeny.Code)
	}
}

func TestSingleScopedAPIKeyReportsGPUModel(t *testing.T) {
	store := newMemStore()
	svc := NewService(store, &mockGeoResolver{}, nil)
	h := NewHandler(svc, 1<<20, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)

	ctx := auth.WithUser(context.Background(), &auth.User{ID: 8})
	created, err := svc.CreateNode(ctx, 8, CreateNodeInput{Name: "单节点上报测试机"})
	if err != nil {
		t.Fatalf("create node: %v", err)
	}

	body, _ := json.Marshal(ReportRequest{
		System: &ReportSystem{
			Hostname:      "gpu-host",
			CPUModel:      "AMD Ryzen 5 5600",
			CPUCores:      12,
			GPUModel:      "AMD Radeon RX 6650 XT",
			MemTotalBytes: 32000,
		},
		Memory:  ReportMemory{TotalBytes: 32000, UsedBytes: 8000},
		Disk:    ReportDisk{TotalBytes: 100000, UsedBytes: 25000},
		Network: ReportNetwork{BootID: "b-auto", BootRxBytes: 100, BootTxBytes: 50},
	})
	req := httptest.NewRequest(http.MethodPost, "/nodes/"+created.Node.NodeID+"/report", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
		User: &auth.User{ID: 8},
		Kind: auth.PrincipalAPIKey,
		Policies: []auth.PolicyRule{
			{Permission: PermissionReport, Resources: []string{created.Node.NodeID}},
		},
	}))
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /nodes/{node_id}/report with dedicated key, got %d: %s", rr.Code, rr.Body.String())
	}

	detail, err := svc.GetNodeDetail(ctx, 8, created.Node.NodeID, false)
	if err != nil {
		t.Fatalf("get detail: %v", err)
	}
	if detail.Node.System.GPUModel != "AMD Radeon RX 6650 XT" {
		t.Fatalf("expected GPUModel saved, got %q", detail.Node.System.GPUModel)
	}
}

func TestPercentile95Calculation(t *testing.T) {
	// 20 values: 19 normal samples (10..190) + 1 spike (10000); P95 drops the top 5% (1 item) -> 190.
	vals := make([]int64, 0, 20)
	for i := int64(1); i <= 19; i++ {
		vals = append(vals, i*10)
	}
	vals = append(vals, 10_000)
	if got := percentile95Int64(vals); got != 190 {
		t.Fatalf("expected P95=190, got %d", got)
	}
	if got := percentile95Int64([]int64{42}); got != 42 {
		t.Fatalf("expected single-element P95=42, got %d", got)
	}
}

func TestDiskHistoryAndIOAggregation(t *testing.T) {
	store := newMemStore()
	svc := NewService(store, &mockGeoResolver{}, nil)
	clk := &testClock{cur: time.Date(2026, 12, 26, 8, 0, 10, 0, time.UTC)}
	svc.nowFn = clk.Now

	ctx := auth.WithUser(context.Background(), &auth.User{ID: 9, Timezone: "Asia/Shanghai"})

	// Report 3 ticks across 2 minutes with 2 physical disks + disk I/O
	for i := 0; i < 3; i++ {
		readBps := int64((i + 1) * 10_000_000)
		writeBps := int64((i + 1) * 5_000_000)
		_, err := svc.Report(ctx, 9, "nas-1", true, "10.0.0.5", ReportRequest{
			System: &ReportSystem{Hostname: "nas-1", CPUCores: 4, MemTotalBytes: 16 << 30},
			Memory: ReportMemory{TotalBytes: 16 << 30, UsedBytes: 4 << 30},
			Disk: ReportDisk{
				TotalBytes:      1_500_000_000_000,
				UsedBytes:       int64(300_000_000_000 + i*1_000_000_000),
				ReadBps:         readBps,
				WriteBps:        writeBps,
				ReadBytesDelta:  readBps * 3,
				WriteBytesDelta: writeBps * 3,
				PhysicalDisks: []PhysicalDisk{
					{
						Device:        "nvme0n1",
						Model:         "Samsung 980",
						Kind:          "nvme",
						PhysicalBytes: 500_000_000_000,
						FSTotalBytes:  500_000_000_000,
						FSUsedBytes:   int64(100_000_000_000 + i*500_000_000),
					},
					{
						Device:        "sda",
						Model:         "WD Red",
						Kind:          "hdd",
						PhysicalBytes: 1_000_000_000_000,
						FSTotalBytes:  1_000_000_000_000,
						FSUsedBytes:   int64(200_000_000_000 + i*500_000_000),
					},
				},
			},
			Network: ReportNetwork{BootID: "b1", BootRxBytes: 1000, BootTxBytes: 500},
		})
		if err != nil {
			t.Fatalf("report %d failed: %v", i, err)
		}
		clk.Advance(35 * time.Second)
	}

	detail, err := svc.GetNodeDetail(ctx, 9, "nas-1", false)
	if err != nil {
		t.Fatalf("detail failed: %v", err)
	}
	if !detail.Node.Capabilities.HasDiskIO {
		t.Fatalf("expected HasDiskIO=true")
	}

	// Flush & rollup to hourly
	if err := svc.RollupAndPurge(ctx); err != nil {
		t.Fatalf("rollup failed: %v", err)
	}
	svc.Flush(ctx, true)
	if err := svc.RollupAndPurge(ctx); err != nil {
		t.Fatalf("second rollup failed: %v", err)
	}

	hist, err := svc.GetNodeHistory(ctx, 9, "nas-1", HistoryQuery{Range: "24h", Granularity: "hour", Timezone: "UTC"})
	if err != nil {
		t.Fatalf("history failed: %v", err)
	}
	if len(hist.DiskKeys) != 2 || hist.DiskKeys[0] != "nvme0n1" || hist.DiskKeys[1] != "sda" {
		t.Fatalf("expected disk_keys [nvme0n1 sda], got %v", hist.DiskKeys)
	}
	if hist.Totals.DiskReadBytesDelta != (10+20+30)*3*1_000_000 {
		t.Fatalf("unexpected DiskReadBytesDelta: %d", hist.Totals.DiskReadBytesDelta)
	}
	if hist.Totals.DiskWriteBytesDelta != (5+10+15)*3*1_000_000 {
		t.Fatalf("unexpected DiskWriteBytesDelta: %d", hist.Totals.DiskWriteBytesDelta)
	}
	if len(hist.Points) == 0 || hist.Points[0].Disks["nvme0n1"].UsedBytes != 101_000_000_000 {
		t.Fatalf("expected latest per-disk nvme0n1 used=101GB, got %+v", hist.Points)
	}
	if hist.Points[0].DiskReadBpsP95 <= 0 || hist.Points[0].DiskWriteBpsP95 <= 0 {
		t.Fatalf("expected positive disk I/O P95, got read=%d write=%d", hist.Points[0].DiskReadBpsP95, hist.Points[0].DiskWriteBpsP95)
	}
}
