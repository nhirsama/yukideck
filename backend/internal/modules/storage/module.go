package storage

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
)

const (
	PermissionRead  = "storage:read"
	PermissionWrite = "storage:write"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Module struct {
	module.BaseModule
	svc     *Service
	handler *Handler
}

func New(deps module.Deps) *Module {
	factory := func(cfg PlainConfig) (Bucket, error) {
		return NewAWSS3Bucket(cfg, deps.Config.ExternalHTTPTimeout)
	}
	svc := NewService(NewPGConfigStore(deps.DB), deps.Crypto, factory, deps.Config.StorageProxyMaxMB)
	handler := NewHandler(svc, deps.Config.RequestMaxBodyBytes, deps.Logger)
	return &Module{svc: svc, handler: handler}
}

func (m *Module) Meta() module.Meta {
	return module.Meta{
		ID:          "storage",
		Name:        "图床管理",
		Description: "基于用户自有 S3 / R2 对象存储桶的轻量相册与文件管理（支持直传与无损去 EXIF）",
		APIPrefix:   "/api/v1/storage",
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
		ModuleID:    "storage",
		ModuleName:  "图床管理",
		Label:       "浏览图床目录",
		Description: "允许查看对象存储文件列表与子目录（不含存储桶凭证配置）",
	}, nil)
	reg.Register(auth.PermissionDef{
		Key:         PermissionWrite,
		ModuleID:    "storage",
		ModuleName:  "图床管理",
		Label:       "上传与管理文件",
		Description: "允许生成直传签名、中转上传、建目录、重命名、移动与删除文件",
	}, nil)
}

// RegisterCommands hooks image upload support into the platform CommandBus (both explicit /storage and optional media default).
func (m *Module) RegisterCommands(bus *messenger.CommandBus) {
	bus.RegisterCommand(messenger.CommandSpec{
		Command:     "storage",
		Usage:       "/storage（配图说明发送）",
		Description: "上传附带的图片到图床并返回直链",
		ModuleID:    "storage",
		ModuleName:  "图床管理",
		Handler: func(ctx context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return m.handleInboundImage(ctx, ev, true)
		},
	})
	bus.RegisterMediaHandler(messenger.MediaHandlerSpec{
		ModuleID:    "storage",
		ModuleName:  "图床管理",
		MediaTypes:  []string{"image"},
		Description: "发送图片自动无损去 EXIF 并上传到对象存储图床",
		Handler: func(ctx context.Context, ev *messenger.IncomingEvent) (*messenger.Message, error) {
			return m.handleInboundImage(ctx, ev, false)
		},
	})
}

func (m *Module) handleInboundImage(ctx context.Context, ev *messenger.IncomingEvent, explicit bool) (*messenger.Message, error) {
	var att *messenger.Attachment
	for i := range ev.Attachments {
		if strings.EqualFold(ev.Attachments[i].Type, "image") && ev.Attachments[i].Download != nil {
			att = &ev.Attachments[i]
			break
		}
	}
	if att == nil {
		if explicit {
			return &messenger.Message{
				Content: "请附带图片并在图片说明中发送 /storage 上传图床。",
			}, nil
		}
		return nil, nil
	}

	data, err := att.Download(ctx, m.svc.ProxyMaxBytes())
	if err != nil {
		return nil, err
	}
	dir := strings.TrimSpace(ev.ChannelType)
	if dir == "" {
		dir = "inbound"
	}
	saved, err := m.svc.ProxyUpload(ctx, ev.UserID, data, att.FileName, att.MimeType, dir, "", false)
	if err != nil {
		return nil, err
	}
	return &messenger.Message{
		Title:   "图床上传成功",
		Content: fmt.Sprintf("直链：\n%s\n\nMarkdown：\n![](%s)", saved.URL, saved.URL),
	}, nil
}
