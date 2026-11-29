-- v1: Argon2id-protected AES-256-GCM data key. No recovery material or plaintext.
CREATE TABLE clipboard_vaults (
    user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    vault_id text NOT NULL,
    format integer NOT NULL CHECK (format = 1),
    salt bytea NOT NULL CHECK (octet_length(salt) = 16),
    wrapped_key bytea NOT NULL CHECK (octet_length(wrapped_key) = 60),
    key_digest bytea NOT NULL CHECK (octet_length(key_digest) = 32),
    revision bigint NOT NULL DEFAULT 1,
    UNIQUE (user_id, vault_id)
);

CREATE TABLE clipboard_vault_items (
    user_id bigint NOT NULL,
    vault_id text NOT NULL,
    id text NOT NULL,
    sealed bytea NOT NULL CHECK (octet_length(sealed) >= 28),
    version bigint NOT NULL DEFAULT 1,
    starred boolean NOT NULL DEFAULT false,
    sort_order integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (user_id, vault_id, id),
    FOREIGN KEY (user_id, vault_id) REFERENCES clipboard_vaults(user_id, vault_id) ON DELETE CASCADE
);
CREATE INDEX clipboard_vault_expiry_idx ON clipboard_vault_items(expires_at);
