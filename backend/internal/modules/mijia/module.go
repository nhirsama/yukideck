package mijia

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
	ModuleID       = "mijia"
	PermissionRead = "mijia:read"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Module struct {
	module.BaseModule
	svc     *Service
	handler *Handler
}

func New(deps module.Deps) *Module {
	store := NewPGStore(deps.DB)
	client := NewHTTPMijiaClient(deps.Config.ExternalHTTPTimeout)
	svc := NewService(store, deps.Crypto, client, deps.Messenger, deps.Logger)
	handler := NewHandler(svc, deps.Config.RequestMaxBodyBytes, deps.Logger)
	return &Module{svc: svc, handler: handler}
}

func (m *Module) Meta() module.Meta {
	return module.Meta{
		ID:          ModuleID,
		Name:        "米家",
		Description: "单账号纯只读接入米家云端数据，支持不限年限全量历史回填、小时级 P95 归档与设备可视化看板",
		APIPrefix:   "/api/v1/" + ModuleID,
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
		Key:         PermissionRead,
		ModuleID:    ModuleID,
		ModuleName:  "米家",
		Label:       "读取米家设备与监控数据",
		Description: "允许读取账号脱敏状态、设备列表、只读属性、耗材与用电/功率历史曲线（不含扫码、解绑、采集配置与历史导入）",
	}, nil)
}

func (m *Module) RegisterJobs(_ context.Context, sched *scheduler.Engine) error {
	if err := sched.Upsert("mijia:collect", "* * * * *", "UTC", m.svc.RunCollectJob); err != nil {
		return err
	}
	return sched.Upsert("mijia:daily-sync", "15 3 * * *", "UTC", m.svc.RunDailySyncAndArchiveJob)
}
