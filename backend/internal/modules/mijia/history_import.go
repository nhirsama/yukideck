package mijia

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"yukideck/internal/core/httpx"
)

const (
	historyMaxPagesPerMetric = 100
	historyPageLimit         = 300
	historyPagePaceDelay     = 300 * time.Millisecond
)

func (s *Service) GetHistoryImportStatus(userID int64) HistoryImportStatus {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	if st, ok := s.importStates[userID]; ok {
		return *st
	}
	return HistoryImportStatus{Stage: "idle"}
}

func (s *Service) StartHistoryImport(ctx context.Context, userID int64) (HistoryImportStatus, error) {
	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil {
		return HistoryImportStatus{}, httpx.Internal("查询账号状态失败", err)
	}
	if acc == nil || acc.CredentialsEnc == "" || acc.Status == "disconnected" {
		return HistoryImportStatus{}, httpx.BadRequest("请先扫码绑定小米账号")
	}
	if acc.Status == "auth_error" {
		return HistoryImportStatus{}, httpx.BadRequest("小米账号登录已过期，请先重新扫码登录")
	}

	s.importMu.Lock()
	if cur, ok := s.importStates[userID]; ok && cur.Running {
		cp := *cur
		s.importMu.Unlock()
		return cp, nil
	}
	now := s.now()
	st := &HistoryImportStatus{
		Running:     true,
		Stage:       "devices",
		ProgressPct: 2,
		Message:     "正在同步设备目录…",
		StartedAt:   &now,
	}
	s.importStates[userID] = st
	cp := *st
	s.importMu.Unlock()

	go s.runHistoryImport(userID)
	return cp, nil
}

func (s *Service) updateImportState(userID int64, fn func(st *HistoryImportStatus)) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	st, ok := s.importStates[userID]
	if !ok {
		return
	}
	fn(st)
}

func (s *Service) runHistoryImport(userID int64) {
	unlock := s.lockUser(userID)
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	fail := func(msg string) {
		now := s.now()
		s.updateImportState(userID, func(st *HistoryImportStatus) {
			st.Running = false
			st.Stage = "failed"
			st.Error = msg
			st.Message = "历史数据同步失败"
			st.FinishedAt = &now
		})
	}

	acc, err := s.store.GetAccount(ctx, userID)
	if err != nil || acc == nil || acc.CredentialsEnc == "" {
		fail("未找到已绑定的小米账号")
		return
	}

	if _, err := s.syncDeviceCatalogLocked(ctx, acc); err != nil {
		fail("同步设备目录失败：" + err.Error())
		return
	}

	devices, err := s.store.ListDevices(ctx, userID)
	if err != nil {
		fail("读取设备列表失败：" + err.Error())
		return
	}

	// Pre-compute weighted task plan so progress advances smoothly on every fetched page.
	type statTask struct {
		device DeviceRecord
		spec   cloudStatSpec
	}
	type eventTask struct {
		device DeviceRecord
		spec   cloudEventSpec
	}
	var statTasks []statTask
	var eventTasks []eventTask
	for _, d := range devices {
		for _, sp := range detectCloudStatSpecs(d) {
			statTasks = append(statTasks, statTask{device: d, spec: sp})
		}
		for _, es := range detectCloudEventSpecs(d) {
			eventTasks = append(eventTasks, eventTask{device: d, spec: es})
		}
	}

	const (
		weightMonthPass = 1.0
		weightDayPass   = 4.0
		weightEventPass = 3.0
		basePct         = 8.0
		workSpanPct     = 86.0 // 8% -> 94%
	)
	totalWeight := float64(len(statTasks))*(weightMonthPass+weightDayPass) + float64(len(eventTasks))*weightEventPass
	if totalWeight <= 0 {
		totalWeight = 1
	}
	completedWeight := 0.0

	setWorkProgress := func(stage, deviceName string, partialWeight float64, rollupsCount, samplesCount, pages int, msg string) {
		frac := (completedWeight + partialWeight) / totalWeight
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		pct := int(math.Round(basePct + frac*workSpanPct))
		s.updateImportState(userID, func(st *HistoryImportStatus) {
			st.Stage = stage
			st.CurrentDevice = deviceName
			if pct > st.ProgressPct {
				st.ProgressPct = minInt(94, pct)
			}
			st.RollupsImported = rollupsCount
			st.SamplesImported = samplesCount
			st.PagesFetched = pages
			st.Message = msg
		})
	}

	var earliestUnix int64
	deviceEarliest := make(map[string]int64)
	recordEarliest := func(did string, ts int64) {
		if ts <= 0 {
			return
		}
		if cur, ok := deviceEarliest[did]; !ok || ts < cur {
			deviceEarliest[did] = ts
		}
		if earliestUnix == 0 || ts < earliestUnix {
			earliestUnix = ts
			dateStr := time.Unix(ts, 0).UTC().Format("2006-01-02")
			s.updateImportState(userID, func(st *HistoryImportStatus) {
				st.EarliestDate = dateStr
			})
		}
	}

	nowUnix := s.now().UTC().Unix()
	totalRollups := 0
	totalSamples := 0
	totalPages := 0

	setWorkProgress("statistics", "", 0, 0, 0, 0, "正在回溯云端历史统计…")

	// Stage 1: Paginate backward on /v2/user/statistics without artificial year limits.
	// Run stat_month_v3 first so we discover each device's actual earliest timestamp for accurate day-pass progress.
	for _, task := range statTasks {
		d := task.device
		sp := task.spec
		for _, pass := range []struct {
			dataType    string
			granularity string
			weight      float64
		}{
			{"stat_month_v3", "month", weightMonthPass},
			{"stat_day_v3", sp.dayGranularity, weightDayPass},
		} {
			cursorEnd := nowUnix
			for page := 0; page < historyMaxPagesPerMetric; page++ {
				var pts []CloudStatPoint
				err := s.withAuth(ctx, acc, func(creds StoredCredentials) error {
					var gErr error
					pts, gErr = s.client.GetUserStatistics(ctx, acc.Country, creds, d.DID, pass.dataType, sp.propKey, 1, cursorEnd, historyPageLimit)
					return gErr
				})
				if err != nil {
					if errors.Is(err, ErrSessionExpired) {
						fail("小米会话已过期，请重新扫码登录")
						return
					}
					if errors.Is(err, ErrRateLimited) {
						retryIn := s.recordRateLimit(userID, err)
						msg := s.formatCloudRateLimitError(retryIn)
						acc.Status = "error"
						acc.LastError = msg
						_, _ = s.store.UpsertAccount(ctx, *acc)
						s.logger.Warn("mijia history import statistics rate limited; backing off", "user_id", userID, "did", d.DID, "data_type", pass.dataType, "retry_in", retryIn.Round(time.Second), "err", err)
						fail(msg)
						return
					}
					s.logger.Warn("mijia history import statistics page failed", "user_id", userID, "did", d.DID, "data_type", pass.dataType, "err", err)
					break
				}
				totalPages++
				if len(pts) == 0 {
					break
				}
				rollups := cloudStatPointsToRollups(userID, d.DID, sp, pass.granularity, pts)
				if len(rollups) > 0 {
					if err := s.store.UpsertMetricRollups(ctx, rollups); err != nil {
						fail("写入历史归档失败：" + err.Error())
						return
					}
					totalRollups += len(rollups)
				}

				oldest := oldestStatTime(pts)
				recordEarliest(d.DID, oldest)

				// Compute real time-span progress using earliest known timestamp from stat_month_v3.
				passFrac := 1.0 - 1.0/(1.0+0.4*float64(page+1))
				if targetStart := deviceEarliest[d.DID]; targetStart > 0 && nowUnix > targetStart && oldest > 0 {
					spanFrac := float64(nowUnix-oldest) / float64(nowUnix-targetStart)
					if spanFrac > passFrac {
						passFrac = spanFrac
					}
				}
				if passFrac > 0.96 {
					passFrac = 0.96
				}
				reachedStr := ""
				if oldest > 0 {
					reachedStr = "（已回溯至 " + time.Unix(oldest, 0).UTC().Format("2006-01-02") + "）"
				}
				setWorkProgress(
					"statistics",
					d.Name,
					pass.weight*passFrac,
					totalRollups,
					totalSamples,
					totalPages,
					fmt.Sprintf("拉取 %s 统计第 %d 页%s", d.Name, page+1, reachedStr),
				)

				if len(pts) < historyPageLimit || oldest <= 1 || oldest >= cursorEnd {
					break
				}
				cursorEnd = oldest - 1
				sleepWithCtx(ctx, historyPagePaceDelay)
			}
			completedWeight += pass.weight
			setWorkProgress("statistics", d.Name, 0, totalRollups, totalSamples, totalPages, fmt.Sprintf("已完成 %s 统计阶段", d.Name))
		}
	}

	// Stage 2: Paginate backward on /user/get_user_device_data for all retained raw events.
	for _, task := range eventTasks {
		d := task.device
		es := task.spec
		cursorEnd := nowUnix
		for page := 0; page < historyMaxPagesPerMetric; page++ {
			var pts []CloudDataPoint
			err := s.withAuth(ctx, acc, func(creds StoredCredentials) error {
				var gErr error
				pts, gErr = s.client.GetUserDeviceData(ctx, acc.Country, creds, d.DID, es.propKey, 1, cursorEnd, historyPageLimit)
				return gErr
			})
			if err != nil {
				if errors.Is(err, ErrSessionExpired) {
					fail("小米会话已过期，请重新扫码登录")
					return
				}
				if errors.Is(err, ErrRateLimited) {
					retryIn := s.recordRateLimit(userID, err)
					msg := s.formatCloudRateLimitError(retryIn)
					acc.Status = "error"
					acc.LastError = msg
					_, _ = s.store.UpsertAccount(ctx, *acc)
					s.logger.Warn("mijia history import events rate limited; backing off", "user_id", userID, "did", d.DID, "prop", es.propKey, "retry_in", retryIn.Round(time.Second), "err", err)
					fail(msg)
					return
				}
				s.logger.Warn("mijia history import event page failed", "user_id", userID, "did", d.DID, "prop", es.propKey, "err", err)
				break
			}
			totalPages++
			if len(pts) == 0 {
				break
			}
			samples := cloudDataPointsToSamples(userID, d.DID, es.metricKey, es.scale, pts)
			if len(samples) > 0 {
				if err := s.store.UpsertMetricSamples(ctx, samples); err != nil {
					fail("写入原始事件样本失败：" + err.Error())
					return
				}
				totalSamples += len(samples)
			}

			oldest := oldestDataTime(pts)
			recordEarliest(d.DID, oldest)

			// Smooth real-time progress per page within this event stream pass.
			passFrac := 1.0 - 1.0/(1.0+0.35*float64(page+1))
			if passFrac > 0.96 {
				passFrac = 0.96
			}
			reachedStr := ""
			if oldest > 0 {
				reachedStr = "（已回溯至 " + time.Unix(oldest, 0).UTC().Format("2006-01-02") + "）"
			}
			setWorkProgress(
				"events",
				d.Name,
				weightEventPass*passFrac,
				totalRollups,
				totalSamples,
				totalPages,
				fmt.Sprintf("拉取 %s 事件第 %d 页%s", d.Name, page+1, reachedStr),
			)

			if len(pts) < historyPageLimit || oldest <= 1 || oldest >= cursorEnd {
				break
			}
			cursorEnd = oldest - 1
			sleepWithCtx(ctx, historyPagePaceDelay)
		}
		completedWeight += weightEventPass
		setWorkProgress("events", d.Name, 0, totalRollups, totalSamples, totalPages, fmt.Sprintf("已完成 %s 事件拉取", d.Name))
	}

	// Stage 3: Aggregate raw samples into permanent hourly rollups and prune > retention days.
	s.updateImportState(userID, func(st *HistoryImportStatus) {
		st.Stage = "rolling_up"
		if st.ProgressPct < 96 {
			st.ProgressPct = 96
		}
		st.Message = "正在按小时聚合归档…"
	})

	now := s.now().UTC()
	if err := s.store.RollupSamplesToHourly(ctx, userID, now.Truncate(time.Hour)); err != nil {
		fail("小时级归档聚合失败：" + err.Error())
		return
	}
	days := acc.RawRetentionDays
	if days < 7 {
		days = DefaultRawRetentionDays
	}
	_, _ = s.store.PruneOldSamples(ctx, userID, now.AddDate(0, 0, -days).Truncate(time.Hour))

	acc.HistoryImportedAt = &now
	acc.LastStatSyncAt = &now
	acc.LastEventSyncAt = &now
	acc.LastDeviceSyncAt = &now
	s.clearRateLimit(userID)
	acc.Status = "active"
	acc.LastError = ""
	_, _ = s.store.UpsertAccount(ctx, *acc)

	doneMsg := fmt.Sprintf("同步完成：统计 %d 条，事件 %d 条", totalRollups, totalSamples)
	if earliestUnix > 0 {
		doneMsg += fmt.Sprintf("（最早 %s）", time.Unix(earliestUnix, 0).UTC().Format("2006-01-02"))
	}
	s.updateImportState(userID, func(st *HistoryImportStatus) {
		st.Running = false
		st.Stage = "completed"
		st.ProgressPct = 100
		st.RollupsImported = totalRollups
		st.SamplesImported = totalSamples
		st.PagesFetched = totalPages
		st.Message = doneMsg
		st.FinishedAt = &now
	})
}

func oldestStatTime(pts []CloudStatPoint) int64 {
	var minT int64
	for _, p := range pts {
		if p.Time > 0 && (minT == 0 || p.Time < minT) {
			minT = p.Time
		}
	}
	return minT
}

func oldestDataTime(pts []CloudDataPoint) int64 {
	var minT int64
	for _, p := range pts {
		if p.Time > 0 && (minT == 0 || p.Time < minT) {
			minT = p.Time
		}
	}
	return minT
}

func sleepWithCtx(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
