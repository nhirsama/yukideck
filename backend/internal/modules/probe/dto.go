package probe

import "time"

// --- Shared Hardware & Sensor DTOs ---

type PhysicalDisk struct {
	Device        string   `json:"device"`
	Model         string   `json:"model"`
	Kind          string   `json:"kind" tstype:"'nvme' | 'ssd' | 'hdd' | 'virtio' | 'flash' | 'other'"`
	PhysicalBytes int64    `json:"physical_bytes"`
	FSTotalBytes  int64    `json:"fs_total_bytes"`
	FSUsedBytes   int64    `json:"fs_used_bytes"`
	TempC         *float64 `json:"temp_c,omitempty"`
}

type DiskUsageSnapshot struct {
	UsedBytes  int64 `json:"used_bytes"`
	TotalBytes int64 `json:"total_bytes"`
}

type SensorTempReading struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	ValueC float64 `json:"value_c"`
}

type SensorPowerReading struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	ValueW float64 `json:"value_w"`
}

type SensorSnapshot struct {
	CPUTempC    *float64             `json:"cpu_temp_c,omitempty"`
	PowerTotalW *float64             `json:"power_total_w,omitempty"`
	Temps       []SensorTempReading  `json:"temps,omitempty"`
	Powers      []SensorPowerReading `json:"powers,omitempty"`
}

// --- Probe Heartbeat Report DTOs ---

type ReportSystem struct {
	Hostname       string `json:"hostname"`
	OSDistro       string `json:"os_distro"`
	KernelVersion  string `json:"kernel_version"`
	Arch           string `json:"arch"`
	Virtualization string `json:"virtualization,omitempty"`
	CPUModel       string `json:"cpu_model"`
	CPUCores       int    `json:"cpu_cores"`
	GPUModel       string `json:"gpu_model,omitempty"`
	MemTotalBytes  int64  `json:"mem_total_bytes"`
}

type ReportEndpoints struct {
	PublicIPv4 string `json:"public_ipv4,omitempty"`
	PublicIPv6 string `json:"public_ipv6,omitempty"`
}

type ReportCPU struct {
	UsagePct float64 `json:"usage_pct"`
	Load1    float64 `json:"load_1"`
	Load5    float64 `json:"load_5"`
	Load15   float64 `json:"load_15"`
}

type ReportMemory struct {
	TotalBytes int64 `json:"total_bytes"`
	UsedBytes  int64 `json:"used_bytes"`
}

type ReportDisk struct {
	TotalBytes      int64          `json:"total_bytes"`
	UsedBytes       int64          `json:"used_bytes"`
	ReadBps         int64          `json:"read_bps,omitempty"`
	WriteBps        int64          `json:"write_bps,omitempty"`
	ReadBytesDelta  int64          `json:"read_bytes_delta,omitempty"`
	WriteBytesDelta int64          `json:"write_bytes_delta,omitempty"`
	PhysicalDisks   []PhysicalDisk `json:"physical_disks,omitempty"`
}

type ReportNetwork struct {
	BootID      string `json:"boot_id"`
	BootRxBytes int64  `json:"boot_rx_bytes"`
	BootTxBytes int64  `json:"boot_tx_bytes"`
	RxBps       int64  `json:"rx_bps"`
	TxBps       int64  `json:"tx_bps"`
}

type ReportRequest struct {
	AgentVersion  string           `json:"agent_version,omitempty"`
	UptimeSeconds int64            `json:"uptime_seconds"`
	System        *ReportSystem    `json:"system,omitempty"`
	Endpoints     *ReportEndpoints `json:"endpoints,omitempty"`
	CPU           ReportCPU        `json:"cpu"`
	Memory        ReportMemory     `json:"memory"`
	Disk          ReportDisk       `json:"disk"`
	Network       ReportNetwork    `json:"network"`
	Sensors       *SensorSnapshot  `json:"sensors,omitempty"`
}

type ReportResponse struct {
	OK         bool      `json:"ok"`
	ServerTime time.Time `json:"server_time"`
}

// --- Cluster Overview & Node Detail DTOs ---

type ClusterSummary struct {
	TotalNodes   int   `json:"total_nodes"`
	OnlineNodes  int   `json:"online_nodes"`
	RxBpsTotal   int64 `json:"rx_bps_total"`
	TxBpsTotal   int64 `json:"tx_bps_total"`
	TotalRxBytes int64 `json:"total_rx_bytes"`
	TotalTxBytes int64 `json:"total_tx_bytes"`
}

type NodeSystemSummary struct {
	Hostname          string `json:"hostname"`
	OSDistro          string `json:"os_distro"`
	KernelVersion     string `json:"kernel_version"`
	Arch              string `json:"arch"`
	Virtualization    string `json:"virtualization,omitempty"`
	CPUModel          string `json:"cpu_model"`
	CPUCores          int    `json:"cpu_cores"`
	GPUModel          string `json:"gpu_model,omitempty"`
	MemTotalBytes     int64  `json:"mem_total_bytes"`
	DiskTotalBytes    int64  `json:"disk_total_bytes"`
	PhysicalDiskCount int    `json:"physical_disk_count"`
}

type NodeLocation struct {
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region"`
	ASN         string `json:"asn"`
	IsCustom    bool   `json:"is_custom"`
	IsLAN       bool   `json:"is_lan"`
	HasIPv4     bool   `json:"has_ipv4"`
	HasIPv6     bool   `json:"has_ipv6"`
	IPv4Masked  string `json:"ipv4_masked,omitempty"`
	IPv6Masked  string `json:"ipv6_masked,omitempty"`
}

type NodeLiveStats struct {
	CPUUsagePct    float64    `json:"cpu_usage_pct"`
	Load1          float64    `json:"load_1"`
	Load5          float64    `json:"load_5"`
	Load15         float64    `json:"load_15"`
	MemUsedBytes   int64      `json:"mem_used_bytes"`
	MemTotalBytes  int64      `json:"mem_total_bytes"`
	DiskUsedBytes  int64      `json:"disk_used_bytes"`
	DiskTotalBytes int64      `json:"disk_total_bytes"`
	DiskReadBps    int64      `json:"disk_read_bps"`
	DiskWriteBps   int64      `json:"disk_write_bps"`
	RxBps          int64      `json:"rx_bps"`
	TxBps          int64      `json:"tx_bps"`
	TotalRxBytes   int64      `json:"total_rx_bytes"`
	TotalTxBytes   int64      `json:"total_tx_bytes"`
	TrafficResetAt *time.Time `json:"traffic_reset_at,omitempty"`
	CPUTempC       *float64   `json:"cpu_temp_c,omitempty"`
	PowerTotalW    *float64   `json:"power_total_w,omitempty"`
}

type NodeCapabilities struct {
	HasTempSensor  bool `json:"has_temp_sensor"`
	HasPowerSensor bool `json:"has_power_sensor"`
	HasDiskIO      bool `json:"has_disk_io"`
}

type NodeSummaryView struct {
	NodeID        string            `json:"node_id"`
	Name          string            `json:"name"`
	SortOrder     int               `json:"sort_order"`
	Online        bool              `json:"online"`
	LastSeenAt    *time.Time        `json:"last_seen_at,omitempty"`
	UptimeSeconds int64             `json:"uptime_seconds"`
	System        NodeSystemSummary `json:"system"`
	Location      NodeLocation      `json:"location"`
	Stats         NodeLiveStats     `json:"stats"`
	Capabilities  NodeCapabilities  `json:"capabilities"`
}

type NodesListResponse struct {
	Summary ClusterSummary    `json:"summary"`
	Nodes   []NodeSummaryView `json:"nodes"`
}

type NodeDetailView struct {
	NodeSummaryView `tstype:",extends"`
	AgentVersion    string          `json:"agent_version"`
	PhysicalDisks   []PhysicalDisk  `json:"physical_disks"`
	Sensors         *SensorSnapshot `json:"sensors,omitempty"`
	GeoRegion       string          `json:"geo_region"`
	CustomRegion    string          `json:"custom_region"`
	PublicIPv4      string          `json:"public_ipv4,omitempty"`
	PublicIPv6      string          `json:"public_ipv6,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

type NodeDetailResponse struct {
	Node NodeDetailView `json:"node"`
}

// --- Management Input / Response DTOs ---

type CreateNodeInput struct {
	Name         string `json:"name"`
	CustomRegion string `json:"custom_region,omitempty"`
}

type UpdateNodeInput struct {
	Name         *string `json:"name,omitempty"`
	SortOrder    *int    `json:"sort_order,omitempty"`
	CustomRegion *string `json:"custom_region,omitempty"`
}

type SetTrafficInput struct {
	TotalRxBytes int64 `json:"total_rx_bytes"`
	TotalTxBytes int64 `json:"total_tx_bytes"`
}

type ReorderNodesInput struct {
	NodeIDs []string `json:"node_ids"`
}

type OKResponse struct {
	OK bool `json:"ok"`
}

// --- SSE Stream DTO ---

type ProbeStreamEvent struct {
	Type    string            `json:"type" tstype:"'snapshot' | 'tick' | 'node_upserted' | 'node_deleted' | 'nodes_reordered'"`
	Summary *ClusterSummary   `json:"summary,omitempty"`
	Nodes   []NodeSummaryView `json:"nodes,omitempty"`
	Node    *NodeSummaryView  `json:"node,omitempty"`
	NodeID  string            `json:"node_id,omitempty"`
	NodeIDs []string          `json:"node_ids,omitempty"`
}

// --- History Time-Series DTOs ---

type HistoryTrafficTotals struct {
	RxBytesDelta        int64 `json:"rx_bytes_delta"`
	TxBytesDelta        int64 `json:"tx_bytes_delta"`
	DiskReadBytesDelta  int64 `json:"disk_read_bytes_delta"`
	DiskWriteBytesDelta int64 `json:"disk_write_bytes_delta"`
}

type HistorySensorKeys struct {
	Temps  []string `json:"temps"`
	Powers []string `json:"powers"`
}

type HistoryPoint struct {
	TS                  time.Time                    `json:"ts"`
	CPUPctAvg           float64                      `json:"cpu_pct_avg"`
	CPUPctMax           float64                      `json:"cpu_pct_max"`
	Load1               float64                      `json:"load_1"`
	Load5               float64                      `json:"load_5"`
	Load15              float64                      `json:"load_15"`
	MemUsedBytes        int64                        `json:"mem_used_bytes"`
	MemTotalBytes       int64                        `json:"mem_total_bytes"`
	DiskUsedBytes       int64                        `json:"disk_used_bytes"`
	DiskTotalBytes      int64                        `json:"disk_total_bytes"`
	DiskReadBpsAvg      int64                        `json:"disk_read_bps_avg"`
	DiskReadBpsP95      int64                        `json:"disk_read_bps_p95"`
	DiskReadBpsMax      int64                        `json:"disk_read_bps_max"`
	DiskWriteBpsAvg     int64                        `json:"disk_write_bps_avg"`
	DiskWriteBpsP95     int64                        `json:"disk_write_bps_p95"`
	DiskWriteBpsMax     int64                        `json:"disk_write_bps_max"`
	DiskReadBytesDelta  int64                        `json:"disk_read_bytes_delta"`
	DiskWriteBytesDelta int64                        `json:"disk_write_bytes_delta"`
	NetRxBpsAvg         int64                        `json:"net_rx_bps_avg"`
	NetRxBpsP95         int64                        `json:"net_rx_bps_p95"`
	NetRxBpsMax         int64                        `json:"net_rx_bps_max"`
	NetTxBpsAvg         int64                        `json:"net_tx_bps_avg"`
	NetTxBpsP95         int64                        `json:"net_tx_bps_p95"`
	NetTxBpsMax         int64                        `json:"net_tx_bps_max"`
	NetRxBytesDelta     int64                        `json:"net_rx_bytes_delta"`
	NetTxBytesDelta     int64                        `json:"net_tx_bytes_delta"`
	TempCAvg            *float64                     `json:"temp_c_avg,omitempty"`
	TempCMax            *float64                     `json:"temp_c_max,omitempty"`
	PowerWAvg           *float64                     `json:"power_w_avg,omitempty"`
	PowerWMax           *float64                     `json:"power_w_max,omitempty"`
	Temps               map[string]float64           `json:"temps,omitempty"`
	Powers              map[string]float64           `json:"powers,omitempty"`
	Disks               map[string]DiskUsageSnapshot `json:"disks,omitempty"`
}

type NodeHistoryResponse struct {
	NodeID      string               `json:"node_id"`
	Start       time.Time            `json:"start"`
	End         time.Time            `json:"end"`
	Granularity string               `json:"granularity" tstype:"'raw' | 'minute' | '15m' | 'hour' | 'day'"`
	Timezone    string               `json:"timezone"`
	Totals      HistoryTrafficTotals `json:"totals"`
	SensorKeys  HistorySensorKeys    `json:"sensor_keys"`
	DiskKeys    []string             `json:"disk_keys"`
	Points      []HistoryPoint       `json:"points"`
}
