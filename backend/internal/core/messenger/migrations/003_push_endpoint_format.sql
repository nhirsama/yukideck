ALTER TABLE push_endpoints
    ADD COLUMN IF NOT EXISTS payload_format TEXT NOT NULL DEFAULT 'standard';
