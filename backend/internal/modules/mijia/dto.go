package mijia

import "time"

// --- Account & Auth DTOs ---

type AccountView struct {
	Bound               bool       `json:"bound"`
	HasHistory          bool       `json:"has_history"`
	XiaomiUIDMasked     string     `json:"xiaomi_uid_masked"`
	Country             string     `json:"country"`
	Status              string     `json:"status" tstype:"'disconnected' | 'active' | 'auth_error' | 'error'"`
	LastError           string     `json:"last_error"`
	PollIntervalSeconds int        `json:"poll_interval_seconds"`
	RawRetentionDays    int        `json:"raw_retention_days"`
	LastDeviceSyncAt    *time.Time `json:"last_device_sync_at,omitempty"`
	LastPollAt          *time.Time `json:"last_poll_at,omitempty"`
	LastEventSyncAt     *time.Time `json:"last_event_sync_at,omitempty"`
	LastStatSyncAt      *time.Time `json:"last_stat_sync_at,omitempty"`
	HistoryImportedAt   *time.Time `json:"history_imported_at,omitempty"`
}

type AccountResponse struct {
	Account AccountView `json:"account"`
}

type StartQRLoginRequest struct {
	Country string `json:"country,omitempty"`
}

type StartQRLoginResponse struct {
	SessionID string    `json:"session_id"`
	QRDataURL string    `json:"qr_data_url"`
	LoginURL  string    `json:"login_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

type QRLoginStatusResponse struct {
	SessionID string `json:"session_id"`
	Status    string `json:"status" tstype:"'pending' | 'success' | 'expired' | 'failed' | 'cancelled'"`
	Message   string `json:"message,omitempty"`
	Error     string `json:"error,omitempty"`
}

type UpdateSettingsRequest struct {
	PollIntervalSeconds *int `json:"poll_interval_seconds,omitempty"`
	RawRetentionDays    *int `json:"raw_retention_days,omitempty"`
}

type UnbindAccountResponse struct {
	Unbound    bool `json:"unbound"`
	PurgedData bool `json:"purged_data"`
}

// --- Device & Property DTOs ---

type PollMetricConfig struct {
	MetricKey string  `json:"metric_key"`
	Label     string  `json:"label"`
	SIID      int     `json:"siid"`
	PIID      int     `json:"piid"`
	Unit      string  `json:"unit"`
	Scale     float64 `json:"scale"`
	Kind      string  `json:"kind" tstype:"'gauge' | 'counter'"`
}

type DevicePropertyValue struct {
	SIID        int    `json:"siid"`
	PIID        int    `json:"piid"`
	ServiceType string `json:"service_type"`
	ServiceDesc string `json:"service_desc"`
	PropType    string `json:"prop_type"`
	PropDesc    string `json:"prop_desc"`
	Format      string `json:"format"`
	Unit        string `json:"unit"`
	Code        int    `json:"code"`
	Value       any    `json:"value"`
	Numeric     bool   `json:"numeric"`
	MetricKey   string `json:"metric_key"`
	Polling     bool   `json:"polling"`
}

type DeviceSummaryMetric struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

type DeviceView struct {
	DID             string                `json:"did"`
	Name            string                `json:"name"`
	Model           string                `json:"model"`
	SpecType        string                `json:"spec_type"`
	Category        string                `json:"category"`
	HasIcon         bool                  `json:"has_icon"`
	IconAPIPath     string                `json:"icon_api_path"`
	HomeName        string                `json:"home_name"`
	RoomName        string                `json:"room_name"`
	IsOnline        bool                  `json:"is_online"`
	IsPoweredOn     *bool                 `json:"is_powered_on,omitempty"`
	RSSI            *int                  `json:"rssi,omitempty"`
	FirmwareVersion string                `json:"firmware_version"`
	LocalIP         string                `json:"local_ip"`
	SSID            string                `json:"ssid"`
	SupportsEnergy  bool                  `json:"supports_energy"`
	SupportsPower   bool                  `json:"supports_power"`
	HasCloudMIoT    bool                  `json:"has_cloud_miot"`
	SummaryMetrics  []DeviceSummaryMetric `json:"summary_metrics"`
	LastSeenAt      *time.Time            `json:"last_seen_at,omitempty"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

type DeviceListResponse struct {
	Devices []DeviceView `json:"devices"`
}

type AvailableMetric struct {
	MetricKey     string   `json:"metric_key"`
	Label         string   `json:"label"`
	Unit          string   `json:"unit"`
	Kind          string   `json:"kind" tstype:"'gauge' | 'counter'"`
	Granularities []string `json:"granularities"`
}

type DeviceDetailResponse struct {
	Device           DeviceView            `json:"device"`
	Properties       []DevicePropertyValue `json:"properties"`
	PollMetrics      []PollMetricConfig    `json:"poll_metrics"`
	AvailableMetrics []AvailableMetric     `json:"available_metrics"`
}

type UpdatePollMetricsRequest struct {
	Metrics []PollMetricConfig `json:"metrics"`
}

// --- Overview, Series, Heatmap & Consumables DTOs ---

type OverviewResponse struct {
	Account          AccountView `json:"account"`
	TotalDevices     int         `json:"total_devices"`
	OnlineDevices    int         `json:"online_devices"`
	OfflineDevices   int         `json:"offline_devices"`
	CurrentPowerW    *float64    `json:"current_power_w,omitempty"`
	PeakPowerTodayW  *float64    `json:"peak_power_today_w,omitempty"`
	TodayEnergyKWh   *float64    `json:"today_energy_kwh,omitempty"`
	YesterdayKWh     *float64    `json:"yesterday_energy_kwh,omitempty"`
	MonthEnergyKWh   *float64    `json:"month_energy_kwh,omitempty"`
	TotalEnergyKWh   *float64    `json:"total_energy_kwh,omitempty"`
	PlugTemperatureC *float64    `json:"plug_temperature_c,omitempty"`
	LowConsumables   int         `json:"low_consumables"`
	EarliestDataAt   *time.Time  `json:"earliest_data_at,omitempty"`
}

type SeriesPoint struct {
	Timestamp   time.Time `json:"timestamp"`
	Value       *float64  `json:"value,omitempty"`
	Sum         *float64  `json:"sum,omitempty"`
	Avg         *float64  `json:"avg,omitempty"`
	Min         *float64  `json:"min,omitempty"`
	Max         *float64  `json:"max,omitempty"`
	P95         *float64  `json:"p95,omitempty"`
	SampleCount int       `json:"sample_count"`
	Source      string    `json:"source"`
}

type SeriesSummary struct {
	Total      *float64 `json:"total,omitempty"`
	Avg        *float64 `json:"avg,omitempty"`
	Min        *float64 `json:"min,omitempty"`
	Max        *float64 `json:"max,omitempty"`
	P95        *float64 `json:"p95,omitempty"`
	PointCount int      `json:"point_count"`
}

type SeriesResponse struct {
	DID         string        `json:"did"`
	MetricKey   string        `json:"metric_key"`
	Label       string        `json:"label"`
	Unit        string        `json:"unit"`
	Kind        string        `json:"kind" tstype:"'gauge' | 'counter'"`
	Granularity string        `json:"granularity" tstype:"'raw' | 'hour' | 'day' | 'month'"`
	Start       time.Time     `json:"start"`
	End         time.Time     `json:"end"`
	Summary     SeriesSummary `json:"summary"`
	Points      []SeriesPoint `json:"points"`
}

type HeatmapDay struct {
	Date  string  `json:"date"`
	Value float64 `json:"value"`
	Level int     `json:"level"`
}

type HeatmapResponse struct {
	DID            string       `json:"did"`
	MetricKey      string       `json:"metric_key"`
	Unit           string       `json:"unit"`
	Year           int          `json:"year"`
	StartDate      string       `json:"start_date"`
	EndDate        string       `json:"end_date"`
	AvailableYears []int        `json:"available_years"`
	Total          float64      `json:"total"`
	MaxValue       float64      `json:"max_value"`
	Days           []HeatmapDay `json:"days"`
}

type ConsumableItem struct {
	HomeID       string   `json:"home_id"`
	DID          string   `json:"did"`
	DeviceName   string   `json:"device_name"`
	Description  string   `json:"description"`
	RemainingPct *float64 `json:"remaining_pct,omitempty"`
	RawValue     string   `json:"raw_value"`
}

type ConsumablesResponse struct {
	Items []ConsumableItem `json:"items"`
}

// --- Sync & History Import DTOs ---

type SyncResponse struct {
	Synced        bool       `json:"synced"`
	Skipped       bool       `json:"skipped"`
	Reason        string     `json:"reason,omitempty"`
	DevicesSynced int        `json:"devices_synced"`
	SamplesAdded  int        `json:"samples_added"`
	LastSyncAt    *time.Time `json:"last_sync_at,omitempty"`
}

type HistoryImportStatus struct {
	Running         bool       `json:"running"`
	Stage           string     `json:"stage" tstype:"'idle' | 'devices' | 'statistics' | 'events' | 'rolling_up' | 'completed' | 'failed'"`
	ProgressPct     int        `json:"progress_pct"`
	CurrentDevice   string     `json:"current_device"`
	EarliestDate    string     `json:"earliest_date"`
	RollupsImported int        `json:"rollups_imported"`
	SamplesImported int        `json:"samples_imported"`
	PagesFetched    int        `json:"pages_fetched"`
	Message         string     `json:"message"`
	Error           string     `json:"error"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
}
