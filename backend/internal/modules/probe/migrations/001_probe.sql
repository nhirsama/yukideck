CREATE TABLE IF NOT EXISTS probe_nodes (
    user_id              BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    node_id              TEXT NOT NULL CHECK (node_id ~ '^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$'),
    name                 TEXT NOT NULL DEFAULT '',
    sort_order           INT NOT NULL DEFAULT 0,

    -- Static hardware & OS parameters
    hostname             TEXT NOT NULL DEFAULT '',
    os_distro            TEXT NOT NULL DEFAULT '',
    kernel_version       TEXT NOT NULL DEFAULT '',
    arch                 TEXT NOT NULL DEFAULT '',
    virtualization       TEXT NOT NULL DEFAULT '',
    cpu_model            TEXT NOT NULL DEFAULT '',
    cpu_cores            INT NOT NULL DEFAULT 0 CHECK (cpu_cores >= 0),
    gpu_model            TEXT NOT NULL DEFAULT '',
    mem_total_bytes      BIGINT NOT NULL DEFAULT 0 CHECK (mem_total_bytes >= 0),
    disk_total_bytes     BIGINT NOT NULL DEFAULT 0 CHECK (disk_total_bytes >= 0),
    disk_used_bytes      BIGINT NOT NULL DEFAULT 0 CHECK (disk_used_bytes >= 0),
    physical_disks       JSONB NOT NULL DEFAULT '[]'::jsonb,
    agent_version        TEXT NOT NULL DEFAULT '',

    -- Public IP, automatic GeoIP cache & manual region override
    public_ipv4          TEXT NOT NULL DEFAULT '',
    public_ipv6          TEXT NOT NULL DEFAULT '',
    is_lan               BOOLEAN NOT NULL DEFAULT FALSE,
    geo_ip_resolved      TEXT NOT NULL DEFAULT '',
    geo_country_code     TEXT NOT NULL DEFAULT '',
    geo_region           TEXT NOT NULL DEFAULT '',
    geo_asn              TEXT NOT NULL DEFAULT '',
    geo_updated_at       TIMESTAMPTZ,
    custom_region        TEXT NOT NULL DEFAULT '',

    -- Reboot-persistent network traffic ledger
    last_boot_id         TEXT NOT NULL DEFAULT '',
    last_boot_rx_bytes   BIGINT NOT NULL DEFAULT 0 CHECK (last_boot_rx_bytes >= 0),
    last_boot_tx_bytes   BIGINT NOT NULL DEFAULT 0 CHECK (last_boot_tx_bytes >= 0),
    total_rx_bytes       BIGINT NOT NULL DEFAULT 0 CHECK (total_rx_bytes >= 0),
    total_tx_bytes       BIGINT NOT NULL DEFAULT 0 CHECK (total_tx_bytes >= 0),
    traffic_reset_at     TIMESTAMPTZ,

    -- Hardware sensor capability flags
    has_temp_sensor      BOOLEAN NOT NULL DEFAULT FALSE,
    has_power_sensor     BOOLEAN NOT NULL DEFAULT FALSE,

    last_seen_at         TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (user_id, node_id)
);

CREATE INDEX IF NOT EXISTS idx_probe_nodes_user_sort
    ON probe_nodes(user_id, sort_order ASC, created_at ASC);

CREATE TABLE IF NOT EXISTS probe_metric_samples (
    user_id             BIGINT NOT NULL,
    node_id             TEXT NOT NULL,
    bucket_at           TIMESTAMPTZ NOT NULL,
    sample_count        SMALLINT NOT NULL DEFAULT 1 CHECK (sample_count > 0),

    cpu_pct_avg         REAL NOT NULL CHECK (cpu_pct_avg >= 0),
    cpu_pct_max         REAL NOT NULL CHECK (cpu_pct_max >= 0),
    load_1              REAL NOT NULL CHECK (load_1 >= 0),
    load_5              REAL NOT NULL CHECK (load_5 >= 0),
    load_15             REAL NOT NULL CHECK (load_15 >= 0),

    mem_used_bytes      BIGINT NOT NULL CHECK (mem_used_bytes >= 0),
    mem_total_bytes     BIGINT NOT NULL CHECK (mem_total_bytes >= 0),
    disk_used_bytes     BIGINT NOT NULL CHECK (disk_used_bytes >= 0),
    disk_total_bytes    BIGINT NOT NULL CHECK (disk_total_bytes >= 0),

    net_rx_bps_avg      BIGINT NOT NULL CHECK (net_rx_bps_avg >= 0),
    net_rx_bps_max      BIGINT NOT NULL CHECK (net_rx_bps_max >= 0),
    net_tx_bps_avg      BIGINT NOT NULL CHECK (net_tx_bps_avg >= 0),
    net_tx_bps_max      BIGINT NOT NULL CHECK (net_tx_bps_max >= 0),
    net_rx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_rx_bytes_delta >= 0),
    net_tx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_tx_bytes_delta >= 0),

    temp_c_avg          REAL,
    temp_c_max          REAL,
    power_w_avg         REAL,
    power_w_max         REAL,
    sensors             JSONB,

    PRIMARY KEY (user_id, node_id, bucket_at),
    FOREIGN KEY (user_id, node_id) REFERENCES probe_nodes(user_id, node_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_probe_metric_samples_bucket
    ON probe_metric_samples(bucket_at);

CREATE TABLE IF NOT EXISTS probe_metric_hourly (
    user_id             BIGINT NOT NULL,
    node_id             TEXT NOT NULL,
    bucket_at           TIMESTAMPTZ NOT NULL,
    sample_count        INT NOT NULL DEFAULT 1 CHECK (sample_count > 0),

    cpu_pct_avg         REAL NOT NULL CHECK (cpu_pct_avg >= 0),
    cpu_pct_max         REAL NOT NULL CHECK (cpu_pct_max >= 0),
    load_1_avg          REAL NOT NULL CHECK (load_1_avg >= 0),
    load_1_max          REAL NOT NULL CHECK (load_1_max >= 0),
    load_5_avg          REAL NOT NULL CHECK (load_5_avg >= 0),
    load_15_avg         REAL NOT NULL CHECK (load_15_avg >= 0),

    mem_used_avg        BIGINT NOT NULL CHECK (mem_used_avg >= 0),
    mem_used_max        BIGINT NOT NULL CHECK (mem_used_max >= 0),
    mem_total_bytes     BIGINT NOT NULL CHECK (mem_total_bytes >= 0),
    disk_used_avg       BIGINT NOT NULL CHECK (disk_used_avg >= 0),
    disk_used_max       BIGINT NOT NULL CHECK (disk_used_max >= 0),
    disk_total_bytes    BIGINT NOT NULL CHECK (disk_total_bytes >= 0),

    net_rx_bps_avg      BIGINT NOT NULL CHECK (net_rx_bps_avg >= 0),
    net_rx_bps_max      BIGINT NOT NULL CHECK (net_rx_bps_max >= 0),
    net_tx_bps_avg      BIGINT NOT NULL CHECK (net_tx_bps_avg >= 0),
    net_tx_bps_max      BIGINT NOT NULL CHECK (net_tx_bps_max >= 0),
    net_rx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_rx_bytes_delta >= 0),
    net_tx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_tx_bytes_delta >= 0),

    temp_c_avg          REAL,
    temp_c_max          REAL,
    power_w_avg         REAL,
    power_w_max         REAL,
    sensors             JSONB,

    PRIMARY KEY (user_id, node_id, bucket_at),
    FOREIGN KEY (user_id, node_id) REFERENCES probe_nodes(user_id, node_id) ON DELETE CASCADE
);
