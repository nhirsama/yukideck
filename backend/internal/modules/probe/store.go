package probe

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yukideck/internal/modules/probe/sqlcgen"
)

type PGStore struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{
		pool: pool,
		q:    sqlcgen.New(pool),
	}
}

func (s *PGStore) ListNodesByUser(ctx context.Context, userID int64) ([]NodeRecord, error) {
	rows, err := s.q.ListNodesByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]NodeRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, nodeFromSQL(r))
	}
	return out, nil
}

func (s *PGStore) GetNode(ctx context.Context, userID int64, nodeID string) (*NodeRecord, error) {
	row, err := s.q.GetNode(ctx, sqlcgen.GetNodeParams{
		UserID: userID,
		NodeID: nodeID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	rec := nodeFromSQL(row)
	return &rec, nil
}

func (s *PGStore) CountNodesByUser(ctx context.Context, userID int64) (int64, error) {
	return s.q.CountNodesByUser(ctx, userID)
}

func (s *PGStore) InsertNode(ctx context.Context, rec NodeRecord) (*NodeRecord, error) {
	row, err := s.q.InsertNode(ctx, sqlcgen.InsertNodeParams{
		UserID:       rec.UserID,
		NodeID:       rec.NodeID,
		Name:         rec.Name,
		SortOrder:    int32(rec.SortOrder),
		CustomRegion: rec.CustomRegion,
	})
	if err != nil {
		return nil, err
	}
	out := nodeFromSQL(row)
	return &out, nil
}

func (s *PGStore) UpsertNodeOnReport(ctx context.Context, rec NodeRecord) (*NodeRecord, error) {
	row, err := s.q.UpsertNodeOnReport(ctx, sqlcgen.UpsertNodeOnReportParams{
		UserID:          rec.UserID,
		NodeID:          rec.NodeID,
		Name:            rec.Name,
		SortOrder:       int32(rec.SortOrder),
		Hostname:        rec.Hostname,
		OsDistro:        rec.OSDistro,
		KernelVersion:   rec.KernelVersion,
		Arch:            rec.Arch,
		Virtualization:  rec.Virtualization,
		CpuModel:        rec.CPUModel,
		CpuCores:        int32(rec.CPUCores),
		GpuModel:        rec.GPUModel,
		MemTotalBytes:   rec.MemTotalBytes,
		DiskTotalBytes:  rec.DiskTotalBytes,
		DiskUsedBytes:   rec.DiskUsedBytes,
		PhysicalDisks:   marshalDisksJSON(rec.PhysicalDisks),
		AgentVersion:    rec.AgentVersion,
		PublicIpv4:      rec.PublicIPv4,
		PublicIpv6:      rec.PublicIPv6,
		IsLan:           rec.IsLAN,
		LastBootID:      rec.LastBootID,
		LastBootRxBytes: rec.LastBootRxBytes,
		LastBootTxBytes: rec.LastBootTxBytes,
		TotalRxBytes:    rec.TotalRxBytes,
		TotalTxBytes:    rec.TotalTxBytes,
		HasTempSensor:   rec.HasTempSensor,
		HasPowerSensor:  rec.HasPowerSensor,
		HasDiskIo:       rec.HasDiskIO,
		LastSeenAt:      rec.LastSeenAt,
	})
	if err != nil {
		return nil, err
	}
	out := nodeFromSQL(row)
	return &out, nil
}

func (s *PGStore) FlushNodeRuntimeState(ctx context.Context, st FlushNodeState) error {
	ts := st.LastSeenAt
	return s.q.FlushNodeRuntimeState(ctx, sqlcgen.FlushNodeRuntimeStateParams{
		UserID:          st.UserID,
		NodeID:          st.NodeID,
		DiskTotalBytes:  st.DiskTotalBytes,
		DiskUsedBytes:   st.DiskUsedBytes,
		PhysicalDisks:   marshalDisksJSON(st.PhysicalDisks),
		LastBootID:      st.LastBootID,
		LastBootRxBytes: st.LastBootRxBytes,
		LastBootTxBytes: st.LastBootTxBytes,
		TotalRxBytes:    st.TotalRxBytes,
		TotalTxBytes:    st.TotalTxBytes,
		HasTempSensor:   st.HasTempSensor,
		HasPowerSensor:  st.HasPowerSensor,
		HasDiskIo:       st.HasDiskIO,
		LastSeenAt:      &ts,
	})
}

func (s *PGStore) UpdateNodeGeo(ctx context.Context, userID int64, nodeID, resolvedIP, countryCode, region, asn string) error {
	return s.q.UpdateNodeGeo(ctx, sqlcgen.UpdateNodeGeoParams{
		UserID:         userID,
		NodeID:         nodeID,
		GeoIpResolved:  resolvedIP,
		GeoCountryCode: countryCode,
		GeoRegion:      region,
		GeoAsn:         asn,
	})
}

func (s *PGStore) UpdateNodeMeta(ctx context.Context, userID int64, nodeID, name string, sortOrder int, customRegion string) (*NodeRecord, error) {
	row, err := s.q.UpdateNodeMeta(ctx, sqlcgen.UpdateNodeMetaParams{
		UserID:       userID,
		NodeID:       nodeID,
		Name:         name,
		SortOrder:    int32(sortOrder),
		CustomRegion: customRegion,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	out := nodeFromSQL(row)
	return &out, nil
}

func (s *PGStore) SetNodeTraffic(ctx context.Context, userID int64, nodeID string, totalRx, totalTx int64, resetAt time.Time) (*NodeRecord, error) {
	ts := resetAt
	row, err := s.q.SetNodeTraffic(ctx, sqlcgen.SetNodeTrafficParams{
		UserID:         userID,
		NodeID:         nodeID,
		TotalRxBytes:   totalRx,
		TotalTxBytes:   totalTx,
		TrafficResetAt: &ts,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	out := nodeFromSQL(row)
	return &out, nil
}

func (s *PGStore) ReorderNodes(ctx context.Context, userID int64, nodeIDs []string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := s.q.WithTx(tx)
	for idx, id := range nodeIDs {
		if err := qtx.UpdateNodeSortOrder(ctx, sqlcgen.UpdateNodeSortOrderParams{
			UserID:    userID,
			NodeID:    id,
			SortOrder: int32(idx),
		}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *PGStore) DeleteNode(ctx context.Context, userID int64, nodeID string) (bool, error) {
	n, err := s.q.DeleteNode(ctx, sqlcgen.DeleteNodeParams{
		UserID: userID,
		NodeID: nodeID,
	})
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *PGStore) UpsertMetricSample(ctx context.Context, rec MetricSampleRecord) error {
	return s.q.UpsertMetricSample(ctx, sqlcgen.UpsertMetricSampleParams{
		UserID:              rec.UserID,
		NodeID:              rec.NodeID,
		BucketAt:            rec.BucketAt.UTC(),
		SampleCount:         rec.SampleCount,
		CpuPctAvg:           rec.CPUPctAvg,
		CpuPctMax:           rec.CPUPctMax,
		Load1:               rec.Load1,
		Load5:               rec.Load5,
		Load15:              rec.Load15,
		MemUsedBytes:        rec.MemUsedBytes,
		MemTotalBytes:       rec.MemTotalBytes,
		DiskUsedBytes:       rec.DiskUsedBytes,
		DiskTotalBytes:      rec.DiskTotalBytes,
		DiskReadBpsAvg:      rec.DiskReadBpsAvg,
		DiskReadBpsP95:      rec.DiskReadBpsP95,
		DiskReadBpsMax:      rec.DiskReadBpsMax,
		DiskWriteBpsAvg:     rec.DiskWriteBpsAvg,
		DiskWriteBpsP95:     rec.DiskWriteBpsP95,
		DiskWriteBpsMax:     rec.DiskWriteBpsMax,
		DiskReadBytesDelta:  rec.DiskReadBytesDelta,
		DiskWriteBytesDelta: rec.DiskWriteBytesDelta,
		NetRxBpsAvg:         rec.NetRxBpsAvg,
		NetRxBpsP95:         rec.NetRxBpsP95,
		NetRxBpsMax:         rec.NetRxBpsMax,
		NetTxBpsAvg:         rec.NetTxBpsAvg,
		NetTxBpsP95:         rec.NetTxBpsP95,
		NetTxBpsMax:         rec.NetTxBpsMax,
		NetRxBytesDelta:     rec.NetRxBytesDelta,
		NetTxBytesDelta:     rec.NetTxBytesDelta,
		TempCAvg:            rec.TempCAvg,
		TempCMax:            rec.TempCMax,
		PowerWAvg:           rec.PowerWAvg,
		PowerWMax:           rec.PowerWMax,
		Sensors:             marshalSensorsJSON(rec.Sensors),
		Disks:               marshalDiskBucketJSON(rec.Disks),
	})
}

func (s *PGStore) ListMetricSamples(ctx context.Context, userID int64, nodeID string, start, end time.Time) ([]MetricSampleRecord, error) {
	rows, err := s.q.ListMetricSamples(ctx, sqlcgen.ListMetricSamplesParams{
		UserID:     userID,
		NodeID:     nodeID,
		BucketAt:   start.UTC(),
		BucketAt_2: end.UTC(),
	})
	if err != nil {
		return nil, err
	}
	out := make([]MetricSampleRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, sampleFromSQL(r))
	}
	return out, nil
}

func (s *PGStore) ListSamplesForRollup(ctx context.Context, start, end time.Time) ([]MetricSampleRecord, error) {
	rows, err := s.q.ListSamplesForRollup(ctx, sqlcgen.ListSamplesForRollupParams{
		BucketAt:   start.UTC(),
		BucketAt_2: end.UTC(),
	})
	if err != nil {
		return nil, err
	}
	out := make([]MetricSampleRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, sampleFromSQL(r))
	}
	return out, nil
}

func (s *PGStore) PurgeExpiredSamples(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.q.PurgeExpiredSamples(ctx, cutoff.UTC())
}

func (s *PGStore) UpsertMetricHourly(ctx context.Context, rec MetricHourlyRecord) error {
	return s.q.UpsertMetricHourly(ctx, sqlcgen.UpsertMetricHourlyParams{
		UserID:              rec.UserID,
		NodeID:              rec.NodeID,
		BucketAt:            rec.BucketAt.UTC(),
		SampleCount:         rec.SampleCount,
		CpuPctAvg:           rec.CPUPctAvg,
		CpuPctMax:           rec.CPUPctMax,
		Load1Avg:            rec.Load1Avg,
		Load1Max:            rec.Load1Max,
		Load5Avg:            rec.Load5Avg,
		Load15Avg:           rec.Load15Avg,
		MemUsedAvg:          rec.MemUsedAvg,
		MemUsedMax:          rec.MemUsedMax,
		MemTotalBytes:       rec.MemTotalBytes,
		DiskUsedAvg:         rec.DiskUsedAvg,
		DiskUsedMax:         rec.DiskUsedMax,
		DiskTotalBytes:      rec.DiskTotalBytes,
		DiskReadBpsAvg:      rec.DiskReadBpsAvg,
		DiskReadBpsP95:      rec.DiskReadBpsP95,
		DiskReadBpsMax:      rec.DiskReadBpsMax,
		DiskWriteBpsAvg:     rec.DiskWriteBpsAvg,
		DiskWriteBpsP95:     rec.DiskWriteBpsP95,
		DiskWriteBpsMax:     rec.DiskWriteBpsMax,
		DiskReadBytesDelta:  rec.DiskReadBytesDelta,
		DiskWriteBytesDelta: rec.DiskWriteBytesDelta,
		NetRxBpsAvg:         rec.NetRxBpsAvg,
		NetRxBpsP95:         rec.NetRxBpsP95,
		NetRxBpsMax:         rec.NetRxBpsMax,
		NetTxBpsAvg:         rec.NetTxBpsAvg,
		NetTxBpsP95:         rec.NetTxBpsP95,
		NetTxBpsMax:         rec.NetTxBpsMax,
		NetRxBytesDelta:     rec.NetRxBytesDelta,
		NetTxBytesDelta:     rec.NetTxBytesDelta,
		TempCAvg:            rec.TempCAvg,
		TempCMax:            rec.TempCMax,
		PowerWAvg:           rec.PowerWAvg,
		PowerWMax:           rec.PowerWMax,
		Sensors:             marshalSensorsJSON(rec.Sensors),
		Disks:               marshalDiskBucketJSON(rec.Disks),
	})
}

func (s *PGStore) ListMetricHourly(ctx context.Context, userID int64, nodeID string, start, end time.Time) ([]MetricHourlyRecord, error) {
	rows, err := s.q.ListMetricHourly(ctx, sqlcgen.ListMetricHourlyParams{
		UserID:     userID,
		NodeID:     nodeID,
		BucketAt:   start.UTC(),
		BucketAt_2: end.UTC(),
	})
	if err != nil {
		return nil, err
	}
	out := make([]MetricHourlyRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, hourlyFromSQL(r))
	}
	return out, nil
}

func (s *PGStore) ListAllMetricHourly(ctx context.Context, userID int64, nodeID string) ([]MetricHourlyRecord, error) {
	rows, err := s.q.ListAllMetricHourly(ctx, sqlcgen.ListAllMetricHourlyParams{
		UserID: userID,
		NodeID: nodeID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]MetricHourlyRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, hourlyFromSQL(r))
	}
	return out, nil
}

func nodeFromSQL(r sqlcgen.ProbeNode) NodeRecord {
	return NodeRecord{
		UserID:            r.UserID,
		NodeID:            r.NodeID,
		Name:              r.Name,
		SortOrder:         int(r.SortOrder),
		Hostname:          r.Hostname,
		OSDistro:          r.OsDistro,
		KernelVersion:     r.KernelVersion,
		Arch:              r.Arch,
		Virtualization:    r.Virtualization,
		CPUModel:          r.CpuModel,
		CPUCores:          int(r.CpuCores),
		GPUModel:          r.GpuModel,
		MemTotalBytes:     r.MemTotalBytes,
		DiskTotalBytes:    r.DiskTotalBytes,
		DiskUsedBytes:     r.DiskUsedBytes,
		PhysicalDisks:     unmarshalDisksJSON(r.PhysicalDisks),
		AgentVersion:      r.AgentVersion,
		PublicIPv4:        r.PublicIpv4,
		PublicIPv6:        r.PublicIpv6,
		IsLAN:             r.IsLan,
		GeoIPResolved:     r.GeoIpResolved,
		GeoCountryCode:    r.GeoCountryCode,
		GeoRegion:         r.GeoRegion,
		GeoASN:          r.GeoAsn,
		GeoUpdatedAt:    r.GeoUpdatedAt,
		CustomRegion:    r.CustomRegion,
		LastBootID:      r.LastBootID,
		LastBootRxBytes:   r.LastBootRxBytes,
		LastBootTxBytes:   r.LastBootTxBytes,
		TotalRxBytes:      r.TotalRxBytes,
		TotalTxBytes:      r.TotalTxBytes,
		TrafficResetAt:    r.TrafficResetAt,
		HasTempSensor:     r.HasTempSensor,
		HasPowerSensor:    r.HasPowerSensor,
		HasDiskIO:         r.HasDiskIo,
		LastSeenAt:        r.LastSeenAt,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}
}

func sampleFromSQL(r sqlcgen.ProbeMetricSample) MetricSampleRecord {
	return MetricSampleRecord{
		UserID:              r.UserID,
		NodeID:              r.NodeID,
		BucketAt:            r.BucketAt,
		SampleCount:         r.SampleCount,
		CPUPctAvg:           r.CpuPctAvg,
		CPUPctMax:           r.CpuPctMax,
		Load1:               r.Load1,
		Load5:               r.Load5,
		Load15:              r.Load15,
		MemUsedBytes:        r.MemUsedBytes,
		MemTotalBytes:       r.MemTotalBytes,
		DiskUsedBytes:       r.DiskUsedBytes,
		DiskTotalBytes:      r.DiskTotalBytes,
		DiskReadBpsAvg:      r.DiskReadBpsAvg,
		DiskReadBpsP95:      r.DiskReadBpsP95,
		DiskReadBpsMax:      r.DiskReadBpsMax,
		DiskWriteBpsAvg:     r.DiskWriteBpsAvg,
		DiskWriteBpsP95:     r.DiskWriteBpsP95,
		DiskWriteBpsMax:     r.DiskWriteBpsMax,
		DiskReadBytesDelta:  r.DiskReadBytesDelta,
		DiskWriteBytesDelta: r.DiskWriteBytesDelta,
		NetRxBpsAvg:         r.NetRxBpsAvg,
		NetRxBpsP95:         r.NetRxBpsP95,
		NetRxBpsMax:         r.NetRxBpsMax,
		NetTxBpsAvg:         r.NetTxBpsAvg,
		NetTxBpsP95:         r.NetTxBpsP95,
		NetTxBpsMax:         r.NetTxBpsMax,
		NetRxBytesDelta:     r.NetRxBytesDelta,
		NetTxBytesDelta:     r.NetTxBytesDelta,
		TempCAvg:            r.TempCAvg,
		TempCMax:            r.TempCMax,
		PowerWAvg:           r.PowerWAvg,
		PowerWMax:           r.PowerWMax,
		Sensors:             unmarshalSensorsJSON(r.Sensors),
		Disks:               unmarshalDiskBucketJSON(r.Disks),
	}
}

func hourlyFromSQL(r sqlcgen.ProbeMetricHourly) MetricHourlyRecord {
	return MetricHourlyRecord{
		UserID:              r.UserID,
		NodeID:              r.NodeID,
		BucketAt:            r.BucketAt,
		SampleCount:         r.SampleCount,
		CPUPctAvg:           r.CpuPctAvg,
		CPUPctMax:           r.CpuPctMax,
		Load1Avg:            r.Load1Avg,
		Load1Max:            r.Load1Max,
		Load5Avg:            r.Load5Avg,
		Load15Avg:           r.Load15Avg,
		MemUsedAvg:          r.MemUsedAvg,
		MemUsedMax:          r.MemUsedMax,
		MemTotalBytes:       r.MemTotalBytes,
		DiskUsedAvg:         r.DiskUsedAvg,
		DiskUsedMax:         r.DiskUsedMax,
		DiskTotalBytes:      r.DiskTotalBytes,
		DiskReadBpsAvg:      r.DiskReadBpsAvg,
		DiskReadBpsP95:      r.DiskReadBpsP95,
		DiskReadBpsMax:      r.DiskReadBpsMax,
		DiskWriteBpsAvg:     r.DiskWriteBpsAvg,
		DiskWriteBpsP95:     r.DiskWriteBpsP95,
		DiskWriteBpsMax:     r.DiskWriteBpsMax,
		DiskReadBytesDelta:  r.DiskReadBytesDelta,
		DiskWriteBytesDelta: r.DiskWriteBytesDelta,
		NetRxBpsAvg:         r.NetRxBpsAvg,
		NetRxBpsP95:         r.NetRxBpsP95,
		NetRxBpsMax:         r.NetRxBpsMax,
		NetTxBpsAvg:         r.NetTxBpsAvg,
		NetTxBpsP95:         r.NetTxBpsP95,
		NetTxBpsMax:         r.NetTxBpsMax,
		NetRxBytesDelta:     r.NetRxBytesDelta,
		NetTxBytesDelta:     r.NetTxBytesDelta,
		TempCAvg:            r.TempCAvg,
		TempCMax:            r.TempCMax,
		PowerWAvg:           r.PowerWAvg,
		PowerWMax:           r.PowerWMax,
		Sensors:             unmarshalSensorsJSON(r.Sensors),
		Disks:               unmarshalDiskBucketJSON(r.Disks),
	}
}
