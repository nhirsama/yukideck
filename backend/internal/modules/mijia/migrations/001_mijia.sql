CREATE TABLE IF NOT EXISTS mijia_accounts (
    user_id                BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    xiaomi_uid             TEXT NOT NULL DEFAULT '',
    country                TEXT NOT NULL DEFAULT 'cn' CHECK (country IN ('cn', 'sg', 'de', 'us', 'ru')),
    credentials_enc        TEXT NOT NULL DEFAULT '',
    consumables_snapshot   JSONB NOT NULL DEFAULT '[]'::jsonb,
    poll_interval_seconds  INT NOT NULL DEFAULT 120 CHECK (poll_interval_seconds >= 60 AND poll_interval_seconds <= 3600),
    raw_retention_days     INT NOT NULL DEFAULT 30 CHECK (raw_retention_days >= 7 AND raw_retention_days <= 365),
    status                 TEXT NOT NULL DEFAULT 'disconnected' CHECK (status IN ('disconnected', 'active', 'auth_error', 'error')),
    last_error             TEXT NOT NULL DEFAULT '',
    last_device_sync_at    TIMESTAMPTZ,
    last_poll_at           TIMESTAMPTZ,
    last_event_sync_at     TIMESTAMPTZ,
    last_stat_sync_at      TIMESTAMPTZ,
    history_imported_at    TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_mijia_accounts_active
    ON mijia_accounts(status, last_poll_at)
    WHERE credentials_enc <> '' AND status IN ('active', 'error');

CREATE TABLE IF NOT EXISTS mijia_devices (
    user_id            BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    did                TEXT NOT NULL,
    name               TEXT NOT NULL DEFAULT '',
    model              TEXT NOT NULL DEFAULT '',
    spec_type          TEXT NOT NULL DEFAULT '',
    category           TEXT NOT NULL DEFAULT 'unknown',
    icon_url           TEXT NOT NULL DEFAULT '',
    home_id            TEXT NOT NULL DEFAULT '',
    home_name          TEXT NOT NULL DEFAULT '',
    room_id            TEXT NOT NULL DEFAULT '',
    room_name          TEXT NOT NULL DEFAULT '',
    is_online          BOOLEAN NOT NULL DEFAULT FALSE,
    rssi               INT,
    firmware_version   TEXT NOT NULL DEFAULT '',
    local_ip           TEXT NOT NULL DEFAULT '',
    ssid               TEXT NOT NULL DEFAULT '',
    poll_metrics       JSONB NOT NULL DEFAULT '[]'::jsonb,
    latest_properties  JSONB NOT NULL DEFAULT '[]'::jsonb,
    last_seen_at       TIMESTAMPTZ,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, did)
);

CREATE INDEX IF NOT EXISTS idx_mijia_devices_user_online
    ON mijia_devices(user_id, is_online DESC, name ASC);

CREATE TABLE IF NOT EXISTS mijia_metric_samples (
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    did         TEXT NOT NULL,
    metric_key  TEXT NOT NULL,
    sampled_at  TIMESTAMPTZ NOT NULL,
    value_num   DOUBLE PRECISION NOT NULL,
    source      TEXT NOT NULL DEFAULT 'poll' CHECK (source IN ('poll', 'cloud_event')),
    PRIMARY KEY (user_id, did, metric_key, sampled_at)
);

CREATE INDEX IF NOT EXISTS idx_mijia_samples_lookup
    ON mijia_metric_samples(user_id, did, metric_key, sampled_at DESC);

CREATE TABLE IF NOT EXISTS mijia_metric_rollups (
    user_id       BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    did           TEXT NOT NULL,
    metric_key    TEXT NOT NULL,
    granularity   TEXT NOT NULL CHECK (granularity IN ('hour', 'day', 'month')),
    bucket_at     TIMESTAMPTZ NOT NULL,
    sum_val       DOUBLE PRECISION,
    avg_val       DOUBLE PRECISION,
    min_val       DOUBLE PRECISION,
    max_val       DOUBLE PRECISION,
    p95_val       DOUBLE PRECISION,
    sample_count  INT NOT NULL DEFAULT 0 CHECK (sample_count >= 0),
    source        TEXT NOT NULL DEFAULT 'rollup' CHECK (source IN ('rollup', 'cloud_stat')),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, did, metric_key, granularity, bucket_at)
);

CREATE INDEX IF NOT EXISTS idx_mijia_rollups_lookup
    ON mijia_metric_rollups(user_id, did, metric_key, granularity, bucket_at DESC);
