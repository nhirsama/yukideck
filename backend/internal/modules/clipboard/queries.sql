-- name: ListActiveItems :many
SELECT id, user_id, content, byte_size, starred, sort_order, version, expires_at, created_at, updated_at
FROM clipboard_items
WHERE user_id = $1
  AND expires_at > $2
ORDER BY starred DESC, updated_at DESC, id DESC;

-- name: GetActiveItem :one
SELECT id, user_id, content, byte_size, starred, sort_order, version, expires_at, created_at, updated_at
FROM clipboard_items
WHERE id = $1
  AND user_id = $2
  AND expires_at > $3;

-- name: GetMinSortOrder :one
SELECT COALESCE(MIN(sort_order), 0)::INT AS min_sort
FROM clipboard_items
WHERE user_id = $1
  AND expires_at > $2;

-- name: CreateItem :one
INSERT INTO clipboard_items (
    user_id, content, byte_size, starred, sort_order, version, expires_at, created_at, updated_at
)
VALUES ($1, $2, $3, $4, $5, 1, $6, $7, $7)
RETURNING id, user_id, content, byte_size, starred, sort_order, version, expires_at, created_at, updated_at;

-- name: UpdateItemContentWithVersion :one
UPDATE clipboard_items
SET content    = $4,
    byte_size  = $5,
    starred    = $6,
    expires_at = $7,
    version    = version + 1,
    updated_at = $8
WHERE id = $1
  AND user_id = $2
  AND version = $3
  AND expires_at > $8
RETURNING id, user_id, content, byte_size, starred, sort_order, version, expires_at, created_at, updated_at;

-- name: UpdateItemContentForce :one
UPDATE clipboard_items
SET content    = $3,
    byte_size  = $4,
    starred    = $5,
    expires_at = $6,
    version    = version + 1,
    updated_at = $7
WHERE id = $1
  AND user_id = $2
  AND expires_at > $7
RETURNING id, user_id, content, byte_size, starred, sort_order, version, expires_at, created_at, updated_at;

-- name: UpdateItemMeta :one
UPDATE clipboard_items
SET starred    = $3,
    expires_at = $4,
    updated_at = $5
WHERE id = $1
  AND user_id = $2
  AND expires_at > $5
RETURNING id, user_id, content, byte_size, starred, sort_order, version, expires_at, created_at, updated_at;

-- name: DeleteItem :execrows
DELETE FROM clipboard_items
WHERE id = $1
  AND user_id = $2;

-- name: UpdateItemSortOrder :exec
UPDATE clipboard_items
SET sort_order = $3
WHERE id = $1
  AND user_id = $2
  AND expires_at > $4;

-- name: PurgeExpiredItems :execrows
DELETE FROM clipboard_items
WHERE expires_at <= $1;

-- name: GetVault :one
SELECT * FROM clipboard_vaults WHERE user_id = $1;

-- name: CreateVault :one
INSERT INTO clipboard_vaults (user_id, vault_id, format, salt, wrapped_key, key_digest)
VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING RETURNING *;

-- name: RewrapVault :one
UPDATE clipboard_vaults SET salt = $1, wrapped_key = $2, revision = revision+1
WHERE user_id = $3 AND vault_id = $4 AND revision = $5 AND key_digest = $6 RETURNING *;

-- name: ListVaultPage :many
SELECT * FROM clipboard_vault_items
WHERE user_id = $1 AND vault_id = $2 AND id > sqlc.arg(after_id) AND expires_at > now()
ORDER BY id LIMIT 8;

-- name: GetVaultItem :one
SELECT * FROM clipboard_vault_items WHERE user_id=$1 AND vault_id=$2 AND id=$3 AND expires_at > now();

-- name: CreateVaultItem :one
INSERT INTO clipboard_vault_items (user_id,vault_id,id,sealed,expires_at)
SELECT v.user_id,v.vault_id,sqlc.arg(id)::text,sqlc.arg(sealed)::bytea,sqlc.arg(expires_at)::timestamptz
FROM clipboard_vaults v WHERE v.user_id=$1 AND v.vault_id=$2
ON CONFLICT DO NOTHING RETURNING *;

-- name: SaveVaultItem :one
UPDATE clipboard_vault_items SET sealed=$1,version=version+1,updated_at=now()
WHERE user_id=$2 AND vault_id=$3 AND id=$4 AND version=$5 AND expires_at > now() RETURNING *;

-- name: PatchVaultItem :one
UPDATE clipboard_vault_items SET starred=coalesce(sqlc.narg(star)::boolean,starred),
expires_at=coalesce(sqlc.narg(expiry)::timestamptz,expires_at)
WHERE user_id=$1 AND vault_id=$2 AND id=$3 AND expires_at > now() RETURNING *;

-- name: DeleteVaultItem :execrows
DELETE FROM clipboard_vault_items WHERE user_id=$1 AND vault_id=$2 AND id=$3 AND expires_at > now();

-- name: ReorderVaultItems :exec
UPDATE clipboard_vault_items i SET sort_order = ordering.position::integer
FROM unnest(sqlc.arg(ids)::text[]) WITH ORDINALITY AS ordering(item_id, position)
WHERE i.user_id=$1 AND i.vault_id=$2 AND i.id=ordering.item_id AND i.expires_at > now();

-- name: PurgeVaultItems :execrows
DELETE FROM clipboard_vault_items WHERE expires_at <= $1;

-- name: ResetVault :execrows
DELETE FROM clipboard_vaults WHERE user_id=$1 AND vault_id=$2 AND revision=$3;
