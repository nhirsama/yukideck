package mijia

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"yukideck/internal/core/crypto"
	"yukideck/internal/core/httpx"
	"yukideck/internal/core/messenger"
)

const (
	MetricEnergyKWh         = "energy_kwh"
	MetricEnergyPulseKWh    = "energy_pulse_kwh"
	MetricElectricPowerW    = "electric_power_w"
	MetricTemperatureC      = "temperature_c"
	MetricDownloadSpeedBps  = "download_speed_bps"
	MetricUploadSpeedBps    = "upload_speed_bps"
	MetricConnectedDevices  = "connected_devices"
	DefaultPollIntervalSec  = 120
	DefaultRawRetentionDays = 30
	cloudEventSyncInterval    = 15 * time.Minute
	visitSyncCooldown         = 2 * time.Minute
	forceSyncDebounce         = 15 * time.Second
	cloudRateLimitBaseBackoff = 5 * time.Minute
	cloudRateLimitMaxBackoff  = 1 * time.Hour
	cloudSyncPaceDelay        = 250 * time.Millisecond
)

type qrLoginSession struct {
	id        string
	userID    int64
	country   string
	status    string
	message   string
	errMsg    string
	expiresAt time.Time
	cancel    context.CancelFunc
}

const (
	mijiaQRMaxPerHour        = 15
	mijiaIconProxyMaxPerMin  = 60
	mijiaIconBytesCacheLimit = 128
)

type Service struct {
	store     Store
	box       *crypto.Box
	client    CloudClient
	messenger messenger.Notifier
	logger    *slog.Logger
	now       func() time.Time

	renewGroup singleflight.Group

	qrMu         sync.Mutex
	qrByID       map[string]*qrLoginSession
	qrActiveUser map[int64]string

	importMu     sync.Mutex
	importStates map[int64]*HistoryImportStatus

	userLocks sync.Map // map[int64]*sync.Mutex

	iconBytesMu    sync.RWMutex
	iconBytesCache map[string]cachedIconBytes

	backoffMu       sync.Mutex
	rateLimitUntil  map[int64]time.Time
	rateLimitStreak map[int64]int

	rateLimiter *httpx.SlidingWindowLimiter
}

type cachedIconBytes struct {
	data        []byte
	contentType string
	fetchedAt   time.Time
}

func NewService(store Store, box *crypto.Box, client CloudClient, notifier messenger.Notifier, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		store:          store,
		box:            box,
		client:         client,
		messenger:      notifier,
		logger:         logger,
		now:            time.Now,
		qrByID:         make(map[string]*qrLoginSession),
		qrActiveUser:   make(map[int64]string),
		importStates:   make(map[int64]*HistoryImportStatus),
		iconBytesCache:  make(map[string]cachedIconBytes),
		rateLimitUntil:  make(map[int64]time.Time),
		rateLimitStreak: make(map[int64]int),
		rateLimiter:     httpx.NewSlidingWindowLimiter(2048),
	}
}

func (s *Service) lockUser(userID int64) func() {
	v, _ := s.userLocks.LoadOrStore(userID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *Service) tryLockUser(userID int64) (func(), bool) {
	v, _ := s.userLocks.LoadOrStore(userID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
}

func normalizeCountry(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "", "cn":
		return "cn"
	case "sg", "de", "us", "ru":
		return strings.ToLower(strings.TrimSpace(c))
	default:
		return ""
	}
}

func (s *Service) encryptCreds(userID int64, creds StoredCredentials) (string, error) {
	return crypto.EncryptJSON(s.box, crypto.UserScope(userID, ModuleID), creds)
}

func (s *Service) decryptCreds(userID int64, enc string) (StoredCredentials, error) {
	return crypto.DecryptJSON[StoredCredentials](s.box, crypto.UserScope(userID, ModuleID), enc)
}

// --- Account & QR Login ---

func (s *Service) GetAccount(ctx context.Context, userID int64) (AccountResponse, error) {
	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil {
		return AccountResponse{}, httpx.Internal("查询米家账号配置失败", err)
	}
	histCount, err := s.store.CountUserHistory(ctx, userID)
	if err != nil {
		return AccountResponse{}, httpx.Internal("查询历史数据统计失败", err)
	}
	return AccountResponse{Account: toAccountView(acc, histCount > 0)}, nil
}

func toAccountView(acc *AccountRecord, hasHistory bool) AccountView {
	if acc == nil {
		return AccountView{
			Bound:               false,
			HasHistory:          hasHistory,
			Country:             "cn",
			Status:              "disconnected",
			PollIntervalSeconds: DefaultPollIntervalSec,
			RawRetentionDays:    DefaultRawRetentionDays,
		}
	}
	bound := acc.CredentialsEnc != "" && acc.Status != "disconnected"
	return AccountView{
		Bound:               bound,
		HasHistory:          hasHistory,
		XiaomiUIDMasked:     maskXiaomiUID(acc.XiaomiUID),
		Country:             acc.Country,
		Status:              acc.Status,
		LastError:           acc.LastError,
		PollIntervalSeconds: acc.PollIntervalSeconds,
		RawRetentionDays:    acc.RawRetentionDays,
		LastDeviceSyncAt:    acc.LastDeviceSyncAt,
		LastPollAt:          acc.LastPollAt,
		LastEventSyncAt:     acc.LastEventSyncAt,
		LastStatSyncAt:      acc.LastStatSyncAt,
		HistoryImportedAt:   acc.HistoryImportedAt,
	}
}

func maskXiaomiUID(uid string) string {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return ""
	}
	if len(uid) <= 4 {
		return "****"
	}
	return uid[:2] + "****" + uid[len(uid)-3:]
}

func (s *Service) StartQRLogin(ctx context.Context, userID int64, req StartQRLoginRequest) (StartQRLoginResponse, error) {
	if s.rateLimiter != nil && !s.rateLimiter.Allow(fmt.Sprintf("qr:%d", userID), mijiaQRMaxPerHour, time.Hour) {
		return StartQRLoginResponse{}, httpx.TooManyRequests(fmt.Sprintf("获取登录二维码过于频繁，请稍后再试（每小时最多 %d 次）", mijiaQRMaxPerHour))
	}
	country := normalizeCountry(req.Country)
	if country == "" {
		return StartQRLoginResponse{}, httpx.BadRequest("不支持的区域代码，仅支持 cn / sg / de / us / ru")
	}

	initRes, err := s.client.StartQRLogin(ctx)
	if err != nil {
		return StartQRLoginResponse{}, badGateway("获取小米扫码登录链接失败", err)
	}
	qrBytes, err := s.client.DownloadQRImage(ctx, initRes.QRURL)
	if err != nil {
		return StartQRLoginResponse{}, badGateway("下载小米登录二维码失败", err)
	}
	sessionID, err := crypto.RandomToken(16)
	if err != nil {
		return StartQRLoginResponse{}, httpx.Internal("生成扫码会话 ID 失败", err)
	}

	ttl := time.Duration(initRes.Timeout) * time.Second
	if ttl < 60*time.Second || ttl > 10*time.Minute {
		ttl = 300 * time.Second
	}
	expiresAt := s.now().Add(ttl)

	bgCtx, cancel := context.WithTimeout(context.Background(), ttl+15*time.Second)
	sess := &qrLoginSession{
		id:        sessionID,
		userID:    userID,
		country:   country,
		status:    "pending",
		message:   "请使用米家或小米账号扫码并确认登录",
		expiresAt: expiresAt,
		cancel:    cancel,
	}

	// Enforce 1 active QR login session per user to protect server resources.
	s.qrMu.Lock()
	if prevID, ok := s.qrActiveUser[userID]; ok {
		if prev, exists := s.qrByID[prevID]; exists && prev.status == "pending" {
			prev.status = "cancelled"
			prev.expiresAt = s.now()
			prev.cancel()
		}
	}
	s.qrByID[sessionID] = sess
	s.qrActiveUser[userID] = sessionID
	s.pruneExpiredQRSessionsLocked()
	s.qrMu.Unlock()

	go s.runQRLongPoll(bgCtx, sess, initRes.LPURL, ttl)

	return StartQRLoginResponse{
		SessionID: sessionID,
		QRDataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(qrBytes),
		LoginURL:  initRes.LoginURL,
		ExpiresAt: expiresAt,
	}, nil
}

func (s *Service) runQRLongPoll(ctx context.Context, sess *qrLoginSession, lpURL string, ttl time.Duration) {
	defer sess.cancel()

	res, err := s.client.WaitQRLogin(ctx, lpURL, ttl)
	if err != nil {
		s.qrMu.Lock()
		if sess.status == "pending" {
			if errors.Is(err, context.DeadlineExceeded) {
				sess.status = "expired"
				sess.errMsg = "二维码已过期，请重新生成"
			} else if errors.Is(err, context.Canceled) {
				sess.status = "cancelled"
			} else {
				sess.status = "failed"
				sess.errMsg = err.Error()
			}
		}
		s.qrMu.Unlock()
		return
	}

	creds := StoredCredentials{
		UserID:    res.UserID,
		CUserID:   res.CUserID,
		PassToken: res.PassToken,
		Ssecurity: res.Ssecurity,
		DeviceID:  generateDeviceID(),
	}
	serviceToken, err := s.client.CompleteServiceLogin(ctx, &creds, res.Location, res.Nonce)
	if err != nil {
		s.qrMu.Lock()
		sess.status = "failed"
		sess.errMsg = "换取 serviceToken 失败：" + err.Error()
		s.qrMu.Unlock()
		return
	}
	creds.ServiceToken = serviceToken

	enc, err := s.encryptCreds(sess.userID, creds)
	if err != nil {
		s.qrMu.Lock()
		sess.status = "failed"
		sess.errMsg = "加密保存凭证失败"
		s.qrMu.Unlock()
		return
	}

	saveCtx, saveCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer saveCancel()

	existing, _ := s.store.GetAccount(saveCtx, sess.userID)
	rec := AccountRecord{
		UserID:              sess.userID,
		XiaomiUID:           creds.UserID,
		Country:             sess.country,
		CredentialsEnc:      enc,
		PollIntervalSeconds: DefaultPollIntervalSec,
		RawRetentionDays:    DefaultRawRetentionDays,
		Status:              "active",
		LastError:           "",
	}
	if existing != nil {
		rec.Consumables = existing.Consumables
		if existing.PollIntervalSeconds >= 60 {
			rec.PollIntervalSeconds = existing.PollIntervalSeconds
		}
		if existing.RawRetentionDays >= 7 {
			rec.RawRetentionDays = existing.RawRetentionDays
		}
		rec.HistoryImportedAt = existing.HistoryImportedAt
		rec.LastDeviceSyncAt = existing.LastDeviceSyncAt
		rec.LastPollAt = existing.LastPollAt
		rec.LastEventSyncAt = existing.LastEventSyncAt
		rec.LastStatSyncAt = existing.LastStatSyncAt
	}
	if _, err := s.store.UpsertAccount(saveCtx, rec); err != nil {
		s.qrMu.Lock()
		sess.status = "failed"
		sess.errMsg = "保存账号失败：" + err.Error()
		s.qrMu.Unlock()
		return
	}
	s.clearRateLimit(sess.userID)

	s.qrMu.Lock()
	sess.status = "success"
	sess.message = "小米账号绑定成功，正在同步设备列表"
	s.qrMu.Unlock()

	// Kick off an immediate non-blocking device + recent data sync in background.
	go func() {
		syncCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if _, err := s.syncAccountFullLight(syncCtx, sess.userID, "Asia/Shanghai", true); err != nil {
			s.logger.Warn("mijia initial sync after QR login failed", "user_id", sess.userID, "err", err)
		}
	}()
}

func (s *Service) GetQRLoginStatus(userID int64, sessionID string) (QRLoginStatusResponse, error) {
	s.qrMu.Lock()
	defer s.qrMu.Unlock()
	sess, ok := s.qrByID[sessionID]
	if !ok || sess.userID != userID {
		return QRLoginStatusResponse{}, httpx.NotFound("扫码会话不存在或已过期")
	}
	if sess.status == "pending" && s.now().After(sess.expiresAt) {
		sess.status = "expired"
		sess.errMsg = "二维码已过期，请重新生成"
	}
	return QRLoginStatusResponse{
		SessionID: sess.id,
		Status:    sess.status,
		Message:   sess.message,
		Error:     sess.errMsg,
	}, nil
}

func (s *Service) CancelQRLogin(userID int64, sessionID string) {
	s.qrMu.Lock()
	defer s.qrMu.Unlock()
	sess, ok := s.qrByID[sessionID]
	if !ok || sess.userID != userID {
		return
	}
	if sess.status == "pending" {
		sess.status = "cancelled"
		sess.expiresAt = s.now()
		sess.cancel()
	}
}

func (s *Service) pruneExpiredQRSessionsLocked() {
	cutoff := s.now().Add(-time.Minute)
	for id, sess := range s.qrByID {
		if sess.status != "pending" && sess.expiresAt.Before(cutoff) {
			delete(s.qrByID, id)
		}
	}
}

func (s *Service) UpdateSettings(ctx context.Context, userID int64, req UpdateSettingsRequest) (AccountResponse, error) {
	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil {
		return AccountResponse{}, httpx.Internal("读取账号配置失败", err)
	}
	if acc == nil {
		return AccountResponse{}, httpx.BadRequest("请先扫码绑定小米账号")
	}
	if req.PollIntervalSeconds != nil {
		v := *req.PollIntervalSeconds
		if v < 60 || v > 3600 {
			return AccountResponse{}, httpx.BadRequest("轮询间隔需在 60 ~ 3600 秒之间")
		}
		acc.PollIntervalSeconds = v
	}
	if req.RawRetentionDays != nil {
		v := *req.RawRetentionDays
		if v < 7 || v > 365 {
			return AccountResponse{}, httpx.BadRequest("原始点保留天数需在 7 ~ 365 天之间")
		}
		acc.RawRetentionDays = v
	}
	updated, err := s.store.UpsertAccount(ctx, *acc)
	if err != nil {
		return AccountResponse{}, httpx.Internal("保存配置失败", err)
	}
	histCount, _ := s.store.CountUserHistory(ctx, userID)
	return AccountResponse{Account: toAccountView(updated, histCount > 0)}, nil
}

func (s *Service) UnbindAccount(ctx context.Context, userID int64, purgeData bool) (UnbindAccountResponse, error) {
	unlock := s.lockUser(userID)
	defer unlock()

	// Cancel any pending QR login session for this user.
	s.qrMu.Lock()
	if sid, ok := s.qrActiveUser[userID]; ok {
		if sess, exists := s.qrByID[sid]; exists && sess.status == "pending" {
			sess.status = "cancelled"
			sess.cancel()
		}
		delete(s.qrActiveUser, userID)
	}
	s.qrMu.Unlock()

	if err := s.store.DisconnectAccount(ctx, userID, purgeData); err != nil {
		return UnbindAccountResponse{}, httpx.Internal("解绑小米账号失败", err)
	}
	return UnbindAccountResponse{Unbound: true, PurgedData: purgeData}, nil
}

// --- Transparent Credential Renewal & Cloud Execution Wrapper ---

func (s *Service) withAuth(ctx context.Context, acc *AccountRecord, fn func(creds StoredCredentials) error) error {
	if acc == nil || acc.CredentialsEnc == "" {
		return httpx.BadRequest("尚未绑定小米账号")
	}
	creds, err := s.decryptCreds(acc.UserID, acc.CredentialsEnc)
	if err != nil {
		return fmt.Errorf("decrypt credentials: %w", err)
	}
	err = fn(creds)
	if !errors.Is(err, ErrUnauthorized) {
		return err
	}

	// Deduplicate concurrent renewals for the same user.
	key := strconv.FormatInt(acc.UserID, 10)
	res, renewErr, _ := s.renewGroup.Do(key, func() (any, error) {
		fresh, rErr := s.client.RenewSession(ctx, creds)
		if rErr != nil {
			return nil, rErr
		}
		enc, eErr := s.encryptCreds(acc.UserID, fresh)
		if eErr != nil {
			return nil, eErr
		}
		acc.CredentialsEnc = enc
		acc.Status = "active"
		acc.LastError = ""
		if _, uErr := s.store.UpsertAccount(ctx, *acc); uErr != nil {
			return nil, uErr
		}
		return fresh, nil
	})
	if renewErr != nil {
		s.markAuthExpired(ctx, acc, renewErr)
		return ErrSessionExpired
	}
	freshCreds := res.(StoredCredentials)
	return fn(freshCreds)
}

func (s *Service) markAuthExpired(ctx context.Context, acc *AccountRecord, cause error) {
	wasAuthErr := acc.Status == "auth_error"
	acc.Status = "auth_error"
	acc.LastError = "小米账号登录已过期，请前往「设置 → 米家」重新扫码登录"
	_, _ = s.store.UpsertAccount(ctx, *acc)
	s.logger.Warn("mijia passToken expired, pausing background polling", "user_id", acc.UserID, "err", cause)
	if !wasAuthErr && s.messenger != nil {
		go func(uid int64) {
			nCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = s.messenger.Send(nCtx, uid, nil, messenger.Message{
				Title:   "米家账号登录已过期",
				Content: "YukiDeck 米家模块的小米会话已失效，已自动暂停后台数据采集，请前往「设置 → 米家」重新扫码登录。",
			})
		}(acc.UserID)
	}
}

// --- Device Sync, Polling & Event Sync ---

func (s *Service) rateLimitRemaining(userID int64) (time.Duration, bool) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	until, ok := s.rateLimitUntil[userID]
	if !ok {
		return 0, false
	}
	rem := until.Sub(s.now())
	if rem <= 0 {
		delete(s.rateLimitUntil, userID)
		return 0, false
	}
	return rem, true
}

func (s *Service) recordRateLimit(userID int64, err error) time.Duration {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	streak := s.rateLimitStreak[userID] + 1
	s.rateLimitStreak[userID] = streak

	wait := cloudRateLimitBaseBackoff
	for i := 1; i < streak && wait < cloudRateLimitMaxBackoff; i++ {
		wait *= 2
	}
	if wait > cloudRateLimitMaxBackoff {
		wait = cloudRateLimitMaxBackoff
	}

	var rlErr *CloudRateLimitError
	if errors.As(err, &rlErr) && rlErr.RetryAfter > 0 && rlErr.RetryAfter > wait {
		wait = rlErr.RetryAfter
		if wait > cloudRateLimitMaxBackoff {
			wait = cloudRateLimitMaxBackoff
		}
	}

	s.rateLimitUntil[userID] = s.now().Add(wait)
	return wait
}

func (s *Service) clearRateLimit(userID int64) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	delete(s.rateLimitUntil, userID)
	delete(s.rateLimitStreak, userID)
}

func (s *Service) formatCloudRateLimitError(retryIn time.Duration) string {
	return fmt.Sprintf("米家云端限流 (HTTP 429)，将在约 %s 后自动重试", retryIn.Round(time.Second))
}

func (s *Service) SyncOnVisit(ctx context.Context, userID int64, userTZ string, force bool) (SyncResponse, error) {
	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil {
		return SyncResponse{}, httpx.Internal("查询账号状态失败", err)
	}
	if acc == nil || acc.CredentialsEnc == "" || acc.Status == "disconnected" {
		return SyncResponse{Skipped: true, Reason: "not_bound"}, nil
	}
	if acc.Status == "auth_error" {
		return SyncResponse{Skipped: true, Reason: "auth_error"}, nil
	}

	now := s.now()
	if force {
		if acc.LastPollAt != nil && now.Sub(*acc.LastPollAt) < forceSyncDebounce {
			return SyncResponse{Skipped: true, Reason: "debounce", LastSyncAt: acc.LastPollAt}, nil
		}
	} else {
		if _, limited := s.rateLimitRemaining(userID); limited {
			return SyncResponse{Skipped: true, Reason: "rate_limited", LastSyncAt: acc.LastPollAt}, nil
		}
		if acc.LastPollAt != nil && now.Sub(*acc.LastPollAt) < visitSyncCooldown {
			return SyncResponse{Skipped: true, Reason: "cooldown", LastSyncAt: acc.LastPollAt}, nil
		}
	}

	return s.syncAccountFullLight(ctx, userID, userTZ, force)
}

func (s *Service) syncAccountFullLight(ctx context.Context, userID int64, userTZ string, refreshDevices bool) (SyncResponse, error) {
	unlock := s.lockUser(userID)
	defer unlock()

	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil || acc == nil || acc.CredentialsEnc == "" || acc.Status == "disconnected" {
		return SyncResponse{Skipped: true, Reason: "not_bound"}, nil
	}

	now := s.now()
	devicesSynced := 0
	if refreshDevices || acc.LastDeviceSyncAt == nil || now.Sub(*acc.LastDeviceSyncAt) >= 6*time.Hour {
		n, err := s.syncDeviceCatalogLocked(ctx, acc)
		if err != nil {
			if errors.Is(err, ErrSessionExpired) {
				return SyncResponse{Skipped: true, Reason: "auth_error"}, nil
			}
			acc.Status = "error"
			if errors.Is(err, ErrRateLimited) {
				retryIn := s.recordRateLimit(userID, err)
				acc.LastError = s.formatCloudRateLimitError(retryIn)
				s.logger.Warn("mijia device sync rate limited; backing off", "user_id", userID, "retry_in", retryIn.Round(time.Second), "err", err)
			} else {
				acc.LastError = err.Error()
				s.logger.Warn("mijia device sync failed", "user_id", userID, "err", err)
			}
			_, _ = s.store.UpsertAccount(ctx, *acc)
			return SyncResponse{}, badGateway("同步米家设备列表失败", err)
		}
		devicesSynced = n
		acc.LastDeviceSyncAt = &now
	}

	var syncErr error
	var rateLimited bool
	setSyncErr := func(err error, op string) {
		if errors.Is(err, ErrSessionExpired) {
			return
		}
		if errors.Is(err, ErrRateLimited) {
			retryIn := s.recordRateLimit(userID, err)
			rateLimited = true
			if syncErr == nil {
				syncErr = errors.New(s.formatCloudRateLimitError(retryIn))
			}
			s.logger.Warn("mijia "+op+" rate limited; backing off", "user_id", userID, "retry_in", retryIn.Round(time.Second), "err", err)
			return
		}
		if syncErr == nil {
			syncErr = err
		}
		s.logger.Warn("mijia "+op+" warning", "user_id", userID, "err", err)
	}

	samplesAdded, err := s.pollAccountMetricsLocked(ctx, acc)
	if err != nil {
		setSyncErr(err, "poll metrics")
	}

	var eventSamples int
	if !rateLimited && acc.Status != "auth_error" {
		eventSamples, err = s.syncCloudEventsLocked(ctx, acc, 2*time.Hour)
		if err != nil {
			setSyncErr(err, "cloud event sync")
		} else {
			acc.LastEventSyncAt = &now
		}
	}

	if !rateLimited && acc.Status != "auth_error" && (acc.LastStatSyncAt == nil || now.Sub(*acc.LastStatSyncAt) >= 6*time.Hour) {
		if _, sErr := s.syncRecentStatisticsLocked(ctx, acc, userTZ); sErr != nil {
			setSyncErr(sErr, "recent statistics sync")
		} else {
			acc.LastStatSyncAt = &now
		}
	}

	acc.LastPollAt = &now
	if acc.Status != "auth_error" {
		if syncErr != nil {
			acc.Status = "error"
			acc.LastError = syncErr.Error()
		} else {
			s.clearRateLimit(userID)
			acc.Status = "active"
			acc.LastError = ""
		}
	}
	_, _ = s.store.UpsertAccount(ctx, *acc)

	return SyncResponse{
		Synced:        syncErr == nil,
		DevicesSynced: devicesSynced,
		SamplesAdded:  samplesAdded + eventSamples,
		LastSyncAt:    &now,
	}, nil
}

func (s *Service) syncDeviceCatalogLocked(ctx context.Context, acc *AccountRecord) (int, error) {
	var homes []CloudHome
	var devices []CloudDevice
	if err := s.withAuth(ctx, acc, func(creds StoredCredentials) error {
		var err error
		homes, err = s.client.GetHomes(ctx, acc.Country, creds)
		if err != nil {
			return err
		}
		devices, err = s.client.GetDeviceListPage(ctx, acc.Country, creds)
		return err
	}); err != nil {
		return 0, err
	}

	// Build home & room ownership lookup by DID.
	homeByDID := make(map[string][2]string) // did -> [homeID, homeName]
	roomByDID := make(map[string][2]string) // did -> [roomID, roomName]
	var consumables []ConsumableItem
	for _, h := range homes {
		for _, did := range h.DIDs {
			homeByDID[did] = [2]string{h.ID, h.Name}
		}
		for _, rm := range h.RoomList {
			for _, did := range rm.DIDs {
				roomByDID[did] = [2]string{rm.ID, rm.Name}
				if _, ok := homeByDID[did]; !ok {
					homeByDID[did] = [2]string{h.ID, h.Name}
				}
			}
		}
		hid, _ := strconv.ParseInt(h.ID, 10, 64)
		if hid > 0 {
			_ = s.withAuth(ctx, acc, func(creds StoredCredentials) error {
				items, err := s.client.GetConsumables(ctx, acc.Country, creds, hid, h.UID)
				if err == nil {
					consumables = append(consumables, items...)
				}
				return err
			})
		}
	}
	acc.Consumables = nonNilConsumables(consumables)

	existingList, _ := s.store.ListDevices(ctx, acc.UserID)
	existingByDID := make(map[string]DeviceRecord, len(existingList))
	for _, ex := range existingList {
		existingByDID[ex.DID] = ex
	}

	now := s.now()
	for _, d := range devices {
		ex, hasExisting := existingByDID[d.DID]
		iconURL := d.IconURL
		if iconURL == "" && hasExisting {
			iconURL = ex.IconURL
		}
		if iconURL == "" && d.Model != "" {
			if fetched, err := s.client.FetchProductIconURL(ctx, d.Model); err == nil && fetched != "" {
				iconURL = fetched
			}
		}

		// Fetch MIoT spec & current readable property values.
		var latestProps []DevicePropertyValue
		var defaultPolls []PollMetricConfig
		if d.SpecType != "" {
			if spec, err := s.client.FetchMIoTSpec(ctx, d.SpecType); err == nil && spec != nil {
				reqs := make([]MIoTPropRequest, 0, len(spec.Properties))
				readable := make([]MIoTSpecProperty, 0, len(spec.Properties))
				for _, p := range spec.Properties {
					if !specHasRead(p.Access) || isSensitiveSpecProperty(p) {
						continue
					}
					reqs = append(reqs, MIoTPropRequest{DID: d.DID, SIID: p.SIID, PIID: p.PIID})
					readable = append(readable, p)
				}
				var propRes []MIoTPropResult
				if len(reqs) > 0 {
					_ = s.withAuth(ctx, acc, func(creds StoredCredentials) error {
						var pErr error
						propRes, pErr = s.client.GetMIoTProps(ctx, acc.Country, creds, reqs)
						return pErr
					})
				}
				byPair := make(map[string]MIoTPropResult, len(propRes))
				for _, pr := range propRes {
					byPair[fmt.Sprintf("%d.%d", pr.SIID, pr.PIID)] = pr
				}
				for _, p := range readable {
					pr, ok := byPair[fmt.Sprintf("%d.%d", p.SIID, p.PIID)]
					code := -1
					var val any
					if ok {
						code = pr.Code
						val = pr.Value
					}
					mKey, label, unit, scale, kind := classifySpecMetric(d.Model, p)
					numeric := isNumericFormat(p.Format)
					latestProps = append(latestProps, DevicePropertyValue{
						SIID:        p.SIID,
						PIID:        p.PIID,
						ServiceType: p.ServiceType,
						ServiceDesc: p.ServiceDesc,
						PropType:    p.PropType,
						PropDesc:    p.PropDesc,
						Format:      p.Format,
						Unit:        unit,
						Code:        code,
						Value:       val,
						Numeric:     numeric,
						MetricKey:   mKey,
					})
					if code == 0 && numeric && isDefaultPollMetric(mKey) {
						defaultPolls = append(defaultPolls, PollMetricConfig{
							MetricKey: mKey,
							Label:     label,
							SIID:      p.SIID,
							PIID:      p.PIID,
							Unit:      unit,
							Scale:     scale,
							Kind:      kind,
						})
					}
				}
			}
		}

		pollMetrics := defaultPolls
		if hasExisting && len(ex.PollMetrics) > 0 {
			pollMetrics = ex.PollMetrics
		}
		markPollingFlags(latestProps, pollMetrics)

		var lastSeen *time.Time
		if d.IsOnline {
			t := now
			lastSeen = &t
		} else if hasExisting {
			lastSeen = ex.LastSeenAt
		}

		rec := DeviceRecord{
			UserID:           acc.UserID,
			DID:              d.DID,
			Name:             d.Name,
			Model:            d.Model,
			SpecType:         d.SpecType,
			Category:         inferDeviceCategory(d.Model, d.SpecType),
			IconURL:          iconURL,
			HomeID:           homeByDID[d.DID][0],
			HomeName:         homeByDID[d.DID][1],
			RoomID:           roomByDID[d.DID][0],
			RoomName:         roomByDID[d.DID][1],
			IsOnline:         d.IsOnline,
			RSSI:             d.RSSI,
			FirmwareVersion:  d.FirmwareVersion,
			LocalIP:          d.LocalIP,
			SSID:             d.SSID,
			PollMetrics:      pollMetrics,
			LatestProperties: latestProps,
			LastSeenAt:       lastSeen,
		}
		if err := s.store.UpsertDevice(ctx, rec); err != nil {
			return 0, err
		}
	}
	return len(devices), nil
}

func (s *Service) pollAccountMetricsLocked(ctx context.Context, acc *AccountRecord) (int, error) {
	devices, err := s.store.ListDevices(ctx, acc.UserID)
	if err != nil {
		return 0, err
	}
	type pollTarget struct {
		dev         *DeviceRecord
		metric      PollMetricConfig
		statusOnly  bool
	}
	reqs := make([]MIoTPropRequest, 0)
	targetMap := make(map[string]pollTarget)
	devMap := make(map[string]*DeviceRecord, len(devices))
	for i := range devices {
		d := &devices[i]
		devMap[d.DID] = d
		for _, pm := range d.PollMetrics {
			if pm.SIID <= 0 || pm.PIID <= 0 {
				continue
			}
			key := fmt.Sprintf("%s:%d.%d", d.DID, pm.SIID, pm.PIID)
			reqs = append(reqs, MIoTPropRequest{DID: d.DID, SIID: pm.SIID, PIID: pm.PIID})
			targetMap[key] = pollTarget{dev: d, metric: pm}
		}
		// Also piggyback the main power switch property in the same batched request to keep on/off indicator fresh.
		if p := findPowerSwitchProperty(*d); p != nil {
			key := fmt.Sprintf("%s:%d.%d", d.DID, p.SIID, p.PIID)
			if _, exists := targetMap[key]; !exists {
				reqs = append(reqs, MIoTPropRequest{DID: d.DID, SIID: p.SIID, PIID: p.PIID})
				targetMap[key] = pollTarget{dev: d, statusOnly: true}
			}
		}
	}
	if len(reqs) == 0 {
		return 0, nil
	}

	var results []MIoTPropResult
	if err := s.withAuth(ctx, acc, func(creds StoredCredentials) error {
		var pErr error
		results, pErr = s.client.GetMIoTProps(ctx, acc.Country, creds, reqs)
		return pErr
	}); err != nil {
		return 0, err
	}

	now := s.now().UTC().Truncate(time.Second)
	samples := make([]SampleRecord, 0, len(results))
	touchedDevs := make(map[string]bool)

	for _, r := range results {
		key := fmt.Sprintf("%s:%d.%d", r.DID, r.SIID, r.PIID)
		t, ok := targetMap[key]
		if !ok {
			continue
		}
		// Never record 0 on error/offline so charts display clean breaks instead of fake drops.
		if r.Code != 0 || r.Value == nil {
			continue
		}
		// Update latest property value on device snapshot.
		for j := range t.dev.LatestProperties {
			if t.dev.LatestProperties[j].SIID == r.SIID && t.dev.LatestProperties[j].PIID == r.PIID {
				t.dev.LatestProperties[j].Value = r.Value
				t.dev.LatestProperties[j].Code = r.Code
				touchedDevs[t.dev.DID] = true
				break
			}
		}
		if t.statusOnly {
			continue
		}
		val, ok := anyFloat(r.Value)
		if !ok {
			continue
		}
		scale := t.metric.Scale
		if scale == 0 {
			scale = 1
		}
		scaled := val * scale
		samples = append(samples, SampleRecord{
			UserID:    acc.UserID,
			DID:       r.DID,
			MetricKey: t.metric.MetricKey,
			SampledAt: now,
			ValueNum:  scaled,
			Source:    "poll",
		})
	}

	if err := s.store.UpsertMetricSamples(ctx, samples); err != nil {
		return 0, err
	}
	for did := range touchedDevs {
		d := devMap[did]
		t := now
		d.LastSeenAt = &t
		_ = s.store.UpsertDevice(ctx, *d)
	}
	return len(samples), nil
}

func (s *Service) syncCloudEventsLocked(ctx context.Context, acc *AccountRecord, lookback time.Duration) (int, error) {
	devices, err := s.store.ListDevices(ctx, acc.UserID)
	if err != nil {
		return 0, err
	}
	now := s.now().UTC()
	startUnix := now.Add(-lookback).Unix()
	endUnix := now.Unix()
	totalAdded := 0
	calledCloud := false
	var firstErr error
	var rateLimitErr error

	for _, d := range devices {
		eventSpecs := detectCloudEventSpecs(d)
		for _, es := range eventSpecs {
			if calledCloud {
				sleepWithCtx(ctx, cloudSyncPaceDelay)
				if ctx.Err() != nil {
					firstErr = ctx.Err()
					goto finalize
				}
			}
			calledCloud = true

			var pts []CloudDataPoint
			if err := s.withAuth(ctx, acc, func(creds StoredCredentials) error {
				var gErr error
				pts, gErr = s.client.GetUserDeviceData(ctx, acc.Country, creds, d.DID, es.propKey, startUnix, endUnix, 300)
				return gErr
			}); err != nil {
				if errors.Is(err, ErrSessionExpired) {
					if totalAdded > 0 {
						_ = s.store.RollupSamplesToHourly(ctx, acc.UserID, now.Truncate(time.Hour))
					}
					return totalAdded, err
				}
				if errors.Is(err, ErrRateLimited) {
					rateLimitErr = err
					goto finalize
				}
				s.logger.Warn("mijia cloud event fetch failed", "user_id", acc.UserID, "did", d.DID, "prop", es.propKey, "err", err)
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			samples := cloudDataPointsToSamples(acc.UserID, d.DID, es.metricKey, es.scale, pts)
			if len(samples) > 0 {
				if err := s.store.UpsertMetricSamples(ctx, samples); err != nil {
					return totalAdded, err
				}
				totalAdded += len(samples)
			}
		}
	}

finalize:
	// Materialize completed past hours into hourly rollups immediately so hourly charts stay fresh.
	currentHour := now.Truncate(time.Hour)
	if totalAdded > 0 {
		_ = s.store.RollupSamplesToHourly(ctx, acc.UserID, currentHour)
	}
	if rateLimitErr != nil {
		return totalAdded, rateLimitErr
	}
	return totalAdded, firstErr
}

func (s *Service) syncRecentStatisticsLocked(ctx context.Context, acc *AccountRecord, userTZ string) (int, error) {
	devices, err := s.store.ListDevices(ctx, acc.UserID)
	if err != nil {
		return 0, err
	}
	now := s.now().UTC()
	total := 0
	calledCloud := false
	var firstErr error
	for _, d := range devices {
		specs := detectCloudStatSpecs(d)
		for _, sp := range specs {
			// Recent 14 days daily + recent 3 months monthly.
			for _, win := range []struct {
				dataType    string
				granularity string
				days        int
			}{
				{"stat_day_v3", sp.dayGranularity, 14},
				{"stat_month_v3", "month", 95},
			} {
				if calledCloud {
					sleepWithCtx(ctx, cloudSyncPaceDelay)
					if ctx.Err() != nil {
						return total, ctx.Err()
					}
				}
				calledCloud = true

				var pts []CloudStatPoint
				if err := s.withAuth(ctx, acc, func(creds StoredCredentials) error {
					var gErr error
					pts, gErr = s.client.GetUserStatistics(ctx, acc.Country, creds, d.DID, win.dataType, sp.propKey, now.AddDate(0, 0, -win.days).Unix(), now.Unix(), 300)
					return gErr
				}); err != nil {
					if errors.Is(err, ErrSessionExpired) || errors.Is(err, ErrRateLimited) {
						return total, err
					}
					s.logger.Warn("mijia cloud statistics fetch failed", "user_id", acc.UserID, "did", d.DID, "data_type", win.dataType, "prop", sp.propKey, "err", err)
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				rollups := cloudStatPointsToRollups(acc.UserID, d.DID, sp, win.granularity, pts)
				if len(rollups) > 0 {
					if err := s.store.UpsertMetricRollups(ctx, rollups); err != nil {
						return total, err
					}
					total += len(rollups)
				}
			}
		}
	}
	_ = userTZ
	return total, firstErr
}

// --- Background Scheduled Jobs ---

// RunCollectJob runs every minute and unifies per-user metric polling (default every 2m)
// with incremental cloud event-stream syncing (every 15m) under a single user lock.
func (s *Service) RunCollectJob(ctx context.Context) error {
	accounts, err := s.store.ListActiveAccounts(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	for i := range accounts {
		acc := accounts[i]
		if _, limited := s.rateLimitRemaining(acc.UserID); limited {
			continue
		}
		interval := time.Duration(acc.PollIntervalSeconds) * time.Second
		if interval < 60*time.Second {
			interval = DefaultPollIntervalSec * time.Second
		}
		pollDue := acc.LastPollAt == nil || now.Sub(*acc.LastPollAt) >= interval-5*time.Second
		eventDue := acc.LastEventSyncAt == nil || now.Sub(*acc.LastEventSyncAt) >= cloudEventSyncInterval-5*time.Second
		if !pollDue && !eventDue {
			continue
		}

		// Non-blocking lock so a user running a long history import never starves other users' polling.
		unlock, locked := s.tryLockUser(acc.UserID)
		if !locked {
			continue
		}
		freshAcc, _ := s.store.GetAccount(ctx, acc.UserID)
		if freshAcc != nil && freshAcc.CredentialsEnc != "" && freshAcc.Status != "auth_error" && freshAcc.Status != "disconnected" {
			dirty := false
			rateLimited := false
			if pollDue {
				if _, pErr := s.pollAccountMetricsLocked(ctx, freshAcc); pErr != nil {
					if errors.Is(pErr, ErrRateLimited) {
						retryIn := s.recordRateLimit(acc.UserID, pErr)
						freshAcc.Status = "error"
						freshAcc.LastError = s.formatCloudRateLimitError(retryIn)
						rateLimited = true
						s.logger.Warn("mijia poll metrics rate limited; backing off", "user_id", acc.UserID, "retry_in", retryIn.Round(time.Second), "err", pErr)
					} else if !errors.Is(pErr, ErrSessionExpired) {
						freshAcc.Status = "error"
						freshAcc.LastError = pErr.Error()
						s.logger.Warn("mijia poll metrics failed", "user_id", acc.UserID, "err", pErr)
					}
				} else {
					s.clearRateLimit(acc.UserID)
					freshAcc.Status = "active"
					freshAcc.LastError = ""
				}
				t := s.now()
				freshAcc.LastPollAt = &t
				dirty = true
			}
			if eventDue && !rateLimited && freshAcc.Status != "auth_error" {
				lookback := 45 * time.Minute
				if freshAcc.LastEventSyncAt != nil {
					d := s.now().Sub(*freshAcc.LastEventSyncAt) + 15*time.Minute
					if d > lookback && d < 24*time.Hour {
						lookback = d
					}
				}
				if _, eErr := s.syncCloudEventsLocked(ctx, freshAcc, lookback); eErr != nil {
					if errors.Is(eErr, ErrRateLimited) {
						retryIn := s.recordRateLimit(acc.UserID, eErr)
						freshAcc.Status = "error"
						freshAcc.LastError = s.formatCloudRateLimitError(retryIn)
						dirty = true
						s.logger.Warn("mijia cloud events sync rate limited; backing off", "user_id", acc.UserID, "retry_in", retryIn.Round(time.Second), "err", eErr)
					} else if !errors.Is(eErr, ErrSessionExpired) {
						s.logger.Warn("mijia cloud events sync failed", "user_id", acc.UserID, "err", eErr)
					}
				} else {
					t := s.now()
					freshAcc.LastEventSyncAt = &t
					dirty = true
				}
			}
			if dirty {
				_, _ = s.store.UpsertAccount(ctx, *freshAcc)
			}
		}
		unlock()
	}
	return nil
}

func (s *Service) RunDailySyncAndArchiveJob(ctx context.Context) error {
	accounts, err := s.store.ListActiveAccounts(ctx)
	if err != nil {
		return err
	}
	for i := range accounts {
		acc := accounts[i]
		unlock, locked := s.tryLockUser(acc.UserID)
		if !locked {
			continue
		}
		freshAcc, _ := s.store.GetAccount(ctx, acc.UserID)
		if freshAcc != nil && freshAcc.CredentialsEnc != "" && freshAcc.Status != "auth_error" && freshAcc.Status != "disconnected" {
			now := s.now().UTC()
			if rem, limited := s.rateLimitRemaining(acc.UserID); limited {
				s.logger.Info("mijia daily cloud sync skipped during rate-limit backoff", "user_id", acc.UserID, "retry_in", rem.Round(time.Second))
			} else {
				rateLimited := false
				var syncErr error

				if _, dErr := s.syncDeviceCatalogLocked(ctx, freshAcc); dErr != nil {
					if errors.Is(dErr, ErrRateLimited) {
						retryIn := s.recordRateLimit(acc.UserID, dErr)
						rateLimited = true
						syncErr = errors.New(s.formatCloudRateLimitError(retryIn))
						s.logger.Warn("mijia daily device sync rate limited; backing off", "user_id", acc.UserID, "retry_in", retryIn.Round(time.Second), "err", dErr)
					} else if !errors.Is(dErr, ErrSessionExpired) {
						syncErr = dErr
						s.logger.Warn("mijia daily device sync failed", "user_id", acc.UserID, "err", dErr)
					}
				} else {
					freshAcc.LastDeviceSyncAt = &now
				}

				if !rateLimited && freshAcc.Status != "auth_error" {
					if _, stErr := s.syncRecentStatisticsLocked(ctx, freshAcc, acc.Timezone); stErr != nil {
						if errors.Is(stErr, ErrRateLimited) {
							retryIn := s.recordRateLimit(acc.UserID, stErr)
							msg := s.formatCloudRateLimitError(retryIn)
							if syncErr == nil {
								syncErr = errors.New(msg)
							}
							s.logger.Warn("mijia daily statistics sync rate limited; backing off", "user_id", acc.UserID, "retry_in", retryIn.Round(time.Second), "err", stErr)
						} else if !errors.Is(stErr, ErrSessionExpired) {
							if syncErr == nil {
								syncErr = stErr
							}
							s.logger.Warn("mijia daily statistics sync failed", "user_id", acc.UserID, "err", stErr)
						}
					} else {
						freshAcc.LastStatSyncAt = &now
					}
				}

				if freshAcc.Status != "auth_error" {
					if syncErr != nil {
						freshAcc.Status = "error"
						freshAcc.LastError = syncErr.Error()
					} else {
						s.clearRateLimit(acc.UserID)
						freshAcc.Status = "active"
						freshAcc.LastError = ""
					}
				}
			}

			// Always run local DB archiving/pruning regardless of cloud rate limits.
			if rErr := s.store.RollupSamplesToHourly(ctx, acc.UserID, now.Truncate(time.Hour)); rErr == nil {
				days := freshAcc.RawRetentionDays
				if days < 7 {
					days = DefaultRawRetentionDays
				}
				pruneBefore := now.AddDate(0, 0, -days).Truncate(time.Hour)
				_, _ = s.store.PruneOldSamples(ctx, acc.UserID, pruneBefore)
			} else {
				s.logger.Warn("mijia daily hourly rollup failed", "user_id", acc.UserID, "err", rErr)
			}
			_, _ = s.store.UpsertAccount(ctx, *freshAcc)
		}
		unlock()
	}
	return nil
}

// --- Read-Only Dashboard Queries ---

func (s *Service) GetOverview(ctx context.Context, userID int64, userTZ string) (OverviewResponse, error) {
	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil {
		return OverviewResponse{}, httpx.Internal("查询账号失败", err)
	}
	devices, err := s.store.ListDevices(ctx, userID)
	if err != nil {
		return OverviewResponse{}, httpx.Internal("查询设备失败", err)
	}
	histCount, _ := s.store.CountUserHistory(ctx, userID)
	loc := loadTZ(userTZ)
	nowLocal := s.now().In(loc)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	yesterdayStart := todayStart.AddDate(0, 0, -1)
	monthStart := time.Date(nowLocal.Year(), nowLocal.Month(), 1, 0, 0, 0, 0, loc)

	res := OverviewResponse{
		Account:      toAccountView(acc, histCount > 0),
		TotalDevices: len(devices),
	}
	if acc != nil {
		for _, c := range acc.Consumables {
			if c.RemainingPct != nil && *c.RemainingPct <= 20 {
				res.LowConsumables++
			}
		}
	}

	var powerSum, todaySum, yesterdaySum, monthSum, totalSum float64
	var hasPower, hasToday, hasYesterday, hasMonth, hasTotal bool
	var peakToday float64
	var hasPeakToday bool

	for _, d := range devices {
		if d.IsOnline {
			res.OnlineDevices++
		} else {
			res.OfflineDevices++
		}
		if w, ok := extractDevicePowerW(d); ok {
			powerSum += w
			hasPower = true
		}
		if res.PlugTemperatureC == nil {
			if tc, ok := extractDeviceTempC(d); ok {
				v := tc
				res.PlugTemperatureC = &v
			}
		}
		if supportsEnergy(d) {
			// Daily rollups for today/yesterday and earliest timestamp.
			dayRollups, _ := s.store.ListAllMetricRollups(ctx, userID, d.DID, MetricEnergyKWh, "day")
			for _, rl := range dayRollups {
				if rl.SumVal == nil {
					continue
				}
				if res.EarliestDataAt == nil || rl.BucketAt.Before(*res.EarliestDataAt) {
					t := rl.BucketAt
					res.EarliestDataAt = &t
				}
				bt := rl.BucketAt.In(loc)
				if sameDate(bt, todayStart) {
					todaySum += *rl.SumVal
					hasToday = true
				} else if sameDate(bt, yesterdayStart) {
					yesterdaySum += *rl.SumVal
					hasYesterday = true
				}
			}
			// Also supplement today's energy from hourly pulses if cloud daily stat hasn't rolled yet.
			if !hasToday {
				pulses, _ := s.store.ListMetricSamples(ctx, userID, d.DID, MetricEnergyPulseKWh, todayStart.UTC(), s.now().UTC())
				if len(pulses) > 0 {
					for _, p := range pulses {
						todaySum += p.ValueNum
					}
					hasToday = true
				}
			}
			// Monthly rollups cover full multi-year history (10+ years).
			monthRollups, _ := s.store.ListAllMetricRollups(ctx, userID, d.DID, MetricEnergyKWh, "month")
			for _, rl := range monthRollups {
				if rl.SumVal == nil {
					continue
				}
				if res.EarliestDataAt == nil || rl.BucketAt.Before(*res.EarliestDataAt) {
					t := rl.BucketAt
					res.EarliestDataAt = &t
				}
				totalSum += *rl.SumVal
				hasTotal = true
				bt := rl.BucketAt.In(loc)
				if bt.Year() == monthStart.Year() && bt.Month() == monthStart.Month() {
					monthSum += *rl.SumVal
					hasMonth = true
				}
			}
			// Peak power today from raw samples.
			todayPower, _ := s.store.ListMetricSamples(ctx, userID, d.DID, MetricElectricPowerW, todayStart.UTC(), s.now().UTC())
			for _, sm := range todayPower {
				if !hasPeakToday || sm.ValueNum > peakToday {
					peakToday = sm.ValueNum
					hasPeakToday = true
				}
			}
		}
	}

	if hasPower {
		v := round2(powerSum)
		res.CurrentPowerW = &v
	}
	if hasPeakToday {
		v := round2(peakToday)
		res.PeakPowerTodayW = &v
	}
	if hasToday {
		v := round2(todaySum)
		res.TodayEnergyKWh = &v
	}
	if hasYesterday {
		v := round2(yesterdaySum)
		res.YesterdayKWh = &v
	}
	if hasMonth {
		v := round2(monthSum)
		res.MonthEnergyKWh = &v
	}
	if hasTotal {
		v := round2(totalSum)
		res.TotalEnergyKWh = &v
	}
	return res, nil
}

func (s *Service) ListDevices(ctx context.Context, userID int64) (DeviceListResponse, error) {
	devices, err := s.store.ListDevices(ctx, userID)
	if err != nil {
		return DeviceListResponse{}, httpx.Internal("查询设备列表失败", err)
	}
	out := make([]DeviceView, 0, len(devices))
	for _, d := range devices {
		out = append(out, toDeviceView(d))
	}
	return DeviceListResponse{Devices: out}, nil
}

func (s *Service) GetDeviceDetail(ctx context.Context, userID int64, did string) (DeviceDetailResponse, error) {
	d, err := s.store.GetDevice(ctx, userID, did)
	if err != nil {
		return DeviceDetailResponse{}, httpx.Internal("查询设备详情失败", err)
	}
	if d == nil {
		return DeviceDetailResponse{}, httpx.NotFound("设备不存在")
	}
	props := append([]DevicePropertyValue(nil), d.LatestProperties...)
	markPollingFlags(props, d.PollMetrics)
	return DeviceDetailResponse{
		Device:           toDeviceView(*d),
		Properties:       nonNilProps(props),
		PollMetrics:      nonNilPollMetrics(d.PollMetrics),
		AvailableMetrics: buildAvailableMetrics(*d),
	}, nil
}

func (s *Service) UpdateDevicePollMetrics(ctx context.Context, userID int64, did string, req UpdatePollMetricsRequest) (DeviceDetailResponse, error) {
	d, err := s.store.GetDevice(ctx, userID, did)
	if err != nil {
		return DeviceDetailResponse{}, httpx.Internal("查询设备失败", err)
	}
	if d == nil {
		return DeviceDetailResponse{}, httpx.NotFound("设备不存在")
	}
	if len(req.Metrics) > 20 {
		return DeviceDetailResponse{}, httpx.BadRequest("单设备最多同时采集 20 项指标")
	}
	cleaned := make([]PollMetricConfig, 0, len(req.Metrics))
	seen := make(map[string]bool)
	for _, m := range req.Metrics {
		m.MetricKey = strings.TrimSpace(m.MetricKey)
		if m.MetricKey == "" || m.SIID <= 0 || m.PIID <= 0 || seen[m.MetricKey] {
			continue
		}
		if m.Scale == 0 {
			m.Scale = 1
		}
		if m.Kind != "counter" {
			m.Kind = "gauge"
		}
		seen[m.MetricKey] = true
		cleaned = append(cleaned, m)
	}
	if err := s.store.UpdateDevicePollMetrics(ctx, userID, did, cleaned); err != nil {
		return DeviceDetailResponse{}, httpx.Internal("更新采集指标失败", err)
	}
	return s.GetDeviceDetail(ctx, userID, did)
}

func (s *Service) GetDeviceSeries(ctx context.Context, userID int64, did, metricKey, granularity, startStr, endStr, userTZ string) (SeriesResponse, error) {
	d, err := s.store.GetDevice(ctx, userID, did)
	if err != nil {
		return SeriesResponse{}, httpx.Internal("查询设备失败", err)
	}
	if d == nil {
		return SeriesResponse{}, httpx.NotFound("设备不存在")
	}
	metricKey = strings.TrimSpace(metricKey)
	if metricKey == "" {
		if supportsEnergy(*d) {
			metricKey = MetricEnergyKWh
		} else if len(d.PollMetrics) > 0 {
			metricKey = d.PollMetrics[0].MetricKey
		} else {
			metricKey = MetricElectricPowerW
		}
	}

	loc := loadTZ(userTZ)
	now := s.now().In(loc)
	end := now
	if endStr != "" {
		if parsed, ok := parseQueryTime(endStr, loc, true); ok {
			end = parsed
		}
	}
	var start time.Time
	allHistory := strings.EqualFold(strings.TrimSpace(startStr), "all")
	if allHistory {
		start = time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)
	} else if startStr != "" {
		if parsed, ok := parseQueryTime(startStr, loc, false); ok {
			start = parsed
		}
	}
	if start.IsZero() {
		switch granularity {
		case "month":
			start = time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)
			allHistory = true
		case "day":
			start = end.AddDate(0, 0, -30)
		default:
			start = end.Add(-24 * time.Hour)
		}
	}

	label, unit, kind := describeMetric(*d, metricKey)
	span := end.Sub(start)

	if granularity == "" || granularity == "auto" {
		if kind == "counter" {
			switch {
			case span > 180*24*time.Hour:
				granularity = "month"
			case span > 3*24*time.Hour:
				granularity = "day"
			default:
				granularity = "hour"
			}
		} else {
			switch {
			case span <= 7*24*time.Hour:
				granularity = "raw"
			case span <= 90*24*time.Hour:
				granularity = "hour"
			default:
				granularity = "day"
			}
		}
	}

	resp := SeriesResponse{
		DID:         did,
		MetricKey:   metricKey,
		Label:       label,
		Unit:        unit,
		Kind:        kind,
		Granularity: granularity,
		Start:       start.UTC(),
		End:         end.UTC(),
		Points:      []SeriesPoint{},
	}

	if granularity == "raw" {
		sampleKey := metricKey
		if metricKey == MetricEnergyKWh {
			sampleKey = MetricEnergyPulseKWh
		}
		samples, err := s.store.ListMetricSamples(ctx, userID, did, sampleKey, start.UTC(), end.UTC())
		if err != nil {
			return SeriesResponse{}, httpx.Internal("查询原始采样点失败", err)
		}
		if len(samples) > 0 {
			vals := make([]float64, 0, len(samples))
			pts := make([]SeriesPoint, 0, len(samples))
			for _, sm := range samples {
				v := sm.ValueNum
				vals = append(vals, v)
				pts = append(pts, SeriesPoint{
					Timestamp:   sm.SampledAt,
					Value:       &v,
					SampleCount: 1,
					Source:      sm.Source,
				})
			}
			resp.Points = downsampleRawPoints(pts, 720)
			resp.Summary = summarizeValues(vals, kind)
			return resp, nil
		}
		// Fallback to hourly rollups when raw samples have been archived or not yet present.
		granularity = "hour"
		resp.Granularity = "hour"
	}

	if granularity == "hour" {
		rollups, err := s.store.ListMetricRollups(ctx, userID, did, metricKey, "hour", start.UTC(), end.UTC())
		if err != nil {
			return SeriesResponse{}, httpx.Internal("查询小时归档数据失败", err)
		}
		// Supplement in-progress recent hours from raw samples (especially current unfinished hour).
		sampleKey := metricKey
		if metricKey == MetricEnergyKWh {
			sampleKey = MetricEnergyPulseKWh
		}
		rawRecent, _ := s.store.ListMetricSamples(ctx, userID, did, sampleKey, start.UTC(), end.UTC())
		merged := mergeHourlyRollupsWithRaw(rollups, rawRecent, kind)
		resp.Points = merged
		resp.Summary = summarizeSeriesPoints(merged, kind)
		return resp, nil
	}

	// Day or Month granularity: read directly from rollups (and if empty for gauge metrics, aggregate hourly rollups).
	var rollups []RollupRecord
	if allHistory {
		rollups, err = s.store.ListAllMetricRollups(ctx, userID, did, metricKey, granularity)
	} else {
		rollups, err = s.store.ListMetricRollups(ctx, userID, did, metricKey, granularity, start.UTC(), end.UTC())
	}
	if err != nil {
		return SeriesResponse{}, httpx.Internal("查询归档统计失败", err)
	}
	if len(rollups) == 0 && (granularity == "day" || granularity == "month") {
		hourly, _ := s.store.ListMetricRollups(ctx, userID, did, metricKey, "hour", start.UTC(), end.UTC())
		if len(hourly) == 0 {
			sampleKey := metricKey
			if metricKey == MetricEnergyKWh {
				sampleKey = MetricEnergyPulseKWh
			}
			if rawRecent, rErr := s.store.ListMetricSamples(ctx, userID, did, sampleKey, start.UTC(), end.UTC()); rErr == nil && len(rawRecent) > 0 {
				mergedHourly := mergeHourlyRollupsWithRaw(nil, rawRecent, kind)
				hourly = make([]RollupRecord, 0, len(mergedHourly))
				for _, mp := range mergedHourly {
					hourly = append(hourly, RollupRecord{
						BucketAt:    mp.Timestamp,
						SumVal:      mp.Sum,
						AvgVal:      mp.Avg,
						MinVal:      mp.Min,
						MaxVal:      mp.Max,
						P95Val:      mp.P95,
						SampleCount: mp.SampleCount,
						Source:      mp.Source,
					})
				}
			}
		}
		if len(hourly) > 0 {
			pts := aggregateRollupsToBucket(hourly, granularity, loc, kind)
			resp.Points = pts
			resp.Summary = summarizeSeriesPoints(pts, kind)
			return resp, nil
		}
	}

	pts := make([]SeriesPoint, 0, len(rollups))
	for _, rl := range rollups {
		val := rl.AvgVal
		if kind == "counter" {
			val = rl.SumVal
		}
		pts = append(pts, SeriesPoint{
			Timestamp:   rl.BucketAt,
			Value:       val,
			Sum:         rl.SumVal,
			Avg:         rl.AvgVal,
			Min:         rl.MinVal,
			Max:         rl.MaxVal,
			P95:         rl.P95Val,
			SampleCount: rl.SampleCount,
			Source:      rl.Source,
		})
	}
	if len(pts) > 0 && allHistory {
		resp.Start = pts[0].Timestamp
		resp.End = pts[len(pts)-1].Timestamp
	}
	resp.Points = pts
	resp.Summary = summarizeSeriesPoints(pts, kind)
	return resp, nil
}

func (s *Service) GetDeviceHeatmap(ctx context.Context, userID int64, did, metricKey string, year int, userTZ string) (HeatmapResponse, error) {
	d, err := s.store.GetDevice(ctx, userID, did)
	if err != nil {
		return HeatmapResponse{}, httpx.Internal("查询设备失败", err)
	}
	if d == nil {
		return HeatmapResponse{}, httpx.NotFound("设备不存在")
	}
	if metricKey == "" {
		metricKey = MetricEnergyKWh
	}
	_, unit, _ := describeMetric(*d, metricKey)
	loc := loadTZ(userTZ)

	allDays, err := s.store.ListAllMetricRollups(ctx, userID, did, metricKey, "day")
	if err != nil {
		return HeatmapResponse{}, httpx.Internal("查询年度热力图失败", err)
	}

	yearSet := make(map[int]bool)
	byDate := make(map[string]float64, len(allDays))
	for _, rl := range allDays {
		bt := rl.BucketAt.In(loc)
		yearSet[bt.Year()] = true
		var val float64
		if rl.SumVal != nil {
			val = *rl.SumVal
		} else if rl.AvgVal != nil {
			val = *rl.AvgVal
		}
		dateKey := bt.Format("2006-01-02")
		byDate[dateKey] += val
	}

	nowLocal := s.now().In(loc)
	yearSet[nowLocal.Year()] = true
	years := make([]int, 0, len(yearSet))
	for y := range yearSet {
		years = append(years, y)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(years)))

	var startDate, endDate time.Time
	if year > 0 {
		startDate = time.Date(year, 1, 1, 0, 0, 0, 0, loc)
		endDate = time.Date(year, 12, 31, 0, 0, 0, 0, loc)
	} else {
		endDate = time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
		startDate = endDate.AddDate(0, 0, -364)
	}

	var maxVal, total float64
	rawDays := make([]HeatmapDay, 0, 366)
	for cur := startDate; !cur.After(endDate); cur = cur.AddDate(0, 0, 1) {
		ds := cur.Format("2006-01-02")
		v := round2(byDate[ds])
		if v > 0 {
			total += v
			if v > maxVal {
				maxVal = v
			}
			rawDays = append(rawDays, HeatmapDay{Date: ds, Value: v})
		}
	}
	for i := range rawDays {
		if maxVal > 0 {
			ratio := rawDays[i].Value / maxVal
			switch {
			case ratio >= 0.75:
				rawDays[i].Level = 4
			case ratio >= 0.50:
				rawDays[i].Level = 3
			case ratio >= 0.25:
				rawDays[i].Level = 2
			default:
				rawDays[i].Level = 1
			}
		}
	}
	return HeatmapResponse{
		DID:            did,
		MetricKey:      metricKey,
		Unit:           unit,
		Year:           year,
		StartDate:      startDate.Format("2006-01-02"),
		EndDate:        endDate.Format("2006-01-02"),
		AvailableYears: years,
		Total:          round2(total),
		MaxValue:       round2(maxVal),
		Days:           rawDays,
	}, nil
}

func (s *Service) GetConsumables(ctx context.Context, userID int64) (ConsumablesResponse, error) {
	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil {
		return ConsumablesResponse{}, httpx.Internal("查询耗材失败", err)
	}
	if acc == nil {
		return ConsumablesResponse{Items: []ConsumableItem{}}, nil
	}
	return ConsumablesResponse{Items: nonNilConsumables(acc.Consumables)}, nil
}

func (s *Service) ProxyDeviceIcon(ctx context.Context, userID int64, model string) ([]byte, string, error) {
	if s.rateLimiter != nil && !s.rateLimiter.Allow(fmt.Sprintf("icon:%d", userID), mijiaIconProxyMaxPerMin, time.Minute) {
		return nil, "", httpx.TooManyRequests("请求设备图标过于频繁，请稍后再试")
	}
	model = strings.TrimSpace(model)
	if model == "" || len(model) > 128 || strings.Contains(model, "/") || strings.Contains(model, "..") {
		return nil, "", httpx.BadRequest("无效的设备型号")
	}
	s.iconBytesMu.RLock()
	if hit, ok := s.iconBytesCache[model]; ok && time.Since(hit.fetchedAt) < 24*time.Hour {
		s.iconBytesMu.RUnlock()
		return hit.data, hit.contentType, nil
	}
	s.iconBytesMu.RUnlock()

	iconURL, _ := s.store.FindDeviceIconURLByModel(ctx, userID, model)
	if iconURL == "" {
		var err error
		iconURL, err = s.client.FetchProductIconURL(ctx, model)
		if err != nil || iconURL == "" {
			return nil, "", httpx.NotFound("未找到官方产品图标")
		}
	}
	data, ct, err := s.client.DownloadIcon(ctx, iconURL)
	if err != nil || len(data) == 0 {
		return nil, "", httpx.NotFound("拉取官方产品图标失败")
	}
	s.iconBytesMu.Lock()
	if len(s.iconBytesCache) >= mijiaIconBytesCacheLimit {
		now := s.now()
		for k, v := range s.iconBytesCache {
			if now.Sub(v.fetchedAt) >= 24*time.Hour {
				delete(s.iconBytesCache, k)
			}
		}
		if len(s.iconBytesCache) >= mijiaIconBytesCacheLimit {
			for k := range s.iconBytesCache {
				delete(s.iconBytesCache, k)
				break
			}
		}
	}
	s.iconBytesCache[model] = cachedIconBytes{data: data, contentType: ct, fetchedAt: s.now()}
	s.iconBytesMu.Unlock()
	return data, ct, nil
}

// --- Domain Helpers & Classification ---

func specHasRead(access []string) bool {
	for _, a := range access {
		if strings.EqualFold(a, "read") {
			return true
		}
	}
	return false
}

func isSensitiveSpecProperty(p MIoTSpecProperty) bool {
	text := strings.ToLower(p.PropType + " " + p.PropDesc + " " + p.ServiceType)
	for _, kw := range []string{"password", "passwd", "psk", "secret", "passkey", "wifi-key", "token"} {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

func isNumericFormat(format string) bool {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "float", "double", "int8", "int16", "int32", "int64", "uint8", "uint16", "uint32", "uint64":
		return true
	default:
		return false
	}
}

func inferDeviceCategory(model, specType string) string {
	all := strings.ToLower(model + " " + specType)
	switch {
	case strings.Contains(all, "plug") || strings.Contains(all, "outlet"):
		return "plug"
	case strings.Contains(all, "router") || strings.Contains(all, "miwifi"):
		return "router"
	case strings.Contains(all, "light") || strings.Contains(all, "lamp") || strings.Contains(all, "bulb"):
		return "light"
	case strings.Contains(all, "air-conditioner") || strings.Contains(all, "aircondition"):
		return "air_conditioner"
	case strings.Contains(all, "air-purifier") || strings.Contains(all, "airpurifier"):
		return "air_purifier"
	case strings.Contains(all, "humidifier"):
		return "humidifier"
	case strings.Contains(all, "vacuum") || strings.Contains(all, "sweeper"):
		return "vacuum"
	case strings.Contains(all, "sensor") || strings.Contains(all, "thermometer") || strings.Contains(all, "hygrometer"):
		return "sensor"
	case strings.Contains(all, "switch"):
		return "switch"
	case strings.Contains(all, "camera"):
		return "camera"
	case strings.Contains(all, "curtain"):
		return "curtain"
	case strings.Contains(all, "lock"):
		return "lock"
	case strings.Contains(all, "fan"):
		return "fan"
	case strings.Contains(all, "speaker") || strings.Contains(all, "wifispeaker"):
		return "speaker"
	default:
		return "unknown"
	}
}

func classifySpecMetric(model string, p MIoTSpecProperty) (metricKey, label, unit string, scale float64, kind string) {
	pt := strings.ToLower(p.PropType)
	unit = normalizeUnit(p.Unit)
	scale = 1
	kind = "gauge"
	label = p.PropDesc
	if label == "" {
		label = fmt.Sprintf("属性 %d.%d", p.SIID, p.PIID)
	}

	switch {
	case strings.Contains(pt, ":electric-power:"):
		return MetricElectricPowerW, "实时功率", "W", 1, "gauge"
	case strings.Contains(pt, ":power-consumption:"):
		s := 1.0
		if strings.Contains(strings.ToLower(model), "cuco.plug.v3") {
			s = 0.01
		}
		return MetricEnergyKWh, "用电量", "kWh", s, "counter"
	case strings.Contains(pt, ":temperature:"):
		return MetricTemperatureC, "温度", "℃", 1, "gauge"
	case strings.Contains(pt, ":download-speed:"):
		if unit == "" {
			unit = "B/s"
		}
		return MetricDownloadSpeedBps, "下载速率", unit, 1, "gauge"
	case strings.Contains(pt, ":upload-speed:"):
		if unit == "" {
			unit = "B/s"
		}
		return MetricUploadSpeedBps, "上传速率", unit, 1, "gauge"
	case strings.Contains(pt, ":connected-device-number:"):
		return MetricConnectedDevices, "在线终端数", "台", 1, "gauge"
	default:
		return fmt.Sprintf("prop_%d_%d", p.SIID, p.PIID), label, unit, 1, "gauge"
	}
}

func normalizeUnit(u string) string {
	switch strings.ToLower(strings.TrimSpace(u)) {
	case "watt":
		return "W"
	case "celsius":
		return "℃"
	case "percentage":
		return "%"
	case "minutes":
		return "min"
	case "seconds":
		return "s"
	default:
		return strings.TrimSpace(u)
	}
}

func isDefaultPollMetric(metricKey string) bool {
	switch metricKey {
	case MetricElectricPowerW, MetricTemperatureC, MetricDownloadSpeedBps, MetricUploadSpeedBps, MetricConnectedDevices:
		return true
	default:
		return false
	}
}

func markPollingFlags(props []DevicePropertyValue, polls []PollMetricConfig) {
	active := make(map[string]bool, len(polls))
	for _, pm := range polls {
		active[fmt.Sprintf("%d.%d", pm.SIID, pm.PIID)] = true
	}
	for i := range props {
		props[i].Polling = active[fmt.Sprintf("%d.%d", props[i].SIID, props[i].PIID)]
	}
}

type cloudEventSpec struct {
	propKey   string
	metricKey string
	scale     float64
}

func detectCloudEventSpecs(d DeviceRecord) []cloudEventSpec {
	var specs []cloudEventSpec
	for _, p := range d.LatestProperties {
		if p.Code != 0 {
			continue
		}
		pt := strings.ToLower(p.PropType)
		pk := fmt.Sprintf("%d.%d", p.SIID, p.PIID)
		switch {
		case strings.Contains(pt, ":electric-power:"):
			specs = append(specs, cloudEventSpec{propKey: pk, metricKey: MetricElectricPowerW, scale: 1})
		case strings.Contains(pt, ":power-consumption:"):
			scale := 1.0
			if strings.Contains(strings.ToLower(d.Model), "cuco.plug.v3") {
				scale = 0.01
			}
			specs = append(specs, cloudEventSpec{propKey: pk, metricKey: MetricEnergyPulseKWh, scale: scale})
		case strings.Contains(pt, ":temperature:"):
			specs = append(specs, cloudEventSpec{propKey: pk, metricKey: MetricTemperatureC, scale: 1})
		}
	}
	return specs
}

type cloudStatSpec struct {
	propKey        string
	metricKey      string
	scale          float64
	isRange        bool
	dayGranularity string // "day" for 11.1, "hour" for 11.2 on cuco.plug.v3
}

func detectCloudStatSpecs(d DeviceRecord) []cloudStatSpec {
	var specs []cloudStatSpec
	for _, p := range d.LatestProperties {
		if p.Code != 0 {
			continue
		}
		pt := strings.ToLower(p.PropType)
		pk := fmt.Sprintf("%d.%d", p.SIID, p.PIID)
		switch {
		case strings.Contains(pt, ":power-consumption:"):
			scale := 1.0
			if strings.Contains(strings.ToLower(d.Model), "cuco.plug.v3") {
				scale = 0.01
			}
			specs = append(specs, cloudStatSpec{
				propKey:        pk,
				metricKey:      MetricEnergyKWh,
				scale:          scale,
				isRange:        false,
				dayGranularity: "day",
			})
		case strings.Contains(pt, ":electric-power:"):
			specs = append(specs, cloudStatSpec{
				propKey:        pk,
				metricKey:      MetricElectricPowerW,
				scale:          1,
				isRange:        true,
				dayGranularity: "hour",
			})
		}
	}
	return specs
}

func cloudDataPointsToSamples(userID int64, did, metricKey string, scale float64, pts []CloudDataPoint) []SampleRecord {
	if scale == 0 {
		scale = 1
	}
	out := make([]SampleRecord, 0, len(pts))
	for _, p := range pts {
		if p.Time <= 0 || len(p.Values) == 0 {
			continue
		}
		out = append(out, SampleRecord{
			UserID:    userID,
			DID:       did,
			MetricKey: metricKey,
			SampledAt: time.Unix(p.Time, 0).UTC(),
			ValueNum:  p.Values[0] * scale,
			Source:    "cloud_event",
		})
	}
	return out
}

func cloudStatPointsToRollups(userID int64, did string, sp cloudStatSpec, granularity string, pts []CloudStatPoint) []RollupRecord {
	scale := sp.scale
	if scale == 0 {
		scale = 1
	}
	out := make([]RollupRecord, 0, len(pts))
	for _, p := range pts {
		if p.Time <= 0 || len(p.Values) == 0 {
			continue
		}
		bt := time.Unix(p.Time, 0).UTC()
		if sp.isRange {
			minV := p.Values[0] * scale
			maxV := minV
			if len(p.Values) >= 2 {
				maxV = p.Values[1] * scale
			}
			out = append(out, RollupRecord{
				UserID:      userID,
				DID:         did,
				MetricKey:   sp.metricKey,
				Granularity: granularity,
				BucketAt:    bt,
				MinVal:      &minV,
				MaxVal:      &maxV,
				SampleCount: 1,
				Source:      "cloud_stat",
			})
		} else {
			sumV := p.Values[0] * scale
			out = append(out, RollupRecord{
				UserID:      userID,
				DID:         did,
				MetricKey:   sp.metricKey,
				Granularity: granularity,
				BucketAt:    bt,
				SumVal:      &sumV,
				SampleCount: 1,
				Source:      "cloud_stat",
			})
		}
	}
	return out
}

func supportsEnergy(d DeviceRecord) bool {
	if d.Category == "plug" {
		return true
	}
	for _, p := range d.LatestProperties {
		if p.Code == 0 && strings.Contains(strings.ToLower(p.PropType), ":power-consumption:") {
			return true
		}
	}
	return false
}

func supportsPower(d DeviceRecord) bool {
	for _, p := range d.LatestProperties {
		if p.Code == 0 && strings.Contains(strings.ToLower(p.PropType), ":electric-power:") {
			return true
		}
	}
	return false
}

func supportsTemperature(d DeviceRecord) bool {
	for _, p := range d.LatestProperties {
		if p.Code == 0 && strings.Contains(strings.ToLower(p.PropType), ":temperature:") {
			return true
		}
	}
	return false
}

func hasCloudMIoT(d DeviceRecord) bool {
	for _, p := range d.LatestProperties {
		if p.SIID > 1 && p.Code == 0 {
			return true
		}
	}
	return false
}

func extractDevicePowerW(d DeviceRecord) (float64, bool) {
	for _, p := range d.LatestProperties {
		if p.Code == 0 && p.MetricKey == MetricElectricPowerW {
			return anyFloat(p.Value)
		}
	}
	return 0, false
}

func extractDeviceTempC(d DeviceRecord) (float64, bool) {
	for _, p := range d.LatestProperties {
		if p.Code == 0 && p.MetricKey == MetricTemperatureC {
			return anyFloat(p.Value)
		}
	}
	return 0, false
}

func findPowerSwitchProperty(d DeviceRecord) *DevicePropertyValue {
	for i := range d.LatestProperties {
		p := &d.LatestProperties[i]
		if p.Code != 0 || p.SIID <= 1 {
			continue
		}
		st := strings.ToLower(p.ServiceType)
		pt := strings.ToLower(p.PropType)
		if !strings.Contains(pt, ":on:") {
			continue
		}
		if strings.Contains(st, "indicator") ||
			strings.Contains(st, "charging-protection") ||
			strings.Contains(st, "countdown") ||
			strings.Contains(st, "power-limit") ||
			strings.Contains(st, "ele-alert") ||
			strings.Contains(st, "guest-wifi") ||
			strings.Contains(st, ":wifi:") {
			continue
		}
		return p
	}
	return nil
}

func extractDevicePoweredOn(d DeviceRecord) *bool {
	p := findPowerSwitchProperty(d)
	if p == nil {
		return nil
	}
	if b, ok := p.Value.(bool); ok {
		v := b
		return &v
	}
	return nil
}

func toDeviceView(d DeviceRecord) DeviceView {
	summary := make([]DeviceSummaryMetric, 0, 4)
	for _, p := range d.LatestProperties {
		if p.Code != 0 || !p.Numeric {
			continue
		}
		v, ok := anyFloat(p.Value)
		if !ok {
			continue
		}
		switch p.MetricKey {
		case MetricElectricPowerW:
			summary = append(summary, DeviceSummaryMetric{Key: p.MetricKey, Label: "实时功率", Value: round2(v), Unit: "W"})
		case MetricTemperatureC:
			summary = append(summary, DeviceSummaryMetric{Key: p.MetricKey, Label: "温度", Value: round2(v), Unit: "℃"})
		case MetricDownloadSpeedBps:
			summary = append(summary, DeviceSummaryMetric{Key: p.MetricKey, Label: "下载速率", Value: round2(v), Unit: p.Unit})
		case MetricConnectedDevices:
			summary = append(summary, DeviceSummaryMetric{Key: p.MetricKey, Label: "在线终端", Value: v, Unit: "台"})
		}
	}
	iconPath := ""
	if d.Model != "" {
		iconPath = "/api/v1/" + ModuleID + "/icon/" + d.Model
	}
	return DeviceView{
		DID:             d.DID,
		Name:            d.Name,
		Model:           d.Model,
		SpecType:        d.SpecType,
		Category:        d.Category,
		HasIcon:         d.IconURL != "",
		IconAPIPath:     iconPath,
		HomeName:        d.HomeName,
		RoomName:        d.RoomName,
		IsOnline:        d.IsOnline,
		IsPoweredOn:     extractDevicePoweredOn(d),
		RSSI:            d.RSSI,
		FirmwareVersion: d.FirmwareVersion,
		LocalIP:         d.LocalIP,
		SSID:            d.SSID,
		SupportsEnergy:  supportsEnergy(d),
		SupportsPower:   supportsPower(d),
		HasCloudMIoT:    hasCloudMIoT(d),
		SummaryMetrics:  summary,
		LastSeenAt:      d.LastSeenAt,
		UpdatedAt:       d.UpdatedAt,
	}
}

func buildAvailableMetrics(d DeviceRecord) []AvailableMetric {
	out := make([]AvailableMetric, 0, 6)
	seen := make(map[string]bool)
	if supportsEnergy(d) {
		out = append(out, AvailableMetric{
			MetricKey:     MetricEnergyKWh,
			Label:         "用电量",
			Unit:          "kWh",
			Kind:          "counter",
			Granularities: []string{"hour", "day", "month"},
		})
		seen[MetricEnergyKWh] = true
	}
	if supportsPower(d) {
		out = append(out, AvailableMetric{
			MetricKey:     MetricElectricPowerW,
			Label:         "实时功率",
			Unit:          "W",
			Kind:          "gauge",
			Granularities: []string{"raw", "hour", "day", "month"},
		})
		seen[MetricElectricPowerW] = true
	}
	if supportsTemperature(d) {
		out = append(out, AvailableMetric{
			MetricKey:     MetricTemperatureC,
			Label:         "设备温度",
			Unit:          "℃",
			Kind:          "gauge",
			Granularities: []string{"raw", "hour", "day"},
		})
		seen[MetricTemperatureC] = true
	}
	for _, pm := range d.PollMetrics {
		if seen[pm.MetricKey] {
			continue
		}
		seen[pm.MetricKey] = true
		out = append(out, AvailableMetric{
			MetricKey:     pm.MetricKey,
			Label:         pm.Label,
			Unit:          pm.Unit,
			Kind:          pm.Kind,
			Granularities: []string{"raw", "hour", "day"},
		})
	}
	return out
}

func describeMetric(d DeviceRecord, metricKey string) (label, unit, kind string) {
	switch metricKey {
	case MetricEnergyKWh, MetricEnergyPulseKWh:
		return "用电量", "kWh", "counter"
	case MetricElectricPowerW:
		return "实时功率", "W", "gauge"
	case MetricTemperatureC:
		return "设备温度", "℃", "gauge"
	case MetricDownloadSpeedBps:
		return "下载速率", "B/s", "gauge"
	case MetricUploadSpeedBps:
		return "上传速率", "B/s", "gauge"
	case MetricConnectedDevices:
		return "在线终端数", "台", "gauge"
	}
	for _, pm := range d.PollMetrics {
		if pm.MetricKey == metricKey {
			return pm.Label, pm.Unit, pm.Kind
		}
	}
	for _, p := range d.LatestProperties {
		if p.MetricKey == metricKey {
			return p.PropDesc, p.Unit, "gauge"
		}
	}
	return metricKey, "", "gauge"
}

// --- Statistics & Time-Series Helpers ---

func loadTZ(tz string) *time.Location {
	if strings.TrimSpace(tz) != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

func sameDate(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day()
}

func parseQueryTime(raw string, loc *time.Location, endOfDay bool) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if endOfDay {
			return t.Add(24*time.Hour - time.Second), true
		}
		return t, true
	}
	return time.Time{}, false
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func badGateway(msg string, err error) *httpx.AppError {
	return &httpx.AppError{
		Status:  http.StatusBadGateway,
		Code:    "bad_gateway",
		Message: msg + "：" + err.Error(),
		Err:     err,
	}
}

func percentileCont(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	idx := p * float64(n-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	frac := idx - float64(lo)
	return sorted[lo] + frac*(sorted[hi]-sorted[lo])
}

func summarizeValues(vals []float64, kind string) SeriesSummary {
	if len(vals) == 0 {
		return SeriesSummary{}
	}
	sorted := append([]float64(nil), vals...)
	sort.Float64s(sorted)
	sum := 0.0
	for _, v := range sorted {
		sum += v
	}
	avg := round2(sum / float64(len(sorted)))
	minV := round2(sorted[0])
	maxV := round2(sorted[len(sorted)-1])
	p95 := round2(percentileCont(sorted, 0.95))
	out := SeriesSummary{
		Avg:        &avg,
		Min:        &minV,
		Max:        &maxV,
		P95:        &p95,
		PointCount: len(sorted),
	}
	if kind == "counter" {
		tot := round2(sum)
		out.Total = &tot
	}
	return out
}

func summarizeSeriesPoints(pts []SeriesPoint, kind string) SeriesSummary {
	if len(pts) == 0 {
		return SeriesSummary{}
	}
	var sumTotal, weightedSum, minV, maxV float64
	var weightTotal int
	var hasMin, hasMax, hasTotal bool
	p95Vals := make([]float64, 0, len(pts))

	for _, pt := range pts {
		if pt.Sum != nil {
			sumTotal += *pt.Sum
			hasTotal = true
		}
		if pt.Avg != nil {
			w := pt.SampleCount
			if w <= 0 {
				w = 1
			}
			weightedSum += *pt.Avg * float64(w)
			weightTotal += w
		}
		if pt.Min != nil {
			if !hasMin || *pt.Min < minV {
				minV = *pt.Min
				hasMin = true
			}
		}
		if pt.Max != nil {
			if !hasMax || *pt.Max > maxV {
				maxV = *pt.Max
				hasMax = true
			}
		}
		if pt.P95 != nil {
			p95Vals = append(p95Vals, *pt.P95)
		}
	}

	out := SeriesSummary{PointCount: len(pts)}
	if kind == "counter" && hasTotal {
		t := round2(sumTotal)
		out.Total = &t
	}
	if weightTotal > 0 {
		a := round2(weightedSum / float64(weightTotal))
		out.Avg = &a
	}
	if hasMin {
		m := round2(minV)
		out.Min = &m
	}
	if hasMax {
		m := round2(maxV)
		out.Max = &m
	}
	if len(p95Vals) > 0 {
		sort.Float64s(p95Vals)
		p := round2(p95Vals[len(p95Vals)-1])
		out.P95 = &p
	}
	return out
}

func mergeHourlyRollupsWithRaw(rollups []RollupRecord, raw []SampleRecord, kind string) []SeriesPoint {
	byHour := make(map[int64]SeriesPoint, len(rollups)+24)
	for _, rl := range rollups {
		h := rl.BucketAt.UTC().Truncate(time.Hour)
		val := rl.AvgVal
		if kind == "counter" {
			val = rl.SumVal
		}
		byHour[h.Unix()] = SeriesPoint{
			Timestamp:   h,
			Value:       val,
			Sum:         rl.SumVal,
			Avg:         rl.AvgVal,
			Min:         rl.MinVal,
			Max:         rl.MaxVal,
			P95:         rl.P95Val,
			SampleCount: rl.SampleCount,
			Source:      rl.Source,
		}
	}

	// Group raw samples by UTC hour; raw samples give richer avg+p95 than cloud_stat [min,max] alone.
	rawByHour := make(map[int64][]float64)
	for _, sm := range raw {
		h := sm.SampledAt.UTC().Truncate(time.Hour).Unix()
		rawByHour[h] = append(rawByHour[h], sm.ValueNum)
	}
	for ts, vals := range rawByHour {
		sort.Float64s(vals)
		sum := 0.0
		for _, v := range vals {
			sum += v
		}
		avg := round2(sum / float64(len(vals)))
		minV := round2(vals[0])
		maxV := round2(vals[len(vals)-1])
		p95 := round2(percentileCont(vals, 0.95))
		sumR := round2(sum)

		existing, exists := byHour[ts]
		if exists && existing.Source == "cloud_stat" && existing.Min != nil && *existing.Min < minV {
			minV = *existing.Min
		}
		if exists && existing.Source == "cloud_stat" && existing.Max != nil && *existing.Max > maxV {
			maxV = *existing.Max
		}
		val := &avg
		if kind == "counter" {
			val = &sumR
		}
		byHour[ts] = SeriesPoint{
			Timestamp:   time.Unix(ts, 0).UTC(),
			Value:       val,
			Sum:         &sumR,
			Avg:         &avg,
			Min:         &minV,
			Max:         &maxV,
			P95:         &p95,
			SampleCount: len(vals),
			Source:      "rollup",
		}
	}

	out := make([]SeriesPoint, 0, len(byHour))
	for _, pt := range byHour {
		out = append(out, pt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	return out
}

func aggregateRollupsToBucket(hourly []RollupRecord, granularity string, loc *time.Location, kind string) []SeriesPoint {
	type accBucket struct {
		ts          time.Time
		sum         float64
		weightedSum float64
		weight      int
		minV        float64
		maxV        float64
		p95Max      float64
		hasSum      bool
		hasMin      bool
		hasMax      bool
		hasP95      bool
	}
	buckets := make(map[string]*accBucket)
	for _, rl := range hourly {
		local := rl.BucketAt.In(loc)
		var bt time.Time
		if granularity == "month" {
			bt = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
		} else {
			bt = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		}
		k := bt.Format("2006-01-02")
		b, ok := buckets[k]
		if !ok {
			b = &accBucket{ts: bt.UTC()}
			buckets[k] = b
		}
		if rl.SumVal != nil {
			b.sum += *rl.SumVal
			b.hasSum = true
		}
		if rl.AvgVal != nil {
			w := rl.SampleCount
			if w <= 0 {
				w = 1
			}
			b.weightedSum += *rl.AvgVal * float64(w)
			b.weight += w
		}
		if rl.MinVal != nil && (!b.hasMin || *rl.MinVal < b.minV) {
			b.minV = *rl.MinVal
			b.hasMin = true
		}
		if rl.MaxVal != nil && (!b.hasMax || *rl.MaxVal > b.maxV) {
			b.maxV = *rl.MaxVal
			b.hasMax = true
		}
		if rl.P95Val != nil && (!b.hasP95 || *rl.P95Val > b.p95Max) {
			b.p95Max = *rl.P95Val
			b.hasP95 = true
		}
	}
	out := make([]SeriesPoint, 0, len(buckets))
	for _, b := range buckets {
		pt := SeriesPoint{
			Timestamp:   b.ts,
			SampleCount: b.weight,
			Source:      "rollup",
		}
		if b.hasSum {
			v := round2(b.sum)
			pt.Sum = &v
		}
		if b.weight > 0 {
			v := round2(b.weightedSum / float64(b.weight))
			pt.Avg = &v
		}
		if b.hasMin {
			v := round2(b.minV)
			pt.Min = &v
		}
		if b.hasMax {
			v := round2(b.maxV)
			pt.Max = &v
		}
		if b.hasP95 {
			v := round2(b.p95Max)
			pt.P95 = &v
		}
		if kind == "counter" {
			pt.Value = pt.Sum
		} else {
			pt.Value = pt.Avg
		}
		out = append(out, pt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	return out
}

// downsampleRawPoints reduces dense raw event streams while strictly preserving
// time-gap boundaries, zero-value transitions, and per-bucket min/max extrema so
// idle 0 W stretches and spikes are never dropped.
func downsampleRawPoints(pts []SeriesPoint, maxPoints int) []SeriesPoint {
	n := len(pts)
	if n <= maxPoints || maxPoints <= 4 {
		return pts
	}
	keep := make([]bool, n)
	keep[0] = true
	keep[n-1] = true

	valOf := func(i int) (float64, bool) {
		if pts[i].Value != nil {
			return *pts[i].Value, true
		}
		return 0, false
	}

	// Preserve boundaries of time gaps (>= 10 min) and transitions into/out of 0.
	const gapThreshold = 10 * time.Minute
	for i := 1; i < n; i++ {
		if pts[i].Timestamp.Sub(pts[i-1].Timestamp) >= gapThreshold {
			keep[i-1] = true
			keep[i] = true
		}
		vPrev, okPrev := valOf(i - 1)
		vCur, okCur := valOf(i)
		if okPrev && okCur && ((vPrev == 0) != (vCur == 0)) {
			keep[i-1] = true
			keep[i] = true
		}
	}

	// Fill remaining budget with bucket min/max extrema in chronological order.
	keptCount := 0
	for _, k := range keep {
		if k {
			keptCount++
		}
	}
	budget := maxPoints - keptCount
	if budget > 2 {
		buckets := budget / 2
		if buckets < 1 {
			buckets = 1
		}
		for b := 0; b < buckets; b++ {
			lo := (b * n) / buckets
			hi := ((b + 1) * n) / buckets
			if hi <= lo {
				continue
			}
			minIdx, maxIdx := lo, lo
			minV, _ := valOf(lo)
			maxV := minV
			for i := lo + 1; i < hi; i++ {
				if v, ok := valOf(i); ok {
					if v < minV {
						minV = v
						minIdx = i
					}
					if v > maxV {
						maxV = v
						maxIdx = i
					}
				}
			}
			keep[minIdx] = true
			keep[maxIdx] = true
		}
	}

	out := make([]SeriesPoint, 0, minInt(n, maxPoints))
	for i := 0; i < n; i++ {
		if keep[i] {
			out = append(out, pts[i])
		}
	}
	return out
}
