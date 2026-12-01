-- name: GetAccount :one
SELECT user_id, xiaomi_uid, country, credentials_enc, consumables_snapshot,
       poll_interval_seconds, raw_retention_days, status, last_error,
       last_device_sync_at, last_poll_at, last_event_sync_at, last_stat_sync_at,
       history_imported_at, created_at, updated_at
FROM mijia_accounts
WHERE user_id = $1;

-- name: UpsertAccount :one
INSERT INTO mijia_accounts (
    user_id, xiaomi_uid, country, credentials_enc, consumables_snapshot,
    poll_interval_seconds, raw_retention_days, status, last_error,
    last_device_sync_at, last_poll_at, last_event_sync_at, last_stat_sync_at,
    history_imported_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NOW()
)
ON CONFLICT (user_id) DO UPDATE SET
    xiaomi_uid            = EXCLUDED.xiaomi_uid,
    country               = EXCLUDED.country,
    credentials_enc       = EXCLUDED.credentials_enc,
    consumables_snapshot  = EXCLUDED.consumables_snapshot,
    poll_interval_seconds = EXCLUDED.poll_interval_seconds,
    raw_retention_days    = EXCLUDED.raw_retention_days,
    status                = EXCLUDED.status,
    last_error            = EXCLUDED.last_error,
    last_device_sync_at   = EXCLUDED.last_device_sync_at,
    last_poll_at          = EXCLUDED.last_poll_at,
    last_event_sync_at    = EXCLUDED.last_event_sync_at,
    last_stat_sync_at     = EXCLUDED.last_stat_sync_at,
    history_imported_at   = EXCLUDED.history_imported_at,
    updated_at            = NOW()
RETURNING user_id, xiaomi_uid, country, credentials_enc, consumables_snapshot,
          poll_interval_seconds, raw_retention_days, status, last_error,
          last_device_sync_at, last_poll_at, last_event_sync_at, last_stat_sync_at,
          history_imported_at, created_at, updated_at;

-- name: ListActiveAccounts :many
SELECT a.user_id, a.xiaomi_uid, a.country, a.credentials_enc, a.consumables_snapshot,
       a.poll_interval_seconds, a.raw_retention_days, a.status, a.last_error,
       a.last_device_sync_at, a.last_poll_at, a.last_event_sync_at, a.last_stat_sync_at,
       a.history_imported_at, a.created_at, a.updated_at, u.timezone
FROM mijia_accounts a
JOIN users u ON u.id = a.user_id
WHERE a.credentials_enc <> ''
  AND a.status IN ('active', 'error')
  AND NOT ('mijia' = ANY(u.disabled_modules));

-- name: DisconnectAccountKeepData :exec
UPDATE mijia_accounts
SET credentials_enc = '',
    status = 'disconnected',
    last_error = '',
    updated_at = NOW()
WHERE user_id = $1;

-- name: DeleteAccount :exec
DELETE FROM mijia_accounts WHERE user_id = $1;

-- name: DeleteAllUserDevices :exec
DELETE FROM mijia_devices WHERE user_id = $1;

-- name: DeleteAllUserSamples :exec
DELETE FROM mijia_metric_samples WHERE user_id = $1;

-- name: DeleteAllUserRollups :exec
DELETE FROM mijia_metric_rollups WHERE user_id = $1;

-- name: ListDevices :many
SELECT user_id, did, name, model, spec_type, category, icon_url,
       home_id, home_name, room_id, room_name, is_online, rssi,
       firmware_version, local_ip, ssid, poll_metrics, latest_properties,
       last_seen_at, updated_at
FROM mijia_devices
WHERE user_id = $1
ORDER BY is_online DESC, name ASC, did ASC;

-- name: GetDevice :one
SELECT user_id, did, name, model, spec_type, category, icon_url,
       home_id, home_name, room_id, room_name, is_online, rssi,
       firmware_version, local_ip, ssid, poll_metrics, latest_properties,
       last_seen_at, updated_at
FROM mijia_devices
WHERE user_id = $1 AND did = $2;

-- name: UpsertDevice :exec
INSERT INTO mijia_devices (
    user_id, did, name, model, spec_type, category, icon_url,
    home_id, home_name, room_id, room_name, is_online, rssi,
    firmware_version, local_ip, ssid, poll_metrics, latest_properties,
    last_seen_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, NOW()
)
ON CONFLICT (user_id, did) DO UPDATE SET
    name              = EXCLUDED.name,
    model             = EXCLUDED.model,
    spec_type         = CASE WHEN EXCLUDED.spec_type <> '' THEN EXCLUDED.spec_type ELSE mijia_devices.spec_type END,
    category          = EXCLUDED.category,
    icon_url          = CASE WHEN EXCLUDED.icon_url <> '' THEN EXCLUDED.icon_url ELSE mijia_devices.icon_url END,
    home_id           = EXCLUDED.home_id,
    home_name         = EXCLUDED.home_name,
    room_id           = EXCLUDED.room_id,
    room_name         = EXCLUDED.room_name,
    is_online         = EXCLUDED.is_online,
    rssi              = EXCLUDED.rssi,
    firmware_version  = CASE WHEN EXCLUDED.firmware_version <> '' THEN EXCLUDED.firmware_version ELSE mijia_devices.firmware_version END,
    local_ip          = EXCLUDED.local_ip,
    ssid              = EXCLUDED.ssid,
    poll_metrics      = EXCLUDED.poll_metrics,
    latest_properties = EXCLUDED.latest_properties,
    last_seen_at      = COALESCE(EXCLUDED.last_seen_at, mijia_devices.last_seen_at),
    updated_at        = NOW();

-- name: UpdateDevicePollMetrics :exec
UPDATE mijia_devices
SET poll_metrics = $3,
    updated_at = NOW()
WHERE user_id = $1 AND did = $2;

-- name: FindDeviceIconURLByModel :one
SELECT icon_url
FROM mijia_devices
WHERE user_id = $1 AND model = $2 AND icon_url <> ''
LIMIT 1;

-- name: UpsertMetricSamplesBatch :batchexec
INSERT INTO mijia_metric_samples (user_id, did, metric_key, sampled_at, value_num, source)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, did, metric_key, sampled_at) DO UPDATE SET
    value_num = EXCLUDED.value_num,
    source    = EXCLUDED.source;

-- name: ListMetricSamples :many
SELECT sampled_at, value_num, source
FROM mijia_metric_samples
WHERE user_id = $1 AND did = $2 AND metric_key = $3
  AND sampled_at >= $4 AND sampled_at <= $5
ORDER BY sampled_at ASC;

-- name: GetLatestMetricSample :one
SELECT sampled_at, value_num, source
FROM mijia_metric_samples
WHERE user_id = $1 AND did = $2 AND metric_key = $3
ORDER BY sampled_at DESC
LIMIT 1;

-- name: UpsertMetricRollupsBatch :batchexec
INSERT INTO mijia_metric_rollups (
    user_id, did, metric_key, granularity, bucket_at,
    sum_val, avg_val, min_val, max_val, p95_val, sample_count, source, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW()
)
ON CONFLICT (user_id, did, metric_key, granularity, bucket_at) DO UPDATE SET
    sum_val      = COALESCE(EXCLUDED.sum_val, mijia_metric_rollups.sum_val),
    avg_val      = COALESCE(EXCLUDED.avg_val, mijia_metric_rollups.avg_val),
    min_val      = COALESCE(EXCLUDED.min_val, mijia_metric_rollups.min_val),
    max_val      = COALESCE(EXCLUDED.max_val, mijia_metric_rollups.max_val),
    p95_val      = COALESCE(EXCLUDED.p95_val, mijia_metric_rollups.p95_val),
    sample_count = GREATEST(EXCLUDED.sample_count, mijia_metric_rollups.sample_count),
    source       = EXCLUDED.source,
    updated_at   = NOW();

-- name: ListMetricRollups :many
SELECT bucket_at, sum_val, avg_val, min_val, max_val, p95_val, sample_count, source
FROM mijia_metric_rollups
WHERE user_id = $1 AND did = $2 AND metric_key = $3 AND granularity = $4
  AND bucket_at >= $5 AND bucket_at <= $6
ORDER BY bucket_at ASC;

-- name: ListAllMetricRollupsForDevice :many
SELECT bucket_at, sum_val, avg_val, min_val, max_val, p95_val, sample_count, source
FROM mijia_metric_rollups
WHERE user_id = $1 AND did = $2 AND metric_key = $3 AND granularity = $4
ORDER BY bucket_at ASC;

-- name: RollupSamplesToHourly :exec
INSERT INTO mijia_metric_rollups (
    user_id, did, metric_key, granularity, bucket_at,
    sum_val, avg_val, min_val, max_val, p95_val, sample_count, source, updated_at
)
SELECT
    s.user_id,
    s.did,
    CASE WHEN s.metric_key = 'energy_pulse_kwh' THEN 'energy_kwh' ELSE s.metric_key END AS metric_key,
    'hour'::text AS granularity,
    date_trunc('hour', s.sampled_at) AS bucket_at,
    SUM(s.value_num)::double precision AS sum_val,
    AVG(s.value_num)::double precision AS avg_val,
    MIN(s.value_num)::double precision AS min_val,
    MAX(s.value_num)::double precision AS max_val,
    (percentile_cont(0.95) WITHIN GROUP (ORDER BY s.value_num))::double precision AS p95_val,
    COUNT(*)::int AS sample_count,
    'rollup'::text AS source,
    NOW()
FROM mijia_metric_samples s
WHERE s.user_id = $1 AND s.sampled_at < $2
GROUP BY s.user_id, s.did,
         CASE WHEN s.metric_key = 'energy_pulse_kwh' THEN 'energy_kwh' ELSE s.metric_key END,
         date_trunc('hour', s.sampled_at)
ON CONFLICT (user_id, did, metric_key, granularity, bucket_at) DO UPDATE SET
    sum_val      = EXCLUDED.sum_val,
    avg_val      = EXCLUDED.avg_val,
    min_val      = EXCLUDED.min_val,
    max_val      = EXCLUDED.max_val,
    p95_val      = EXCLUDED.p95_val,
    sample_count = EXCLUDED.sample_count,
    source       = 'rollup',
    updated_at   = NOW();

-- name: PruneOldSamples :execrows
DELETE FROM mijia_metric_samples
WHERE user_id = $1 AND sampled_at < $2;

-- name: CountUserHistory :one
SELECT (
    (SELECT COUNT(*) FROM mijia_devices d WHERE d.user_id = $1) +
    (SELECT COUNT(*) FROM mijia_metric_samples s WHERE s.user_id = $1) +
    (SELECT COUNT(*) FROM mijia_metric_rollups r WHERE r.user_id = $1)
)::bigint AS total_count;
