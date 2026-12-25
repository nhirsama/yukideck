package probe

import (
	"sort"
	"sync"
	"time"
)

const (
	onlineThreshold       = 12 * time.Second
	ringBufferCap         = 1200 // ~1 hour at 3s heartbeat
	offlineEvictThreshold = 2 * time.Hour
	maxSSEPerUser         = 16
	sseTickInterval       = 2 * time.Second
	sseSubBufSize         = 16
)

type nodeKey struct {
	UserID int64
	NodeID string
}

type rawPoint struct {
	TS                  time.Time
	CPUUsagePct         float64
	Load1               float64
	Load5               float64
	Load15              float64
	MemUsedBytes        int64
	MemTotalBytes       int64
	DiskUsedBytes       int64
	DiskTotalBytes      int64
	DiskReadBps         int64
	DiskWriteBps        int64
	DiskReadBytesDelta  int64
	DiskWriteBytesDelta int64
	RxBps               int64
	TxBps               int64
	RxBytesDelta        int64
	TxBytesDelta        int64
	CPUTempC            *float64
	PowerTotalW         *float64
	Temps               map[string]float64
	Powers              map[string]float64
	Disks               map[string]DiskUsageSnapshot
}

type ringBuffer struct {
	buf   []rawPoint
	head  int
	count int
}

func (rb *ringBuffer) push(p rawPoint) {
	if len(rb.buf) == 0 {
		rb.buf = make([]rawPoint, ringBufferCap)
	}
	if rb.count < ringBufferCap {
		idx := (rb.head + rb.count) % ringBufferCap
		rb.buf[idx] = p
		rb.count++
		return
	}
	rb.buf[rb.head] = p
	rb.head = (rb.head + 1) % ringBufferCap
}

func (rb *ringBuffer) sliceSince(start, end time.Time) []rawPoint {
	if rb.count == 0 {
		return nil
	}
	out := make([]rawPoint, 0, rb.count)
	for i := 0; i < rb.count; i++ {
		p := rb.buf[(rb.head+i)%ringBufferCap]
		if !start.IsZero() && p.TS.Before(start) {
			continue
		}
		if !end.IsZero() && p.TS.After(end) {
			continue
		}
		out = append(out, p)
	}
	return out
}

type sensorSum struct {
	sum   float64
	count int
}

type minuteBucket struct {
	UserID              int64
	NodeID              string
	BucketAt            time.Time
	SampleCount         int
	CPUPctSum           float64
	CPUPctMax           float64
	Load1               float64
	Load5               float64
	Load15              float64
	MemUsedSum          int64
	MemTotalBytes       int64
	DiskUsedBytes       int64
	DiskTotalBytes      int64
	DiskReadBpsSum      int64
	DiskReadBpsMax      int64
	DiskReadBpsSamples  []int64
	DiskWriteBpsSum     int64
	DiskWriteBpsMax     int64
	DiskWriteBpsSamples []int64
	DiskReadBytesDelta  int64
	DiskWriteBytesDelta int64
	NetRxBpsSum         int64
	NetRxBpsMax         int64
	NetRxBpsSamples     []int64
	NetTxBpsSum         int64
	NetTxBpsMax         int64
	NetTxBpsSamples     []int64
	NetRxBytesDelta     int64
	NetTxBytesDelta     int64
	TempSum             float64
	TempMax             float64
	TempCount           int
	PowerSum            float64
	PowerMax            float64
	PowerCount          int
	TempSensors         map[string]*sensorSum
	PowerSensors        map[string]*sensorSum
	Disks               map[string]DiskUsageSnapshot
}

func newMinuteBucket(userID int64, nodeID string, bucketAt time.Time) *minuteBucket {
	return &minuteBucket{
		UserID:   userID,
		NodeID:   nodeID,
		BucketAt: bucketAt,
	}
}

func (b *minuteBucket) add(p rawPoint) {
	b.SampleCount++
	b.CPUPctSum += p.CPUUsagePct
	if b.SampleCount == 1 || p.CPUUsagePct > b.CPUPctMax {
		b.CPUPctMax = p.CPUUsagePct
	}
	b.Load1 = p.Load1
	b.Load5 = p.Load5
	b.Load15 = p.Load15
	b.MemUsedSum += p.MemUsedBytes
	b.MemTotalBytes = p.MemTotalBytes
	b.DiskUsedBytes = p.DiskUsedBytes
	b.DiskTotalBytes = p.DiskTotalBytes
	if len(p.Disks) > 0 {
		b.Disks = cloneDiskMap(p.Disks)
	}

	b.DiskReadBpsSum += p.DiskReadBps
	if b.SampleCount == 1 || p.DiskReadBps > b.DiskReadBpsMax {
		b.DiskReadBpsMax = p.DiskReadBps
	}
	if len(b.DiskReadBpsSamples) < 120 {
		b.DiskReadBpsSamples = append(b.DiskReadBpsSamples, p.DiskReadBps)
	}
	b.DiskWriteBpsSum += p.DiskWriteBps
	if b.SampleCount == 1 || p.DiskWriteBps > b.DiskWriteBpsMax {
		b.DiskWriteBpsMax = p.DiskWriteBps
	}
	if len(b.DiskWriteBpsSamples) < 120 {
		b.DiskWriteBpsSamples = append(b.DiskWriteBpsSamples, p.DiskWriteBps)
	}
	b.DiskReadBytesDelta += p.DiskReadBytesDelta
	b.DiskWriteBytesDelta += p.DiskWriteBytesDelta

	b.NetRxBpsSum += p.RxBps
	if b.SampleCount == 1 || p.RxBps > b.NetRxBpsMax {
		b.NetRxBpsMax = p.RxBps
	}
	if len(b.NetRxBpsSamples) < 120 {
		b.NetRxBpsSamples = append(b.NetRxBpsSamples, p.RxBps)
	}
	b.NetTxBpsSum += p.TxBps
	if b.SampleCount == 1 || p.TxBps > b.NetTxBpsMax {
		b.NetTxBpsMax = p.TxBps
	}
	if len(b.NetTxBpsSamples) < 120 {
		b.NetTxBpsSamples = append(b.NetTxBpsSamples, p.TxBps)
	}
	b.NetRxBytesDelta += p.RxBytesDelta
	b.NetTxBytesDelta += p.TxBytesDelta

	if p.CPUTempC != nil {
		v := *p.CPUTempC
		b.TempSum += v
		if b.TempCount == 0 || v > b.TempMax {
			b.TempMax = v
		}
		b.TempCount++
	}
	if p.PowerTotalW != nil {
		v := *p.PowerTotalW
		b.PowerSum += v
		if b.PowerCount == 0 || v > b.PowerMax {
			b.PowerMax = v
		}
		b.PowerCount++
	}
	if len(p.Temps) > 0 {
		if b.TempSensors == nil {
			b.TempSensors = make(map[string]*sensorSum, len(p.Temps))
		}
		for k, v := range p.Temps {
			acc := b.TempSensors[k]
			if acc == nil {
				acc = &sensorSum{}
				b.TempSensors[k] = acc
			}
			acc.sum += v
			acc.count++
		}
	}
	if len(p.Powers) > 0 {
		if b.PowerSensors == nil {
			b.PowerSensors = make(map[string]*sensorSum, len(p.Powers))
		}
		for k, v := range p.Powers {
			acc := b.PowerSensors[k]
			if acc == nil {
				acc = &sensorSum{}
				b.PowerSensors[k] = acc
			}
			acc.sum += v
			acc.count++
		}
	}
}

func (b *minuteBucket) toRecord() MetricSampleRecord {
	n := b.SampleCount
	if n <= 0 {
		n = 1
	}
	rec := MetricSampleRecord{
		UserID:              b.UserID,
		NodeID:              b.NodeID,
		BucketAt:            b.BucketAt,
		SampleCount:         int16(minInt(n, 32767)),
		CPUPctAvg:           float32(b.CPUPctSum / float64(n)),
		CPUPctMax:           float32(b.CPUPctMax),
		Load1:               float32(b.Load1),
		Load5:               float32(b.Load5),
		Load15:              float32(b.Load15),
		MemUsedBytes:        b.MemUsedSum / int64(n),
		MemTotalBytes:       b.MemTotalBytes,
		DiskUsedBytes:       b.DiskUsedBytes,
		DiskTotalBytes:      b.DiskTotalBytes,
		DiskReadBpsAvg:      b.DiskReadBpsSum / int64(n),
		DiskReadBpsP95:      percentile95Int64(b.DiskReadBpsSamples),
		DiskReadBpsMax:      b.DiskReadBpsMax,
		DiskWriteBpsAvg:     b.DiskWriteBpsSum / int64(n),
		DiskWriteBpsP95:     percentile95Int64(b.DiskWriteBpsSamples),
		DiskWriteBpsMax:     b.DiskWriteBpsMax,
		DiskReadBytesDelta:  b.DiskReadBytesDelta,
		DiskWriteBytesDelta: b.DiskWriteBytesDelta,
		NetRxBpsAvg:         b.NetRxBpsSum / int64(n),
		NetRxBpsP95:         percentile95Int64(b.NetRxBpsSamples),
		NetRxBpsMax:         b.NetRxBpsMax,
		NetTxBpsAvg:         b.NetTxBpsSum / int64(n),
		NetTxBpsP95:         percentile95Int64(b.NetTxBpsSamples),
		NetTxBpsMax:         b.NetTxBpsMax,
		NetRxBytesDelta:     b.NetRxBytesDelta,
		NetTxBytesDelta:     b.NetTxBytesDelta,
		Disks:               cloneDiskMap(b.Disks),
	}
	if b.TempCount > 0 {
		avg := float32(b.TempSum / float64(b.TempCount))
		mx := float32(b.TempMax)
		rec.TempCAvg = &avg
		rec.TempCMax = &mx
	}
	if b.PowerCount > 0 {
		avg := float32(b.PowerSum / float64(b.PowerCount))
		mx := float32(b.PowerMax)
		rec.PowerWAvg = &avg
		rec.PowerWMax = &mx
	}
	if len(b.TempSensors) > 0 || len(b.PowerSensors) > 0 {
		sj := &SensorBucketJSON{}
		if len(b.TempSensors) > 0 {
			sj.Temps = make(map[string]float64, len(b.TempSensors))
			for k, acc := range b.TempSensors {
				sj.Temps[k] = round2(acc.sum / float64(acc.count))
			}
		}
		if len(b.PowerSensors) > 0 {
			sj.Powers = make(map[string]float64, len(b.PowerSensors))
			for k, acc := range b.PowerSensors {
				sj.Powers[k] = round2(acc.sum / float64(acc.count))
			}
		}
		rec.Sensors = sj
	}
	return rec
}

// nodeRuntime holds live in-memory metrics and ledger state for one node.
type nodeRuntime struct {
	UptimeSeconds int64
	CPUUsagePct   float64
	Load1         float64
	Load5         float64
	Load15        float64
	MemUsedBytes  int64
	MemTotalBytes int64
	DiskUsedBytes int64
	DiskTotal     int64
	DiskReadBps   int64
	DiskWriteBps  int64
	PhysicalDisks []PhysicalDisk
	RxBps         int64
	TxBps         int64
	Sensors       *SensorSnapshot

	LastBootID      string
	LastBootRxBytes int64
	LastBootTxBytes int64
	TotalRxBytes    int64
	TotalTxBytes    int64
	TrafficResetAt  *time.Time

	HasTempSensor  bool
	HasPowerSensor bool
	HasDiskIO      bool
	LastSeenAt     time.Time

	Ring   *ringBuffer
	Active *minuteBucket
	Dirty  bool
}

type FlushNodeState struct {
	UserID          int64
	NodeID          string
	DiskTotalBytes  int64
	DiskUsedBytes   int64
	PhysicalDisks   []PhysicalDisk
	LastBootID      string
	LastBootRxBytes int64
	LastBootTxBytes int64
	TotalRxBytes    int64
	TotalTxBytes    int64
	HasTempSensor   bool
	HasPowerSensor  bool
	HasDiskIO       bool
	LastSeenAt      time.Time
}

type SSESubscriber struct {
	userID int64
	ch     chan ProbeStreamEvent
	closed bool
}

func (s *SSESubscriber) Events() <-chan ProbeStreamEvent {
	return s.ch
}

type Hub struct {
	mu              sync.RWMutex
	nodes           map[nodeKey]*nodeRuntime
	pendingSamples  []MetricSampleRecord
	subs            map[int64][]*SSESubscriber
	dirtyUsers      map[int64]struct{}
	lastOnlineState map[nodeKey]bool
}

func NewHub() *Hub {
	return &Hub{
		nodes:           make(map[nodeKey]*nodeRuntime),
		subs:            make(map[int64][]*SSESubscriber),
		dirtyUsers:      make(map[int64]struct{}),
		lastOnlineState: make(map[nodeKey]bool),
	}
}

func (h *Hub) Subscribe(userID int64) *SSESubscriber {
	sub := &SSESubscriber{
		userID: userID,
		ch:     make(chan ProbeStreamEvent, sseSubBufSize),
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	list := h.subs[userID]
	if len(list) >= maxSSEPerUser {
		evicted := list[0]
		if !evicted.closed {
			evicted.closed = true
			close(evicted.ch)
		}
		list = list[1:]
	}
	h.subs[userID] = append(list, sub)
	return sub
}

func (h *Hub) Unsubscribe(sub *SSESubscriber) {
	if sub == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.subs[sub.userID]
	for i, s := range list {
		if s == sub {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(h.subs, sub.userID)
		delete(h.dirtyUsers, sub.userID)
	} else {
		h.subs[sub.userID] = list
	}
	if !sub.closed {
		sub.closed = true
		close(sub.ch)
	}
}

func (h *Hub) BroadcastImmediate(userID int64, ev ProbeStreamEvent) {
	h.mu.RLock()
	subs := append([]*SSESubscriber(nil), h.subs[userID]...)
	h.mu.RUnlock()
	for _, s := range subs {
		select {
		case s.ch <- ev:
		default:
		}
	}
}

func (h *Hub) ActiveSubscriberUsers(now time.Time) []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) == 0 {
		return nil
	}
	// Detect any online -> offline transitions for users with active SSE listeners.
	for key, rt := range h.nodes {
		if _, hasSubs := h.subs[key.UserID]; !hasSubs {
			continue
		}
		online := isOnline(rt.LastSeenAt, now)
		if prev, exists := h.lastOnlineState[key]; !exists || prev != online {
			h.lastOnlineState[key] = online
			h.dirtyUsers[key.UserID] = struct{}{}
		}
	}
	out := make([]int64, 0, len(h.dirtyUsers))
	for uid := range h.dirtyUsers {
		if len(h.subs[uid]) > 0 {
			out = append(out, uid)
		}
		delete(h.dirtyUsers, uid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ApplyReport updates live in-memory state, computes boot_id traffic delta, records ring buffer & minute bucket.
func (h *Hub) ApplyReport(
	userID int64,
	nodeID string,
	dbNode *NodeRecord,
	req ReportRequest,
	disks []PhysicalDisk,
	sensors *SensorSnapshot,
	now time.Time,
) (totalRx, totalTx, lastBootRx, lastBootTx int64, lastBootID string) {
	key := nodeKey{UserID: userID, NodeID: nodeID}
	h.mu.Lock()
	defer h.mu.Unlock()

	rt := h.nodes[key]
	if rt == nil {
		rt = &nodeRuntime{
			Ring: &ringBuffer{},
		}
		if dbNode != nil {
			rt.LastBootID = dbNode.LastBootID
			rt.LastBootRxBytes = dbNode.LastBootRxBytes
			rt.LastBootTxBytes = dbNode.LastBootTxBytes
			rt.TotalRxBytes = dbNode.TotalRxBytes
			rt.TotalTxBytes = dbNode.TotalTxBytes
			rt.TrafficResetAt = dbNode.TrafficResetAt
			rt.HasTempSensor = dbNode.HasTempSensor
			rt.HasPowerSensor = dbNode.HasPowerSensor
			rt.HasDiskIO = dbNode.HasDiskIO
			rt.PhysicalDisks = dbNode.PhysicalDisks
		}
		h.nodes[key] = rt
	}

	// Boot-ID monotonic traffic ledger calculation.
	bootID := req.Network.BootID
	bootRx := clampNonNeg(req.Network.BootRxBytes)
	bootTx := clampNonNeg(req.Network.BootTxBytes)

	var deltaRx, deltaTx int64
	if rt.LastBootID == "" {
		// First heartbeat ever for this node.
		if rt.TrafficResetAt == nil {
			rt.TotalRxBytes = bootRx
			rt.TotalTxBytes = bootTx
		}
		rt.LastBootID = bootID
		rt.LastBootRxBytes = bootRx
		rt.LastBootTxBytes = bootTx
	} else if bootID != "" && bootID == rt.LastBootID {
		// Same boot cycle: take non-negative delta; protect against counter reset/wrap.
		if bootRx >= rt.LastBootRxBytes {
			deltaRx = bootRx - rt.LastBootRxBytes
		} else {
			deltaRx = bootRx
		}
		if bootTx >= rt.LastBootTxBytes {
			deltaTx = bootTx - rt.LastBootTxBytes
		} else {
			deltaTx = bootTx
		}
		rt.TotalRxBytes += deltaRx
		rt.TotalTxBytes += deltaTx
		rt.LastBootRxBytes = bootRx
		rt.LastBootTxBytes = bootTx
	} else {
		// Host rebooted (new boot_id): previous boot already accumulated up to last heartbeat.
		deltaRx = bootRx
		deltaTx = bootTx
		rt.TotalRxBytes += deltaRx
		rt.TotalTxBytes += deltaTx
		rt.LastBootID = bootID
		rt.LastBootRxBytes = bootRx
		rt.LastBootTxBytes = bootTx
	}

	// Live metrics update.
	rt.UptimeSeconds = clampNonNeg(req.UptimeSeconds)
	rt.CPUUsagePct = clampPct(req.CPU.UsagePct)
	rt.Load1 = clampNonNegFloat(req.CPU.Load1)
	rt.Load5 = clampNonNegFloat(req.CPU.Load5)
	rt.Load15 = clampNonNegFloat(req.CPU.Load15)
	rt.MemTotalBytes = clampNonNeg(req.Memory.TotalBytes)
	rt.MemUsedBytes = clampNonNeg(req.Memory.UsedBytes)
	if rt.MemTotalBytes > 0 && rt.MemUsedBytes > rt.MemTotalBytes {
		rt.MemUsedBytes = rt.MemTotalBytes
	}
	rt.DiskTotal = clampNonNeg(req.Disk.TotalBytes)
	rt.DiskUsedBytes = clampNonNeg(req.Disk.UsedBytes)
	if rt.DiskTotal > 0 && rt.DiskUsedBytes > rt.DiskTotal {
		rt.DiskUsedBytes = rt.DiskTotal
	}
	if disks != nil {
		rt.PhysicalDisks = disks
	}
	rt.DiskReadBps = clampNonNeg(req.Disk.ReadBps)
	rt.DiskWriteBps = clampNonNeg(req.Disk.WriteBps)
	diskReadDelta := clampNonNeg(req.Disk.ReadBytesDelta)
	diskWriteDelta := clampNonNeg(req.Disk.WriteBytesDelta)
	if rt.DiskReadBps > 0 || rt.DiskWriteBps > 0 || diskReadDelta > 0 || diskWriteDelta > 0 {
		rt.HasDiskIO = true
	}
	rt.RxBps = clampNonNeg(req.Network.RxBps)
	rt.TxBps = clampNonNeg(req.Network.TxBps)
	rt.Sensors = sensors

	var cpuTemp *float64
	var powerTotal *float64
	var tempMap map[string]float64
	var powerMap map[string]float64
	if sensors != nil {
		if sensors.CPUTempC != nil {
			v := *sensors.CPUTempC
			cpuTemp = &v
			rt.HasTempSensor = true
		}
		if len(sensors.Temps) > 0 {
			rt.HasTempSensor = true
			tempMap = make(map[string]float64, len(sensors.Temps))
			for _, t := range sensors.Temps {
				tempMap[t.Key] = t.ValueC
				if cpuTemp == nil || t.ValueC > *cpuTemp {
					v := t.ValueC
					cpuTemp = &v
				}
			}
		}
		if sensors.PowerTotalW != nil {
			v := *sensors.PowerTotalW
			powerTotal = &v
			rt.HasPowerSensor = true
		}
		if len(sensors.Powers) > 0 {
			rt.HasPowerSensor = true
			powerMap = make(map[string]float64, len(sensors.Powers))
			var sum float64
			for _, p := range sensors.Powers {
				powerMap[p.Key] = p.ValueW
				sum += p.ValueW
			}
			if powerTotal == nil {
				v := round2(sum)
				powerTotal = &v
			}
		}
	}

	rt.LastSeenAt = now
	rt.Dirty = true

	pt := rawPoint{
		TS:                  now,
		CPUUsagePct:         rt.CPUUsagePct,
		Load1:               rt.Load1,
		Load5:               rt.Load5,
		Load15:              rt.Load15,
		MemUsedBytes:        rt.MemUsedBytes,
		MemTotalBytes:       rt.MemTotalBytes,
		DiskUsedBytes:       rt.DiskUsedBytes,
		DiskTotalBytes:      rt.DiskTotal,
		DiskReadBps:         rt.DiskReadBps,
		DiskWriteBps:        rt.DiskWriteBps,
		DiskReadBytesDelta:  diskReadDelta,
		DiskWriteBytesDelta: diskWriteDelta,
		RxBps:               rt.RxBps,
		TxBps:               rt.TxBps,
		RxBytesDelta:        deltaRx,
		TxBytesDelta:        deltaTx,
		CPUTempC:            cpuTemp,
		PowerTotalW:         powerTotal,
		Temps:               tempMap,
		Powers:              powerMap,
		Disks:               buildDiskSnapshotMap(rt.PhysicalDisks),
	}
	if rt.Ring == nil {
		rt.Ring = &ringBuffer{}
	}
	rt.Ring.push(pt)

	// Fold into minute bucket.
	bucketTS := now.UTC().Truncate(time.Minute)
	if rt.Active != nil && !rt.Active.BucketAt.Equal(bucketTS) {
		h.pendingSamples = append(h.pendingSamples, rt.Active.toRecord())
		rt.Active = nil
	}
	if rt.Active == nil {
		rt.Active = newMinuteBucket(userID, nodeID, bucketTS)
	}
	rt.Active.add(pt)

	h.lastOnlineState[key] = true
	if len(h.subs[userID]) > 0 {
		h.dirtyUsers[userID] = struct{}{}
	}

	return rt.TotalRxBytes, rt.TotalTxBytes, rt.LastBootRxBytes, rt.LastBootTxBytes, rt.LastBootID
}

// SetTrafficOverride updates the in-memory traffic total without disturbing the current boot anchor.
func (h *Hub) SetTrafficOverride(userID int64, nodeID string, totalRx, totalTx int64, resetAt time.Time) {
	key := nodeKey{UserID: userID, NodeID: nodeID}
	h.mu.Lock()
	defer h.mu.Unlock()
	if rt, ok := h.nodes[key]; ok {
		rt.TotalRxBytes = totalRx
		rt.TotalTxBytes = totalTx
		ts := resetAt
		rt.TrafficResetAt = &ts
		rt.Dirty = false // already persisted synchronously by SetNodeTraffic
	}
}

func (h *Hub) DeleteNode(userID int64, nodeID string) {
	key := nodeKey{UserID: userID, NodeID: nodeID}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.nodes, key)
	delete(h.lastOnlineState, key)
}

func (h *Hub) GetRuntimeCopy(userID int64, nodeID string) *nodeRuntime {
	key := nodeKey{UserID: userID, NodeID: nodeID}
	h.mu.RLock()
	defer h.mu.RUnlock()
	rt, ok := h.nodes[key]
	if !ok {
		return nil
	}
	cp := *rt
	if len(rt.PhysicalDisks) > 0 {
		cp.PhysicalDisks = append([]PhysicalDisk(nil), rt.PhysicalDisks...)
	}
	if rt.Sensors != nil {
		sc := *rt.Sensors
		sc.Temps = append([]SensorTempReading(nil), rt.Sensors.Temps...)
		sc.Powers = append([]SensorPowerReading(nil), rt.Sensors.Powers...)
		cp.Sensors = &sc
	}
	cp.Ring = nil
	cp.Active = nil
	return &cp
}

func (h *Hub) ReadRawPoints(userID int64, nodeID string, start, end time.Time) []rawPoint {
	key := nodeKey{UserID: userID, NodeID: nodeID}
	h.mu.RLock()
	defer h.mu.RUnlock()
	rt, ok := h.nodes[key]
	if !ok || rt.Ring == nil {
		return nil
	}
	return rt.Ring.sliceSince(start, end)
}

// DrainFlushBatch pops completed minute samples and dirty node ledger snapshots for periodic/shutdown PG flush.
func (h *Hub) DrainFlushBatch(now time.Time, includeOpen bool) ([]FlushNodeState, []MetricSampleRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()

	samples := h.pendingSamples
	h.pendingSamples = nil

	currentMinute := now.UTC().Truncate(time.Minute)
	var nodes []FlushNodeState

	for key, rt := range h.nodes {
		if rt.Active != nil && (includeOpen || rt.Active.BucketAt.Before(currentMinute)) {
			samples = append(samples, rt.Active.toRecord())
			rt.Active = nil
		}
		if rt.Dirty {
			nodes = append(nodes, FlushNodeState{
				UserID:          key.UserID,
				NodeID:          key.NodeID,
				DiskTotalBytes:  rt.DiskTotal,
				DiskUsedBytes:   rt.DiskUsedBytes,
				PhysicalDisks:   append([]PhysicalDisk(nil), rt.PhysicalDisks...),
				LastBootID:      rt.LastBootID,
				LastBootRxBytes: rt.LastBootRxBytes,
				LastBootTxBytes: rt.LastBootTxBytes,
				TotalRxBytes:    rt.TotalRxBytes,
				TotalTxBytes:    rt.TotalTxBytes,
				HasTempSensor:   rt.HasTempSensor,
				HasPowerSensor:  rt.HasPowerSensor,
				HasDiskIO:       rt.HasDiskIO,
				LastSeenAt:      rt.LastSeenAt,
			})
			rt.Dirty = false
		}
		// Evict memory ring buffer for nodes offline > 2h to prevent unbounded memory usage.
		if !rt.LastSeenAt.IsZero() && now.Sub(rt.LastSeenAt) > offlineEvictThreshold {
			rt.Ring = nil
			if !rt.Dirty && rt.Active == nil {
				delete(h.nodes, key)
				delete(h.lastOnlineState, key)
			}
		}
	}
	return nodes, samples
}

func isOnline(lastSeen time.Time, now time.Time) bool {
	if lastSeen.IsZero() {
		return false
	}
	return now.Sub(lastSeen) <= onlineThreshold
}
