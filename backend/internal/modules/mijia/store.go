package mijia

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yukideck/internal/modules/mijia/sqlcgen"
)

type AccountRecord struct {
	UserID              int64
	XiaomiUID           string
	Country             string
	CredentialsEnc      string
	Consumables         []ConsumableItem
	PollIntervalSeconds int
	RawRetentionDays    int
	Status              string
	LastError           string
	LastDeviceSyncAt    *time.Time
	LastPollAt          *time.Time
	LastEventSyncAt     *time.Time
	LastStatSyncAt      *time.Time
	HistoryImportedAt   *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
	Timezone            string // populated by ListActiveAccounts
}

type DeviceRecord struct {
	UserID           int64
	DID              string
	Name             string
	Model            string
	SpecType         string
	Category         string
	IconURL          string
	HomeID           string
	HomeName         string
	RoomID           string
	RoomName         string
	IsOnline         bool
	RSSI             *int
	FirmwareVersion  string
	LocalIP          string
	SSID             string
	PollMetrics      []PollMetricConfig
	LatestProperties []DevicePropertyValue
	LastSeenAt       *time.Time
	UpdatedAt        time.Time
}

type SampleRecord struct {
	UserID    int64
	DID       string
	MetricKey string
	SampledAt time.Time
	ValueNum  float64
	Source    string
}

type RollupRecord struct {
	UserID      int64
	DID         string
	MetricKey   string
	Granularity string
	BucketAt    time.Time
	SumVal      *float64
	AvgVal      *float64
	MinVal      *float64
	MaxVal      *float64
	P95Val      *float64
	SampleCount int
	Source      string
}

type Store interface {
	GetAccount(ctx context.Context, userID int64) (*AccountRecord, error)
	UpsertAccount(ctx context.Context, rec AccountRecord) (*AccountRecord, error)
	ListActiveAccounts(ctx context.Context) ([]AccountRecord, error)
	DisconnectAccount(ctx context.Context, userID int64, purgeData bool) error
	CountUserHistory(ctx context.Context, userID int64) (int64, error)

	ListDevices(ctx context.Context, userID int64) ([]DeviceRecord, error)
	GetDevice(ctx context.Context, userID int64, did string) (*DeviceRecord, error)
	UpsertDevice(ctx context.Context, rec DeviceRecord) error
	UpdateDevicePollMetrics(ctx context.Context, userID int64, did string, metrics []PollMetricConfig) error
	FindDeviceIconURLByModel(ctx context.Context, userID int64, model string) (string, error)

	UpsertMetricSamples(ctx context.Context, samples []SampleRecord) error
	ListMetricSamples(ctx context.Context, userID int64, did, metricKey string, start, end time.Time) ([]SampleRecord, error)
	GetLatestMetricSample(ctx context.Context, userID int64, did, metricKey string) (*SampleRecord, error)

	UpsertMetricRollups(ctx context.Context, rollups []RollupRecord) error
	ListMetricRollups(ctx context.Context, userID int64, did, metricKey, granularity string, start, end time.Time) ([]RollupRecord, error)
	ListAllMetricRollups(ctx context.Context, userID int64, did, metricKey, granularity string) ([]RollupRecord, error)
	RollupSamplesToHourly(ctx context.Context, userID int64, before time.Time) error
	PruneOldSamples(ctx context.Context, userID int64, before time.Time) (int64, error)
}

type PGStore struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool, q: sqlcgen.New(pool)}
}

func (s *PGStore) GetAccount(ctx context.Context, userID int64) (*AccountRecord, error) {
	row, err := s.q.GetAccount(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	rec := accountFromSQLC(row)
	return &rec, nil
}

func (s *PGStore) UpsertAccount(ctx context.Context, rec AccountRecord) (*AccountRecord, error) {
	consJSON, err := json.Marshal(nonNilConsumables(rec.Consumables))
	if err != nil {
		return nil, err
	}
	row, err := s.q.UpsertAccount(ctx, sqlcgen.UpsertAccountParams{
		UserID:              rec.UserID,
		XiaomiUid:           rec.XiaomiUID,
		Country:             rec.Country,
		CredentialsEnc:      rec.CredentialsEnc,
		ConsumablesSnapshot: consJSON,
		PollIntervalSeconds: int32(rec.PollIntervalSeconds),
		RawRetentionDays:    int32(rec.RawRetentionDays),
		Status:              rec.Status,
		LastError:           rec.LastError,
		LastDeviceSyncAt:    rec.LastDeviceSyncAt,
		LastPollAt:          rec.LastPollAt,
		LastEventSyncAt:     rec.LastEventSyncAt,
		LastStatSyncAt:      rec.LastStatSyncAt,
		HistoryImportedAt:   rec.HistoryImportedAt,
	})
	if err != nil {
		return nil, err
	}
	out := accountFromSQLC(row)
	return &out, nil
}

func (s *PGStore) ListActiveAccounts(ctx context.Context) ([]AccountRecord, error) {
	rows, err := s.q.ListActiveAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AccountRecord, 0, len(rows))
	for _, r := range rows {
		var cons []ConsumableItem
		_ = json.Unmarshal(r.ConsumablesSnapshot, &cons)
		out = append(out, AccountRecord{
			UserID:              r.UserID,
			XiaomiUID:           r.XiaomiUid,
			Country:             r.Country,
			CredentialsEnc:      r.CredentialsEnc,
			Consumables:         nonNilConsumables(cons),
			PollIntervalSeconds: int(r.PollIntervalSeconds),
			RawRetentionDays:    int(r.RawRetentionDays),
			Status:              r.Status,
			LastError:           r.LastError,
			LastDeviceSyncAt:    r.LastDeviceSyncAt,
			LastPollAt:          r.LastPollAt,
			LastEventSyncAt:     r.LastEventSyncAt,
			LastStatSyncAt:      r.LastStatSyncAt,
			HistoryImportedAt:   r.HistoryImportedAt,
			CreatedAt:           r.CreatedAt,
			UpdatedAt:           r.UpdatedAt,
			Timezone:            r.Timezone,
		})
	}
	return out, nil
}

func (s *PGStore) DisconnectAccount(ctx context.Context, userID int64, purgeData bool) error {
	if !purgeData {
		return s.q.DisconnectAccountKeepData(ctx, userID)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := s.q.WithTx(tx)
	if err := qtx.DeleteAllUserSamples(ctx, userID); err != nil {
		return err
	}
	if err := qtx.DeleteAllUserRollups(ctx, userID); err != nil {
		return err
	}
	if err := qtx.DeleteAllUserDevices(ctx, userID); err != nil {
		return err
	}
	if err := qtx.DeleteAccount(ctx, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PGStore) CountUserHistory(ctx context.Context, userID int64) (int64, error) {
	return s.q.CountUserHistory(ctx, userID)
}

func (s *PGStore) ListDevices(ctx context.Context, userID int64) ([]DeviceRecord, error) {
	rows, err := s.q.ListDevices(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]DeviceRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, deviceFromSQLC(r))
	}
	return out, nil
}

func (s *PGStore) GetDevice(ctx context.Context, userID int64, did string) (*DeviceRecord, error) {
	row, err := s.q.GetDevice(ctx, sqlcgen.GetDeviceParams{UserID: userID, Did: did})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	rec := deviceFromSQLC(row)
	return &rec, nil
}

func (s *PGStore) UpsertDevice(ctx context.Context, rec DeviceRecord) error {
	pollJSON, err := json.Marshal(nonNilPollMetrics(rec.PollMetrics))
	if err != nil {
		return err
	}
	propsJSON, err := json.Marshal(nonNilProps(rec.LatestProperties))
	if err != nil {
		return err
	}
	var rssi *int32
	if rec.RSSI != nil {
		v := int32(*rec.RSSI)
		rssi = &v
	}
	return s.q.UpsertDevice(ctx, sqlcgen.UpsertDeviceParams{
		UserID:           rec.UserID,
		Did:              rec.DID,
		Name:             rec.Name,
		Model:            rec.Model,
		SpecType:         rec.SpecType,
		Category:         rec.Category,
		IconUrl:          rec.IconURL,
		HomeID:           rec.HomeID,
		HomeName:         rec.HomeName,
		RoomID:           rec.RoomID,
		RoomName:         rec.RoomName,
		IsOnline:         rec.IsOnline,
		Rssi:             rssi,
		FirmwareVersion:  rec.FirmwareVersion,
		LocalIp:          rec.LocalIP,
		Ssid:             rec.SSID,
		PollMetrics:      pollJSON,
		LatestProperties: propsJSON,
		LastSeenAt:       rec.LastSeenAt,
	})
}

func (s *PGStore) UpdateDevicePollMetrics(ctx context.Context, userID int64, did string, metrics []PollMetricConfig) error {
	pollJSON, err := json.Marshal(nonNilPollMetrics(metrics))
	if err != nil {
		return err
	}
	return s.q.UpdateDevicePollMetrics(ctx, sqlcgen.UpdateDevicePollMetricsParams{
		UserID:      userID,
		Did:         did,
		PollMetrics: pollJSON,
	})
}

func (s *PGStore) FindDeviceIconURLByModel(ctx context.Context, userID int64, model string) (string, error) {
	u, err := s.q.FindDeviceIconURLByModel(ctx, sqlcgen.FindDeviceIconURLByModelParams{
		UserID: userID,
		Model:  model,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return u, nil
}

func (s *PGStore) UpsertMetricSamples(ctx context.Context, samples []SampleRecord) error {
	if len(samples) == 0 {
		return nil
	}
	params := make([]sqlcgen.UpsertMetricSamplesBatchParams, 0, len(samples))
	for _, sm := range samples {
		params = append(params, sqlcgen.UpsertMetricSamplesBatchParams{
			UserID:    sm.UserID,
			Did:       sm.DID,
			MetricKey: sm.MetricKey,
			SampledAt: sm.SampledAt,
			ValueNum:  sm.ValueNum,
			Source:    sm.Source,
		})
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := s.q.WithTx(tx)
	var batchErr error
	br := qtx.UpsertMetricSamplesBatch(ctx, params)
	br.Exec(func(_ int, execErr error) {
		if execErr != nil && batchErr == nil {
			batchErr = execErr
		}
	})
	if batchErr != nil {
		return batchErr
	}
	return tx.Commit(ctx)
}

func (s *PGStore) ListMetricSamples(ctx context.Context, userID int64, did, metricKey string, start, end time.Time) ([]SampleRecord, error) {
	rows, err := s.q.ListMetricSamples(ctx, sqlcgen.ListMetricSamplesParams{
		UserID:      userID,
		Did:         did,
		MetricKey:   metricKey,
		SampledAt:   start,
		SampledAt_2: end,
	})
	if err != nil {
		return nil, err
	}
	out := make([]SampleRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, SampleRecord{
			UserID:    userID,
			DID:       did,
			MetricKey: metricKey,
			SampledAt: r.SampledAt,
			ValueNum:  r.ValueNum,
			Source:    r.Source,
		})
	}
	return out, nil
}

func (s *PGStore) GetLatestMetricSample(ctx context.Context, userID int64, did, metricKey string) (*SampleRecord, error) {
	r, err := s.q.GetLatestMetricSample(ctx, sqlcgen.GetLatestMetricSampleParams{
		UserID:    userID,
		Did:       did,
		MetricKey: metricKey,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &SampleRecord{
		UserID:    userID,
		DID:       did,
		MetricKey: metricKey,
		SampledAt: r.SampledAt,
		ValueNum:  r.ValueNum,
		Source:    r.Source,
	}, nil
}

func (s *PGStore) UpsertMetricRollups(ctx context.Context, rollups []RollupRecord) error {
	if len(rollups) == 0 {
		return nil
	}
	params := make([]sqlcgen.UpsertMetricRollupsBatchParams, 0, len(rollups))
	for _, rl := range rollups {
		params = append(params, sqlcgen.UpsertMetricRollupsBatchParams{
			UserID:      rl.UserID,
			Did:         rl.DID,
			MetricKey:   rl.MetricKey,
			Granularity: rl.Granularity,
			BucketAt:    rl.BucketAt,
			SumVal:      rl.SumVal,
			AvgVal:      rl.AvgVal,
			MinVal:      rl.MinVal,
			MaxVal:      rl.MaxVal,
			P95Val:      rl.P95Val,
			SampleCount: int32(rl.SampleCount),
			Source:      rl.Source,
		})
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := s.q.WithTx(tx)
	var batchErr error
	br := qtx.UpsertMetricRollupsBatch(ctx, params)
	br.Exec(func(_ int, execErr error) {
		if execErr != nil && batchErr == nil {
			batchErr = execErr
		}
	})
	if batchErr != nil {
		return batchErr
	}
	return tx.Commit(ctx)
}

func (s *PGStore) ListMetricRollups(ctx context.Context, userID int64, did, metricKey, granularity string, start, end time.Time) ([]RollupRecord, error) {
	rows, err := s.q.ListMetricRollups(ctx, sqlcgen.ListMetricRollupsParams{
		UserID:      userID,
		Did:         did,
		MetricKey:   metricKey,
		Granularity: granularity,
		BucketAt:    start,
		BucketAt_2:  end,
	})
	if err != nil {
		return nil, err
	}
	out := make([]RollupRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, RollupRecord{
			UserID:      userID,
			DID:         did,
			MetricKey:   metricKey,
			Granularity: granularity,
			BucketAt:    r.BucketAt,
			SumVal:      r.SumVal,
			AvgVal:      r.AvgVal,
			MinVal:      r.MinVal,
			MaxVal:      r.MaxVal,
			P95Val:      r.P95Val,
			SampleCount: int(r.SampleCount),
			Source:      r.Source,
		})
	}
	return out, nil
}

func (s *PGStore) ListAllMetricRollups(ctx context.Context, userID int64, did, metricKey, granularity string) ([]RollupRecord, error) {
	rows, err := s.q.ListAllMetricRollupsForDevice(ctx, sqlcgen.ListAllMetricRollupsForDeviceParams{
		UserID:      userID,
		Did:         did,
		MetricKey:   metricKey,
		Granularity: granularity,
	})
	if err != nil {
		return nil, err
	}
	out := make([]RollupRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, RollupRecord{
			UserID:      userID,
			DID:         did,
			MetricKey:   metricKey,
			Granularity: granularity,
			BucketAt:    r.BucketAt,
			SumVal:      r.SumVal,
			AvgVal:      r.AvgVal,
			MinVal:      r.MinVal,
			MaxVal:      r.MaxVal,
			P95Val:      r.P95Val,
			SampleCount: int(r.SampleCount),
			Source:      r.Source,
		})
	}
	return out, nil
}

func (s *PGStore) RollupSamplesToHourly(ctx context.Context, userID int64, before time.Time) error {
	return s.q.RollupSamplesToHourly(ctx, sqlcgen.RollupSamplesToHourlyParams{
		UserID:    userID,
		SampledAt: before,
	})
}

func (s *PGStore) PruneOldSamples(ctx context.Context, userID int64, before time.Time) (int64, error) {
	return s.q.PruneOldSamples(ctx, sqlcgen.PruneOldSamplesParams{
		UserID:    userID,
		SampledAt: before,
	})
}

func accountFromSQLC(r sqlcgen.MijiaAccount) AccountRecord {
	var cons []ConsumableItem
	_ = json.Unmarshal(r.ConsumablesSnapshot, &cons)
	return AccountRecord{
		UserID:              r.UserID,
		XiaomiUID:           r.XiaomiUid,
		Country:             r.Country,
		CredentialsEnc:      r.CredentialsEnc,
		Consumables:         nonNilConsumables(cons),
		PollIntervalSeconds: int(r.PollIntervalSeconds),
		RawRetentionDays:    int(r.RawRetentionDays),
		Status:              r.Status,
		LastError:           r.LastError,
		LastDeviceSyncAt:    r.LastDeviceSyncAt,
		LastPollAt:          r.LastPollAt,
		LastEventSyncAt:     r.LastEventSyncAt,
		LastStatSyncAt:      r.LastStatSyncAt,
		HistoryImportedAt:   r.HistoryImportedAt,
		CreatedAt:           r.CreatedAt,
		UpdatedAt:           r.UpdatedAt,
	}
}

func deviceFromSQLC(r sqlcgen.MijiaDevice) DeviceRecord {
	var polls []PollMetricConfig
	_ = json.Unmarshal(r.PollMetrics, &polls)
	var props []DevicePropertyValue
	_ = json.Unmarshal(r.LatestProperties, &props)
	var rssi *int
	if r.Rssi != nil {
		v := int(*r.Rssi)
		rssi = &v
	}
	return DeviceRecord{
		UserID:           r.UserID,
		DID:              r.Did,
		Name:             r.Name,
		Model:            r.Model,
		SpecType:         r.SpecType,
		Category:         r.Category,
		IconURL:          r.IconUrl,
		HomeID:           r.HomeID,
		HomeName:         r.HomeName,
		RoomID:           r.RoomID,
		RoomName:         r.RoomName,
		IsOnline:         r.IsOnline,
		RSSI:             rssi,
		FirmwareVersion:  r.FirmwareVersion,
		LocalIP:          r.LocalIp,
		SSID:             r.Ssid,
		PollMetrics:      nonNilPollMetrics(polls),
		LatestProperties: nonNilProps(props),
		LastSeenAt:       r.LastSeenAt,
		UpdatedAt:        r.UpdatedAt,
	}
}

func nonNilConsumables(in []ConsumableItem) []ConsumableItem {
	if in == nil {
		return []ConsumableItem{}
	}
	return in
}

func nonNilPollMetrics(in []PollMetricConfig) []PollMetricConfig {
	if in == nil {
		return []PollMetricConfig{}
	}
	return in
}

func nonNilProps(in []DevicePropertyValue) []DevicePropertyValue {
	if in == nil {
		return []DevicePropertyValue{}
	}
	return in
}
