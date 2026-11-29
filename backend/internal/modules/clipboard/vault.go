package clipboard

import (
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/httpx"
	"yukideck/internal/modules/clipboard/sqlcgen"
)

const vaultTTL = 30 * 24 * time.Hour
const vaultOverhead = 12 + 16 // GCM nonce + tag
var vaultID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")

// Vault handlers have no reference to the plaintext store or event hub.
type vaultAPI struct {
	q                       *sqlcgen.Queries
	maxBytes, metaBodyBytes int64
}
type vaultScope struct {
	user      int64
	box, item string
}
type vaultAction func(http.ResponseWriter, *http.Request, vaultScope) (any, error)

func (h *Handler) registerVault(r chi.Router, v vaultAPI) {
	bind := func(method, path string, action vaultAction) {
		r.MethodFunc(method, path, httpx.Handle(h.logger, func(w http.ResponseWriter, r *http.Request) error {
			uid, ok := auth.UserID(r.Context())
			if !ok {
				return httpx.Unauthorized("未登录")
			}
			s := vaultScope{uid, chi.URLParam(r, "box"), chi.URLParam(r, "item")}
			if (s.box != "" && !vaultID.MatchString(s.box)) || (s.item != "" && !vaultID.MatchString(s.item)) {
				return httpx.BadRequest("无效的末影箱或条目标识")
			}
			res, err := action(w, r, s)
			if err != nil {
				return err
			}
			httpx.JSON(w, http.StatusOK, res)
			return nil
		}))
	}
	bind("GET", "/vault", v.state)
	bind("POST", "/vault", v.envelope)
	bind("PUT", "/vault", v.envelope)
	bind("DELETE", "/vault/{box}", v.reset)
	const items = "/vault/{box}/items"
	bind("GET", items, v.list)
	bind("POST", items+"/reorder", v.reorder)
	bind("GET", items+"/{item}", v.item)
	bind("PUT", items+"/{item}", v.write)
	bind("PATCH", items+"/{item}", v.patch)
	bind("DELETE", items+"/{item}", v.remove)
}

func envelopeDTO(row sqlcgen.ClipboardVault) VaultEnvelope {
	b64 := base64.StdEncoding.EncodeToString
	return VaultEnvelope{VaultID: row.VaultID, Format: row.Format, Revision: row.Revision, Salt: b64(row.Salt), WrappedKey: b64(row.WrappedKey), KeyDigest: b64(row.KeyDigest)}
}
func (v vaultAPI) state(_ http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	row, err := v.q.GetVault(r.Context(), s.user)
	state := VaultState{MaxBytes: v.maxBytes}
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	box := envelopeDTO(row)
	state.Vault = &box
	return state, nil
}
func (v vaultAPI) envelope(w http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	var in VaultEnvelope
	if err := httpx.DecodeJSON(w, r, 2048, &in); err != nil {
		return nil, err
	}
	decode := base64.StdEncoding.Strict().DecodeString
	salt, e1 := decode(in.Salt)
	wrapped, e2 := decode(in.WrappedKey)
	digest, e3 := decode(in.KeyDigest)
	if !vaultID.MatchString(in.VaultID) || in.Format != 1 || e1 != nil || len(salt) != 16 || e2 != nil || len(wrapped) != 60 || e3 != nil || len(digest) != 32 {
		return nil, httpx.BadRequest("箱钥匙封装格式无效")
	}
	var row sqlcgen.ClipboardVault
	var err error
	if r.Method == "POST" && in.Revision == 0 {
		row, err = v.q.CreateVault(r.Context(), sqlcgen.CreateVaultParams{UserID: s.user, VaultID: in.VaultID, Format: in.Format, Salt: salt, WrappedKey: wrapped, KeyDigest: digest})
	} else if r.Method == "PUT" && in.Revision > 0 {
		row, err = v.q.RewrapVault(r.Context(), sqlcgen.RewrapVaultParams{UserID: s.user, VaultID: in.VaultID, Revision: in.Revision, Salt: salt, WrappedKey: wrapped, KeyDigest: digest})
	} else {
		return nil, httpx.BadRequest("无效的箱钥匙版本")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.Conflict("末影箱配置已变更，请重新打开")
	}
	if err != nil {
		return nil, err
	}
	return envelopeDTO(row), nil
}
func vaultItemDTO(row sqlcgen.ClipboardVaultItem) VaultItem {
	return VaultItem{ID: row.ID, Sealed: base64.StdEncoding.EncodeToString(row.Sealed), Version: row.Version, Starred: row.Starred, SortOrder: row.SortOrder, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, ExpiresAt: row.ExpiresAt}
}
func itemResult(row sqlcgen.ClipboardVaultItem, err error) (any, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("文本不存在或已过期")
	}
	if err != nil {
		return nil, err
	}
	return vaultItemDTO(row), nil
}
func (v vaultAPI) list(_ http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	after := r.URL.Query().Get("after")
	if after != "" && !vaultID.MatchString(after) {
		return nil, httpx.BadRequest("无效的分页位置")
	}
	rows, err := v.q.ListVaultPage(r.Context(), sqlcgen.ListVaultPageParams{UserID: s.user, VaultID: s.box, AfterID: after})
	if err != nil {
		return nil, err
	}
	page := VaultPage{Items: make([]VaultItem, 0, len(rows))}
	for _, row := range rows {
		page.Items = append(page.Items, vaultItemDTO(row))
	}
	return page, nil
}
func (v vaultAPI) item(_ http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	return itemResult(v.q.GetVaultItem(r.Context(), sqlcgen.GetVaultItemParams{UserID: s.user, VaultID: s.box, ID: s.item}))
}
func decodeSealed(raw string, max int64) ([]byte, error) {
	data, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(data) < vaultOverhead {
		return nil, httpx.BadRequest("无效的密文格式")
	}
	if int64(len(data))-vaultOverhead > max {
		return nil, httpx.PayloadTooLarge("文本超出服务端大小限制")
	}
	return data, nil
}
func (v vaultAPI) write(w http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	var in VaultWrite
	if err := httpx.DecodeJSON(w, r, (v.maxBytes+vaultOverhead+2)/3*4+512, &in); err != nil {
		return nil, err
	}
	sealed, err := decodeSealed(in.Sealed, v.maxBytes)
	if err != nil {
		return nil, err
	}
	var row sqlcgen.ClipboardVaultItem
	switch {
	case in.ExpectedVersion == 0:
		row, err = v.q.CreateVaultItem(r.Context(), sqlcgen.CreateVaultItemParams{UserID: s.user, VaultID: s.box, ID: s.item, Sealed: sealed, ExpiresAt: time.Now().UTC().Add(vaultTTL)})
	case in.ExpectedVersion > 0:
		row, err = v.q.SaveVaultItem(r.Context(), sqlcgen.SaveVaultItemParams{UserID: s.user, VaultID: s.box, ID: s.item, Version: in.ExpectedVersion, Sealed: sealed})
	default:
		return nil, httpx.BadRequest("无效的条目版本")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.Conflict("文本已变更、已删除或已到期")
	}
	return itemResult(row, err)
}
func (v vaultAPI) patch(w http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	var in VaultPatch
	if err := httpx.DecodeJSON(w, r, 1024, &in); err != nil {
		return nil, err
	}
	params := sqlcgen.PatchVaultItemParams{UserID: s.user, VaultID: s.box, ID: s.item, Star: in.Starred}
	if in.ExpiresAt != nil {
		exp, err := parseAndValidateExpiry(in.ExpiresAt, time.Now().UTC(), false)
		if err != nil {
			return nil, err
		}
		params.Expiry = &exp
	} else if in.Starred == nil {
		return nil, httpx.BadRequest("缺少要更新的字段")
	}
	return itemResult(v.q.PatchVaultItem(r.Context(), params))
}
func (v vaultAPI) remove(_ http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	n, err := v.q.DeleteVaultItem(r.Context(), sqlcgen.DeleteVaultItemParams{UserID: s.user, VaultID: s.box, ID: s.item})
	if err == nil && n == 0 {
		return nil, httpx.NotFound("文本不存在或已过期")
	}
	return OKResponse{OK: true}, err
}
func (v vaultAPI) reorder(w http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	var in VaultOrder
	if err := httpx.DecodeJSON(w, r, v.metaBodyBytes, &in); err != nil {
		return nil, err
	}
	for _, id := range in.IDs {
		if !vaultID.MatchString(id) {
			return nil, httpx.BadRequest("无效的条目标识")
		}
	}
	return OKResponse{OK: true}, v.q.ReorderVaultItems(r.Context(), sqlcgen.ReorderVaultItemsParams{UserID: s.user, VaultID: s.box, Ids: in.IDs})
}

func (v vaultAPI) reset(_ http.ResponseWriter, r *http.Request, s vaultScope) (any, error) {
	revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil || revision < 1 {
		return nil, httpx.BadRequest("缺少箱钥匙版本")
	}
	n, err := v.q.ResetVault(r.Context(), sqlcgen.ResetVaultParams{UserID: s.user, VaultID: s.box, Revision: revision})
	if err == nil && n == 0 {
		return nil, httpx.Conflict("末影箱配置已变更，请重新打开")
	}
	return OKResponse{OK: true}, err
}
