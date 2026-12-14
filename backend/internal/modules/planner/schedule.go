package planner

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/6tail/lunar-go/calendar"
	"github.com/robfig/cron/v3"
)

const (
	CalendarSolar = "solar"
	CalendarLunar = "lunar"

	RepeatNone         = "none"
	RepeatDaily        = "daily"
	RepeatWeekly       = "weekly"
	RepeatMonthly      = "monthly"
	RepeatYearly       = "yearly"
	RepeatIntervalDays = "interval_days"
	RepeatCron         = "cron"

	StatusPending = "pending"
	StatusDone    = "done"

	EventReminder = "reminder"
	EventOverdue  = "overdue"
	EventPause    = "pause"

	LogStatusOK       = "ok"
	LogStatusRetrying = "retrying"
	LogStatusFailed   = "failed"
	LogStatusSkipped  = "skipped"

	ReasonPartialChannelFailure = "partial_channel_failure"
	ReasonRetryScheduled        = "retry_scheduled"
	ReasonRetryExhausted        = "retry_exhausted"
	ReasonNoChannel             = "no_channel"
	ReasonMissedGraceWindow     = "missed_grace_window"
	ReasonPaused                = "paused"
	ReasonOverdueLimitReached   = "overdue_limit_reached"
	ReasonCycleSuperseded       = "cycle_superseded"

	DefaultOverdueMaxCount = 3
	MaxOverdueCount        = 10
)

func (o RemindOffset) Key() string {
	if o.Value <= 0 {
		return "0m"
	}
	switch o.Unit {
	case "day":
		return fmt.Sprintf("-%dd", o.Value)
	case "hour":
		return fmt.Sprintf("-%dh", o.Value)
	default:
		return fmt.Sprintf("-%dm", o.Value)
	}
}

func (o RemindOffset) Label() string {
	if o.Value <= 0 {
		return "准点"
	}
	switch o.Unit {
	case "day":
		return fmt.Sprintf("提前 %d 天", o.Value)
	case "hour":
		return fmt.Sprintf("提前 %d 小时", o.Value)
	default:
		return fmt.Sprintf("提前 %d 分钟", o.Value)
	}
}

type TriggerPoint struct {
	TriggerAt    time.Time
	TriggerKey   string
	TriggerLabel string
	EventType    string
	OverdueIndex int
	Offset       RemindOffset
}

const maxRemindOffsets = 10

var (
	// Standard 5-field cron only (descriptors like @every 1s are disallowed to prevent sub-minute push floods).
	cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	tzCache    sync.Map // map[string]*time.Location
)

func LoadTimezone(tz string) (*time.Location, string, error) {
	name := strings.TrimSpace(tz)
	if name == "" {
		name = "Asia/Shanghai"
	}
	if cached, ok := tzCache.Load(name); ok {
		return cached.(*time.Location), name, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, "", fmt.Errorf("无效时区 %q: %w", name, err)
	}
	tzCache.Store(name, loc)
	return loc, name, nil
}

func DaysInSolarMonth(year, month int) int {
	// Day 0 of next month equals the last day of `month`.
	return time.Date(year, time.Month(month+1), 0, 0, 0, 0, 0, time.UTC).Day()
}

func daysInLunarMonth(lunarYear, lunarMonth int, isLeap bool) (int, bool) {
	ly := calendar.NewLunarYear(lunarYear)
	m := lunarMonth
	if isLeap {
		m = -lunarMonth
	}
	lm := ly.GetMonth(m)
	if lm == nil {
		return 0, false
	}
	return lm.GetDayCount(), true
}

// LunarToSolarTime converts a lunar date (clamping day 30->29 on short months and handling missing leap months)
// into a wall-clock time.Time in `loc`.
func LunarToSolarTime(lunarYear, lunarMonth, lunarDay int, isLeap bool, hour, minute int, loc *time.Location) (time.Time, error) {
	if lunarYear < 1901 || lunarYear > 2099 {
		return time.Time{}, errors.New("农历年份仅支持 1901–2099")
	}
	if lunarMonth < 1 || lunarMonth > 12 || lunarDay < 1 || lunarDay > 30 {
		return time.Time{}, errors.New("农历月日无效")
	}

	dayCount, exists := daysInLunarMonth(lunarYear, lunarMonth, isLeap)
	useLeap := isLeap
	if !exists && isLeap {
		// Fallback to non-leap month when target year does not have that leap month.
		useLeap = false
		dayCount, exists = daysInLunarMonth(lunarYear, lunarMonth, false)
	}
	if !exists || dayCount <= 0 {
		return time.Time{}, fmt.Errorf("无效的农历月份 %d-%d", lunarYear, lunarMonth)
	}
	clampedDay := lunarDay
	if clampedDay > dayCount {
		clampedDay = dayCount
	}

	signedMonth := lunarMonth
	if useLeap {
		signedMonth = -lunarMonth
	}
	l := calendar.NewLunar(lunarYear, signedMonth, clampedDay, hour, minute, 0)
	s := l.GetSolar()
	return time.Date(s.GetYear(), time.Month(s.GetMonth()), s.GetDay(), hour, minute, 0, 0, loc), nil
}

// FormatLunarDate returns a concise Chinese lunar label for a UTC/local time in `tz`.
func FormatLunarDate(t time.Time, tz string) string {
	loc, _, err := LoadTimezone(tz)
	if err != nil {
		loc = time.UTC
	}
	lt := t.In(loc)
	s := calendar.NewSolar(lt.Year(), int(lt.Month()), lt.Day(), lt.Hour(), lt.Minute(), 0)
	l := s.GetLunar()
	return fmt.Sprintf("农历%s月%s", l.GetMonthInChinese(), l.GetDayInChinese())
}

// ValidateRepeat checks repeat_type & repeat_config consistency.
func ValidateRepeat(repeatType, calendarType, tz string, cfg RepeatConfig) error {
	switch repeatType {
	case RepeatNone, RepeatDaily, RepeatMonthly, RepeatYearly:
		return nil
	case RepeatWeekly:
		for _, wd := range cfg.Weekdays {
			if wd < 0 || wd > 6 {
				return errors.New("weekly 星期几范围必须为 0–6")
			}
		}
		return nil
	case RepeatIntervalDays:
		if cfg.Interval < 1 || cfg.Interval > 3650 {
			return errors.New("每隔 N 天的间隔需在 1–3650 之间")
		}
		return nil
	case RepeatCron:
		if calendarType == CalendarLunar {
			return errors.New("自定义 Cron 表达式仅支持公历模式")
		}
		expr := strings.TrimSpace(cfg.CronExpr)
		if expr == "" {
			return errors.New("请填写自定义 Cron 表达式")
		}
		if _, err := parseCronWithTZ(expr, tz); err != nil {
			return fmt.Errorf("Cron 表达式无效: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("不支持的周期类型: %s", repeatType)
	}
}

func parseCronWithTZ(expr, tz string) (cron.Schedule, error) {
	spec := strings.TrimSpace(expr)
	if tz != "" && !strings.HasPrefix(spec, "CRON_TZ=") && !strings.HasPrefix(spec, "TZ=") {
		spec = "CRON_TZ=" + tz + " " + spec
	}
	return cronParser.Parse(spec)
}

func NormalizeOffsets(in []RemindOffset) ([]RemindOffset, error) {
	if len(in) == 0 {
		return []RemindOffset{}, nil
	}
	seenMinutes := make(map[int]struct{}, len(in))
	out := make([]RemindOffset, 0, len(in))
	for _, o := range in {
		unit := strings.ToLower(strings.TrimSpace(o.Unit))
		if unit == "" {
			unit = "minute"
		}
		if unit != "minute" && unit != "hour" && unit != "day" {
			return nil, fmt.Errorf("不支持的提前提醒单位: %s", o.Unit)
		}
		if o.Value < 0 || o.Value > 36500 {
			return nil, errors.New("提前提醒数值超出合理范围")
		}
		norm := RemindOffset{Unit: unit, Value: o.Value}
		if norm.Value == 0 {
			norm.Unit = "minute"
		}
		mins := norm.Value
		switch norm.Unit {
		case "hour":
			mins = norm.Value * 60
		case "day":
			mins = norm.Value * 1440
		}
		if _, dup := seenMinutes[mins]; dup {
			continue
		}
		seenMinutes[mins] = struct{}{}
		out = append(out, norm)
		if len(out) > maxRemindOffsets {
			return nil, fmt.Errorf("单个事项最多配置 %d 个提前提醒时间点", maxRemindOffsets)
		}
	}
	return out, nil
}

// MinCycleDuration returns the conservative minimum duration between two consecutive occurrences
// of a recurring item. Returns ok=false for non-recurring items.
func MinCycleDuration(repeatType, calType, tz string, cfg RepeatConfig, refTime time.Time) (time.Duration, bool) {
	switch repeatType {
	case RepeatNone, "":
		return 0, false
	case RepeatDaily:
		return 24 * time.Hour, true
	case RepeatIntervalDays:
		step := cfg.Interval
		if step < 1 {
			step = 1
		}
		return time.Duration(step) * 24 * time.Hour, true
	case RepeatWeekly:
		if len(cfg.Weekdays) <= 1 {
			return 7 * 24 * time.Hour, true
		}
		seen := make(map[int]struct{}, len(cfg.Weekdays))
		days := make([]int, 0, len(cfg.Weekdays))
		for _, wd := range cfg.Weekdays {
			if wd >= 0 && wd <= 6 {
				if _, dup := seen[wd]; !dup {
					seen[wd] = struct{}{}
					days = append(days, wd)
				}
			}
		}
		if len(days) <= 1 {
			return 7 * 24 * time.Hour, true
		}
		sort.Ints(days)
		minGap := 7
		for i := 0; i < len(days); i++ {
			var gap int
			if i+1 < len(days) {
				gap = days[i+1] - days[i]
			} else {
				gap = 7 - days[i] + days[0]
			}
			if gap > 0 && gap < minGap {
				minGap = gap
			}
		}
		return time.Duration(minGap) * 24 * time.Hour, true
	case RepeatMonthly:
		if calType == CalendarLunar {
			return 29 * 24 * time.Hour, true
		}
		return 28 * 24 * time.Hour, true
	case RepeatYearly:
		if calType == CalendarLunar {
			return 353 * 24 * time.Hour, true
		}
		return 365 * 24 * time.Hour, true
	case RepeatCron:
		sched, err := parseCronWithTZ(cfg.CronExpr, tz)
		if err != nil {
			return 0, false
		}
		loc, _, err := LoadTimezone(tz)
		if err != nil {
			loc = time.UTC
		}
		cur := refTime
		if cur.IsZero() {
			cur = time.Now().UTC()
		}
		cur = cur.In(loc)
		var minDur time.Duration
		prev := sched.Next(cur)
		for i := 0; i < 10 && !prev.IsZero(); i++ {
			next := sched.Next(prev)
			if next.IsZero() || !next.After(prev) {
				break
			}
			d := next.Sub(prev)
			if minDur == 0 || d < minDur {
				minDur = d
			}
			prev = next
		}
		if minDur > 0 {
			return minDur, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func formatDurationHuman(d time.Duration) string {
	if d <= 0 {
		return "0 分钟"
	}
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d 天", int(d/(24*time.Hour)))
	}
	if d%time.Hour == 0 {
		hours := int(d / time.Hour)
		if hours >= 24 {
			return fmt.Sprintf("%d 天 %d 小时", hours/24, hours%24)
		}
		return fmt.Sprintf("%d 小时", hours)
	}
	mins := int(d / time.Minute)
	if mins >= 60 {
		return fmt.Sprintf("%d 小时 %d 分钟", mins/60, mins%60)
	}
	return fmt.Sprintf("%d 分钟", mins)
}

// NormalizeOverdueConfig validates, defaults, clamps max_count to 1..10, and enforces
// strictly `max_count * interval < cycle_duration` for recurring items.
func NormalizeOverdueConfig(in *OverdueConfig, repeatType, calType, tz string, cfg RepeatConfig, targetAt *time.Time) (OverdueConfig, error) {
	if in == nil || !in.Enabled || targetAt == nil {
		return OverdueConfig{Enabled: false}, nil
	}
	unit := strings.ToLower(strings.TrimSpace(in.IntervalUnit))
	if unit == "" {
		unit = "day"
	}
	if unit != "hour" && unit != "day" {
		return OverdueConfig{}, fmt.Errorf("不支持的逾期催办间隔单位: %s", in.IntervalUnit)
	}
	val := in.IntervalValue
	if val <= 0 {
		val = 1
	}
	if val > 3650 {
		return OverdueConfig{}, errors.New("逾期催办间隔超出合理范围")
	}

	maxCount := in.MaxCount
	if maxCount <= 0 {
		maxCount = DefaultOverdueMaxCount
	}
	if maxCount > MaxOverdueCount {
		maxCount = MaxOverdueCount
	}

	out := OverdueConfig{
		Enabled:       true,
		IntervalUnit:  unit,
		IntervalValue: val,
		MaxCount:      maxCount,
	}

	if cycleDur, ok := MinCycleDuration(repeatType, calType, tz, cfg, *targetAt); ok && cycleDur > 0 {
		var span time.Duration
		if unit == "hour" {
			span = time.Duration(maxCount*val) * time.Hour
		} else {
			span = time.Duration(maxCount*val) * 24 * time.Hour
		}
		if span >= cycleDur {
			return OverdueConfig{}, fmt.Errorf("催办总时长（%s）必须严格小于循环周期长度（%s）", formatDurationHuman(span), formatDurationHuman(cycleDur))
		}
	}

	return out, nil
}

func OccurrenceKey(targetAt time.Time, tz string) string {
	loc, _, err := LoadTimezone(tz)
	if err != nil {
		loc = time.UTC
	}
	return targetAt.In(loc).Truncate(time.Minute).UTC().Format("20060102T1504Z")
}

// ComputeTriggersForOccurrence calculates all sorted trigger timestamps for a single target_at occurrence.
// Day-based offsets use calendar AddDate in user's IANA timezone to preserve wall-clock HH:MM across DST.
// Hour/minute offsets subtract exact duration from target_at.
func ComputeTriggersForOccurrence(targetAt time.Time, tz string, offsets []RemindOffset) []TriggerPoint {
	if targetAt.IsZero() || len(offsets) == 0 {
		return nil
	}
	loc, _, err := LoadTimezone(tz)
	if err != nil {
		loc = time.UTC
	}
	localTarget := targetAt.In(loc).Truncate(time.Minute)
	occKey := localTarget.UTC().Format("20060102T1504Z")

	points := make([]TriggerPoint, 0, len(offsets))
	for _, o := range offsets {
		var triggerAt time.Time
		if o.Value <= 0 {
			triggerAt = localTarget
		} else {
			switch o.Unit {
			case "day":
				// Calendar subtraction preserves wall-clock HH:MM across DST transitions!
				d := localTarget.AddDate(0, 0, -o.Value)
				triggerAt = time.Date(d.Year(), d.Month(), d.Day(), localTarget.Hour(), localTarget.Minute(), 0, 0, loc)
			case "hour":
				triggerAt = localTarget.Add(-time.Duration(o.Value) * time.Hour)
			default:
				triggerAt = localTarget.Add(-time.Duration(o.Value) * time.Minute)
			}
		}
		utcAt := triggerAt.UTC().Truncate(time.Minute)
		points = append(points, TriggerPoint{
			TriggerAt:    utcAt,
			TriggerKey:   occKey + "|" + o.Key(),
			TriggerLabel: o.Label(),
			EventType:    EventReminder,
			Offset:       o,
		})
	}

	sort.Slice(points, func(i, j int) bool {
		if !points[i].TriggerAt.Equal(points[j].TriggerAt) {
			return points[i].TriggerAt.Before(points[j].TriggerAt)
		}
		return points[i].TriggerKey < points[j].TriggerKey
	})
	return points
}

// ComputeOverdueTriggersForOccurrence computes all overdue nagging points for a single occurrence.
// Day-based intervals use AddDate in user's IANA timezone to preserve wall-clock HH:MM across DST.
func ComputeOverdueTriggersForOccurrence(targetAt time.Time, tz string, cfg OverdueConfig) []TriggerPoint {
	if targetAt.IsZero() || !cfg.Enabled || cfg.MaxCount <= 0 || cfg.IntervalValue <= 0 {
		return nil
	}
	loc, _, err := LoadTimezone(tz)
	if err != nil {
		loc = time.UTC
	}
	localTarget := targetAt.In(loc).Truncate(time.Minute)
	occKey := localTarget.UTC().Format("20060102T1504Z")
	maxCount := cfg.MaxCount
	if maxCount > MaxOverdueCount {
		maxCount = MaxOverdueCount
	}

	points := make([]TriggerPoint, 0, maxCount)
	for i := 1; i <= maxCount; i++ {
		var triggerAt time.Time
		if cfg.IntervalUnit == "hour" {
			triggerAt = localTarget.Add(time.Duration(i*cfg.IntervalValue) * time.Hour)
		} else {
			d := localTarget.AddDate(0, 0, i*cfg.IntervalValue)
			triggerAt = time.Date(d.Year(), d.Month(), d.Day(), localTarget.Hour(), localTarget.Minute(), 0, 0, loc)
		}
		utcAt := triggerAt.UTC().Truncate(time.Minute)
		points = append(points, TriggerPoint{
			TriggerAt:    utcAt,
			TriggerKey:   fmt.Sprintf("%s|overdue#%d", occKey, i),
			TriggerLabel: fmt.Sprintf("逾期催办 %d/%d", i, maxCount),
			EventType:    EventOverdue,
			OverdueIndex: i,
		})
	}
	return points
}

// AdvanceTarget computes the next occurrence after `currentTarget` using original anchors so
// leap years (Feb 29), month-ends (31st), lunar leap months, and DST transitions never drift.
func AdvanceTarget(currentTarget time.Time, cfg RepeatConfig, calType, repeatType, tz string) (time.Time, bool, error) {
	if currentTarget.IsZero() || repeatType == RepeatNone || repeatType == "" {
		return time.Time{}, false, nil
	}
	loc, tzName, err := LoadTimezone(tz)
	if err != nil {
		return time.Time{}, false, err
	}
	cur := currentTarget.In(loc)
	hour := cfg.AnchorHour
	minute := cfg.AnchorMinute
	if cfg.AnchorMonth == 0 && cfg.AnchorDay == 0 && hour == 0 && minute == 0 {
		hour = cur.Hour()
		minute = cur.Minute()
	}

	switch repeatType {
	case RepeatDaily:
		nextDate := cur.AddDate(0, 0, 1)
		return time.Date(nextDate.Year(), nextDate.Month(), nextDate.Day(), hour, minute, 0, 0, loc).UTC(), true, nil

	case RepeatIntervalDays:
		step := cfg.Interval
		if step < 1 {
			step = 1
		}
		nextDate := cur.AddDate(0, 0, step)
		return time.Date(nextDate.Year(), nextDate.Month(), nextDate.Day(), hour, minute, 0, 0, loc).UTC(), true, nil

	case RepeatWeekly:
		if len(cfg.Weekdays) == 0 {
			nextDate := cur.AddDate(0, 0, 7)
			return time.Date(nextDate.Year(), nextDate.Month(), nextDate.Day(), hour, minute, 0, 0, loc).UTC(), true, nil
		}
		wdSet := make(map[int]struct{}, len(cfg.Weekdays))
		for _, wd := range cfg.Weekdays {
			wdSet[wd] = struct{}{}
		}
		for delta := 1; delta <= 7; delta++ {
			cand := cur.AddDate(0, 0, delta)
			if _, ok := wdSet[int(cand.Weekday())]; ok {
				return time.Date(cand.Year(), cand.Month(), cand.Day(), hour, minute, 0, 0, loc).UTC(), true, nil
			}
		}
		return time.Time{}, false, nil

	case RepeatMonthly:
		if calType == CalendarLunar {
			s := calendar.NewSolar(cur.Year(), int(cur.Month()), cur.Day(), hour, minute, 0)
			l := s.GetLunar()
			ly := l.GetYear()
			lm := l.GetMonth()
			if lm < 0 {
				lm = -lm
			}
			lm++
			if lm > 12 {
				ly++
				lm = 1
			}
			anchorDay := cfg.AnchorDay
			if anchorDay <= 0 {
				anchorDay = l.GetDay()
			}
			nextT, err := LunarToSolarTime(ly, lm, anchorDay, false, hour, minute, loc)
			if err != nil {
				return time.Time{}, false, err
			}
			return nextT.UTC(), true, nil
		}
		// Solar monthly with anchor day clamping (31 -> Feb 28/29 -> Mar 31)
		y := cur.Year()
		m := int(cur.Month()) + 1
		if m > 12 {
			y++
			m = 1
		}
		anchorDay := cfg.AnchorDay
		if anchorDay <= 0 {
			anchorDay = cur.Day()
		}
		maxDay := DaysInSolarMonth(y, m)
		day := anchorDay
		if day > maxDay {
			day = maxDay
		}
		return time.Date(y, time.Month(m), day, hour, minute, 0, 0, loc).UTC(), true, nil

	case RepeatYearly:
		if calType == CalendarLunar {
			s := calendar.NewSolar(cur.Year(), int(cur.Month()), cur.Day(), hour, minute, 0)
			l := s.GetLunar()
			nextYear := l.GetYear() + 1
			anchorMonth := cfg.AnchorMonth
			if anchorMonth <= 0 {
				m := l.GetMonth()
				if m < 0 {
					m = -m
				}
				anchorMonth = m
			}
			anchorDay := cfg.AnchorDay
			if anchorDay <= 0 {
				anchorDay = l.GetDay()
			}
			nextT, err := LunarToSolarTime(nextYear, anchorMonth, anchorDay, cfg.AnchorIsLeap, hour, minute, loc)
			if err != nil {
				return time.Time{}, false, err
			}
			return nextT.UTC(), true, nil
		}
		// Solar yearly with anchor month/day clamping (2024-02-29 -> 2025-02-28 -> 2028-02-29)
		nextYear := cur.Year() + 1
		anchorMonth := cfg.AnchorMonth
		if anchorMonth <= 0 {
			anchorMonth = int(cur.Month())
		}
		anchorDay := cfg.AnchorDay
		if anchorDay <= 0 {
			anchorDay = cur.Day()
		}
		maxDay := DaysInSolarMonth(nextYear, anchorMonth)
		day := anchorDay
		if day > maxDay {
			day = maxDay
		}
		return time.Date(nextYear, time.Month(anchorMonth), day, hour, minute, 0, 0, loc).UTC(), true, nil

	case RepeatCron:
		sched, err := parseCronWithTZ(cfg.CronExpr, tzName)
		if err != nil {
			return time.Time{}, false, err
		}
		return sched.Next(cur).UTC(), true, nil

	default:
		return time.Time{}, false, nil
	}
}

// ComputeNextTrigger returns the earliest pending wakeup timestamp for an item, unifying:
// timed pause expiration, pending retry backoff, normal reminder offsets, and overdue nags.
// If minTime is non-zero, normal/overdue triggers strictly earlier than minTime are skipped.
func ComputeNextTrigger(item ItemRecord, settledKeys map[string]struct{}, minTime time.Time) *time.Time {
	if item.Status != StatusPending {
		return nil
	}
	if item.Paused {
		if item.PausedUntil == nil {
			return nil
		}
		t := item.PausedUntil.UTC()
		return &t
	}
	if item.TargetAt == nil {
		return nil
	}

	if item.RetryState != nil {
		if _, settled := settledKeys[item.RetryState.TriggerKey]; !settled {
			t := item.RetryState.NextRetryAt.UTC()
			return &t
		}
	}

	var earliest *time.Time
	consider := func(t time.Time) {
		utc := t.UTC()
		if earliest == nil || utc.Before(*earliest) {
			earliest = &utc
		}
	}

	for _, p := range ComputeTriggersForOccurrence(*item.TargetAt, item.Timezone, item.RemindOffsets) {
		if _, settled := settledKeys[p.TriggerKey]; settled {
			continue
		}
		if !minTime.IsZero() && p.TriggerAt.Before(minTime) {
			continue
		}
		consider(p.TriggerAt)
		break
	}

	if item.OverdueConfig.Enabled {
		for _, p := range ComputeOverdueTriggersForOccurrence(*item.TargetAt, item.Timezone, item.OverdueConfig) {
			if _, settled := settledKeys[p.TriggerKey]; settled {
				continue
			}
			if !minTime.IsZero() && p.TriggerAt.Before(minTime) {
				continue
			}
			consider(p.TriggerAt)
			break
		}
	}

	return earliest
}

// ProjectOccurrences expands an item's target_at across [rangeStart, rangeEnd] for Calendar view rendering.
func ProjectOccurrences(item ItemRecord, rangeStart, rangeEnd time.Time) []time.Time {
	if item.TargetAt == nil {
		return nil
	}
	var out []time.Time
	cur := *item.TargetAt

	// Walk forward up to 120 occurrences (safe bound for daily/yearly over a calendar window).
	for i := 0; i < 120; i++ {
		if cur.After(rangeEnd) {
			break
		}
		if !cur.Before(rangeStart) && !cur.After(rangeEnd) {
			out = append(out, cur)
		}
		if item.RepeatType == RepeatNone || item.RepeatType == "" {
			break
		}
		next, ok, err := AdvanceTarget(cur, item.RepeatConfig, item.CalendarType, item.RepeatType, item.Timezone)
		if err != nil || !ok || !next.After(cur) {
			break
		}
		cur = next
	}
	return out
}
