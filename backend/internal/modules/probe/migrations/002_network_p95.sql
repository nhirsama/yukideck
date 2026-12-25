ALTER TABLE probe_metric_samples
    ADD COLUMN IF NOT EXISTS net_rx_bps_p95 BIGINT NOT NULL DEFAULT 0 CHECK (net_rx_bps_p95 >= 0),
    ADD COLUMN IF NOT EXISTS net_tx_bps_p95 BIGINT NOT NULL DEFAULT 0 CHECK (net_tx_bps_p95 >= 0);

ALTER TABLE probe_metric_hourly
    ADD COLUMN IF NOT EXISTS net_rx_bps_p95 BIGINT NOT NULL DEFAULT 0 CHECK (net_rx_bps_p95 >= 0),
    ADD COLUMN IF NOT EXISTS net_tx_bps_p95 BIGINT NOT NULL DEFAULT 0 CHECK (net_tx_bps_p95 >= 0);
