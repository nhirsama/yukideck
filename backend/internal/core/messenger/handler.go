package messenger

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/httpx"
)

type Handler struct {
	svc          *Service
	maxBodyBytes int64
	logger       *slog.Logger
}

func NewHandler(svc *Service, maxBodyBytes int64, logger *slog.Logger) *Handler {
	if maxBodyBytes <= 0 {
		maxBodyBytes = 1 << 20
	}
	return &Handler{svc: svc, maxBodyBytes: maxBodyBytes, logger: logger}
}

// RegisterProtectedRoutes mounts session-only channel & push endpoint management APIs at /api/v1/messenger.
func (h *Handler) RegisterProtectedRoutes(r chi.Router) {
	r.Get("/drivers", httpx.Handle(h.logger, h.listDrivers))
	r.Get("/push-formats", httpx.Handle(h.logger, h.listPushFormats))

	r.Get("/channels", httpx.Handle(h.logger, h.listChannels))
	r.Post("/channels", httpx.Handle(h.logger, h.createChannel))
	r.Put("/channels/{id}", httpx.Handle(h.logger, h.updateChannel))
	r.Delete("/channels/{id}", httpx.Handle(h.logger, h.deleteChannel))
	r.Post("/channels/{id}/test", httpx.Handle(h.logger, h.testChannel))

	r.Get("/push-endpoints", httpx.Handle(h.logger, h.listPushEndpoints))
	r.Post("/push-endpoints", httpx.Handle(h.logger, h.createPushEndpoint))
	r.Put("/push-endpoints/{id}", httpx.Handle(h.logger, h.updatePushEndpoint))
	r.Delete("/push-endpoints/{id}", httpx.Handle(h.logger, h.deletePushEndpoint))

	r.Get("/inbound-settings", httpx.Handle(h.logger, h.getInboundSettings))
	r.Put("/inbound-settings", httpx.Handle(h.logger, h.updateInboundSettings))
}

// RegisterPushRoutes mounts the custom push endpoints at /api/v1/messenger/push/{user_id}/{endpoint}.
// Protected by API Key (Bearer or ?key= query param) or OIDC session, plus messenger:push resource policy check.
func (h *Handler) RegisterPushRoutes(r chi.Router) {
	permMW := auth.RequirePermission(PermissionPush, auth.ParamResource("endpoint"))
	r.With(permMW).Get("/{user_id}/{endpoint}", httpx.Handle(h.logger, h.handleNormalizedPush))
	r.With(permMW).Post("/{user_id}/{endpoint}", httpx.Handle(h.logger, h.handleNormalizedPush))
}

// RegisterPublicWebhookRoutes mounts inbound channel webhooks at /api/v1/messenger/webhook.
func (h *Handler) RegisterPublicWebhookRoutes(r chi.Router) {
	r.Post("/{type}/{id}", httpx.Handle(h.logger, h.handleWebhook))
}

func (h *Handler) listDrivers(w http.ResponseWriter, _ *http.Request) error {
	httpx.JSON(w, http.StatusOK, map[string]any{"drivers": h.svc.Drivers()})
	return nil
}

func (h *Handler) listPushFormats(w http.ResponseWriter, _ *http.Request) error {
	httpx.JSON(w, http.StatusOK, map[string]any{"formats": h.svc.PushFormats()})
	return nil
}

func (h *Handler) listChannels(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	capParam := Capability(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("capability"))))
	if capParam != "" && capParam != CapOutbound && capParam != CapInbound {
		return httpx.BadRequest("capability 参数仅支持 outbound 或 inbound")
	}
	items, err := h.svc.ListChannels(r.Context(), userID, capParam)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"channels": items})
	return nil
}

func (h *Handler) createChannel(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var in UpsertChannelInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	view, err := h.svc.CreateChannel(r.Context(), userID, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"channel": view})
	return nil
}

func (h *Handler) updateChannel(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	id, err := parseIDParam(r, "id")
	if err != nil {
		return err
	}
	var in UpsertChannelInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	view, err := h.svc.UpdateChannel(r.Context(), userID, id, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"channel": view})
	return nil
}

func (h *Handler) deleteChannel(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	id, err := parseIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeleteChannel(r.Context(), userID, id); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}

func (h *Handler) testChannel(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	id, err := parseIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.TestChannel(r.Context(), userID, id); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}

func (h *Handler) listPushEndpoints(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	items, err := h.svc.ListPushEndpoints(r.Context(), userID)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"endpoints": items})
	return nil
}

func (h *Handler) createPushEndpoint(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var in UpsertPushEndpointInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	view, err := h.svc.CreatePushEndpoint(r.Context(), userID, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"endpoint": view})
	return nil
}

func (h *Handler) updatePushEndpoint(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	id, err := parseIDParam(r, "id")
	if err != nil {
		return err
	}
	var in UpsertPushEndpointInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	view, err := h.svc.UpdatePushEndpoint(r.Context(), userID, id, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"endpoint": view})
	return nil
}

func (h *Handler) deletePushEndpoint(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	id, err := parseIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeletePushEndpoint(r.Context(), userID, id); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}

func (h *Handler) getInboundSettings(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.GetInboundSettings(r.Context(), userID)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) updateInboundSettings(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var in UpdateInboundSettingsInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	res, err := h.svc.UpdateInboundSettings(r.Context(), userID, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

// handleNormalizedPush resolves the target push endpoint and dispatches using its configured protocol adapter.
func (h *Handler) handleNormalizedPush(w http.ResponseWriter, r *http.Request) error {
	userID, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录或 API Key 无效")
	}
	pathUserID, err := parseIDParam(r, "user_id")
	if err != nil {
		return err
	}
	if pathUserID != userID {
		return httpx.Forbidden("路径用户标识与当前凭证不匹配")
	}
	endpoint := chi.URLParam(r, "endpoint")

	ep, err := h.svc.ResolveActivePushEndpoint(r.Context(), userID, endpoint)
	if err != nil {
		return err
	}
	adapter, ok := getPushFormatAdapter(ep.PayloadFormat)
	if !ok {
		return httpx.Internal("推送终结点协议配置无效", nil)
	}

	msg, err := adapter.parse(w, r, h.maxBodyBytes)
	if err != nil {
		return err
	}

	results, err := h.svc.DispatchResolvedPushEndpoint(r.Context(), ep, msg)
	if err != nil {
		return err
	}
	adapter.writeResponse(w, r, results)
	return nil
}

func (h *Handler) handleWebhook(w http.ResponseWriter, r *http.Request) error {
	driverType := chi.URLParam(r, "type")
	id, err := parseIDParam(r, "id")
	if err != nil {
		return err
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.maxBodyBytes)
	if err := h.svc.HandleWebhook(r.Context(), driverType, id, r); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}

func parseIDParam(r *http.Request, name string) (int64, error) {
	raw := chi.URLParam(r, name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, httpx.BadRequest("无效的资源 ID")
	}
	return id, nil
}
