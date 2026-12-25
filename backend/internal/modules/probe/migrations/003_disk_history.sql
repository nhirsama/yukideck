ALTER TABLE probe_nodes
    ADD COLUMN IF NOT EXISTS has_disk_io BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE probe_metric_samples
    ADD COLUMN IF NOT EXISTS disk_read_bps_avg      BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bps_avg >= 0),
    ADD COLUMN IF NOT EXISTS disk_read_bps_p95      BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bps_p95 >= 0),
    ADD COLUMN IF NOT EXISTS disk_read_bps_max      BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bps_max >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bps_avg     BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bps_avg >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bps_p95     BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bps_p95 >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bps_max     BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bps_max >= 0),
    ADD COLUMN IF NOT EXISTS disk_read_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bytes_delta >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bytes_delta BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bytes_delta >= 0),
    ADD COLUMN IF NOT EXISTS disks                  JSONB;

ALTER TABLE probe_metric_hourly
    ADD COLUMN IF NOT EXISTS disk_read_bps_avg      BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bps_avg >= 0),
    ADD COLUMN IF NOT EXISTS disk_read_bps_p95      BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bps_p95 >= 0),
    ADD COLUMN IF NOT EXISTS disk_read_bps_max      BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bps_max >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bps_avg     BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bps_avg >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bps_p95     BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bps_p95 >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bps_max     BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bps_max >= 0),
    ADD COLUMN IF NOT EXISTS disk_read_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (disk_read_bytes_delta >= 0),
    ADD COLUMN IF NOT EXISTS disk_write_bytes_delta BIGINT NOT NULL DEFAULT 0 CHECK (disk_write_bytes_delta >= 0),
    ADD COLUMN IF NOT EXISTS disks                  JSONB;
