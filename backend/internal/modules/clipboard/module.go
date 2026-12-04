package clipboard

import (
	"context"
	"embed"
	"io/fs"
	"strings"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/core/messenger"
	"yukideck/internal/core/module"
	"yukideck/internal/core/scheduler"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Module struct {
	module.BaseModule
	svc     *Service
	handler *Handler
	vault   vaultAPI
}

func New(deps module.Deps) *Module {
	store := NewPGStore(deps.DB)
	hub := NewHub()
	svc := NewService(store, hub, deps.Config.ClipboardMaxBytes, deps.Logger)
	handler := NewHandler(svc, deps.Config.RequestMaxBodyBytes, deps.Config.ClipboardMaxBytes, deps.Logger)
	return &Module{
		svc:     svc,
		handler: handler,
		vault:   vaultAPI{store.q, svc.maxBytes, handler.maxBodyBytes},
	}
}

func (m *Module) Meta() module.Meta {
	return module.Meta{
		ID:          "clipboard",
		Name:        "剪切板",
		Description: "跨设备云端纯文本剪切板、实时同步编辑与 Markdown 预览",
		APIPrefix:   "/api/v1/clipboard",
	}
}

func (m *Module) Migrations() fs.FS {
	return migrationsFS
}

func (m *Module) RegisterRoutes(r chi.Router) {
	m.handler.RegisterRoutes(r)
	m.handler.registerVault(r, m.vault)
}

func (m *Module) RegisterJobs(_ context.Context, sched *scheduler.Engine) error {
	if sched == nil {
		return nil
	}
	return sched.Upsert("clipboard:purge-expired", "*/15 * * * *", "", func(ctx context.Context) error {
		_, err := m.svc.PurgeExpired(ctx)
		return err
	})
}

func (m *Module) RegisterCommands(bus *messenger.CommandBus) {
	bus.RegisterCommand(messenger.CommandSpec{
		Command:     "clipboard",
		Usage:       "/clipboard <内容>",
		Description: "将文本添加到云剪切板（默认 24 小时有效）",
		ModuleID:    "clipboard",
		ModuleName:  "剪切板",
		Handler: func(ctx context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return m.handleInboundText(ctx, ev.UserID, ev.Args, true)
		},
	})
	bus.RegisterTextHandler(messenger.TextHandlerSpec{
		ModuleID:    "clipboard",
		ModuleName:  "剪切板",
		Description: "发送任意纯文本自动添加到云剪切板",
		Handler: func(ctx context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return m.handleInboundText(ctx, ev.UserID, ev.Text, false)
		},
	})
}

func (m *Module) handleInboundText(ctx context.Context, userID int64, raw string, explicit bool) (*messenger.Message, error) {
	content := strings.TrimSpace(raw)
	if content == "" {
		if explicit {
			return &messenger.Message{
				Content: "用法：/clipboard <要保存的文本>",
			}, nil
		}
		return nil, nil
	}
	if _, err := m.svc.CreateItem(ctx, userID, CreateItemInput{Content: content}); err != nil {
		return nil, err
	}
	return &messenger.Message{
		Title:   "已添加到剪切板",
		Content: "文本已保存至云剪切板（默认 24 小时有效）。",
	}, nil
}
