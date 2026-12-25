package probe

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/httpx"
)

const sseHeartbeatInterval = 25 * time.Second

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
	reportMW := auth.RequirePermission(PermissionReport, auth.ParamResource("node_id"))
	reportAnyMW := auth.RequirePermission(PermissionReport, nil)
	readMW := auth.RequirePermission(PermissionRead, nil)

	// One-way probe heartbeat ingest & authenticated install script (OIDC session or probe:report API Key).
	r.With(reportAnyMW).Post("/report", httpx.Handle(h.logger, h.reportAuto))
	r.With(reportMW).Post("/nodes/{node_id}/report", httpx.Handle(h.logger, h.report))
	r.With(reportAnyMW).Get("/install.sh", h.getInstallScript)

	// Read-only cluster snapshot, node detail (masked IP by default), and history time-series.
	r.With(readMW).Get("/nodes", httpx.Handle(h.logger, h.listNodes))
	r.With(readMW).Get("/nodes/{node_id}", httpx.Handle(h.logger, h.getNode))
	r.With(readMW).Get("/nodes/{node_id}/history", httpx.Handle(h.logger, h.getNodeHistory))

	// Management mutations and SSE stream stay OIDC browser session only.
	r.Group(func(sess chi.Router) {
		sess.Use(auth.RequireSession)

		sess.Get("/stream", h.streamEvents)
		sess.Post("/nodes", httpx.Handle(h.logger, h.createNode))
		sess.Post("/nodes/reorder", httpx.Handle(h.logger, h.reorderNodes))
		sess.Patch("/nodes/{node_id}", httpx.Handle(h.logger, h.updateNode))
		sess.Post("/nodes/{node_id}/traffic", httpx.Handle(h.logger, h.setTraffic))
		sess.Delete("/nodes/{node_id}", httpx.Handle(h.logger, h.deleteNode))
	})
}

func (h *Handler) getInstallScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(installScriptBytes)
}

func (h *Handler) reportAuto(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	nodeID, err := resolveSingleNodeIDFromContext(r.Context())
	if err != nil {
		return err
	}
	var req ReportRequest
	if err := decodeReportJSON(w, r, MaxReportBodyBytes, &req); err != nil {
		return err
	}
	res, err := h.svc.Report(r.Context(), uid, nodeID, false, httpx.ClientIP(r), req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) report(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	nodeID := chi.URLParam(r, "node_id")

	var req ReportRequest
	if err := decodeReportJSON(w, r, MaxReportBodyBytes, &req); err != nil {
		return err
	}

	allowAutoCreate := canAutoCreateNode(r.Context())
	res, err := h.svc.Report(r.Context(), uid, nodeID, allowAutoCreate, httpx.ClientIP(r), req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) listNodes(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	res, err := h.svc.ListNodes(r.Context(), uid)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getNode(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	nodeID := chi.URLParam(r, "node_id")
	revealIP := strings.EqualFold(r.URL.Query().Get("reveal_ip"), "true") || r.URL.Query().Get("reveal_ip") == "1"
	if revealIP {
		p, ok := auth.PrincipalFromContext(r.Context())
		if !ok || p.Kind != auth.PrincipalSession {
			return httpx.Forbidden("明文公网 IP 仅限浏览器会话查看")
		}
	}
	res, err := h.svc.GetNodeDetail(r.Context(), uid, nodeID, revealIP)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) getNodeHistory(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	nodeID := chi.URLParam(r, "node_id")
	q := r.URL.Query()
	res, err := h.svc.GetNodeHistory(r.Context(), uid, nodeID, HistoryQuery{
		Range:       q.Get("range"),
		Start:       q.Get("start"),
		End:         q.Get("end"),
		Granularity: q.Get("granularity"),
		Timezone:    q.Get("tz"),
	})
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) createNode(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var in CreateNodeInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	res, err := h.svc.CreateNode(r.Context(), uid, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, res)
	return nil
}

func (h *Handler) updateNode(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	nodeID := chi.URLParam(r, "node_id")
	var in UpdateNodeInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	res, err := h.svc.UpdateNode(r.Context(), uid, nodeID, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) setTraffic(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	nodeID := chi.URLParam(r, "node_id")
	var in SetTrafficInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	res, err := h.svc.SetTraffic(r.Context(), uid, nodeID, in)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) reorderNodes(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	var in ReorderNodesInput
	if err := httpx.DecodeJSON(w, r, h.maxBodyBytes, &in); err != nil {
		return err
	}
	if err := h.svc.ReorderNodes(r.Context(), uid, in); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, OKResponse{OK: true})
	return nil
}

func (h *Handler) deleteNode(w http.ResponseWriter, r *http.Request) error {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		return httpx.Unauthorized("未登录")
	}
	nodeID := chi.URLParam(r, "node_id")
	if err := h.svc.DeleteNode(r.Context(), uid, nodeID); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, OKResponse{OK: true})
	return nil
}

func (h *Handler) streamEvents(w http.ResponseWriter, r *http.Request) {
	uid, ok := auth.UserID(r.Context())
	if !ok {
		httpx.WriteError(w, r, h.logger, httpx.Unauthorized("未登录"))
		return
	}

	initial, err := h.svc.ListNodes(r.Context(), uid)
	if err != nil {
		httpx.WriteError(w, r, h.logger, err)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Immediately push an initial snapshot frame.
	summary := initial.Summary
	snapEv := ProbeStreamEvent{
		Type:    "snapshot",
		Summary: &summary,
		Nodes:   initial.Nodes,
	}
	if raw, err := json.Marshal(snapEv); err == nil {
		if _, err := fmt.Fprintf(w, "event: probe\ndata: %s\n\n", raw); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}

	sub := h.svc.Hub().Subscribe(uid)
	defer h.svc.Hub().Unsubscribe(sub)

	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-sub.Events():
			if !open {
				return
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: probe\ndata: %s\n\n", payload); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}

func resolveSingleNodeIDFromContext(ctx interface {
	Deadline() (time.Time, bool)
	Done() <-chan struct{}
	Err() error
	Value(any) any
}) (string, error) {
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return "", httpx.Unauthorized("未登录")
	}
	if p.Kind != auth.PrincipalAPIKey {
		return "", httpx.BadRequest("当前会话未绑定单一节点，请使用 /nodes/{node_id}/report 指定节点 ID")
	}
	seen := make(map[string]struct{})
	for _, rule := range p.Policies {
		if rule.Permission != PermissionReport {
			continue
		}
		for _, res := range rule.Resources {
			if res == "*" {
				return "", httpx.BadRequest("通配 API Key 需通过 -n <node_id> 指定目标节点 ID")
			}
			if res != "" {
				seen[res] = struct{}{}
			}
		}
	}
	if len(seen) != 1 {
		return "", httpx.BadRequest("当前 API Key 绑定了多个节点，请通过 -n <node_id> 指定目标节点 ID")
	}
	for id := range seen {
		return id, nil
	}
	return "", httpx.BadRequest("无法从 API Key 推导目标节点 ID")
}

func canAutoCreateNode(ctx interface{ Value(any) any }) bool {
	// Type-safe check using auth.PrincipalFromContext
	c, ok := ctx.(interface {
		Deadline() (time.Time, bool)
		Done() <-chan struct{}
		Err() error
		Value(any) any
	})
	if !ok {
		return false
	}
	p, ok := auth.PrincipalFromContext(c)
	if !ok {
		return false
	}
	if p.Kind == auth.PrincipalSession {
		return true
	}
	for _, rule := range p.Policies {
		if rule.Permission != PermissionReport {
			continue
		}
		for _, res := range rule.Resources {
			if res == "*" {
				return true
			}
		}
	}
	return false
}

// decodeReportJSON decodes a bounded JSON report body, optionally gzip-compressed,
// enforcing strict raw & decompressed size limits to defend against gzip bombs.
func decodeReportJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil {
			return httpx.BadRequest("Content-Type 格式无效")
		}
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		if mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
			return httpx.BadRequest("请求 Content-Type 必须为 application/json")
		}
	}
	if r.ContentLength > maxBytes {
		return httpx.PayloadTooLarge("上报报文超出服务端大小上限")
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))

	rawReader := http.MaxBytesReader(w, r.Body, maxBytes)
	var reader io.Reader = rawReader

	if enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc != "" {
		if enc != "gzip" {
			return httpx.BadRequest("仅支持 gzip 压缩编码")
		}
		gz, err := gzip.NewReader(rawReader)
		if err != nil {
			return httpx.BadRequest("gzip 解压失败: " + err.Error())
		}
		defer gz.Close()
		// Bound decompressed bytes to maxBytes+1 so we can explicitly detect bombs.
		reader = io.LimitReader(gz, maxBytes+1)
	}

	body, err := io.ReadAll(reader)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return httpx.PayloadTooLarge("上报报文超出服务端大小上限")
		}
		return httpx.BadRequest("读取上报报文失败: " + err.Error())
	}
	if int64(len(body)) > maxBytes {
		return httpx.PayloadTooLarge("解压后的上报报文超出服务端大小上限")
	}
	if len(body) == 0 {
		return httpx.BadRequest("请求体不能为空")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return httpx.BadRequest("JSON 格式无效: " + err.Error())
	}
	return nil
}
