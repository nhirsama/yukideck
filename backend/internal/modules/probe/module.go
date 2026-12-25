package probe

import (
	"context"
	"embed"
	"io/fs"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/module"
	"yukideck/internal/core/scheduler"
)

const (
	PermissionReport = "probe:report"
	PermissionRead   = "probe:read"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

//go:embed scripts/install.sh
var installScriptBytes []byte

type Module struct {
	module.BaseModule
	svc     *Service
	handler *Handler
}

func New(deps module.Deps) *Module {
	store := NewPGStore(deps.DB)
	svc := NewService(store, NewHTTPGeoResolver(), deps.Logger)
	handler := NewHandler(svc, deps.Config.RequestMaxBodyBytes, deps.Logger)
	return &Module{
		svc:     svc,
		handler: handler,
	}
}

func (m *Module) Meta() module.Meta {
	return module.Meta{
		ID:          "probe",
		Name:        "服务器探针",
		Description: "单向轻量服务器探针：硬件规格、物理内存/磁盘用量、重启保留流量、温度功率与多周期历史趋势",
		APIPrefix:   "/api/v1/probe",
	}
}

func (m *Module) Migrations() fs.FS {
	return migrationsFS
}

func (m *Module) RegisterRoutes(r chi.Router) {
	m.handler.RegisterRoutes(r)
}

func (m *Module) RegisterPermissions(reg *auth.PermissionRegistry) {
	reg.Register(auth.PermissionDef{
		Key:           PermissionReport,
		ModuleID:      "probe",
		ModuleName:    "服务器探针",
		Label:         "探针状态上报",
		Description:   "允许 Rust 探针向 /api/v1/probe/nodes/{node_id}/report 单向推送心跳（选 * 支持自动注册，或限定单节点最小权限）",
		ResourceType:  "probe_node",
		AllowQueryKey: false,
	}, m.svc.ListResourceOptions)

	reg.Register(auth.PermissionDef{
		Key:           PermissionRead,
		ModuleID:      "probe",
		ModuleName:    "服务器探针",
		Label:         "读取探针状态与历史",
		Description:   "允许读取节点列表、脱敏状态与历史折线图数据（不含节点管理、流量校准与明文 IP）",
		AllowQueryKey: false,
	}, nil)
}

func (m *Module) RegisterJobs(ctx context.Context, sched *scheduler.Engine) error {
	m.svc.StartBackground(ctx)
	if sched != nil {
		return sched.Upsert("probe:rollup-and-purge", "*/15 * * * *", "UTC", m.svc.RollupAndPurge)
	}
	return nil
}

func (m *Module) Shutdown(ctx context.Context) error {
	return m.svc.Shutdown(ctx)
}
