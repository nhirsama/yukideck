CREATE TABLE IF NOT EXISTS messenger_inbound_settings (
    user_id              BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    default_text_module  TEXT NOT NULL DEFAULT '',
    default_media_module TEXT NOT NULL DEFAULT '',
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
