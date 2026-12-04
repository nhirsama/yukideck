package messenger

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode"
)

type CommandHandler func(ctx context.Context, ev *IncomingEvent) (*Message, error)

type CommandSpec struct {
	Command     string // lowercase without leading '/', e.g. "help", "planner"
	Usage       string // e.g. "/planner <标题>（可换行写备注）"
	Description string
	ModuleID    string
	ModuleName  string
	Handler     CommandHandler
}

type TextHandlerSpec struct {
	ModuleID    string
	ModuleName  string
	Description string
	Handler     CommandHandler
}

type MediaHandlerSpec struct {
	ModuleID    string
	ModuleName  string
	MediaTypes  []string // e.g. ["image"]
	Description string
	Handler     CommandHandler
}

// DispatchOptions controls per-user module visibility and optional default routing.
// Empty DefaultTextModule / DefaultMediaModule keeps non-slash inputs silent.
type DispatchOptions struct {
	DisabledModules    map[string]struct{}
	DefaultTextModule  string
	DefaultMediaModule string
}

// CommandBus decouples inbound channels from business modules (M channels + N modules).
type CommandBus struct {
	mu       sync.RWMutex
	commands map[string]CommandSpec
	text     map[string]TextHandlerSpec
	media    map[string]MediaHandlerSpec
}

func NewCommandBus() *CommandBus {
	b := &CommandBus{
		commands: make(map[string]CommandSpec),
		text:     make(map[string]TextHandlerSpec),
		media:    make(map[string]MediaHandlerSpec),
	}
	b.RegisterCommand(CommandSpec{
		Command:     "help",
		Usage:       "/help",
		Description: "查看当前已启用的指令菜单与缺省路由状态",
		ModuleID:    "core",
		ModuleName:  "消息与推送",
		Handler: func(_ context.Context, _ *IncomingEvent) (*Message, error) {
			return b.buildHelpMessage(DispatchOptions{}), nil
		},
	})
	b.RegisterCommand(CommandSpec{
		Command:     "ping",
		Usage:       "/ping",
		Description: "检查 YukiDeck 双向通信状态",
		ModuleID:    "core",
		ModuleName:  "消息与推送",
		Handler: func(_ context.Context, _ *IncomingEvent) (*Message, error) {
			return &Message{Content: "pong — YukiDeck 在线"}, nil
		},
	})
	return b
}

func (b *CommandBus) RegisterCommand(spec CommandSpec) {
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(spec.Command), "/"))
	if key == "" || spec.Handler == nil {
		return
	}
	spec.Command = key
	spec.ModuleID = strings.ToLower(strings.TrimSpace(spec.ModuleID))
	spec.ModuleName = strings.TrimSpace(spec.ModuleName)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.commands[key] = spec
}

func (b *CommandBus) RegisterTextHandler(spec TextHandlerSpec) {
	modID := strings.ToLower(strings.TrimSpace(spec.ModuleID))
	if modID == "" || spec.Handler == nil {
		return
	}
	spec.ModuleID = modID
	spec.ModuleName = strings.TrimSpace(spec.ModuleName)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.text[modID] = spec
}

func (b *CommandBus) RegisterMediaHandler(spec MediaHandlerSpec) {
	modID := strings.ToLower(strings.TrimSpace(spec.ModuleID))
	if modID == "" || spec.Handler == nil {
		return
	}
	spec.ModuleID = modID
	spec.ModuleName = strings.TrimSpace(spec.ModuleName)
	normalizedTypes := make([]string, 0, len(spec.MediaTypes))
	seen := make(map[string]struct{}, len(spec.MediaTypes))
	for _, raw := range spec.MediaTypes {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		normalizedTypes = append(normalizedTypes, t)
	}
	sort.Strings(normalizedTypes)
	spec.MediaTypes = normalizedTypes

	b.mu.Lock()
	defer b.mu.Unlock()
	b.media[modID] = spec
}

func (b *CommandBus) HasTextCandidate(moduleID string) bool {
	key := strings.ToLower(strings.TrimSpace(moduleID))
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, ok := b.text[key]
	return ok
}

func (b *CommandBus) HasMediaCandidate(moduleID string) bool {
	key := strings.ToLower(strings.TrimSpace(moduleID))
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, ok := b.media[key]
	return ok
}

func (b *CommandBus) ListCommands(disabled map[string]struct{}) []CommandInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]CommandInfo, 0, len(b.commands))
	for _, c := range b.commands {
		if isModuleDisabled(c.ModuleID, disabled) {
			continue
		}
		usage := c.Usage
		if usage == "" {
			usage = "/" + c.Command
		}
		out = append(out, CommandInfo{
			Command:     c.Command,
			Usage:       usage,
			Description: c.Description,
			ModuleID:    c.ModuleID,
			ModuleName:  displayModuleName(c.ModuleID, c.ModuleName),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		// Keep core commands first, then alphabetical by command name.
		iCore := out[i].ModuleID == "core"
		jCore := out[j].ModuleID == "core"
		if iCore != jCore {
			return iCore
		}
		return out[i].Command < out[j].Command
	})
	return out
}

func (b *CommandBus) ListTextCandidates(disabled map[string]struct{}) []TextCandidateInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]TextCandidateInfo, 0, len(b.text))
	for _, h := range b.text {
		if isModuleDisabled(h.ModuleID, disabled) {
			continue
		}
		out = append(out, TextCandidateInfo{
			ModuleID:    h.ModuleID,
			ModuleName:  displayModuleName(h.ModuleID, h.ModuleName),
			Description: h.Description,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModuleID < out[j].ModuleID })
	return out
}

func (b *CommandBus) ListMediaCandidates(disabled map[string]struct{}) []MediaCandidateInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]MediaCandidateInfo, 0, len(b.media))
	for _, h := range b.media {
		if isModuleDisabled(h.ModuleID, disabled) {
			continue
		}
		mediaTypes := append([]string{}, h.MediaTypes...)
		out = append(out, MediaCandidateInfo{
			ModuleID:    h.ModuleID,
			ModuleName:  displayModuleName(h.ModuleID, h.ModuleName),
			MediaTypes:  mediaTypes,
			Description: h.Description,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModuleID < out[j].ModuleID })
	return out
}

// Dispatch routes an inbound event with default options (no default modules -> non-slash silent).
func (b *CommandBus) Dispatch(ctx context.Context, ev *IncomingEvent) (*Message, error) {
	return b.DispatchWithOptions(ctx, ev, DispatchOptions{})
}

// DispatchWithOptions routes an inbound event respecting per-user disabled modules and default routing.
func (b *CommandBus) DispatchWithOptions(ctx context.Context, ev *IncomingEvent, opts DispatchOptions) (*Message, error) {
	if ev == nil {
		return nil, nil
	}

	if ev.Command != "" {
		cmdKey := strings.ToLower(strings.TrimSpace(ev.Command))
		if cmdKey == "help" {
			return b.buildHelpMessage(opts), nil
		}

		b.mu.RLock()
		spec, ok := b.commands[cmdKey]
		b.mu.RUnlock()
		if !ok {
			return &Message{
				Content: fmt.Sprintf("未知指令 /%s，发送 /help 查看可用指令。", cmdKey),
			}, nil
		}
		if isModuleDisabled(spec.ModuleID, opts.DisabledModules) {
			return &Message{
				Content: fmt.Sprintf("模块「%s」当前已停用，无法执行 /%s。", displayModuleName(spec.ModuleID, spec.ModuleName), spec.Command),
			}, nil
		}
		return spec.Handler(ctx, ev)
	}

	if len(ev.Attachments) > 0 {
		modID := strings.ToLower(strings.TrimSpace(opts.DefaultMediaModule))
		if modID == "" || isModuleDisabled(modID, opts.DisabledModules) {
			return nil, nil
		}
		b.mu.RLock()
		spec, ok := b.media[modID]
		b.mu.RUnlock()
		if !ok || !supportsMediaType(spec.MediaTypes, ev.Attachments[0].Type) {
			return nil, nil
		}
		return spec.Handler(ctx, ev)
	}

	if strings.TrimSpace(ev.Text) != "" {
		modID := strings.ToLower(strings.TrimSpace(opts.DefaultTextModule))
		if modID == "" || isModuleDisabled(modID, opts.DisabledModules) {
			return nil, nil
		}
		b.mu.RLock()
		spec, ok := b.text[modID]
		b.mu.RUnlock()
		if !ok {
			return nil, nil
		}
		return spec.Handler(ctx, ev)
	}

	return nil, nil
}

func (b *CommandBus) buildHelpMessage(opts DispatchOptions) *Message {
	cmds := b.ListCommands(opts.DisabledModules)

	var sb strings.Builder
	sb.WriteString("可用指令：\n")
	for _, c := range cmds {
		sb.WriteString(fmt.Sprintf("• %s — %s\n", c.Usage, c.Description))
	}

	b.mu.RLock()
	textDef := resolveDefaultStatus(opts.DefaultTextModule, opts.DisabledModules, func(id string) (string, bool) {
		h, ok := b.text[id]
		if !ok {
			return "", false
		}
		return displayModuleName(h.ModuleID, h.ModuleName), true
	})
	mediaDef := resolveDefaultStatus(opts.DefaultMediaModule, opts.DisabledModules, func(id string) (string, bool) {
		h, ok := b.media[id]
		if !ok {
			return "", false
		}
		return displayModuleName(h.ModuleID, h.ModuleName), true
	})
	b.mu.RUnlock()

	sb.WriteString("\n缺省路由（不带 / 发送时）：\n")
	sb.WriteString(fmt.Sprintf("• 文本消息：%s\n", textDef))
	sb.WriteString(fmt.Sprintf("• 媒体附件：%s", mediaDef))

	return &Message{Title: "YukiDeck 指令帮助", Content: strings.TrimSpace(sb.String())}
}

func resolveDefaultStatus(rawID string, disabled map[string]struct{}, lookup func(id string) (string, bool)) string {
	id := strings.ToLower(strings.TrimSpace(rawID))
	if id == "" {
		return "未启用（静默）"
	}
	name, ok := lookup(id)
	if !ok {
		return "未启用（静默）"
	}
	if isModuleDisabled(id, disabled) {
		return fmt.Sprintf("%s（模块已停用，当前静默）", name)
	}
	return name
}

func isModuleDisabled(moduleID string, disabled map[string]struct{}) bool {
	if moduleID == "" || moduleID == "core" || len(disabled) == 0 {
		return false
	}
	_, ok := disabled[strings.ToLower(moduleID)]
	return ok
}

func displayModuleName(id, name string) string {
	if name != "" {
		return name
	}
	return id
}

func supportsMediaType(allowed []string, got string) bool {
	if len(allowed) == 0 {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(got))
	for _, t := range allowed {
		if t == target {
			return true
		}
	}
	return false
}

// ParseSlashCommand extracts "/cmd@bot arg1 arg2" (including multiline args) into ("cmd", "arg1 arg2").
func ParseSlashCommand(text string) (string, string) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", ""
	}
	body := trimmed[1:]
	splitIdx := strings.IndexFunc(body, unicode.IsSpace)
	var cmd, args string
	if splitIdx < 0 {
		cmd = body
	} else {
		cmd = body[:splitIdx]
		args = strings.TrimSpace(body[splitIdx:])
	}
	if atIdx := strings.IndexByte(cmd, '@'); atIdx > 0 {
		cmd = cmd[:atIdx]
	}
	return strings.ToLower(strings.TrimSpace(cmd)), args
}
