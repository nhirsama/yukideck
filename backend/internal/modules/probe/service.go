package probe

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/httpx"
)

const (
	MaxNodesPerUser        = 200
	MaxPhysicalDisks       = 32
	MaxTempSensors         = 32
	MaxPowerSensors        = 16
	MaxReportBodyBytes     = 64 * 1024
	SampleRetentionDays    = 30
	geoRetryBackoff        = 30 * time.Minute
	flushLoopInterval      = 60 * time.Second
)

var (
	nodeIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	ErrNotFound   = errors.New("probe node not found")
)

type SensorBucketJSON struct {
	Temps  map[string]float64 `json:"temps,omitempty"`
	Powers map[string]float64 `json:"powers,omitempty"`
}

type NodeRecord struct {
	UserID            int64
	NodeID            string
	Name              string
	SortOrder         int
	Hostname          string
	OSDistro          string
	KernelVersion     string
	Arch              string
	Virtualization    string
	CPUModel          string
	CPUCores          int
	GPUModel          string
	MemTotalBytes     int64
	DiskTotalBytes    int64
	DiskUsedBytes     int64
	PhysicalDisks     []PhysicalDisk
	AgentVersion      string
	PublicIPv4        string
	PublicIPv6        string
	IsLAN             bool
	GeoIPResolved     string
	GeoCountryCode    string
	GeoRegion         string
	GeoASN            string
	GeoUpdatedAt      *time.Time
	CustomRegion      string
	LastBootID      string
	LastBootRxBytes   int64
	LastBootTxBytes   int64
	TotalRxBytes      int64
	TotalTxBytes      int64
	TrafficResetAt    *time.Time
	HasTempSensor     bool
	HasPowerSensor    bool
	HasDiskIO         bool
	LastSeenAt        *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

type MetricSampleRecord struct {
	UserID              int64
	NodeID              string
	BucketAt            time.Time
	SampleCount         int16
	CPUPctAvg           float32
	CPUPctMax           float32
	Load1               float32
	Load5               float32
	Load15              float32
	MemUsedBytes        int64
	MemTotalBytes       int64
	DiskUsedBytes       int64
	DiskTotalBytes      int64
	DiskReadBpsAvg      int64
	DiskReadBpsP95      int64
	DiskReadBpsMax      int64
	DiskWriteBpsAvg     int64
	DiskWriteBpsP95     int64
	DiskWriteBpsMax     int64
	DiskReadBytesDelta  int64
	DiskWriteBytesDelta int64
	NetRxBpsAvg         int64
	NetRxBpsP95         int64
	NetRxBpsMax         int64
	NetTxBpsAvg         int64
	NetTxBpsP95         int64
	NetTxBpsMax         int64
	NetRxBytesDelta     int64
	NetTxBytesDelta     int64
	TempCAvg            *float32
	TempCMax            *float32
	PowerWAvg           *float32
	PowerWMax           *float32
	Sensors             *SensorBucketJSON
	Disks               map[string]DiskUsageSnapshot
}

type MetricHourlyRecord struct {
	UserID              int64
	NodeID              string
	BucketAt            time.Time
	SampleCount         int32
	CPUPctAvg           float32
	CPUPctMax           float32
	Load1Avg            float32
	Load1Max            float32
	Load5Avg            float32
	Load15Avg           float32
	MemUsedAvg          int64
	MemUsedMax          int64
	MemTotalBytes       int64
	DiskUsedAvg         int64
	DiskUsedMax         int64
	DiskTotalBytes      int64
	DiskReadBpsAvg      int64
	DiskReadBpsP95      int64
	DiskReadBpsMax      int64
	DiskWriteBpsAvg     int64
	DiskWriteBpsP95     int64
	DiskWriteBpsMax     int64
	DiskReadBytesDelta  int64
	DiskWriteBytesDelta int64
	NetRxBpsAvg         int64
	NetRxBpsP95         int64
	NetRxBpsMax         int64
	NetTxBpsAvg         int64
	NetTxBpsP95         int64
	NetTxBpsMax         int64
	NetRxBytesDelta     int64
	NetTxBytesDelta     int64
	TempCAvg            *float32
	TempCMax            *float32
	PowerWAvg           *float32
	PowerWMax           *float32
	Sensors             *SensorBucketJSON
	Disks               map[string]DiskUsageSnapshot
}

type Store interface {
	ListNodesByUser(ctx context.Context, userID int64) ([]NodeRecord, error)
	GetNode(ctx context.Context, userID int64, nodeID string) (*NodeRecord, error)
	CountNodesByUser(ctx context.Context, userID int64) (int64, error)
	InsertNode(ctx context.Context, rec NodeRecord) (*NodeRecord, error)
	UpsertNodeOnReport(ctx context.Context, rec NodeRecord) (*NodeRecord, error)
	FlushNodeRuntimeState(ctx context.Context, st FlushNodeState) error
	UpdateNodeGeo(ctx context.Context, userID int64, nodeID, resolvedIP, countryCode, region, asn string) error
	UpdateNodeMeta(ctx context.Context, userID int64, nodeID, name string, sortOrder int, customRegion string) (*NodeRecord, error)
	SetNodeTraffic(ctx context.Context, userID int64, nodeID string, totalRx, totalTx int64, resetAt time.Time) (*NodeRecord, error)
	ReorderNodes(ctx context.Context, userID int64, nodeIDs []string) error
	DeleteNode(ctx context.Context, userID int64, nodeID string) (bool, error)

	UpsertMetricSample(ctx context.Context, rec MetricSampleRecord) error
	ListMetricSamples(ctx context.Context, userID int64, nodeID string, start, end time.Time) ([]MetricSampleRecord, error)
	ListSamplesForRollup(ctx context.Context, start, end time.Time) ([]MetricSampleRecord, error)
	PurgeExpiredSamples(ctx context.Context, cutoff time.Time) (int64, error)
	UpsertMetricHourly(ctx context.Context, rec MetricHourlyRecord) error
	ListMetricHourly(ctx context.Context, userID int64, nodeID string, start, end time.Time) ([]MetricHourlyRecord, error)
	ListAllMetricHourly(ctx context.Context, userID int64, nodeID string) ([]MetricHourlyRecord, error)
}

type HistoryQuery struct {
	Range       string
	Start       string
	End         string
	Granularity string
	Timezone    string
}

type Service struct {
	store  Store
	hub    *Hub
	geo    GeoResolver
	logger *slog.Logger
	nowFn  func() time.Time

	geoMu        sync.Mutex
	geoInflight  map[nodeKey]string
	geoRetryAt   map[string]time.Time

	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
}

func NewService(store Store, geo GeoResolver, logger *slog.Logger) *Service {
	if geo == nil {
		geo = NewHTTPGeoResolver()
	}
	return &Service{
		store:       store,
		hub:         NewHub(),
		geo:         geo,
		logger:      logger,
		nowFn:       func() time.Time { return time.Now().UTC() },
		geoInflight: make(map[nodeKey]string),
		geoRetryAt:  make(map[string]time.Time),
	}
}

func (s *Service) Hub() *Hub { return s.hub }

func (s *Service) StartBackground(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	s.bgCancel = cancel

	// Periodic 60s flush loop (traffic ledger + completed minute buckets)
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ticker := time.NewTicker(flushLoopInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				flushCtx, c := context.WithTimeout(context.Background(), 20*time.Second)
				s.Flush(flushCtx, false)
				c()
			}
		}
	}()

	// Coalesced 2s SSE tick loop (only queries/broadcasts for users with active SSE subscribers)
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ticker := time.NewTicker(sseTickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				users := s.hub.ActiveSubscriberUsers(s.nowFn())
				for _, uid := range users {
					qCtx, c := context.WithTimeout(runCtx, 5*time.Second)
					list, err := s.ListNodes(qCtx, uid)
					c()
					if err != nil {
						continue
					}
					summary := list.Summary
					s.hub.BroadcastImmediate(uid, ProbeStreamEvent{
						Type:    "tick",
						Summary: &summary,
						Nodes:   list.Nodes,
					})
				}
			}
		}
	}()
}

func (s *Service) Shutdown(ctx context.Context) error {
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.bgWG.Wait()
	s.Flush(ctx, true)
	return nil
}

func (s *Service) Flush(ctx context.Context, includeOpen bool) {
	nodes, samples := s.hub.DrainFlushBatch(s.nowFn(), includeOpen)
	for _, st := range nodes {
		if err := s.store.FlushNodeRuntimeState(ctx, st); err != nil && s.logger != nil {
			s.logger.Error("probe flush node state failed", "user_id", st.UserID, "node_id", st.NodeID, "err", err)
		}
	}
	for _, smp := range samples {
		if err := s.store.UpsertMetricSample(ctx, smp); err != nil && s.logger != nil {
			s.logger.Error("probe flush sample failed", "user_id", smp.UserID, "node_id", smp.NodeID, "err", err)
		}
	}
}

func (s *Service) Report(ctx context.Context, userID int64, rawNodeID string, allowAutoCreate bool, clientIP string, req ReportRequest) (*ReportResponse, error) {
	if auth.IsModuleDisabledForUser(ctx, "probe") {
		return nil, &httpx.AppError{Status: 403, Code: "module_disabled", Message: "探针模块已在用户偏好设置中停用"}
	}

	nodeID, err := validateNodeID(rawNodeID)
	if err != nil {
		return nil, err
	}
	now := s.nowFn()

	existing, err := s.store.GetNode(ctx, userID, nodeID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, httpx.Internal("查询探针节点失败", err)
	}
	isNew := existing == nil
	if isNew {
		if !allowAutoCreate {
			return nil, httpx.NotFound("节点不存在，请先在面板创建节点或使用通配权限 API Key 自动注册")
		}
		cnt, err := s.store.CountNodesByUser(ctx, userID)
		if err != nil {
			return nil, httpx.Internal("统计节点数失败", err)
		}
		if cnt >= MaxNodesPerUser {
			return nil, httpx.TooManyRequests("当前账号探针节点数量已达服务端上限")
		}
	}

	disks := sanitizePhysicalDisks(req.Disk.PhysicalDisks)
	sensors := sanitizeSensors(req.Sensors)
	req.Network.BootID = truncateString(strings.TrimSpace(req.Network.BootID), 128)

	totalRx, totalTx, lastBootRx, lastBootTx, lastBootID := s.hub.ApplyReport(userID, nodeID, existing, req, disks, sensors, now)

	// Merge static hardware & IP fields to determine whether immediate DB upsert is required.
	merged := buildMergedRecord(userID, nodeID, existing, req, disks, sensors, clientIP, now, totalRx, totalTx, lastBootRx, lastBootTx, lastBootID)
	needUpsert := isNew || staticMetadataChanged(existing, &merged)

	if needUpsert {
		saved, err := s.store.UpsertNodeOnReport(ctx, merged)
		if err != nil {
			return nil, httpx.Internal("保存探针节点信息失败", err)
		}
		existing = saved
		if isNew {
			view := s.buildSummaryView(*saved, s.hub.GetRuntimeCopy(userID, nodeID), now)
			s.hub.BroadcastImmediate(userID, ProbeStreamEvent{
				Type: "node_upserted",
				Node: &view,
			})
		}
	}

	// Trigger async GeoIP resolution ONLY when public IP is present and changed.
	targetIP := merged.PublicIPv4
	if targetIP == "" {
		targetIP = merged.PublicIPv6
	}
	resolvedIP := ""
	if existing != nil {
		resolvedIP = existing.GeoIPResolved
	}
	if targetIP != "" && targetIP != resolvedIP {
		s.triggerAsyncGeoLookup(userID, nodeID, targetIP)
	}

	return &ReportResponse{
		OK:         true,
		ServerTime: now,
	}, nil
}

func (s *Service) triggerAsyncGeoLookup(userID int64, nodeID, ip string) {
	if s.geo == nil || ip == "" {
		return
	}
	key := nodeKey{UserID: userID, NodeID: nodeID}
	now := s.nowFn()

	s.geoMu.Lock()
	if s.geoInflight[key] == ip {
		s.geoMu.Unlock()
		return
	}
	if retryAt, ok := s.geoRetryAt[ip]; ok && now.Before(retryAt) {
		s.geoMu.Unlock()
		return
	}
	s.geoInflight[key] = ip
	s.geoMu.Unlock()

	go func() {
		defer func() {
			s.geoMu.Lock()
			if s.geoInflight[key] == ip {
				delete(s.geoInflight, key)
			}
			s.geoMu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), geoHTTPTimeout*2)
		defer cancel()

		res, err := s.geo.Lookup(ctx, ip)
		if err != nil {
			s.geoMu.Lock()
			s.geoRetryAt[ip] = s.nowFn().Add(geoRetryBackoff)
			s.geoMu.Unlock()
			if s.logger != nil {
				s.logger.Warn("probe geoip lookup failed", "node_id", nodeID, "ip", ip, "err", err)
			}
			return
		}
		if err := s.store.UpdateNodeGeo(ctx, userID, nodeID, ip, res.CountryCode, res.Region, res.ASN); err != nil {
			if s.logger != nil {
				s.logger.Error("probe update node geo failed", "node_id", nodeID, "err", err)
			}
			return
		}
		// Refresh SSE clients if connected
		if node, err := s.store.GetNode(ctx, userID, nodeID); err == nil && node != nil {
			view := s.buildSummaryView(*node, s.hub.GetRuntimeCopy(userID, nodeID), s.nowFn())
			s.hub.BroadcastImmediate(userID, ProbeStreamEvent{
				Type: "node_upserted",
				Node: &view,
			})
		}
	}()
}

func (s *Service) ListNodes(ctx context.Context, userID int64) (*NodesListResponse, error) {
	records, err := s.store.ListNodesByUser(ctx, userID)
	if err != nil {
		return nil, httpx.Internal("查询节点列表失败", err)
	}
	now := s.nowFn()
	summary := ClusterSummary{
		TotalNodes: len(records),
	}
	views := make([]NodeSummaryView, 0, len(records))
	for _, rec := range records {
		rt := s.hub.GetRuntimeCopy(userID, rec.NodeID)
		v := s.buildSummaryView(rec, rt, now)
		if v.Online {
			summary.OnlineNodes++
			summary.RxBpsTotal += v.Stats.RxBps
			summary.TxBpsTotal += v.Stats.TxBps
		}
		summary.TotalRxBytes += v.Stats.TotalRxBytes
		summary.TotalTxBytes += v.Stats.TotalTxBytes
		views = append(views, v)
	}
	return &NodesListResponse{
		Summary: summary,
		Nodes:   views,
	}, nil
}

func (s *Service) ListResourceOptions(ctx context.Context, userID int64) ([]auth.ResourceOption, error) {
	records, err := s.store.ListNodesByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]auth.ResourceOption, 0, len(records))
	for _, r := range records {
		label := r.Name
		if label == "" {
			label = r.NodeID
		}
		out = append(out, auth.ResourceOption{
			ID:   r.NodeID,
			Name: label,
		})
	}
	return out, nil
}

func (s *Service) GetNodeDetail(ctx context.Context, userID int64, rawNodeID string, revealIP bool) (*NodeDetailResponse, error) {
	nodeID, err := validateNodeID(rawNodeID)
	if err != nil {
		return nil, err
	}
	rec, err := s.store.GetNode(ctx, userID, nodeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("节点不存在")
		}
		return nil, httpx.Internal("查询节点详情失败", err)
	}
	if rec == nil {
		return nil, httpx.NotFound("节点不存在")
	}

	now := s.nowFn()
	rt := s.hub.GetRuntimeCopy(userID, nodeID)
	base := s.buildSummaryView(*rec, rt, now)

	disks := rec.PhysicalDisks
	if rt != nil && len(rt.PhysicalDisks) > 0 {
		disks = rt.PhysicalDisks
	}
	if disks == nil {
		disks = []PhysicalDisk{}
	}

	var sensors *SensorSnapshot
	if rt != nil && base.Online && rt.Sensors != nil {
		sensors = rt.Sensors
	}

	detail := NodeDetailView{
		NodeSummaryView: base,
		AgentVersion:    rec.AgentVersion,
		PhysicalDisks:   disks,
		Sensors:         sensors,
		GeoRegion:       rec.GeoRegion,
		CustomRegion:    rec.CustomRegion,
		CreatedAt:       rec.CreatedAt,
	}
	if revealIP {
		detail.PublicIPv4 = rec.PublicIPv4
		detail.PublicIPv6 = rec.PublicIPv6
	}
	return &NodeDetailResponse{Node: detail}, nil
}

func (s *Service) CreateNode(ctx context.Context, userID int64, in CreateNodeInput) (*NodeDetailResponse, error) {
	name := truncateString(strings.TrimSpace(in.Name), 80)
	if name == "" {
		return nil, httpx.BadRequest("节点名称不能为空")
	}
	cnt, err := s.store.CountNodesByUser(ctx, userID)
	if err != nil {
		return nil, httpx.Internal("统计节点数失败", err)
	}
	if cnt >= MaxNodesPerUser {
		return nil, httpx.TooManyRequests("当前账号探针节点数量已达服务端上限")
	}

	var nodeID string
	for attempt := 0; attempt < 5; attempt++ {
		candidate, genErr := generateNodeID()
		if genErr != nil {
			return nil, httpx.Internal("生成节点 ID 失败", genErr)
		}
		existing, checkErr := s.store.GetNode(ctx, userID, candidate)
		if checkErr != nil && !errors.Is(checkErr, ErrNotFound) {
			return nil, httpx.Internal("检查节点失败", checkErr)
		}
		if existing == nil {
			nodeID = candidate
			break
		}
	}
	if nodeID == "" {
		return nil, httpx.Internal("生成唯一节点 ID 失败", errors.New("id collision"))
	}

	customRegion := truncateString(strings.TrimSpace(in.CustomRegion), 80)

	created, err := s.store.InsertNode(ctx, NodeRecord{
		UserID:       userID,
		NodeID:       nodeID,
		Name:         name,
		SortOrder:    int(cnt),
		CustomRegion: customRegion,
	})
	if err != nil {
		return nil, httpx.Internal("创建节点失败", err)
	}

	view := s.buildSummaryView(*created, nil, s.nowFn())
	s.hub.BroadcastImmediate(userID, ProbeStreamEvent{
		Type: "node_upserted",
		Node: &view,
	})
	return s.GetNodeDetail(ctx, userID, nodeID, true)
}

func generateNodeID() (string, error) {
	var buf [5]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return "nd_" + hex.EncodeToString(buf[:]), nil
}

func (s *Service) UpdateNode(ctx context.Context, userID int64, rawNodeID string, in UpdateNodeInput) (*NodeDetailResponse, error) {
	nodeID, err := validateNodeID(rawNodeID)
	if err != nil {
		return nil, err
	}
	rec, err := s.store.GetNode(ctx, userID, nodeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("节点不存在")
		}
		return nil, httpx.Internal("查询节点失败", err)
	}
	if rec == nil {
		return nil, httpx.NotFound("节点不存在")
	}

	name := rec.Name
	if in.Name != nil {
		trimmed := truncateString(strings.TrimSpace(*in.Name), 80)
		if trimmed == "" {
			return nil, httpx.BadRequest("节点名称不能为空")
		}
		name = trimmed
	}
	sortOrder := rec.SortOrder
	if in.SortOrder != nil {
		sortOrder = *in.SortOrder
	}
	customRegion := rec.CustomRegion
	if in.CustomRegion != nil {
		customRegion = truncateString(strings.TrimSpace(*in.CustomRegion), 80)
	}

	updated, err := s.store.UpdateNodeMeta(ctx, userID, nodeID, name, sortOrder, customRegion)
	if err != nil {
		return nil, httpx.Internal("更新节点失败", err)
	}
	view := s.buildSummaryView(*updated, s.hub.GetRuntimeCopy(userID, nodeID), s.nowFn())
	s.hub.BroadcastImmediate(userID, ProbeStreamEvent{
		Type: "node_upserted",
		Node: &view,
	})
	return s.GetNodeDetail(ctx, userID, nodeID, true)
}

func (s *Service) SetTraffic(ctx context.Context, userID int64, rawNodeID string, in SetTrafficInput) (*NodeDetailResponse, error) {
	nodeID, err := validateNodeID(rawNodeID)
	if err != nil {
		return nil, err
	}
	if in.TotalRxBytes < 0 || in.TotalTxBytes < 0 {
		return nil, httpx.BadRequest("流量基数不能为负数")
	}
	rec, err := s.store.GetNode(ctx, userID, nodeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("节点不存在")
		}
		return nil, httpx.Internal("查询节点失败", err)
	}
	if rec == nil {
		return nil, httpx.NotFound("节点不存在")
	}

	now := s.nowFn()
	// Flush latest boot anchor first if live in memory so DB boot anchor stays accurate.
	if rt := s.hub.GetRuntimeCopy(userID, nodeID); rt != nil && rt.LastBootID != "" {
		_ = s.store.FlushNodeRuntimeState(ctx, FlushNodeState{
			UserID:          userID,
			NodeID:          nodeID,
			DiskTotalBytes:  rt.DiskTotal,
			DiskUsedBytes:   rt.DiskUsedBytes,
			PhysicalDisks:   rt.PhysicalDisks,
			LastBootID:      rt.LastBootID,
			LastBootRxBytes: rt.LastBootRxBytes,
			LastBootTxBytes: rt.LastBootTxBytes,
			TotalRxBytes:    in.TotalRxBytes,
			TotalTxBytes:    in.TotalTxBytes,
			HasTempSensor:   rt.HasTempSensor,
			HasPowerSensor:  rt.HasPowerSensor,
			HasDiskIO:       rt.HasDiskIO,
			LastSeenAt:      rt.LastSeenAt,
		})
	}

	updated, err := s.store.SetNodeTraffic(ctx, userID, nodeID, in.TotalRxBytes, in.TotalTxBytes, now)
	if err != nil {
		return nil, httpx.Internal("更新流量基数失败", err)
	}
	s.hub.SetTrafficOverride(userID, nodeID, in.TotalRxBytes, in.TotalTxBytes, now)

	view := s.buildSummaryView(*updated, s.hub.GetRuntimeCopy(userID, nodeID), now)
	s.hub.BroadcastImmediate(userID, ProbeStreamEvent{
		Type: "node_upserted",
		Node: &view,
	})
	return s.GetNodeDetail(ctx, userID, nodeID, true)
}

func (s *Service) ReorderNodes(ctx context.Context, userID int64, in ReorderNodesInput) error {
	if len(in.NodeIDs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in.NodeIDs))
	clean := make([]string, 0, len(in.NodeIDs))
	for _, raw := range in.NodeIDs {
		id, err := validateNodeID(raw)
		if err != nil {
			return err
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if err := s.store.ReorderNodes(ctx, userID, clean); err != nil {
		return httpx.Internal("更新节点排序失败", err)
	}
	s.hub.BroadcastImmediate(userID, ProbeStreamEvent{
		Type:    "nodes_reordered",
		NodeIDs: clean,
	})
	return nil
}

func (s *Service) DeleteNode(ctx context.Context, userID int64, rawNodeID string) error {
	nodeID, err := validateNodeID(rawNodeID)
	if err != nil {
		return err
	}
	deleted, err := s.store.DeleteNode(ctx, userID, nodeID)
	if err != nil {
		return httpx.Internal("删除节点失败", err)
	}
	if !deleted {
		return httpx.NotFound("节点不存在")
	}
	s.hub.DeleteNode(userID, nodeID)
	s.hub.BroadcastImmediate(userID, ProbeStreamEvent{
		Type:   "node_deleted",
		NodeID: nodeID,
	})
	return nil
}

// RollupAndPurge rolls recent minute samples into probe_metric_hourly and purges > 30d minute rows.
func (s *Service) RollupAndPurge(ctx context.Context) error {
	now := s.nowFn()
	// Flush completed minute buckets first so recent hours include fresh data.
	s.Flush(ctx, false)

	// Re-aggregate the last 4 hours (covers late flushes + current open hour) idempotently.
	windowStart := now.UTC().Truncate(time.Hour).Add(-3 * time.Hour)
	windowEnd := now.UTC().Add(time.Minute)

	samples, err := s.store.ListSamplesForRollup(ctx, windowStart, windowEnd)
	if err != nil {
		return err
	}
	hourlyRecs := aggregateSamplesToHourly(samples)
	for _, hr := range hourlyRecs {
		if err := s.store.UpsertMetricHourly(ctx, hr); err != nil {
			return err
		}
	}

	cutoff := now.UTC().AddDate(0, 0, -SampleRetentionDays)
	if _, err := s.store.PurgeExpiredSamples(ctx, cutoff); err != nil {
		return err
	}
	return nil
}

func (s *Service) GetNodeHistory(ctx context.Context, userID int64, rawNodeID string, q HistoryQuery) (*NodeHistoryResponse, error) {
	nodeID, err := validateNodeID(rawNodeID)
	if err != nil {
		return nil, err
	}
	rec, err := s.store.GetNode(ctx, userID, nodeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("节点不存在")
		}
		return nil, httpx.Internal("查询节点失败", err)
	}
	if rec == nil {
		return nil, httpx.NotFound("节点不存在")
	}

	tzName := strings.TrimSpace(q.Timezone)
	if tzName == "" {
		tzName = auth.UserTimezone(ctx)
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return nil, httpx.BadRequest("无效的时区: " + tzName)
	}

	now := s.nowFn()
	start, end, isAll, err := resolveHistoryWindow(q, now, loc)
	if err != nil {
		return nil, err
	}

	gran, err := resolveGranularity(q.Granularity, start, end, isAll)
	if err != nil {
		return nil, err
	}

	var points []HistoryPoint

	switch gran {
	case "raw":
		rawPts := s.hub.ReadRawPoints(userID, nodeID, start, end)
		// If memory ring buffer started after `start` (e.g. server recently restarted), stitch earlier minutes from DB.
		stitchEnd := end
		if len(rawPts) > 0 {
			stitchEnd = rawPts[0].TS.Add(-time.Second)
		}
		if !stitchEnd.Before(start) {
			dbSamples, err := s.store.ListMetricSamples(ctx, userID, nodeID, start, stitchEnd)
			if err != nil {
				return nil, httpx.Internal("查询分钟历史数据失败", err)
			}
			for _, smp := range dbSamples {
				points = append(points, sampleToHistoryPoint(smp))
			}
		}
		for _, rp := range rawPts {
			points = append(points, rawToHistoryPoint(rp))
		}

	case "minute":
		dbSamples, err := s.store.ListMetricSamples(ctx, userID, nodeID, start, end)
		if err != nil {
			return nil, httpx.Internal("查询分钟历史数据失败", err)
		}
		points = make([]HistoryPoint, 0, len(dbSamples))
		for _, smp := range dbSamples {
			points = append(points, sampleToHistoryPoint(smp))
		}

	case "15m":
		dbSamples, err := s.store.ListMetricSamples(ctx, userID, nodeID, start, end)
		if err != nil {
			return nil, httpx.Internal("查询分钟历史数据失败", err)
		}
		points = bucketSamples(dbSamples, 15*time.Minute)

	case "hour":
		var hourly []MetricHourlyRecord
		if isAll {
			hourly, err = s.store.ListAllMetricHourly(ctx, userID, nodeID)
		} else {
			hourly, err = s.store.ListMetricHourly(ctx, userID, nodeID, start, end)
		}
		if err != nil {
			return nil, httpx.Internal("查询小时归档数据失败", err)
		}
		hourly = s.stitchRecentHoursFromSamples(ctx, userID, nodeID, start, end, hourly)
		points = make([]HistoryPoint, 0, len(hourly))
		for _, hr := range hourly {
			points = append(points, hourlyToHistoryPoint(hr))
		}
		if isAll && len(points) > 0 {
			start = points[0].TS
		}

	case "day":
		var hourly []MetricHourlyRecord
		if isAll {
			hourly, err = s.store.ListAllMetricHourly(ctx, userID, nodeID)
		} else {
			hourly, err = s.store.ListMetricHourly(ctx, userID, nodeID, start, end)
		}
		if err != nil {
			return nil, httpx.Internal("查询小时归档数据失败", err)
		}
		hourly = s.stitchRecentHoursFromSamples(ctx, userID, nodeID, start, end, hourly)
		points = bucketHourlyByDay(hourly, loc)
		if isAll && len(points) > 0 {
			start = points[0].TS
		}
	}

	if points == nil {
		points = []HistoryPoint{}
	}

	totals := HistoryTrafficTotals{}
	tempKeySet := make(map[string]struct{})
	powerKeySet := make(map[string]struct{})
	diskKeySet := make(map[string]struct{})
	for _, p := range points {
		totals.RxBytesDelta += p.NetRxBytesDelta
		totals.TxBytesDelta += p.NetTxBytesDelta
		totals.DiskReadBytesDelta += p.DiskReadBytesDelta
		totals.DiskWriteBytesDelta += p.DiskWriteBytesDelta
		for k := range p.Temps {
			tempKeySet[k] = struct{}{}
		}
		for k := range p.Powers {
			powerKeySet[k] = struct{}{}
		}
		for k := range p.Disks {
			diskKeySet[k] = struct{}{}
		}
	}

	tempKeys := make([]string, 0, len(tempKeySet))
	for k := range tempKeySet {
		tempKeys = append(tempKeys, k)
	}
	sort.Strings(tempKeys)

	powerKeys := make([]string, 0, len(powerKeySet))
	for k := range powerKeySet {
		powerKeys = append(powerKeys, k)
	}
	sort.Strings(powerKeys)

	diskKeys := make([]string, 0, len(diskKeySet))
	for k := range diskKeySet {
		diskKeys = append(diskKeys, k)
	}
	sort.Strings(diskKeys)

	return &NodeHistoryResponse{
		NodeID:      nodeID,
		Start:       start,
		End:         end,
		Granularity: gran,
		Timezone:    tzName,
		Totals:      totals,
		SensorKeys: HistorySensorKeys{
			Temps:  tempKeys,
			Powers: powerKeys,
		},
		DiskKeys: diskKeys,
		Points:   points,
	}, nil
}

func (s *Service) stitchRecentHoursFromSamples(
	ctx context.Context,
	userID int64,
	nodeID string,
	start, end time.Time,
	hourly []MetricHourlyRecord,
) []MetricHourlyRecord {
	// Ensure the most recent un-rolled hour(s) in probe_metric_samples are reflected in hourly queries.
	stitchStart := end.UTC().Truncate(time.Hour).Add(-time.Hour)
	if len(hourly) > 0 {
		lastH := hourly[len(hourly)-1].BucketAt.UTC()
		if lastH.After(stitchStart) {
			stitchStart = lastH
		}
	}
	if !start.IsZero() && stitchStart.Before(start) {
		stitchStart = start
	}
	if stitchStart.After(end) {
		return hourly
	}
	recentSamples, err := s.store.ListMetricSamples(ctx, userID, nodeID, stitchStart, end)
	if err != nil || len(recentSamples) == 0 {
		return hourly
	}
	fresh := aggregateSamplesToHourly(recentSamples)
	if len(fresh) == 0 {
		return hourly
	}
	byTS := make(map[int64]MetricHourlyRecord, len(hourly)+len(fresh))
	for _, h := range hourly {
		byTS[h.BucketAt.UTC().Unix()] = h
	}
	for _, h := range fresh {
		byTS[h.BucketAt.UTC().Unix()] = h
	}
	merged := make([]MetricHourlyRecord, 0, len(byTS))
	for _, h := range byTS {
		merged = append(merged, h)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].BucketAt.Before(merged[j].BucketAt)
	})
	return merged
}

func (s *Service) buildSummaryView(rec NodeRecord, rt *nodeRuntime, now time.Time) NodeSummaryView {
	lastSeen := rec.LastSeenAt
	if rt != nil && !rt.LastSeenAt.IsZero() {
		ts := rt.LastSeenAt
		lastSeen = &ts
	}
	online := lastSeen != nil && isOnline(*lastSeen, now)

	region := rec.GeoRegion
	isCustom := false
	if rec.CustomRegion != "" {
		isCustom = true
		region = rec.CustomRegion
	}

	diskCount := len(rec.PhysicalDisks)
	if rt != nil && len(rt.PhysicalDisks) > 0 {
		diskCount = len(rt.PhysicalDisks)
	}

	memTotal := rec.MemTotalBytes
	diskTotal := rec.DiskTotalBytes
	diskUsed := rec.DiskUsedBytes
	totalRx := rec.TotalRxBytes
	totalTx := rec.TotalTxBytes
	trafficResetAt := rec.TrafficResetAt
	hasTemp := rec.HasTempSensor
	hasPower := rec.HasPowerSensor
	hasDiskIO := rec.HasDiskIO

	stats := NodeLiveStats{
		MemTotalBytes:  memTotal,
		DiskTotalBytes: diskTotal,
		DiskUsedBytes:  diskUsed,
		TotalRxBytes:   totalRx,
		TotalTxBytes:   totalTx,
		TrafficResetAt: trafficResetAt,
	}
	var uptime int64

	if rt != nil {
		if rt.TotalRxBytes > 0 || rt.LastBootID != "" {
			stats.TotalRxBytes = rt.TotalRxBytes
			stats.TotalTxBytes = rt.TotalTxBytes
		}
		if rt.TrafficResetAt != nil {
			stats.TrafficResetAt = rt.TrafficResetAt
		}
		if rt.MemTotalBytes > 0 {
			memTotal = rt.MemTotalBytes
			stats.MemTotalBytes = rt.MemTotalBytes
		}
		if rt.DiskTotal > 0 {
			diskTotal = rt.DiskTotal
			stats.DiskTotalBytes = rt.DiskTotal
			stats.DiskUsedBytes = rt.DiskUsedBytes
		}
		hasTemp = hasTemp || rt.HasTempSensor
		hasPower = hasPower || rt.HasPowerSensor
		hasDiskIO = hasDiskIO || rt.HasDiskIO

		if online {
			uptime = rt.UptimeSeconds
			stats.CPUUsagePct = round2(rt.CPUUsagePct)
			stats.Load1 = round2(rt.Load1)
			stats.Load5 = round2(rt.Load5)
			stats.Load15 = round2(rt.Load15)
			stats.MemUsedBytes = rt.MemUsedBytes
			stats.DiskReadBps = rt.DiskReadBps
			stats.DiskWriteBps = rt.DiskWriteBps
			stats.RxBps = rt.RxBps
			stats.TxBps = rt.TxBps
			if rt.Sensors != nil {
				stats.CPUTempC = pickPrimaryTemp(rt.Sensors)
				stats.PowerTotalW = pickTotalPower(rt.Sensors)
			}
		}
	}

	name := rec.Name
	if name == "" {
		name = rec.NodeID
	}

	return NodeSummaryView{
		NodeID:        rec.NodeID,
		Name:          name,
		SortOrder:     rec.SortOrder,
		Online:        online,
		LastSeenAt:    lastSeen,
		UptimeSeconds: uptime,
		System: NodeSystemSummary{
			Hostname:          rec.Hostname,
			OSDistro:          rec.OSDistro,
			KernelVersion:     rec.KernelVersion,
			Arch:              rec.Arch,
			Virtualization:    rec.Virtualization,
			CPUModel:          rec.CPUModel,
			CPUCores:          rec.CPUCores,
			GPUModel:          rec.GPUModel,
			MemTotalBytes:     memTotal,
			DiskTotalBytes:    diskTotal,
			PhysicalDiskCount: diskCount,
		},
		Location: NodeLocation{
			CountryCode: rec.GeoCountryCode,
			Region:      region,
			ASN:         rec.GeoASN,
			IsCustom:    isCustom,
			IsLAN:       rec.IsLAN,
			HasIPv4:     rec.PublicIPv4 != "",
			HasIPv6:     rec.PublicIPv6 != "",
			IPv4Masked:  MaskIPv4(rec.PublicIPv4),
			IPv6Masked:  MaskIPv6(rec.PublicIPv6),
		},
		Stats: stats,
		Capabilities: NodeCapabilities{
			HasTempSensor:  hasTemp,
			HasPowerSensor: hasPower,
			HasDiskIO:      hasDiskIO,
		},
	}
}

// --- Helpers & Aggregation ---

func validateNodeID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if !nodeIDPattern.MatchString(id) {
		return "", httpx.BadRequest("节点 ID 格式无效（仅支持字母、数字、点、下划线、短横线，长度 1~64 且以字母或数字开头）")
	}
	return id, nil
}

func buildMergedRecord(
	userID int64,
	nodeID string,
	existing *NodeRecord,
	req ReportRequest,
	disks []PhysicalDisk,
	sensors *SensorSnapshot,
	clientIP string,
	now time.Time,
	totalRx, totalTx, lastBootRx, lastBootTx int64,
	lastBootID string,
) NodeRecord {
	var rec NodeRecord
	if existing != nil {
		rec = *existing
	} else {
		rec.UserID = userID
		rec.NodeID = nodeID
		rec.Name = nodeID
		if req.System != nil && strings.TrimSpace(req.System.Hostname) != "" {
			rec.Name = truncateString(strings.TrimSpace(req.System.Hostname), 80)
		}
	}

	if req.AgentVersion != "" {
		rec.AgentVersion = truncateString(strings.TrimSpace(req.AgentVersion), 64)
	}
	if req.System != nil {
		rec.Hostname = truncateString(strings.TrimSpace(req.System.Hostname), 128)
		rec.OSDistro = truncateString(strings.TrimSpace(req.System.OSDistro), 128)
		rec.KernelVersion = truncateString(strings.TrimSpace(req.System.KernelVersion), 128)
		rec.Arch = truncateString(strings.TrimSpace(req.System.Arch), 32)
		rec.Virtualization = truncateString(strings.TrimSpace(req.System.Virtualization), 32)
		rec.CPUModel = truncateString(strings.TrimSpace(req.System.CPUModel), 160)
		if req.System.CPUCores >= 0 {
			rec.CPUCores = req.System.CPUCores
		}
		rec.GPUModel = truncateString(strings.TrimSpace(req.System.GPUModel), 160)
		if req.System.MemTotalBytes > 0 {
			rec.MemTotalBytes = req.System.MemTotalBytes
		}
	}
	if req.Memory.TotalBytes > 0 && rec.MemTotalBytes == 0 {
		rec.MemTotalBytes = req.Memory.TotalBytes
	}
	if req.Disk.TotalBytes >= 0 {
		rec.DiskTotalBytes = req.Disk.TotalBytes
	}
	if req.Disk.UsedBytes >= 0 {
		rec.DiskUsedBytes = req.Disk.UsedBytes
	}
	if disks != nil {
		rec.PhysicalDisks = disks
	}

	// Endpoints / IP extraction
	if req.Endpoints != nil {
		v4 := NormalizePublicIP(req.Endpoints.PublicIPv4, false)
		v6 := NormalizePublicIP(req.Endpoints.PublicIPv6, true)
		if v4 != "" || v6 != "" {
			rec.PublicIPv4 = v4
			rec.PublicIPv6 = v6
			rec.IsLAN = false
		} else {
			c4, c6, lan := ClassifyClientIP(clientIP)
			if c4 != "" || c6 != "" {
				rec.PublicIPv4 = c4
				rec.PublicIPv6 = c6
				rec.IsLAN = false
			} else if lan {
				rec.PublicIPv4 = ""
				rec.PublicIPv6 = ""
				rec.IsLAN = true
			}
		}
	} else if rec.PublicIPv4 == "" && rec.PublicIPv6 == "" {
		c4, c6, lan := ClassifyClientIP(clientIP)
		if c4 != "" {
			rec.PublicIPv4 = c4
			rec.IsLAN = false
		} else if c6 != "" {
			rec.PublicIPv6 = c6
			rec.IsLAN = false
		} else if lan {
			rec.IsLAN = true
		}
	}

	rec.LastBootID = lastBootID
	rec.LastBootRxBytes = lastBootRx
	rec.LastBootTxBytes = lastBootTx
	rec.TotalRxBytes = totalRx
	rec.TotalTxBytes = totalTx

	if sensors != nil {
		if sensors.CPUTempC != nil || len(sensors.Temps) > 0 {
			rec.HasTempSensor = true
		}
		if sensors.PowerTotalW != nil || len(sensors.Powers) > 0 {
			rec.HasPowerSensor = true
		}
	}
	if req.Disk.ReadBps > 0 || req.Disk.WriteBps > 0 || req.Disk.ReadBytesDelta > 0 || req.Disk.WriteBytesDelta > 0 {
		rec.HasDiskIO = true
	}

	ts := now
	rec.LastSeenAt = &ts
	return rec
}

func staticMetadataChanged(oldRec, newRec *NodeRecord) bool {
	if oldRec == nil {
		return true
	}
	if oldRec.Hostname != newRec.Hostname ||
		oldRec.OSDistro != newRec.OSDistro ||
		oldRec.KernelVersion != newRec.KernelVersion ||
		oldRec.Arch != newRec.Arch ||
		oldRec.Virtualization != newRec.Virtualization ||
		oldRec.CPUModel != newRec.CPUModel ||
		oldRec.CPUCores != newRec.CPUCores ||
		oldRec.GPUModel != newRec.GPUModel ||
		oldRec.MemTotalBytes != newRec.MemTotalBytes ||
		oldRec.AgentVersion != newRec.AgentVersion ||
		oldRec.PublicIPv4 != newRec.PublicIPv4 ||
		oldRec.PublicIPv6 != newRec.PublicIPv6 ||
		oldRec.IsLAN != newRec.IsLAN ||
		oldRec.HasTempSensor != newRec.HasTempSensor ||
		oldRec.HasPowerSensor != newRec.HasPowerSensor ||
		oldRec.HasDiskIO != newRec.HasDiskIO ||
		oldRec.LastBootID != newRec.LastBootID {
		return true
	}
	if len(oldRec.PhysicalDisks) != len(newRec.PhysicalDisks) {
		return true
	}
	for i := range oldRec.PhysicalDisks {
		a, b := oldRec.PhysicalDisks[i], newRec.PhysicalDisks[i]
		if a.Device != b.Device || a.Model != b.Model || a.Kind != b.Kind || a.PhysicalBytes != b.PhysicalBytes {
			return true
		}
	}
	return false
}

func sanitizePhysicalDisks(in []PhysicalDisk) []PhysicalDisk {
	if in == nil {
		return nil
	}
	limit := minInt(len(in), MaxPhysicalDisks)
	out := make([]PhysicalDisk, 0, limit)
	for i := 0; i < limit; i++ {
		d := in[i]
		kind := strings.ToLower(strings.TrimSpace(d.Kind))
		switch kind {
		case "nvme", "ssd", "hdd", "virtio", "flash", "other":
		default:
			kind = "other"
		}
		item := PhysicalDisk{
			Device:        truncateString(strings.TrimSpace(d.Device), 64),
			Model:         truncateString(strings.TrimSpace(d.Model), 128),
			Kind:          kind,
			PhysicalBytes: clampNonNeg(d.PhysicalBytes),
			FSTotalBytes:  clampNonNeg(d.FSTotalBytes),
			FSUsedBytes:   clampNonNeg(d.FSUsedBytes),
		}
		if d.TempC != nil && isValidTemp(*d.TempC) {
			v := round1(*d.TempC)
			item.TempC = &v
		}
		out = append(out, item)
	}
	return out
}

func sanitizeSensors(in *SensorSnapshot) *SensorSnapshot {
	if in == nil {
		return nil
	}
	out := &SensorSnapshot{}
	hasAny := false

	if in.CPUTempC != nil && isValidTemp(*in.CPUTempC) {
		v := round1(*in.CPUTempC)
		out.CPUTempC = &v
		hasAny = true
	}
	if in.PowerTotalW != nil && isValidPower(*in.PowerTotalW) {
		v := round2(*in.PowerTotalW)
		out.PowerTotalW = &v
		hasAny = true
	}
	if len(in.Temps) > 0 {
		limit := minInt(len(in.Temps), MaxTempSensors)
		for i := 0; i < limit; i++ {
			t := in.Temps[i]
			key := truncateString(strings.TrimSpace(t.Key), 64)
			if key == "" || !isValidTemp(t.ValueC) {
				continue
			}
			label := truncateString(strings.TrimSpace(t.Label), 64)
			if label == "" {
				label = key
			}
			out.Temps = append(out.Temps, SensorTempReading{
				Key:    key,
				Label:  label,
				ValueC: round1(t.ValueC),
			})
			hasAny = true
		}
	}
	if len(in.Powers) > 0 {
		limit := minInt(len(in.Powers), MaxPowerSensors)
		for i := 0; i < limit; i++ {
			p := in.Powers[i]
			key := truncateString(strings.TrimSpace(p.Key), 64)
			if key == "" || !isValidPower(p.ValueW) {
				continue
			}
			label := truncateString(strings.TrimSpace(p.Label), 64)
			if label == "" {
				label = key
			}
			out.Powers = append(out.Powers, SensorPowerReading{
				Key:    key,
				Label:  label,
				ValueW: round2(p.ValueW),
			})
			hasAny = true
		}
	}
	if !hasAny {
		return nil
	}
	return out
}

func pickPrimaryTemp(s *SensorSnapshot) *float64 {
	if s == nil {
		return nil
	}
	if s.CPUTempC != nil {
		v := *s.CPUTempC
		return &v
	}
	if len(s.Temps) == 0 {
		return nil
	}
	mx := s.Temps[0].ValueC
	for _, t := range s.Temps[1:] {
		if t.ValueC > mx {
			mx = t.ValueC
		}
	}
	return &mx
}

func pickTotalPower(s *SensorSnapshot) *float64 {
	if s == nil {
		return nil
	}
	if s.PowerTotalW != nil {
		v := *s.PowerTotalW
		return &v
	}
	if len(s.Powers) == 0 {
		return nil
	}
	var sum float64
	for _, p := range s.Powers {
		sum += p.ValueW
	}
	v := round2(sum)
	return &v
}

func parseHistoryTime(raw string, loc *time.Location, isEnd bool) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if len(s) == len("2006-01-02") && s[4] == '-' && s[7] == '-' {
		d, err := time.ParseInLocation("2006-01-02", s, loc)
		if err != nil {
			return time.Time{}, err
		}
		if isEnd {
			return d.AddDate(0, 0, 1).Add(-time.Nanosecond), nil
		}
		return d, nil
	}
	return time.Parse(time.RFC3339, s)
}

func resolveHistoryWindow(q HistoryQuery, now time.Time, loc *time.Location) (start, end time.Time, isAll bool, err error) {
	if loc == nil {
		loc = time.UTC
	}
	if strings.TrimSpace(q.Start) != "" || strings.TrimSpace(q.End) != "" {
		end = now
		if strings.TrimSpace(q.End) != "" {
			end, err = parseHistoryTime(q.End, loc, true)
			if err != nil {
				return time.Time{}, time.Time{}, false, httpx.BadRequest("end 时间格式无效，需为 RFC3339 或 YYYY-MM-DD")
			}
		}
		start = end.Add(-24 * time.Hour)
		if strings.TrimSpace(q.Start) != "" {
			start, err = parseHistoryTime(q.Start, loc, false)
			if err != nil {
				return time.Time{}, time.Time{}, false, httpx.BadRequest("start 时间格式无效，需为 RFC3339 或 YYYY-MM-DD")
			}
		}
		if start.After(end) {
			return time.Time{}, time.Time{}, false, httpx.BadRequest("start 不能晚于 end")
		}
		if end.After(now) && !start.After(now) {
			end = now
		}
		return start.UTC(), end.UTC(), false, nil
	}

	end = now.UTC()
	switch strings.ToLower(strings.TrimSpace(q.Range)) {
	case "", "24h":
		return end.Add(-24 * time.Hour), end, false, nil
	case "1h":
		return end.Add(-1 * time.Hour), end, false, nil
	case "6h":
		return end.Add(-6 * time.Hour), end, false, nil
	case "7d":
		return end.Add(-7 * 24 * time.Hour), end, false, nil
	case "30d":
		return end.Add(-30 * 24 * time.Hour), end, false, nil
	case "90d":
		return end.Add(-90 * 24 * time.Hour), end, false, nil
	case "1y":
		return end.AddDate(-1, 0, 0), end, false, nil
	case "all":
		return time.Time{}, end, true, nil
	default:
		return time.Time{}, time.Time{}, false, httpx.BadRequest("不支持的 range 参数，可选 1h/6h/24h/7d/30d/90d/1y/all")
	}
}

func resolveGranularity(raw string, start, end time.Time, isAll bool) (string, error) {
	g := strings.ToLower(strings.TrimSpace(raw))
	switch g {
	case "", "auto":
		if isAll {
			return "day", nil
		}
		span := end.Sub(start)
		switch {
		case span <= 65*time.Minute:
			return "raw", nil
		case span <= 25*time.Hour:
			return "minute", nil
		case span <= 7*24*time.Hour+time.Hour:
			return "15m", nil
		case span <= 90*24*time.Hour+time.Hour:
			return "hour", nil
		default:
			return "day", nil
		}
	case "raw", "minute", "15m", "hour", "day":
		return g, nil
	default:
		return "", httpx.BadRequest("不支持的 granularity 参数，可选 auto/raw/minute/15m/hour/day")
	}
}

func rawToHistoryPoint(p rawPoint) HistoryPoint {
	return HistoryPoint{
		TS:                  p.TS.UTC(),
		CPUPctAvg:           round2(p.CPUUsagePct),
		CPUPctMax:           round2(p.CPUUsagePct),
		Load1:               round2(p.Load1),
		Load5:               round2(p.Load5),
		Load15:              round2(p.Load15),
		MemUsedBytes:        p.MemUsedBytes,
		MemTotalBytes:       p.MemTotalBytes,
		DiskUsedBytes:       p.DiskUsedBytes,
		DiskTotalBytes:      p.DiskTotalBytes,
		DiskReadBpsAvg:      p.DiskReadBps,
		DiskReadBpsP95:      p.DiskReadBps,
		DiskReadBpsMax:      p.DiskReadBps,
		DiskWriteBpsAvg:     p.DiskWriteBps,
		DiskWriteBpsP95:     p.DiskWriteBps,
		DiskWriteBpsMax:     p.DiskWriteBps,
		DiskReadBytesDelta:  p.DiskReadBytesDelta,
		DiskWriteBytesDelta: p.DiskWriteBytesDelta,
		NetRxBpsAvg:         p.RxBps,
		NetRxBpsP95:         p.RxBps,
		NetRxBpsMax:         p.RxBps,
		NetTxBpsAvg:         p.TxBps,
		NetTxBpsP95:         p.TxBps,
		NetTxBpsMax:         p.TxBps,
		NetRxBytesDelta:     p.RxBytesDelta,
		NetTxBytesDelta:     p.TxBytesDelta,
		TempCAvg:            p.CPUTempC,
		TempCMax:            p.CPUTempC,
		PowerWAvg:           p.PowerTotalW,
		PowerWMax:           p.PowerTotalW,
		Temps:               p.Temps,
		Powers:              p.Powers,
		Disks:               p.Disks,
	}
}

func sampleToHistoryPoint(s MetricSampleRecord) HistoryPoint {
	rxP95 := s.NetRxBpsP95
	if rxP95 == 0 && s.NetRxBpsAvg > 0 {
		rxP95 = s.NetRxBpsAvg
	}
	txP95 := s.NetTxBpsP95
	if txP95 == 0 && s.NetTxBpsAvg > 0 {
		txP95 = s.NetTxBpsAvg
	}
	diskReadP95 := s.DiskReadBpsP95
	if diskReadP95 == 0 && s.DiskReadBpsAvg > 0 {
		diskReadP95 = s.DiskReadBpsAvg
	}
	diskWriteP95 := s.DiskWriteBpsP95
	if diskWriteP95 == 0 && s.DiskWriteBpsAvg > 0 {
		diskWriteP95 = s.DiskWriteBpsAvg
	}
	pt := HistoryPoint{
		TS:                  s.BucketAt.UTC(),
		CPUPctAvg:           round2(float64(s.CPUPctAvg)),
		CPUPctMax:           round2(float64(s.CPUPctMax)),
		Load1:               round2(float64(s.Load1)),
		Load5:               round2(float64(s.Load5)),
		Load15:              round2(float64(s.Load15)),
		MemUsedBytes:        s.MemUsedBytes,
		MemTotalBytes:       s.MemTotalBytes,
		DiskUsedBytes:       s.DiskUsedBytes,
		DiskTotalBytes:      s.DiskTotalBytes,
		DiskReadBpsAvg:      s.DiskReadBpsAvg,
		DiskReadBpsP95:      diskReadP95,
		DiskReadBpsMax:      s.DiskReadBpsMax,
		DiskWriteBpsAvg:     s.DiskWriteBpsAvg,
		DiskWriteBpsP95:     diskWriteP95,
		DiskWriteBpsMax:     s.DiskWriteBpsMax,
		DiskReadBytesDelta:  s.DiskReadBytesDelta,
		DiskWriteBytesDelta: s.DiskWriteBytesDelta,
		NetRxBpsAvg:         s.NetRxBpsAvg,
		NetRxBpsP95:         rxP95,
		NetRxBpsMax:         s.NetRxBpsMax,
		NetTxBpsAvg:         s.NetTxBpsAvg,
		NetTxBpsP95:         txP95,
		NetTxBpsMax:         s.NetTxBpsMax,
		NetRxBytesDelta:     s.NetRxBytesDelta,
		NetTxBytesDelta:     s.NetTxBytesDelta,
		TempCAvg:            f32PtrToF64Ptr(s.TempCAvg),
		TempCMax:            f32PtrToF64Ptr(s.TempCMax),
		PowerWAvg:           f32PtrToF64Ptr(s.PowerWAvg),
		PowerWMax:           f32PtrToF64Ptr(s.PowerWMax),
		Disks:               s.Disks,
	}
	if s.Sensors != nil {
		pt.Temps = s.Sensors.Temps
		pt.Powers = s.Sensors.Powers
	}
	return pt
}

func hourlyToHistoryPoint(h MetricHourlyRecord) HistoryPoint {
	rxP95 := h.NetRxBpsP95
	if rxP95 == 0 && h.NetRxBpsAvg > 0 {
		rxP95 = h.NetRxBpsAvg
	}
	txP95 := h.NetTxBpsP95
	if txP95 == 0 && h.NetTxBpsAvg > 0 {
		txP95 = h.NetTxBpsAvg
	}
	diskReadP95 := h.DiskReadBpsP95
	if diskReadP95 == 0 && h.DiskReadBpsAvg > 0 {
		diskReadP95 = h.DiskReadBpsAvg
	}
	diskWriteP95 := h.DiskWriteBpsP95
	if diskWriteP95 == 0 && h.DiskWriteBpsAvg > 0 {
		diskWriteP95 = h.DiskWriteBpsAvg
	}
	pt := HistoryPoint{
		TS:                  h.BucketAt.UTC(),
		CPUPctAvg:           round2(float64(h.CPUPctAvg)),
		CPUPctMax:           round2(float64(h.CPUPctMax)),
		Load1:               round2(float64(h.Load1Avg)),
		Load5:               round2(float64(h.Load5Avg)),
		Load15:              round2(float64(h.Load15Avg)),
		MemUsedBytes:        h.MemUsedAvg,
		MemTotalBytes:       h.MemTotalBytes,
		DiskUsedBytes:       h.DiskUsedAvg,
		DiskTotalBytes:      h.DiskTotalBytes,
		DiskReadBpsAvg:      h.DiskReadBpsAvg,
		DiskReadBpsP95:      diskReadP95,
		DiskReadBpsMax:      h.DiskReadBpsMax,
		DiskWriteBpsAvg:     h.DiskWriteBpsAvg,
		DiskWriteBpsP95:     diskWriteP95,
		DiskWriteBpsMax:     h.DiskWriteBpsMax,
		DiskReadBytesDelta:  h.DiskReadBytesDelta,
		DiskWriteBytesDelta: h.DiskWriteBytesDelta,
		NetRxBpsAvg:         h.NetRxBpsAvg,
		NetRxBpsP95:         rxP95,
		NetRxBpsMax:         h.NetRxBpsMax,
		NetTxBpsAvg:         h.NetTxBpsAvg,
		NetTxBpsP95:         txP95,
		NetTxBpsMax:         h.NetTxBpsMax,
		NetRxBytesDelta:     h.NetRxBytesDelta,
		NetTxBytesDelta:     h.NetTxBytesDelta,
		TempCAvg:            f32PtrToF64Ptr(h.TempCAvg),
		TempCMax:            f32PtrToF64Ptr(h.TempCMax),
		PowerWAvg:           f32PtrToF64Ptr(h.PowerWAvg),
		PowerWMax:           f32PtrToF64Ptr(h.PowerWMax),
		Disks:               h.Disks,
	}
	if h.Sensors != nil {
		pt.Temps = h.Sensors.Temps
		pt.Powers = h.Sensors.Powers
	}
	return pt
}

type groupAcc struct {
	ts                  time.Time
	weight              int64
	cpuSum              float64
	cpuMax              float64
	load1Sum            float64
	load1Max            float64
	load5Sum            float64
	load15Sum           float64
	memSum              int64
	memMax              int64
	memTotal            int64
	diskSum             int64
	diskMax             int64
	diskTotal           int64
	diskReadBpsSum      int64
	diskReadBpsMax      int64
	diskReadBpsVals     []int64
	diskReadP95Single   int64
	diskWriteBpsSum     int64
	diskWriteBpsMax     int64
	diskWriteBpsVals    []int64
	diskWriteP95Single  int64
	diskReadBytesDelta  int64
	diskWriteBytesDelta int64
	rxBpsSum            int64
	rxBpsMax            int64
	rxBpsVals           []int64
	rxP95Single         int64
	txBpsSum            int64
	txBpsMax            int64
	txBpsVals           []int64
	txP95Single         int64
	rxBytesDelta        int64
	txBytesDelta        int64
	tempSum             float64
	tempMax             float64
	tempWeight          int64
	powerSum            float64
	powerMax            float64
	powerWeight         int64
	tempSensors         map[string]*sensorSum
	powerSensors        map[string]*sensorSum
	disks               map[string]DiskUsageSnapshot
}

func (a *groupAcc) addSample(s MetricSampleRecord) {
	w := int64(s.SampleCount)
	if w <= 0 {
		w = 1
	}
	if a.weight == 0 {
		a.cpuMax = float64(s.CPUPctMax)
		a.load1Max = float64(s.Load1)
		a.memMax = s.MemUsedBytes
		a.diskMax = s.DiskUsedBytes
		a.diskReadBpsMax = s.DiskReadBpsMax
		a.diskWriteBpsMax = s.DiskWriteBpsMax
		a.rxBpsMax = s.NetRxBpsMax
		a.txBpsMax = s.NetTxBpsMax
	} else {
		if float64(s.CPUPctMax) > a.cpuMax {
			a.cpuMax = float64(s.CPUPctMax)
		}
		if float64(s.Load1) > a.load1Max {
			a.load1Max = float64(s.Load1)
		}
		if s.MemUsedBytes > a.memMax {
			a.memMax = s.MemUsedBytes
		}
		if s.DiskUsedBytes > a.diskMax {
			a.diskMax = s.DiskUsedBytes
		}
		if s.DiskReadBpsMax > a.diskReadBpsMax {
			a.diskReadBpsMax = s.DiskReadBpsMax
		}
		if s.DiskWriteBpsMax > a.diskWriteBpsMax {
			a.diskWriteBpsMax = s.DiskWriteBpsMax
		}
		if s.NetRxBpsMax > a.rxBpsMax {
			a.rxBpsMax = s.NetRxBpsMax
		}
		if s.NetTxBpsMax > a.txBpsMax {
			a.txBpsMax = s.NetTxBpsMax
		}
	}
	a.weight += w
	a.cpuSum += float64(s.CPUPctAvg) * float64(w)
	a.load1Sum += float64(s.Load1) * float64(w)
	a.load5Sum += float64(s.Load5) * float64(w)
	a.load15Sum += float64(s.Load15) * float64(w)
	a.memSum += s.MemUsedBytes * w
	a.memTotal = s.MemTotalBytes
	a.diskSum += s.DiskUsedBytes * w
	a.diskTotal = s.DiskTotalBytes

	a.diskReadBpsSum += s.DiskReadBpsAvg * w
	a.diskReadBpsVals = append(a.diskReadBpsVals, s.DiskReadBpsAvg)
	if len(a.diskReadBpsVals) == 1 {
		if s.DiskReadBpsP95 > 0 {
			a.diskReadP95Single = s.DiskReadBpsP95
		} else {
			a.diskReadP95Single = s.DiskReadBpsAvg
		}
	}
	a.diskWriteBpsSum += s.DiskWriteBpsAvg * w
	a.diskWriteBpsVals = append(a.diskWriteBpsVals, s.DiskWriteBpsAvg)
	if len(a.diskWriteBpsVals) == 1 {
		if s.DiskWriteBpsP95 > 0 {
			a.diskWriteP95Single = s.DiskWriteBpsP95
		} else {
			a.diskWriteP95Single = s.DiskWriteBpsAvg
		}
	}
	a.diskReadBytesDelta += s.DiskReadBytesDelta
	a.diskWriteBytesDelta += s.DiskWriteBytesDelta

	a.rxBpsSum += s.NetRxBpsAvg * w
	a.rxBpsVals = append(a.rxBpsVals, s.NetRxBpsAvg)
	if len(a.rxBpsVals) == 1 {
		if s.NetRxBpsP95 > 0 {
			a.rxP95Single = s.NetRxBpsP95
		} else {
			a.rxP95Single = s.NetRxBpsAvg
		}
	}
	a.txBpsSum += s.NetTxBpsAvg * w
	a.txBpsVals = append(a.txBpsVals, s.NetTxBpsAvg)
	if len(a.txBpsVals) == 1 {
		if s.NetTxBpsP95 > 0 {
			a.txP95Single = s.NetTxBpsP95
		} else {
			a.txP95Single = s.NetTxBpsAvg
		}
	}
	a.rxBytesDelta += s.NetRxBytesDelta
	a.txBytesDelta += s.NetTxBytesDelta

	if s.TempCAvg != nil {
		a.tempSum += float64(*s.TempCAvg) * float64(w)
		tmax := float64(*s.TempCAvg)
		if s.TempCMax != nil {
			tmax = float64(*s.TempCMax)
		}
		if a.tempWeight == 0 || tmax > a.tempMax {
			a.tempMax = tmax
		}
		a.tempWeight += w
	}
	if s.PowerWAvg != nil {
		a.powerSum += float64(*s.PowerWAvg) * float64(w)
		pmax := float64(*s.PowerWAvg)
		if s.PowerWMax != nil {
			pmax = float64(*s.PowerWMax)
		}
		if a.powerWeight == 0 || pmax > a.powerMax {
			a.powerMax = pmax
		}
		a.powerWeight += w
	}
	a.addSensorMap(s.Sensors)
	if len(s.Disks) > 0 {
		a.disks = cloneDiskMap(s.Disks)
	}
}

func (a *groupAcc) addHourly(h MetricHourlyRecord) {
	w := int64(h.SampleCount)
	if w <= 0 {
		w = 1
	}
	if a.weight == 0 {
		a.cpuMax = float64(h.CPUPctMax)
		a.load1Max = float64(h.Load1Max)
		a.memMax = h.MemUsedMax
		a.diskMax = h.DiskUsedMax
		a.diskReadBpsMax = h.DiskReadBpsMax
		a.diskWriteBpsMax = h.DiskWriteBpsMax
		a.rxBpsMax = h.NetRxBpsMax
		a.txBpsMax = h.NetTxBpsMax
	} else {
		if float64(h.CPUPctMax) > a.cpuMax {
			a.cpuMax = float64(h.CPUPctMax)
		}
		if float64(h.Load1Max) > a.load1Max {
			a.load1Max = float64(h.Load1Max)
		}
		if h.MemUsedMax > a.memMax {
			a.memMax = h.MemUsedMax
		}
		if h.DiskUsedMax > a.diskMax {
			a.diskMax = h.DiskUsedMax
		}
		if h.DiskReadBpsMax > a.diskReadBpsMax {
			a.diskReadBpsMax = h.DiskReadBpsMax
		}
		if h.DiskWriteBpsMax > a.diskWriteBpsMax {
			a.diskWriteBpsMax = h.DiskWriteBpsMax
		}
		if h.NetRxBpsMax > a.rxBpsMax {
			a.rxBpsMax = h.NetRxBpsMax
		}
		if h.NetTxBpsMax > a.txBpsMax {
			a.txBpsMax = h.NetTxBpsMax
		}
	}
	a.weight += w
	a.cpuSum += float64(h.CPUPctAvg) * float64(w)
	a.load1Sum += float64(h.Load1Avg) * float64(w)
	a.load5Sum += float64(h.Load5Avg) * float64(w)
	a.load15Sum += float64(h.Load15Avg) * float64(w)
	a.memSum += h.MemUsedAvg * w
	a.memTotal = h.MemTotalBytes
	a.diskSum += h.DiskUsedAvg * w
	a.diskTotal = h.DiskTotalBytes

	a.diskReadBpsSum += h.DiskReadBpsAvg * w
	a.diskReadBpsVals = append(a.diskReadBpsVals, h.DiskReadBpsAvg)
	if len(a.diskReadBpsVals) == 1 {
		if h.DiskReadBpsP95 > 0 {
			a.diskReadP95Single = h.DiskReadBpsP95
		} else {
			a.diskReadP95Single = h.DiskReadBpsAvg
		}
	}
	a.diskWriteBpsSum += h.DiskWriteBpsAvg * w
	a.diskWriteBpsVals = append(a.diskWriteBpsVals, h.DiskWriteBpsAvg)
	if len(a.diskWriteBpsVals) == 1 {
		if h.DiskWriteBpsP95 > 0 {
			a.diskWriteP95Single = h.DiskWriteBpsP95
		} else {
			a.diskWriteP95Single = h.DiskWriteBpsAvg
		}
	}
	a.diskReadBytesDelta += h.DiskReadBytesDelta
	a.diskWriteBytesDelta += h.DiskWriteBytesDelta

	a.rxBpsSum += h.NetRxBpsAvg * w
	a.rxBpsVals = append(a.rxBpsVals, h.NetRxBpsAvg)
	if len(a.rxBpsVals) == 1 {
		if h.NetRxBpsP95 > 0 {
			a.rxP95Single = h.NetRxBpsP95
		} else {
			a.rxP95Single = h.NetRxBpsAvg
		}
	}
	a.txBpsSum += h.NetTxBpsAvg * w
	a.txBpsVals = append(a.txBpsVals, h.NetTxBpsAvg)
	if len(a.txBpsVals) == 1 {
		if h.NetTxBpsP95 > 0 {
			a.txP95Single = h.NetTxBpsP95
		} else {
			a.txP95Single = h.NetTxBpsAvg
		}
	}
	a.rxBytesDelta += h.NetRxBytesDelta
	a.txBytesDelta += h.NetTxBytesDelta

	if h.TempCAvg != nil {
		a.tempSum += float64(*h.TempCAvg) * float64(w)
		tmax := float64(*h.TempCAvg)
		if h.TempCMax != nil {
			tmax = float64(*h.TempCMax)
		}
		if a.tempWeight == 0 || tmax > a.tempMax {
			a.tempMax = tmax
		}
		a.tempWeight += w
	}
	if h.PowerWAvg != nil {
		a.powerSum += float64(*h.PowerWAvg) * float64(w)
		pmax := float64(*h.PowerWAvg)
		if h.PowerWMax != nil {
			pmax = float64(*h.PowerWMax)
		}
		if a.powerWeight == 0 || pmax > a.powerMax {
			a.powerMax = pmax
		}
		a.powerWeight += w
	}
	a.addSensorMap(h.Sensors)
	if len(h.Disks) > 0 {
		a.disks = cloneDiskMap(h.Disks)
	}
}

func (a *groupAcc) addSensorMap(sj *SensorBucketJSON) {
	if sj == nil {
		return
	}
	if len(sj.Temps) > 0 {
		if a.tempSensors == nil {
			a.tempSensors = make(map[string]*sensorSum, len(sj.Temps))
		}
		for k, v := range sj.Temps {
			s := a.tempSensors[k]
			if s == nil {
				s = &sensorSum{}
				a.tempSensors[k] = s
			}
			s.sum += v
			s.count++
		}
	}
	if len(sj.Powers) > 0 {
		if a.powerSensors == nil {
			a.powerSensors = make(map[string]*sensorSum, len(sj.Powers))
		}
		for k, v := range sj.Powers {
			s := a.powerSensors[k]
			if s == nil {
				s = &sensorSum{}
				a.powerSensors[k] = s
			}
			s.sum += v
			s.count++
		}
	}
}

func (a *groupAcc) sensorsJSON() *SensorBucketJSON {
	if len(a.tempSensors) == 0 && len(a.powerSensors) == 0 {
		return nil
	}
	out := &SensorBucketJSON{}
	if len(a.tempSensors) > 0 {
		out.Temps = make(map[string]float64, len(a.tempSensors))
		for k, s := range a.tempSensors {
			out.Temps[k] = round2(s.sum / float64(s.count))
		}
	}
	if len(a.powerSensors) > 0 {
		out.Powers = make(map[string]float64, len(a.powerSensors))
		for k, s := range a.powerSensors {
			out.Powers[k] = round2(s.sum / float64(s.count))
		}
	}
	return out
}

func (a *groupAcc) netRxP95() int64 {
	if len(a.rxBpsVals) >= 2 {
		return percentile95Int64(a.rxBpsVals)
	}
	return a.rxP95Single
}

func (a *groupAcc) netTxP95() int64 {
	if len(a.txBpsVals) >= 2 {
		return percentile95Int64(a.txBpsVals)
	}
	return a.txP95Single
}

func (a *groupAcc) diskReadP95() int64 {
	if len(a.diskReadBpsVals) >= 2 {
		return percentile95Int64(a.diskReadBpsVals)
	}
	return a.diskReadP95Single
}

func (a *groupAcc) diskWriteP95() int64 {
	if len(a.diskWriteBpsVals) >= 2 {
		return percentile95Int64(a.diskWriteBpsVals)
	}
	return a.diskWriteP95Single
}

func percentile95Int64(vals []int64) int64 {
	n := len(vals)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return vals[0]
	}
	cp := make([]int64, n)
	copy(cp, vals)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(math.Ceil(float64(n)*0.95)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return cp[idx]
}

func (a *groupAcc) toHistoryPoint() HistoryPoint {
	w := a.weight
	if w <= 0 {
		w = 1
	}
	pt := HistoryPoint{
		TS:                  a.ts.UTC(),
		CPUPctAvg:           round2(a.cpuSum / float64(w)),
		CPUPctMax:           round2(a.cpuMax),
		Load1:               round2(a.load1Sum / float64(w)),
		Load5:               round2(a.load5Sum / float64(w)),
		Load15:              round2(a.load15Sum / float64(w)),
		MemUsedBytes:        a.memSum / w,
		MemTotalBytes:       a.memTotal,
		DiskUsedBytes:       a.diskSum / w,
		DiskTotalBytes:      a.diskTotal,
		DiskReadBpsAvg:      a.diskReadBpsSum / w,
		DiskReadBpsP95:      a.diskReadP95(),
		DiskReadBpsMax:      a.diskReadBpsMax,
		DiskWriteBpsAvg:     a.diskWriteBpsSum / w,
		DiskWriteBpsP95:     a.diskWriteP95(),
		DiskWriteBpsMax:     a.diskWriteBpsMax,
		DiskReadBytesDelta:  a.diskReadBytesDelta,
		DiskWriteBytesDelta: a.diskWriteBytesDelta,
		NetRxBpsAvg:         a.rxBpsSum / w,
		NetRxBpsP95:         a.netRxP95(),
		NetRxBpsMax:         a.rxBpsMax,
		NetTxBpsAvg:         a.txBpsSum / w,
		NetTxBpsP95:         a.netTxP95(),
		NetTxBpsMax:         a.txBpsMax,
		NetRxBytesDelta:     a.rxBytesDelta,
		NetTxBytesDelta:     a.txBytesDelta,
		Disks:               cloneDiskMap(a.disks),
	}
	if a.tempWeight > 0 {
		avg := round2(a.tempSum / float64(a.tempWeight))
		mx := round2(a.tempMax)
		pt.TempCAvg = &avg
		pt.TempCMax = &mx
	}
	if a.powerWeight > 0 {
		avg := round2(a.powerSum / float64(a.powerWeight))
		mx := round2(a.powerMax)
		pt.PowerWAvg = &avg
		pt.PowerWMax = &mx
	}
	if sj := a.sensorsJSON(); sj != nil {
		pt.Temps = sj.Temps
		pt.Powers = sj.Powers
	}
	return pt
}

func aggregateSamplesToHourly(samples []MetricSampleRecord) []MetricHourlyRecord {
	type hkey struct {
		userID int64
		nodeID string
		hour   int64
	}
	groups := make(map[hkey]*groupAcc)
	order := make([]hkey, 0)
	for _, s := range samples {
		hTS := s.BucketAt.UTC().Truncate(time.Hour)
		k := hkey{userID: s.UserID, nodeID: s.NodeID, hour: hTS.Unix()}
		acc := groups[k]
		if acc == nil {
			acc = &groupAcc{ts: hTS}
			groups[k] = acc
			order = append(order, k)
		}
		acc.addSample(s)
	}
	out := make([]MetricHourlyRecord, 0, len(order))
	for _, k := range order {
		a := groups[k]
		w := a.weight
		if w <= 0 {
			w = 1
		}
		hr := MetricHourlyRecord{
			UserID:              k.userID,
			NodeID:              k.nodeID,
			BucketAt:            a.ts,
			SampleCount:         int32(minInt64(w, math.MaxInt32)),
			CPUPctAvg:           float32(a.cpuSum / float64(w)),
			CPUPctMax:           float32(a.cpuMax),
			Load1Avg:            float32(a.load1Sum / float64(w)),
			Load1Max:            float32(a.load1Max),
			Load5Avg:            float32(a.load5Sum / float64(w)),
			Load15Avg:           float32(a.load15Sum / float64(w)),
			MemUsedAvg:          a.memSum / w,
			MemUsedMax:          a.memMax,
			MemTotalBytes:       a.memTotal,
			DiskUsedAvg:         a.diskSum / w,
			DiskUsedMax:         a.diskMax,
			DiskTotalBytes:      a.diskTotal,
			DiskReadBpsAvg:      a.diskReadBpsSum / w,
			DiskReadBpsP95:      a.diskReadP95(),
			DiskReadBpsMax:      a.diskReadBpsMax,
			DiskWriteBpsAvg:     a.diskWriteBpsSum / w,
			DiskWriteBpsP95:     a.diskWriteP95(),
			DiskWriteBpsMax:     a.diskWriteBpsMax,
			DiskReadBytesDelta:  a.diskReadBytesDelta,
			DiskWriteBytesDelta: a.diskWriteBytesDelta,
			NetRxBpsAvg:         a.rxBpsSum / w,
			NetRxBpsP95:         a.netRxP95(),
			NetRxBpsMax:         a.rxBpsMax,
			NetTxBpsAvg:         a.txBpsSum / w,
			NetTxBpsP95:         a.netTxP95(),
			NetTxBpsMax:         a.txBpsMax,
			NetRxBytesDelta:     a.rxBytesDelta,
			NetTxBytesDelta:     a.txBytesDelta,
			Sensors:             a.sensorsJSON(),
			Disks:               cloneDiskMap(a.disks),
		}
		if a.tempWeight > 0 {
			avg := float32(a.tempSum / float64(a.tempWeight))
			mx := float32(a.tempMax)
			hr.TempCAvg = &avg
			hr.TempCMax = &mx
		}
		if a.powerWeight > 0 {
			avg := float32(a.powerSum / float64(a.powerWeight))
			mx := float32(a.powerMax)
			hr.PowerWAvg = &avg
			hr.PowerWMax = &mx
		}
		out = append(out, hr)
	}
	return out
}

func bucketSamples(samples []MetricSampleRecord, dur time.Duration) []HistoryPoint {
	groups := make(map[int64]*groupAcc)
	order := make([]int64, 0)
	for _, s := range samples {
		bTS := s.BucketAt.UTC().Truncate(dur)
		k := bTS.Unix()
		acc := groups[k]
		if acc == nil {
			acc = &groupAcc{ts: bTS}
			groups[k] = acc
			order = append(order, k)
		}
		acc.addSample(s)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := make([]HistoryPoint, 0, len(order))
	for _, k := range order {
		out = append(out, groups[k].toHistoryPoint())
	}
	return out
}

func bucketHourlyByDay(hourly []MetricHourlyRecord, loc *time.Location) []HistoryPoint {
	groups := make(map[int64]*groupAcc)
	order := make([]int64, 0)
	for _, h := range hourly {
		local := h.BucketAt.In(loc)
		dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		k := dayStart.Unix()
		acc := groups[k]
		if acc == nil {
			acc = &groupAcc{ts: dayStart.UTC()}
			groups[k] = acc
			order = append(order, k)
		}
		acc.addHourly(h)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := make([]HistoryPoint, 0, len(order))
	for _, k := range order {
		out = append(out, groups[k].toHistoryPoint())
	}
	return out
}

func marshalSensorsJSON(s *SensorBucketJSON) []byte {
	if s == nil || (len(s.Temps) == 0 && len(s.Powers) == 0) {
		return nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	return b
}

func unmarshalSensorsJSON(raw []byte) *SensorBucketJSON {
	if len(raw) == 0 {
		return nil
	}
	var s SensorBucketJSON
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil
	}
	if len(s.Temps) == 0 && len(s.Powers) == 0 {
		return nil
	}
	return &s
}

func marshalDisksJSON(disks []PhysicalDisk) []byte {
	if len(disks) == 0 {
		return []byte("[]")
	}
	b, err := json.Marshal(disks)
	if err != nil {
		return []byte("[]")
	}
	return b
}

func unmarshalDisksJSON(raw []byte) []PhysicalDisk {
	if len(raw) == 0 {
		return []PhysicalDisk{}
	}
	var disks []PhysicalDisk
	if err := json.Unmarshal(raw, &disks); err != nil || disks == nil {
		return []PhysicalDisk{}
	}
	return disks
}

type diskBucketWire struct {
	U int64 `json:"u"`
	T int64 `json:"t"`
}

func buildDiskSnapshotMap(disks []PhysicalDisk) map[string]DiskUsageSnapshot {
	if len(disks) == 0 {
		return nil
	}
	var out map[string]DiskUsageSnapshot
	for _, d := range disks {
		if d.Device == "" || d.FSTotalBytes <= 0 {
			continue
		}
		if out == nil {
			out = make(map[string]DiskUsageSnapshot, len(disks))
		}
		used := d.FSUsedBytes
		if used > d.FSTotalBytes {
			used = d.FSTotalBytes
		}
		out[d.Device] = DiskUsageSnapshot{
			UsedBytes:  used,
			TotalBytes: d.FSTotalBytes,
		}
	}
	return out
}

func cloneDiskMap(in map[string]DiskUsageSnapshot) map[string]DiskUsageSnapshot {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]DiskUsageSnapshot, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func marshalDiskBucketJSON(disks map[string]DiskUsageSnapshot) []byte {
	if len(disks) == 0 {
		return nil
	}
	wire := make(map[string]diskBucketWire, len(disks))
	for k, v := range disks {
		wire[k] = diskBucketWire{U: v.UsedBytes, T: v.TotalBytes}
	}
	b, err := json.Marshal(wire)
	if err != nil {
		return nil
	}
	return b
}

func unmarshalDiskBucketJSON(raw []byte) map[string]DiskUsageSnapshot {
	if len(raw) == 0 {
		return nil
	}
	var wire map[string]diskBucketWire
	if err := json.Unmarshal(raw, &wire); err != nil || len(wire) == 0 {
		return nil
	}
	out := make(map[string]DiskUsageSnapshot, len(wire))
	for k, v := range wire {
		out[k] = DiskUsageSnapshot{UsedBytes: v.U, TotalBytes: v.T}
	}
	return out
}

func clampNonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func clampNonNegFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func isValidTemp(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > -50 && v < 200
}

func isValidPower(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v < 100000
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func f32PtrToF64Ptr(p *float32) *float64 {
	if p == nil {
		return nil
	}
	v := round2(float64(*p))
	return &v
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
