-- name: ListNodesByUser :many
SELECT *
FROM probe_nodes
WHERE user_id = $1
ORDER BY sort_order ASC, created_at ASC, node_id ASC;

-- name: GetNode :one
SELECT *
FROM probe_nodes
WHERE user_id = $1 AND node_id = $2;

-- name: CountNodesByUser :one
SELECT COUNT(*)
FROM probe_nodes
WHERE user_id = $1;

-- name: InsertNode :one
INSERT INTO probe_nodes (
    user_id, node_id, name, sort_order, custom_region
) VALUES (
    $1, $2, $3, $4, $5
)
RETURNING *;

-- name: UpsertNodeOnReport :one
INSERT INTO probe_nodes (
    user_id, node_id, name, sort_order,
    hostname, os_distro, kernel_version, arch, virtualization, cpu_model, cpu_cores, gpu_model,
    mem_total_bytes, disk_total_bytes, disk_used_bytes, physical_disks, agent_version,
    public_ipv4, public_ipv6, is_lan,
    last_boot_id, last_boot_rx_bytes, last_boot_tx_bytes, total_rx_bytes, total_tx_bytes,
    has_temp_sensor, has_power_sensor, has_disk_io, last_seen_at
) VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8, $9, $10, $11, $12,
    $13, $14, $15, $16, $17,
    $18, $19, $20,
    $21, $22, $23, $24, $25,
    $26, $27, $28, $29
)
ON CONFLICT (user_id, node_id) DO UPDATE SET
    hostname           = EXCLUDED.hostname,
    os_distro          = EXCLUDED.os_distro,
    kernel_version     = EXCLUDED.kernel_version,
    arch               = EXCLUDED.arch,
    virtualization     = EXCLUDED.virtualization,
    cpu_model          = EXCLUDED.cpu_model,
    cpu_cores          = EXCLUDED.cpu_cores,
    gpu_model          = EXCLUDED.gpu_model,
    mem_total_bytes    = EXCLUDED.mem_total_bytes,
    disk_total_bytes   = EXCLUDED.disk_total_bytes,
    disk_used_bytes    = EXCLUDED.disk_used_bytes,
    physical_disks     = EXCLUDED.physical_disks,
    agent_version      = EXCLUDED.agent_version,
    public_ipv4        = EXCLUDED.public_ipv4,
    public_ipv6        = EXCLUDED.public_ipv6,
    is_lan             = EXCLUDED.is_lan,
    last_boot_id       = EXCLUDED.last_boot_id,
    last_boot_rx_bytes = EXCLUDED.last_boot_rx_bytes,
    last_boot_tx_bytes = EXCLUDED.last_boot_tx_bytes,
    total_rx_bytes     = EXCLUDED.total_rx_bytes,
    total_tx_bytes     = EXCLUDED.total_tx_bytes,
    has_temp_sensor    = probe_nodes.has_temp_sensor OR EXCLUDED.has_temp_sensor,
    has_power_sensor   = probe_nodes.has_power_sensor OR EXCLUDED.has_power_sensor,
    has_disk_io        = probe_nodes.has_disk_io OR EXCLUDED.has_disk_io,
    last_seen_at       = EXCLUDED.last_seen_at,
    updated_at         = NOW()
RETURNING *;

-- name: FlushNodeRuntimeState :exec
UPDATE probe_nodes
SET
    disk_total_bytes   = $3,
    disk_used_bytes    = $4,
    physical_disks     = $5,
    last_boot_id       = $6,
    last_boot_rx_bytes = $7,
    last_boot_tx_bytes = $8,
    total_rx_bytes     = $9,
    total_tx_bytes     = $10,
    has_temp_sensor    = has_temp_sensor OR $11,
    has_power_sensor   = has_power_sensor OR $12,
    has_disk_io        = has_disk_io OR $13,
    last_seen_at       = $14,
    updated_at         = NOW()
WHERE user_id = $1 AND node_id = $2;

-- name: UpdateNodeGeo :exec
UPDATE probe_nodes
SET
    geo_ip_resolved  = $3,
    geo_country_code = $4,
    geo_region       = $5,
    geo_asn          = $6,
    geo_updated_at   = NOW(),
    updated_at       = NOW()
WHERE user_id = $1 AND node_id = $2;

-- name: UpdateNodeMeta :one
UPDATE probe_nodes
SET
    name          = $3,
    sort_order    = $4,
    custom_region = $5,
    updated_at    = NOW()
WHERE user_id = $1 AND node_id = $2
RETURNING *;

-- name: SetNodeTraffic :one
UPDATE probe_nodes
SET
    total_rx_bytes   = $3,
    total_tx_bytes   = $4,
    traffic_reset_at = $5,
    updated_at       = NOW()
WHERE user_id = $1 AND node_id = $2
RETURNING *;

-- name: UpdateNodeSortOrder :exec
UPDATE probe_nodes
SET
    sort_order = $3,
    updated_at = NOW()
WHERE user_id = $1 AND node_id = $2;

-- name: DeleteNode :execrows
DELETE FROM probe_nodes
WHERE user_id = $1 AND node_id = $2;

-- name: UpsertMetricSample :exec
INSERT INTO probe_metric_samples (
    user_id, node_id, bucket_at, sample_count,
    cpu_pct_avg, cpu_pct_max, load_1, load_5, load_15,
    mem_used_bytes, mem_total_bytes, disk_used_bytes, disk_total_bytes,
    disk_read_bps_avg, disk_read_bps_p95, disk_read_bps_max,
    disk_write_bps_avg, disk_write_bps_p95, disk_write_bps_max,
    disk_read_bytes_delta, disk_write_bytes_delta,
    net_rx_bps_avg, net_rx_bps_p95, net_rx_bps_max, net_tx_bps_avg, net_tx_bps_p95, net_tx_bps_max,
    net_rx_bytes_delta, net_tx_bytes_delta,
    temp_c_avg, temp_c_max, power_w_avg, power_w_max, sensors, disks
) VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8, $9,
    $10, $11, $12, $13,
    $14, $15, $16,
    $17, $18, $19,
    $20, $21,
    $22, $23, $24, $25, $26, $27,
    $28, $29,
    $30, $31, $32, $33, $34, $35
)
ON CONFLICT (user_id, node_id, bucket_at) DO UPDATE SET
    sample_count           = probe_metric_samples.sample_count + EXCLUDED.sample_count,
    cpu_pct_avg            = ((probe_metric_samples.cpu_pct_avg * probe_metric_samples.sample_count) + (EXCLUDED.cpu_pct_avg * EXCLUDED.sample_count)) / (probe_metric_samples.sample_count + EXCLUDED.sample_count),
    cpu_pct_max            = GREATEST(probe_metric_samples.cpu_pct_max, EXCLUDED.cpu_pct_max),
    load_1                 = EXCLUDED.load_1,
    load_5                 = EXCLUDED.load_5,
    load_15                = EXCLUDED.load_15,
    mem_used_bytes         = EXCLUDED.mem_used_bytes,
    mem_total_bytes        = EXCLUDED.mem_total_bytes,
    disk_used_bytes        = EXCLUDED.disk_used_bytes,
    disk_total_bytes       = EXCLUDED.disk_total_bytes,
    disk_read_bps_avg      = ((probe_metric_samples.disk_read_bps_avg * probe_metric_samples.sample_count) + (EXCLUDED.disk_read_bps_avg * EXCLUDED.sample_count)) / (probe_metric_samples.sample_count + EXCLUDED.sample_count),
    disk_read_bps_p95      = GREATEST(probe_metric_samples.disk_read_bps_p95, EXCLUDED.disk_read_bps_p95),
    disk_read_bps_max      = GREATEST(probe_metric_samples.disk_read_bps_max, EXCLUDED.disk_read_bps_max),
    disk_write_bps_avg     = ((probe_metric_samples.disk_write_bps_avg * probe_metric_samples.sample_count) + (EXCLUDED.disk_write_bps_avg * EXCLUDED.sample_count)) / (probe_metric_samples.sample_count + EXCLUDED.sample_count),
    disk_write_bps_p95     = GREATEST(probe_metric_samples.disk_write_bps_p95, EXCLUDED.disk_write_bps_p95),
    disk_write_bps_max     = GREATEST(probe_metric_samples.disk_write_bps_max, EXCLUDED.disk_write_bps_max),
    disk_read_bytes_delta  = probe_metric_samples.disk_read_bytes_delta + EXCLUDED.disk_read_bytes_delta,
    disk_write_bytes_delta = probe_metric_samples.disk_write_bytes_delta + EXCLUDED.disk_write_bytes_delta,
    net_rx_bps_avg         = ((probe_metric_samples.net_rx_bps_avg * probe_metric_samples.sample_count) + (EXCLUDED.net_rx_bps_avg * EXCLUDED.sample_count)) / (probe_metric_samples.sample_count + EXCLUDED.sample_count),
    net_rx_bps_p95         = GREATEST(probe_metric_samples.net_rx_bps_p95, EXCLUDED.net_rx_bps_p95),
    net_rx_bps_max         = GREATEST(probe_metric_samples.net_rx_bps_max, EXCLUDED.net_rx_bps_max),
    net_tx_bps_avg         = ((probe_metric_samples.net_tx_bps_avg * probe_metric_samples.sample_count) + (EXCLUDED.net_tx_bps_avg * EXCLUDED.sample_count)) / (probe_metric_samples.sample_count + EXCLUDED.sample_count),
    net_tx_bps_p95         = GREATEST(probe_metric_samples.net_tx_bps_p95, EXCLUDED.net_tx_bps_p95),
    net_tx_bps_max         = GREATEST(probe_metric_samples.net_tx_bps_max, EXCLUDED.net_tx_bps_max),
    net_rx_bytes_delta     = probe_metric_samples.net_rx_bytes_delta + EXCLUDED.net_rx_bytes_delta,
    net_tx_bytes_delta     = probe_metric_samples.net_tx_bytes_delta + EXCLUDED.net_tx_bytes_delta,
    temp_c_avg             = COALESCE(EXCLUDED.temp_c_avg, probe_metric_samples.temp_c_avg),
    temp_c_max             = GREATEST(COALESCE(probe_metric_samples.temp_c_max, EXCLUDED.temp_c_max), COALESCE(EXCLUDED.temp_c_max, probe_metric_samples.temp_c_max)),
    power_w_avg            = COALESCE(EXCLUDED.power_w_avg, probe_metric_samples.power_w_avg),
    power_w_max            = GREATEST(COALESCE(probe_metric_samples.power_w_max, EXCLUDED.power_w_max), COALESCE(EXCLUDED.power_w_max, probe_metric_samples.power_w_max)),
    sensors                = COALESCE(EXCLUDED.sensors, probe_metric_samples.sensors),
    disks                  = COALESCE(EXCLUDED.disks, probe_metric_samples.disks);

-- name: ListMetricSamples :many
SELECT *
FROM probe_metric_samples
WHERE user_id = $1 AND node_id = $2 AND bucket_at >= $3 AND bucket_at <= $4
ORDER BY bucket_at ASC;

-- name: ListSamplesForRollup :many
SELECT *
FROM probe_metric_samples
WHERE bucket_at >= $1 AND bucket_at < $2
ORDER BY user_id ASC, node_id ASC, bucket_at ASC;

-- name: PurgeExpiredSamples :execrows
DELETE FROM probe_metric_samples
WHERE bucket_at < $1;

-- name: UpsertMetricHourly :exec
INSERT INTO probe_metric_hourly (
    user_id, node_id, bucket_at, sample_count,
    cpu_pct_avg, cpu_pct_max, load_1_avg, load_1_max, load_5_avg, load_15_avg,
    mem_used_avg, mem_used_max, mem_total_bytes, disk_used_avg, disk_used_max, disk_total_bytes,
    disk_read_bps_avg, disk_read_bps_p95, disk_read_bps_max,
    disk_write_bps_avg, disk_write_bps_p95, disk_write_bps_max,
    disk_read_bytes_delta, disk_write_bytes_delta,
    net_rx_bps_avg, net_rx_bps_p95, net_rx_bps_max, net_tx_bps_avg, net_tx_bps_p95, net_tx_bps_max,
    net_rx_bytes_delta, net_tx_bytes_delta,
    temp_c_avg, temp_c_max, power_w_avg, power_w_max, sensors, disks
) VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8, $9, $10,
    $11, $12, $13, $14, $15, $16,
    $17, $18, $19,
    $20, $21, $22,
    $23, $24,
    $25, $26, $27, $28, $29, $30,
    $31, $32,
    $33, $34, $35, $36, $37, $38
)
ON CONFLICT (user_id, node_id, bucket_at) DO UPDATE SET
    sample_count           = EXCLUDED.sample_count,
    cpu_pct_avg            = EXCLUDED.cpu_pct_avg,
    cpu_pct_max            = EXCLUDED.cpu_pct_max,
    load_1_avg             = EXCLUDED.load_1_avg,
    load_1_max             = EXCLUDED.load_1_max,
    load_5_avg             = EXCLUDED.load_5_avg,
    load_15_avg            = EXCLUDED.load_15_avg,
    mem_used_avg           = EXCLUDED.mem_used_avg,
    mem_used_max           = EXCLUDED.mem_used_max,
    mem_total_bytes        = EXCLUDED.mem_total_bytes,
    disk_used_avg          = EXCLUDED.disk_used_avg,
    disk_used_max          = EXCLUDED.disk_used_max,
    disk_total_bytes       = EXCLUDED.disk_total_bytes,
    disk_read_bps_avg      = EXCLUDED.disk_read_bps_avg,
    disk_read_bps_p95      = EXCLUDED.disk_read_bps_p95,
    disk_read_bps_max      = EXCLUDED.disk_read_bps_max,
    disk_write_bps_avg     = EXCLUDED.disk_write_bps_avg,
    disk_write_bps_p95     = EXCLUDED.disk_write_bps_p95,
    disk_write_bps_max     = EXCLUDED.disk_write_bps_max,
    disk_read_bytes_delta  = EXCLUDED.disk_read_bytes_delta,
    disk_write_bytes_delta = EXCLUDED.disk_write_bytes_delta,
    net_rx_bps_avg         = EXCLUDED.net_rx_bps_avg,
    net_rx_bps_p95         = EXCLUDED.net_rx_bps_p95,
    net_rx_bps_max         = EXCLUDED.net_rx_bps_max,
    net_tx_bps_avg         = EXCLUDED.net_tx_bps_avg,
    net_tx_bps_p95         = EXCLUDED.net_tx_bps_p95,
    net_tx_bps_max         = EXCLUDED.net_tx_bps_max,
    net_rx_bytes_delta     = EXCLUDED.net_rx_bytes_delta,
    net_tx_bytes_delta     = EXCLUDED.net_tx_bytes_delta,
    temp_c_avg             = EXCLUDED.temp_c_avg,
    temp_c_max             = EXCLUDED.temp_c_max,
    power_w_avg            = EXCLUDED.power_w_avg,
    power_w_max            = EXCLUDED.power_w_max,
    sensors                = EXCLUDED.sensors,
    disks                  = EXCLUDED.disks;

-- name: ListMetricHourly :many
SELECT *
FROM probe_metric_hourly
WHERE user_id = $1 AND node_id = $2 AND bucket_at >= $3 AND bucket_at <= $4
ORDER BY bucket_at ASC;

-- name: ListAllMetricHourly :many
SELECT *
FROM probe_metric_hourly
WHERE user_id = $1 AND node_id = $2
ORDER BY bucket_at ASC;
