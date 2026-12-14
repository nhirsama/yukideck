package mijia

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
	return &Handler{
		svc:          svc,
		maxBodyBytes: maxBodyBytes,
		logger:       logger,
	}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	readMW := auth.RequirePermission(PermissionRead, nil)

	r.With(readMW).Get("/account", httpx.Handle(h.logger, h.getAccount))
	r.With(readMW).Get("/overview", httpx.Handle(h.logger, h.getOverview))
	r.With(readMW).Get("/devices", httpx.Handle(h.logger, h.listDevices))
	r.With(readMW).Get("/devices/{did}", httpx.Handle(h.logger, h.getDeviceDetail))
	r.With(readMW).Get("/devices/{did}/series", httpx.Handle(h.logger, h.getDeviceSeries))
	r.With(readMW).Get("/devices/{did}/heatmap", httpx.Handle(h.logger, h.getDeviceHeatmap))
	r.With(readMW).Get("/consumables", httpx.Handle(h.logger, h.getConsumables))
	r.With(readMW).Get("/icon/{model}", httpx.Handle(h.logger, h.proxyIcon))

	// Session-only auth, settings, sync, history backfill, and unbind endpoints.
	r.Group(func(sess chi.Router) {
		sess.Use(auth.RequireSession)
		sess.Post("/auth/qr", httpx.Handle(h.logger, h.startQRLogin))
		sess.Get("/auth/qr/{sessionID}", httpx.Handle(h.logger, h.getQRLoginStatus))
		sess.Delete("/auth/qr/{sessionID}", httpx.Handle(h.logger, h.cancelQRLogin))
		sess.Delete("/account", httpx.Handle(h.logger, h.unbindAccount))
		sess.Patch("/account/settings", httpx.Handle(h.logger, h.updateSettings))
		sess.Put("/devices/{did}/poll-metrics", httpx.Handle(h.logger, h.updatePollMetrics))
		sess.Post("/sync", httpx.Handle(h.logger, h.syncOnVisit))
		sess.Get("/history-import", httpx.Handle(h.logger, h.getHistoryImportStatus))
		sess.Post("/history-import", httpx.Handle(h.logger, h.startHistoryImport))
	})
}

func resolveTimezone(r *http.Request) string {
	if qtz := strings.TrimSpace(r.URL.Query().Get("tz")); qtz != "" {
		return qtz
	}
	return auth.UserTimezone(r.Context())
}

func (h *Handler) getAccount(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.GetAccount(r.Context(), uid)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) startQRLogin(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var req StartQRLoginRequest
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &req); err != nil {
			return err
		}
	}
	res, err := h.svc.StartQRLogin(r.Context(), uid, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getQRLoginStatus(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	sid := chi.URLParam(r, "sessionID")
	res, err := h.svc.GetQRLoginStatus(uid, sid)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) cancelQRLogin(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	h.svc.CancelQRLogin(uid, chi.URLParam(r, "sessionID"))
	httpx.JSON(w, http.StatusOK, map[string]bool{"cancelled": true})
	return nil
}

func (h *Handler) unbindAccount(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	purge := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("purge_data")), "true")
	res, err := h.svc.UnbindAccount(r.Context(), uid, purge)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) updateSettings(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var req UpdateSettingsRequest
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &req); err != nil {
		return err
	}
	res, err := h.svc.UpdateSettings(r.Context(), uid, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getOverview(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.GetOverview(r.Context(), uid, resolveTimezone(r))
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) listDevices(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.ListDevices(r.Context(), uid)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getDeviceDetail(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.GetDeviceDetail(r.Context(), uid, chi.URLParam(r, "did"))
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) updatePollMetrics(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var req UpdatePollMetricsRequest
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &req); err != nil {
		return err
	}
	res, err := h.svc.UpdateDevicePollMetrics(r.Context(), uid, chi.URLParam(r, "did"), req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getDeviceSeries(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	q := r.URL.Query()
	res, err := h.svc.GetDeviceSeries(
		r.Context(),
		uid,
		chi.URLParam(r, "did"),
		q.Get("metric"),
		q.Get("granularity"),
		q.Get("start"),
		q.Get("end"),
		resolveTimezone(r),
	)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getDeviceHeatmap(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	q := r.URL.Query()
	year := 0
	if y := strings.TrimSpace(q.Get("year")); y != "" {
		if parsed, err := strconv.Atoi(y); err == nil && parsed >= 2010 && parsed <= 2100 {
			year = parsed
		}
	}
	res, err := h.svc.GetDeviceHeatmap(r.Context(), uid, chi.URLParam(r, "did"), q.Get("metric"), year, resolveTimezone(r))
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getConsumables(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.GetConsumables(r.Context(), uid)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) syncOnVisit(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	force := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("force")), "true")
	res, err := h.svc.SyncOnVisit(r.Context(), uid, resolveTimezone(r), force)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getHistoryImportStatus(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	httpx.JSON(w, http.StatusOK, h.svc.GetHistoryImportStatus(uid))
	return nil
}

func (h *Handler) startHistoryImport(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.StartHistoryImport(r.Context(), uid)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) proxyIcon(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	data, ct, err := h.svc.ProxyDeviceIcon(r.Context(), uid, chi.URLParam(r, "model"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=604800")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}
