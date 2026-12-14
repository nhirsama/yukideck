package messenger

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
	"yukideck/internal/core/httpx"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

func Migrations() fs.FS {
	return migrationsFS
}

const PermissionPush = "messenger:push"

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Notifier is the narrow interface injected into business modules for sending notifications.
type Notifier interface {
	Send(ctx context.Context, userID int64, targetChannelIDs []int64, msg Message) ([]DeliveryResult, error)
}

var defaultSendRetryBackoffs = []time.Duration{
	500 * time.Millisecond,
	1500 * time.Millisecond,
}

const (
	defaultTestRateWindow        = time.Hour
	defaultSMTPTestMaxPerWindow  = 10
	defaultOtherTestMaxPerWindow = 20
	defaultPushMaxPerMinute      = 60
	defaultWebhookMaxPerMinute   = 120
	defaultAuthFailureThreshold  = 3
	maxChannelsPerUser           = 30
	maxPushEndpointTargets       = 20
	maxSendFanoutConcurrency     = 8
)

type Service struct {
	store                Store
	registry             *Registry
	bus                  *CommandBus
	box                  *crypto.Box
	publicBaseURL        string
	sendTimeout          time.Duration
	retryBackoffs        []time.Duration
	userLoader           func(ctx context.Context, userID int64) (*auth.User, error)
	logger               *slog.Logger
	guardMu              sync.Mutex
	rateLimiter          *httpx.SlidingWindowLimiter
	authFailureCounts    map[int64]int
	testRateWindow       time.Duration
	smtpTestMaxPerWindow int
	otherTestMaxPerWin   int
	pushMaxPerMinute     int
	authFailureThreshold int
}

func NewService(
	store Store,
	registry *Registry,
	bus *CommandBus,
	box *crypto.Box,
	publicBaseURL string,
	sendTimeout time.Duration,
	logger *slog.Logger,
) *Service {
	if sendTimeout <= 0 {
		sendTimeout = 10 * time.Second
	}
	return &Service{
		store:                store,
		registry:             registry,
		bus:                  bus,
		box:                  box,
		publicBaseURL:        strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"),
		sendTimeout:          sendTimeout,
		retryBackoffs:        append([]time.Duration(nil), defaultSendRetryBackoffs...),
		logger:               logger,
		rateLimiter:          httpx.NewSlidingWindowLimiter(4096),
		authFailureCounts:    make(map[int64]int),
		testRateWindow:       defaultTestRateWindow,
		smtpTestMaxPerWindow: defaultSMTPTestMaxPerWindow,
		otherTestMaxPerWin:   defaultOtherTestMaxPerWindow,
		pushMaxPerMinute:     defaultPushMaxPerMinute,
		authFailureThreshold: defaultAuthFailureThreshold,
	}
}

// SetRetryBackoffs overrides transport-level short retry delays (primarily for deterministic tests).
func (s *Service) SetRetryBackoffs(backoffs []time.Duration) {
	s.retryBackoffs = append([]time.Duration(nil), backoffs...)
}

// SetTestRateLimits overrides per-user channel test rate limits (primarily for deterministic tests).
func (s *Service) SetTestRateLimits(window time.Duration, smtpMax, otherMax int) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	if window > 0 {
		s.testRateWindow = window
	}
	if smtpMax > 0 {
		s.smtpTestMaxPerWindow = smtpMax
	}
	if otherMax > 0 {
		s.otherTestMaxPerWin = otherMax
	}
}

// SetPushRateLimit overrides per-user PushURL rate limit per minute (for deterministic tests).
func (s *Service) SetPushRateLimit(maxPerMinute int) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	if maxPerMinute > 0 {
		s.pushMaxPerMinute = maxPerMinute
	}
}

// SetAuthFailureThreshold overrides the consecutive auth failure count that auto-disables a channel.
func (s *Service) SetAuthFailureThreshold(threshold int) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	if threshold > 0 {
		s.authFailureThreshold = threshold
	}
}

// SetClock overrides the wall clock used for sliding-window rate limiting (for deterministic tests).
func (s *Service) SetClock(fn func() time.Time) {
	if s.rateLimiter != nil {
		s.rateLimiter.SetClock(fn)
	}
}

// SetUserLoader injects a read-only user lookup so inbound webhooks and settings can respect
// per-user preferences (disabled modules and global default timezone) without coupling to auth internals.
func (s *Service) SetUserLoader(fn func(ctx context.Context, userID int64) (*auth.User, error)) {
	s.userLoader = fn
}

func (s *Service) CommandBus() *CommandBus { return s.bus }
func (s *Service) Drivers() []DriverInfo   { return s.registry.ListInfo() }

// RegisterPermissions declares messenger's custom push endpoint permission and dynamic resource lister.
func (s *Service) RegisterPermissions(reg *auth.PermissionRegistry) {
	reg.Register(auth.PermissionDef{
		Key:           PermissionPush,
		ModuleID:      "messenger",
		ModuleName:    "消息中枢",
		Label:         "自定义终结点推送",
		Description:   "允许调用 /api/v1/messenger/push/{user_id}/{endpoint} 发送推送消息（支持 Header Bearer 与 ?key= 查询参数）",
		ResourceType:  "push_endpoint",
		AllowQueryKey: true,
	}, func(ctx context.Context, userID int64) ([]auth.ResourceOption, error) {
		if s.store == nil {
			return []auth.ResourceOption{}, nil
		}
		endpoints, err := s.store.ListPushEndpoints(ctx, userID)
		if err != nil {
			return nil, err
		}
		out := make([]auth.ResourceOption, 0, len(endpoints))
		for _, ep := range endpoints {
			out = append(out, auth.ResourceOption{
				ID:   ep.Slug,
				Name: ep.Name,
			})
		}
		return out, nil
	})
}

// ListChannels lists a user's channels, optionally filtering symmetrically by capability ("outbound" | "inbound").
func (s *Service) ListChannels(ctx context.Context, userID int64, capFilter Capability) ([]ChannelView, error) {
	records, err := s.store.ListChannels(ctx, userID)
	if err != nil {
		return nil, httpx.Internal("查询消息渠道失败", err)
	}
	views := make([]ChannelView, 0, len(records))
	for _, rec := range records {
		driver, ok := s.registry.Get(rec.Type)
		if !ok {
			continue
		}
		info := driver.Info()
		if capFilter == CapOutbound && !(info.Supports(CapOutbound) && rec.EnableOutbound) {
			continue
		}
		if capFilter == CapInbound && !(info.Supports(CapInbound) && rec.EnableInbound) {
			continue
		}
		view, err := s.toChannelView(rec, driver, "")
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *Service) CreateChannel(ctx context.Context, userID int64, in UpsertChannelInput) (*ChannelView, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, httpx.BadRequest("渠道名称不能为空")
	}
	driver, ok := s.registry.Get(strings.TrimSpace(in.Type))
	if !ok {
		return nil, httpx.BadRequest("不支持的渠道类型: " + in.Type)
	}
	info := driver.Info()
	if in.EnableOutbound && !info.Supports(CapOutbound) {
		return nil, httpx.BadRequest("该渠道不支持发送能力 (outbound)")
	}
	if in.EnableInbound && !info.Supports(CapInbound) {
		return nil, httpx.BadRequest("该渠道不支持接收能力 (inbound)")
	}
	if !in.EnableOutbound && !in.EnableInbound {
		return nil, httpx.BadRequest("至少需要开启发送或接收能力中的一项")
	}
	if existingList, listErr := s.store.ListChannels(ctx, userID); listErr == nil && len(existingList) >= maxChannelsPerUser {
		return nil, httpx.BadRequest(fmt.Sprintf("单个账号最多配置 %d 个消息渠道", maxChannelsPerUser))
	}

	merged, err := driver.ValidateAndMergeConfig(nil, in.Config)
	if err != nil {
		return nil, httpx.BadRequest(err.Error())
	}
	encCfg, err := s.encryptMap(merged)
	if err != nil {
		return nil, httpx.Internal("加密渠道配置失败", err)
	}

	webhookSecret := ""
	if info.Supports(CapInbound) {
		webhookSecret, err = crypto.RandomToken(24)
		if err != nil {
			return nil, httpx.Internal("生成 Webhook 密钥失败", err)
		}
	}

	isDefault := in.IsDefaultOutbound && in.EnableOutbound
	created, err := s.store.CreateChannel(ctx, ChannelRecord{
		UserID:            userID,
		Type:              info.Type,
		Name:              name,
		EnableOutbound:    in.EnableOutbound,
		EnableInbound:     in.EnableInbound,
		IsDefaultOutbound: isDefault,
		Enabled:           in.Enabled,
		WebhookSecret:     webhookSecret,
		ConfigEnc:         encCfg,
	})
	if err != nil {
		return nil, httpx.Internal("创建渠道失败", err)
	}

	warning := s.syncInboundHook(ctx, driver, *created, merged)
	view, err := s.toChannelView(*created, driver, warning)
	if err != nil {
		return nil, err
	}
	return &view, nil
}

func (s *Service) UpdateChannel(ctx context.Context, userID, id int64, in UpsertChannelInput) (*ChannelView, error) {
	existing, err := s.store.GetChannel(ctx, userID, id)
	if err != nil {
		return nil, httpx.Internal("查询渠道失败", err)
	}
	if existing == nil {
		return nil, httpx.NotFound("渠道不存在")
	}
	driver, ok := s.registry.Get(existing.Type)
	if !ok {
		return nil, httpx.Internal("渠道驱动未注册: "+existing.Type, nil)
	}
	info := driver.Info()
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, httpx.BadRequest("渠道名称不能为空")
	}
	if in.EnableOutbound && !info.Supports(CapOutbound) {
		return nil, httpx.BadRequest("该渠道不支持发送能力 (outbound)")
	}
	if in.EnableInbound && !info.Supports(CapInbound) {
		return nil, httpx.BadRequest("该渠道不支持接收能力 (inbound)")
	}
	if !in.EnableOutbound && !in.EnableInbound {
		return nil, httpx.BadRequest("至少需要开启发送或接收能力中的一项")
	}
	if existingList, listErr := s.store.ListChannels(ctx, userID); listErr == nil && len(existingList) >= maxChannelsPerUser {
		return nil, httpx.BadRequest(fmt.Sprintf("单个账号最多配置 %d 个消息渠道", maxChannelsPerUser))
	}

	oldCfg, err := s.decryptMap(existing.ConfigEnc)
	if err != nil {
		return nil, httpx.Internal("解密渠道配置失败", err)
	}
	merged, err := driver.ValidateAndMergeConfig(oldCfg, in.Config)
	if err != nil {
		return nil, httpx.BadRequest(err.Error())
	}
	encCfg, err := s.encryptMap(merged)
	if err != nil {
		return nil, httpx.Internal("加密渠道配置失败", err)
	}

	webhookSecret := existing.WebhookSecret
	if info.Supports(CapInbound) && webhookSecret == "" {
		webhookSecret, err = crypto.RandomToken(24)
		if err != nil {
			return nil, httpx.Internal("生成 Webhook 密钥失败", err)
		}
	}

	updated, err := s.store.UpdateChannel(ctx, ChannelRecord{
		ID:                existing.ID,
		UserID:            userID,
		Type:              existing.Type,
		Name:              name,
		EnableOutbound:    in.EnableOutbound,
		EnableInbound:     in.EnableInbound,
		IsDefaultOutbound: in.IsDefaultOutbound && in.EnableOutbound,
		Enabled:           in.Enabled,
		WebhookSecret:     webhookSecret,
		ConfigEnc:         encCfg,
	})
	if err != nil {
		return nil, httpx.Internal("更新渠道失败", err)
	}
	if updated == nil {
		return nil, httpx.NotFound("渠道不存在")
	}
	s.resetAuthFailures(updated.ID)

	warning := s.syncInboundHook(ctx, driver, *updated, merged)
	view, err := s.toChannelView(*updated, driver, warning)
	if err != nil {
		return nil, err
	}
	return &view, nil
}

func (s *Service) DeleteChannel(ctx context.Context, userID, id int64) error {
	existing, err := s.store.GetChannel(ctx, userID, id)
	if err != nil {
		return httpx.Internal("查询渠道失败", err)
	}
	if existing == nil {
		return httpx.NotFound("渠道不存在")
	}
	if driver, ok := s.registry.Get(existing.Type); ok && existing.EnableInbound {
		if cfg, decErr := s.decryptMap(existing.ConfigEnc); decErr == nil {
			tCtx, cancel := context.WithTimeout(ctx, s.sendTimeout)
			_ = driver.TeardownInbound(tCtx, cfg)
			cancel()
		}
	}
	if err := s.store.DeleteChannel(ctx, userID, id); err != nil {
		return httpx.Internal("删除渠道失败", err)
	}
	s.resetAuthFailures(id)
	return nil
}

func (s *Service) TestChannel(ctx context.Context, userID, id int64) error {
	rec, err := s.store.GetChannel(ctx, userID, id)
	if err != nil {
		return httpx.Internal("查询渠道失败", err)
	}
	if rec == nil {
		return httpx.NotFound("渠道不存在")
	}
	driver, ok := s.registry.Get(rec.Type)
	if !ok || !driver.Info().Supports(CapOutbound) || !rec.EnableOutbound {
		return httpx.BadRequest("该渠道未开启发送能力 (outbound)")
	}
	if limitErr := s.allowTestCall(userID, rec.Type); limitErr != nil {
		return limitErr
	}
	cfg, err := s.decryptMap(rec.ConfigEnc)
	if err != nil {
		return httpx.Internal("解密渠道配置失败", err)
	}
	if err := s.sendWithRetry(ctx, driver, cfg, Message{
		Title:   "YukiDeck 测试推送",
		Content: fmt.Sprintf("渠道「%s」连通性验证成功。", rec.Name),
	}); err != nil {
		if s.handleDeliveryFailure(ctx, *rec, err) {
			return httpx.BadRequest(fmt.Sprintf("测试推送失败: %s（连续认证失败已达上限，系统已自动停用该渠道，请核对凭据后重新启用）", err.Error()))
		}
		return httpx.BadRequest("测试推送失败: " + err.Error())
	}
	s.resetAuthFailures(rec.ID)
	return nil
}

func (s *Service) sendWithRetry(ctx context.Context, driver Driver, cfg map[string]any, msg Message) error {
	var lastErr error
	maxAttempts := len(s.retryBackoffs) + 1
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sendCtx, cancel := context.WithTimeout(ctx, s.sendTimeout)
		err := driver.Send(sendCtx, cfg, msg)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if IsPermanentError(err) || ctx.Err() != nil {
			return err
		}
		if attempt < len(s.retryBackoffs) {
			wait := s.retryBackoffs[attempt]
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
	}
	return lastErr
}

// Send routes an outbound message to selected outbound-capable channels, or default outbound channel(s) if targetChannelIDs is empty.
func (s *Service) Send(ctx context.Context, userID int64, targetChannelIDs []int64, msg Message) ([]DeliveryResult, error) {
	all, err := s.store.ListChannels(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}

	targetSet := make(map[int64]struct{}, len(targetChannelIDs))
	for _, id := range targetChannelIDs {
		targetSet[id] = struct{}{}
	}

	var targets []ChannelRecord
	for _, ch := range all {
		if !ch.Enabled || !ch.EnableOutbound {
			continue
		}
		driver, ok := s.registry.Get(ch.Type)
		if !ok || !driver.Info().Supports(CapOutbound) {
			continue
		}
		if len(targetSet) > 0 {
			if _, match := targetSet[ch.ID]; match {
				targets = append(targets, ch)
			}
		} else if ch.IsDefaultOutbound {
			targets = append(targets, ch)
		}
	}

	if len(targets) == 0 {
		return nil, httpx.BadRequest("未找到可用的出站推送渠道（请检查默认渠道或所选渠道的发送能力）")
	}

	results := make([]DeliveryResult, len(targets))
	sem := make(chan struct{}, maxSendFanoutConcurrency)
	var wg sync.WaitGroup
	for i, ch := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, rec ChannelRecord) {
			defer wg.Done()
			defer func() { <-sem }()
			res := DeliveryResult{
				ChannelID:   rec.ID,
				ChannelName: rec.Name,
				ChannelType: rec.Type,
			}
			driver, _ := s.registry.Get(rec.Type)
			cfg, err := s.decryptMap(rec.ConfigEnc)
			if err != nil {
				res.Error = "配置解密失败"
				results[idx] = res
				return
			}
			if err := s.sendWithRetry(ctx, driver, cfg, msg); err != nil {
				if s.handleDeliveryFailure(ctx, rec, err) {
					res.Error = fmt.Sprintf("%s（连续认证失败已达上限，已自动停用该渠道）", err.Error())
				} else {
					res.Error = err.Error()
				}
			} else {
				s.resetAuthFailures(rec.ID)
				res.OK = true
			}
			results[idx] = res
		}(i, ch)
	}
	wg.Wait()
	return results, nil
}

// --- Custom Push Endpoints ---

func (s *Service) PushFormats() []PushFormatInfo {
	return ListPushFormats()
}

func (s *Service) ListPushEndpoints(ctx context.Context, userID int64) ([]PushEndpointView, error) {
	recs, err := s.store.ListPushEndpoints(ctx, userID)
	if err != nil {
		return nil, httpx.Internal("查询推送终结点列表失败", err)
	}
	out := make([]PushEndpointView, 0, len(recs))
	for _, r := range recs {
		out = append(out, s.toPushEndpointView(r))
	}
	return out, nil
}

func (s *Service) CreatePushEndpoint(ctx context.Context, userID int64, in UpsertPushEndpointInput) (*PushEndpointView, error) {
	slug, payloadFormat, err := s.validatePushEndpointInput(ctx, userID, 0, in)
	if err != nil {
		return nil, err
	}
	created, err := s.store.CreatePushEndpoint(ctx, PushEndpointRecord{
		UserID:           userID,
		Name:             strings.TrimSpace(in.Name),
		Slug:             slug,
		PayloadFormat:    payloadFormat,
		TargetMode:       in.TargetMode,
		TargetChannelIDs: in.TargetChannelIDs,
		Enabled:          in.Enabled,
	})
	if err != nil {
		return nil, httpx.Internal("创建推送终结点失败", err)
	}
	v := s.toPushEndpointView(*created)
	return &v, nil
}

func (s *Service) UpdatePushEndpoint(ctx context.Context, userID, id int64, in UpsertPushEndpointInput) (*PushEndpointView, error) {
	slug, payloadFormat, err := s.validatePushEndpointInput(ctx, userID, id, in)
	if err != nil {
		return nil, err
	}
	updated, err := s.store.UpdatePushEndpoint(ctx, PushEndpointRecord{
		ID:               id,
		UserID:           userID,
		Name:             strings.TrimSpace(in.Name),
		Slug:             slug,
		PayloadFormat:    payloadFormat,
		TargetMode:       in.TargetMode,
		TargetChannelIDs: in.TargetChannelIDs,
		Enabled:          in.Enabled,
	})
	if err != nil {
		return nil, httpx.Internal("更新推送终结点失败", err)
	}
	if updated == nil {
		return nil, httpx.NotFound("推送终结点不存在")
	}
	v := s.toPushEndpointView(*updated)
	return &v, nil
}

func (s *Service) DeletePushEndpoint(ctx context.Context, userID, id int64) error {
	if err := s.store.DeletePushEndpoint(ctx, userID, id); err != nil {
		return httpx.Internal("删除推送终结点失败", err)
	}
	return nil
}

func (s *Service) ResolveActivePushEndpoint(ctx context.Context, userID int64, slug string) (*PushEndpointRecord, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return nil, httpx.NotFound("无效的推送终结点")
	}
	ep, err := s.store.GetPushEndpointBySlug(ctx, userID, slug)
	if err != nil {
		return nil, httpx.Internal("查询推送终结点失败", err)
	}
	if ep == nil || !ep.Enabled {
		return nil, httpx.NotFound("推送终结点不存在或已停用")
	}
	if ep.PayloadFormat == "" {
		ep.PayloadFormat = PushFormatStandard
	}
	return ep, nil
}

func (s *Service) DispatchResolvedPushEndpoint(ctx context.Context, ep *PushEndpointRecord, msg Message) ([]DeliveryResult, error) {
	if ep == nil || !ep.Enabled {
		return nil, httpx.NotFound("推送终结点不存在或已停用")
	}
	if err := s.allowPushCall(ep.UserID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(msg.Title) == "" && strings.TrimSpace(msg.Content) == "" {
		return nil, httpx.BadRequest("推送内容不能为空（请提供有效的消息内容）")
	}
	var targetIDs []int64
	if ep.TargetMode == "selected" {
		targetIDs = ep.TargetChannelIDs
	}
	results, err := s.Send(ctx, ep.UserID, targetIDs, msg)
	if err != nil {
		return nil, err
	}
	_ = s.store.TouchPushEndpointCalled(ctx, ep.ID)
	return results, nil
}

func (s *Service) DispatchPushEndpoint(ctx context.Context, userID int64, slug string, msg Message) ([]DeliveryResult, error) {
	ep, err := s.ResolveActivePushEndpoint(ctx, userID, slug)
	if err != nil {
		return nil, err
	}
	return s.DispatchResolvedPushEndpoint(ctx, ep, msg)
}

// --- Inbound Interaction Settings & Webhook ---

func (s *Service) loadUserDisabledModules(ctx context.Context, userID int64) (map[string]struct{}, *auth.User) {
	var user *auth.User
	if u, ok := auth.UserFromContext(ctx); ok && u != nil && u.ID == userID {
		user = u
	} else if s.userLoader != nil {
		loaded, err := s.userLoader(ctx, userID)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("failed to load user preferences for messenger", "user_id", userID, "err", err)
			}
		} else if loaded != nil {
			user = loaded
		}
	}
	if user == nil || len(user.DisabledModules) == 0 {
		return nil, user
	}
	set := make(map[string]struct{}, len(user.DisabledModules))
	for _, id := range user.DisabledModules {
		norm := strings.ToLower(strings.TrimSpace(id))
		if norm != "" {
			set[norm] = struct{}{}
		}
	}
	return set, user
}

func (s *Service) GetInboundSettings(ctx context.Context, userID int64) (*InboundSettingsResponse, error) {
	rec, err := s.store.GetInboundSettings(ctx, userID)
	if err != nil {
		return nil, httpx.Internal("查询指令交互配置失败", err)
	}
	view := InboundSettingsView{}
	if rec != nil {
		view.DefaultTextModule = rec.DefaultTextModule
		view.DefaultMediaModule = rec.DefaultMediaModule
		ts := rec.UpdatedAt
		view.UpdatedAt = &ts
	}
	disabled, _ := s.loadUserDisabledModules(ctx, userID)
	return &InboundSettingsResponse{
		Settings:        view,
		TextCandidates:  s.bus.ListTextCandidates(disabled),
		MediaCandidates: s.bus.ListMediaCandidates(disabled),
		Commands:        s.bus.ListCommands(disabled),
	}, nil
}

func (s *Service) UpdateInboundSettings(ctx context.Context, userID int64, in UpdateInboundSettingsInput) (*InboundSettingsResponse, error) {
	textMod := strings.ToLower(strings.TrimSpace(in.DefaultTextModule))
	mediaMod := strings.ToLower(strings.TrimSpace(in.DefaultMediaModule))

	disabled, _ := s.loadUserDisabledModules(ctx, userID)
	if textMod != "" {
		if !s.bus.HasTextCandidate(textMod) {
			return nil, httpx.BadRequest("无效的消息缺省模块: " + textMod)
		}
		if isModuleDisabled(textMod, disabled) {
			return nil, httpx.BadRequest("模块当前已停用，无法设为消息缺省模块: " + textMod)
		}
	}
	if mediaMod != "" {
		if !s.bus.HasMediaCandidate(mediaMod) {
			return nil, httpx.BadRequest("无效的媒体缺省模块: " + mediaMod)
		}
		if isModuleDisabled(mediaMod, disabled) {
			return nil, httpx.BadRequest("模块当前已停用，无法设为媒体缺省模块: " + mediaMod)
		}
	}

	saved, err := s.store.UpsertInboundSettings(ctx, InboundSettingsRecord{
		UserID:             userID,
		DefaultTextModule:  textMod,
		DefaultMediaModule: mediaMod,
	})
	if err != nil {
		return nil, httpx.Internal("保存指令交互配置失败", err)
	}
	ts := saved.UpdatedAt
	return &InboundSettingsResponse{
		Settings: InboundSettingsView{
			DefaultTextModule:  saved.DefaultTextModule,
			DefaultMediaModule: saved.DefaultMediaModule,
			UpdatedAt:          &ts,
		},
		TextCandidates:  s.bus.ListTextCandidates(disabled),
		MediaCandidates: s.bus.ListMediaCandidates(disabled),
		Commands:        s.bus.ListCommands(disabled),
	}, nil
}

func (s *Service) HandleWebhook(ctx context.Context, driverType string, channelID int64, r *http.Request) error {
	if s.rateLimiter != nil && !s.rateLimiter.Allow(fmt.Sprintf("webhook:%d", channelID), defaultWebhookMaxPerMinute, time.Minute) {
		return httpx.TooManyRequests("Webhook 请求频率过高")
	}
	rec, err := s.store.GetChannelByID(ctx, channelID)
	if err != nil {
		return httpx.Internal("查询渠道失败", err)
	}
	if rec == nil || rec.Type != driverType || !rec.Enabled || !rec.EnableInbound {
		return httpx.NotFound("入站渠道未启用或不存在")
	}
	driver, ok := s.registry.Get(rec.Type)
	if !ok || !driver.Info().Supports(CapInbound) {
		return httpx.NotFound("渠道不支持入站能力")
	}
	cfg, err := s.decryptMap(rec.ConfigEnc)
	if err != nil {
		return httpx.Internal("解密渠道配置失败", err)
	}

	ev, err := driver.ParseInbound(ctx, r, cfg, rec.WebhookSecret)
	if err != nil {
		if err == ErrUnauthorizedWebhook {
			return httpx.Unauthorized("Webhook 鉴权失败")
		}
		return httpx.BadRequest("解析入站事件失败: " + err.Error())
	}
	if ev == nil {
		return nil
	}
	ev.UserID = rec.UserID
	ev.ChannelID = rec.ID
	ev.ChannelType = rec.Type

	disabled, user := s.loadUserDisabledModules(ctx, rec.UserID)
	if user != nil {
		ctx = auth.WithUser(ctx, user)
	}

	opts := DispatchOptions{
		DisabledModules: disabled,
	}
	if s.store != nil {
		settings, settingsErr := s.store.GetInboundSettings(ctx, rec.UserID)
		if settingsErr != nil {
			if s.logger != nil {
				s.logger.Warn("failed to load inbound settings", "user_id", rec.UserID, "err", settingsErr)
			}
		} else if settings != nil {
			opts.DefaultTextModule = settings.DefaultTextModule
			opts.DefaultMediaModule = settings.DefaultMediaModule
		}
	}

	reply, err := s.bus.DispatchWithOptions(ctx, ev, opts)
	if err != nil {
		reply = &Message{Content: "执行失败: " + err.Error()}
	}
	if reply == nil {
		return nil
	}

	var targetIDs []int64
	if driver.Info().Supports(CapOutbound) && rec.EnableOutbound {
		targetIDs = []int64{rec.ID}
	}
	if _, sendErr := s.Send(ctx, rec.UserID, targetIDs, *reply); sendErr != nil && s.logger != nil {
		s.logger.Warn("failed to send inbound reply", "channel_id", rec.ID, "err", sendErr)
	}
	return nil
}

// --- Helpers ---

func (s *Service) validatePushEndpointInput(ctx context.Context, userID, excludeID int64, in UpsertPushEndpointInput) (string, string, error) {
	if strings.TrimSpace(in.Name) == "" {
		return "", "", httpx.BadRequest("推送终结点名称不能为空")
	}
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if !slugPattern.MatchString(slug) {
		return "", "", httpx.BadRequest("终结点标识须为 1~64 位小写字母、数字、- 或 _，且以字母或数字开头")
	}
	payloadFormat, err := normalizePushFormat(in.PayloadFormat)
	if err != nil {
		return "", "", err
	}
	existing, err := s.store.GetPushEndpointBySlug(ctx, userID, slug)
	if err != nil {
		return "", "", httpx.Internal("校验终结点标识失败", err)
	}
	if existing != nil && existing.ID != excludeID {
		return "", "", httpx.Conflict("该终结点标识已存在: " + slug)
	}
	if in.TargetMode != "default" && in.TargetMode != "selected" {
		return "", "", httpx.BadRequest("target_mode 必须为 default 或 selected")
	}
	if in.TargetMode == "selected" {
		if len(in.TargetChannelIDs) == 0 {
			return "", "", httpx.BadRequest("选择指定渠道模式时，至少需要勾选一个具备发送能力的渠道")
		}
		if len(in.TargetChannelIDs) > maxPushEndpointTargets {
			return "", "", httpx.BadRequest(fmt.Sprintf("单个推送终结点最多关联 %d 个目标渠道", maxPushEndpointTargets))
		}
		outboundChannels, err := s.ListChannels(ctx, userID, CapOutbound)
		if err != nil {
			return "", "", err
		}
		validSet := make(map[int64]struct{}, len(outboundChannels))
		for _, ch := range outboundChannels {
			validSet[ch.ID] = struct{}{}
		}
		for _, id := range in.TargetChannelIDs {
			if _, ok := validSet[id]; !ok {
				return "", "", httpx.BadRequest(fmt.Sprintf("渠道 #%d 不存在或未启用发送能力 (outbound)", id))
			}
		}
	}
	return slug, payloadFormat, nil
}

func (s *Service) syncInboundHook(ctx context.Context, driver Driver, rec ChannelRecord, cfg map[string]any) string {
	if !driver.Info().Supports(CapInbound) {
		return ""
	}
	tCtx, cancel := context.WithTimeout(ctx, s.sendTimeout)
	defer cancel()

	if rec.Enabled && rec.EnableInbound {
		if !strings.HasPrefix(s.publicBaseURL, "https://") {
			return "已开启接收能力，但 PUBLIC_BASE_URL 非 HTTPS，未自动注册远程 Webhook（部署 HTTPS 后重新保存即可自动注册）"
		}
		webhookURL := s.webhookURL(rec.Type, rec.ID)
		if err := driver.SetupInbound(tCtx, cfg, webhookURL, rec.WebhookSecret); err != nil {
			return "远程 Webhook 注册失败: " + err.Error()
		}
		return ""
	}

	_ = driver.TeardownInbound(tCtx, cfg)
	return ""
}

func (s *Service) webhookURL(driverType string, id int64) string {
	return fmt.Sprintf("%s/api/v1/messenger/webhook/%s/%d", s.publicBaseURL, driverType, id)
}

func (s *Service) toChannelView(rec ChannelRecord, driver Driver, warning string) (ChannelView, error) {
	plain, err := s.decryptMap(rec.ConfigEnc)
	if err != nil {
		return ChannelView{}, httpx.Internal("解密渠道配置失败", err)
	}
	info := driver.Info()
	webhookURL := ""
	if info.Supports(CapInbound) {
		webhookURL = s.webhookURL(rec.Type, rec.ID)
	}
	return ChannelView{
		ID:                rec.ID,
		Type:              rec.Type,
		Name:              rec.Name,
		Capabilities:      info.Capabilities,
		EnableOutbound:    rec.EnableOutbound,
		EnableInbound:     rec.EnableInbound,
		IsDefaultOutbound: rec.IsDefaultOutbound,
		Enabled:           rec.Enabled,
		Config:            driver.MaskConfig(plain),
		WebhookURL:        webhookURL,
		WebhookWarning:    warning,
		CreatedAt:         rec.CreatedAt,
		UpdatedAt:         rec.UpdatedAt,
	}, nil
}

func (s *Service) toPushEndpointView(rec PushEndpointRecord) PushEndpointView {
	format := rec.PayloadFormat
	if format == "" {
		format = PushFormatStandard
	}
	return PushEndpointView{
		ID:               rec.ID,
		Name:             rec.Name,
		Slug:             rec.Slug,
		PushURL:          fmt.Sprintf("%s/api/v1/messenger/push/%d/%s", s.publicBaseURL, rec.UserID, rec.Slug),
		PayloadFormat:    format,
		TargetMode:       rec.TargetMode,
		TargetChannelIDs: rec.TargetChannelIDs,
		Enabled:          rec.Enabled,
		LastCalledAt:     rec.LastCalledAt,
		CreatedAt:        rec.CreatedAt,
		UpdatedAt:        rec.UpdatedAt,
	}
}

func (s *Service) encryptMap(m map[string]any) (string, error) {
	return crypto.EncryptJSON(s.box, "", m)
}

func (s *Service) decryptMap(enc string) (map[string]any, error) {
	out, err := crypto.DecryptJSON[map[string]any](s.box, "", enc)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return make(map[string]any), nil
	}
	return out, nil
}

func (s *Service) allowTestCall(userID int64, channelType string) error {
	s.guardMu.Lock()
	window := s.testRateWindow
	smtpLimit := s.smtpTestMaxPerWindow
	otherLimit := s.otherTestMaxPerWin
	s.guardMu.Unlock()

	if window <= 0 {
		window = defaultTestRateWindow
	}
	bucket := "other"
	limit := otherLimit
	label := "渠道测试"
	if strings.EqualFold(strings.TrimSpace(channelType), "smtp") {
		bucket = "smtp"
		limit = smtpLimit
		label = "SMTP 测试"
	}
	if limit <= 0 || s.rateLimiter == nil {
		return nil
	}
	key := fmt.Sprintf("test:%d:%s", userID, bucket)
	if !s.rateLimiter.Allow(key, limit, window) {
		return httpx.TooManyRequests(fmt.Sprintf("%s频率过高，请稍后再试（每小时最多 %d 次）", label, limit))
	}
	return nil
}

func (s *Service) allowPushCall(userID int64) error {
	s.guardMu.Lock()
	limit := s.pushMaxPerMinute
	s.guardMu.Unlock()
	if limit <= 0 || s.rateLimiter == nil {
		return nil
	}
	key := fmt.Sprintf("push:%d", userID)
	if !s.rateLimiter.Allow(key, limit, time.Minute) {
		return httpx.TooManyRequests(fmt.Sprintf("推送终结点调用频率过高，请稍后再试（每分钟最多 %d 次）", limit))
	}
	return nil
}

func (s *Service) resetAuthFailures(channelID int64) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	delete(s.authFailureCounts, channelID)
}

// handleDeliveryFailure increments consecutive auth failures for rec and auto-disables the channel
// once the configured threshold is reached. Returns true when the circuit breaker trips.
func (s *Service) handleDeliveryFailure(ctx context.Context, rec ChannelRecord, sendErr error) bool {
	if !IsAuthError(sendErr) {
		return false
	}

	s.guardMu.Lock()
	threshold := s.authFailureThreshold
	if threshold <= 0 {
		threshold = defaultAuthFailureThreshold
	}
	s.authFailureCounts[rec.ID]++
	count := s.authFailureCounts[rec.ID]
	tripped := count >= threshold
	if tripped {
		delete(s.authFailureCounts, rec.ID)
	}
	s.guardMu.Unlock()

	if !tripped {
		return false
	}

	if s.store != nil {
		latest, err := s.store.GetChannel(ctx, rec.UserID, rec.ID)
		if err == nil && latest != nil && latest.Enabled {
			latest.Enabled = false
			if _, updErr := s.store.UpdateChannel(ctx, *latest); updErr != nil && s.logger != nil {
				s.logger.Warn("failed to auto-disable channel after auth failures",
					"channel_id", rec.ID, "channel_type", rec.Type, "err", updErr)
			}
		}
	}
	if s.logger != nil {
		s.logger.Warn("channel auto-disabled due to consecutive auth failures",
			"user_id", rec.UserID, "channel_id", rec.ID, "channel_type", rec.Type, "threshold", threshold)
	}
	return true
}
