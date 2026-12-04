package planner

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"strings"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/messenger"
	"yukideck/internal/core/module"
	"yukideck/internal/core/scheduler"
)

const (
	PermissionRead  = "planner:read"
	PermissionWrite = "planner:write"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Module struct {
	module.BaseModule
	svc     *Service
	handler *Handler
	worker  *WakeupWorker
}

func New(deps module.Deps) *Module {
	store := NewPGStore(deps.DB)
	worker := NewWakeupWorker(store, deps.Messenger, deps.Logger)
	svc := NewService(store, deps.Messenger, worker)
	handler := NewHandler(svc, deps.Config.RequestMaxBodyBytes, deps.Logger)
	return &Module{
		svc:     svc,
		handler: handler,
		worker:  worker,
	}
}

func (m *Module) Meta() module.Meta {
	return module.Meta{
		ID:          "planner",
		Name:        "日程与提醒",
		Description: "统一的待办清单、公历/农历日历计划与精确到分钟的多时间点独立推送",
		APIPrefix:   "/api/v1/planner",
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
		ModuleID:    "planner",
		ModuleName:  "日程与提醒",
		Label:       "读取日程与待办",
		Description: "允许读取事项列表、日历视图与推送历史",
	}, nil)
	reg.Register(auth.PermissionDef{
		Key:         PermissionWrite,
		ModuleID:    "planner",
		ModuleName:  "日程与提醒",
		Label:       "管理日程与待办",
		Description: "允许新建、编辑、删除、完成/恢复事项及触发测试推送",
	}, nil)
}

// RegisterJobs starts the event-driven single-timer wakeup loop tied to application context lifecycle.
func (m *Module) RegisterJobs(ctx context.Context, _ *scheduler.Engine) error {
	go m.worker.Run(ctx)
	return nil
}

func (m *Module) RegisterCommands(bus *messenger.CommandBus) {
	bus.RegisterCommand(messenger.CommandSpec{
		Command:     "planner",
		Usage:       "/planner <标题>（可换行附备注）",
		Description: "快速添加待办事项（仅标题必填，换行可附备注）",
		ModuleID:    "planner",
		ModuleName:  "日程与提醒",
		Handler: func(ctx context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return m.handleInboundTodo(ctx, ev.UserID, ev.Args, true)
		},
	})
	bus.RegisterTextHandler(messenger.TextHandlerSpec{
		ModuleID:    "planner",
		ModuleName:  "日程与提醒",
		Description: "发送任意纯文本自动添加为待办事项（首行标题，换行可附备注）",
		Handler: func(ctx context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return m.handleInboundTodo(ctx, ev.UserID, ev.Text, false)
		},
	})
}

func (m *Module) handleInboundTodo(ctx context.Context, userID int64, raw string, explicit bool) (*messenger.Message, error) {
	title, note := parsePlannerQuickInput(raw)
	if title == "" {
		if explicit {
			return &messenger.Message{
				Content: "用法：/planner <标题>（换行可附备注）",
			}, nil
		}
		return nil, nil
	}
	created, err := m.svc.CreateItem(ctx, userID, UpsertItemInput{
		Title: title,
		Note:  note,
	})
	if err != nil {
		return nil, err
	}
	content := fmt.Sprintf("标题：%s", created.Title)
	if created.Note != "" {
		content += fmt.Sprintf("\n备注：%s", created.Note)
	}
	return &messenger.Message{
		Title:   "已添加到日程待办",
		Content: content,
	}, nil
}

func parsePlannerQuickInput(raw string) (title, note string) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmed := strings.TrimSpace(normalized)
	if trimmed == "" {
		return "", ""
	}
	lines := strings.SplitN(trimmed, "\n", 2)
	title = strings.TrimSpace(lines[0])
	if len(lines) == 2 {
		note = strings.TrimSpace(lines[1])
	}
	return title, note
}
