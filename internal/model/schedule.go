package model

import (
	"fmt"

	"time"
)

// Schedule 是一个按固定间隔或每日时刻循环执行的抓取计划。
type Schedule struct {
	ID int64 `json:"id"`
	CrawlRequest
	Every   string     `json:"every,omitempty"`
	DailyAt string     `json:"daily_at,omitempty"`
	Paused  bool       `json:"paused"`
	NextRun time.Time  `json:"next_run"`
	LastRun *time.Time `json:"last_run,omitempty"`
}

// NextAfter 返回严格晚于 now 的下一次执行时间。
//
// Every 按绝对时长保持既有相位；DailyAt 则按服务器本地日历计算，
// 因此夏令时切换日的实际间隔不一定是 24 小时。
func (s Schedule) NextAfter(now time.Time) (time.Time, error) {
	if (s.Every == "") == (s.DailyAt == "") {
		return time.Time{}, fmt.Errorf("schedule: exactly one of every or daily_at is required")
	}

	if s.Every != "" {
		return s.nextAfterInterval(now)
	}

	hour, minute, err := parseDailyAt(s.DailyAt)
	if err != nil {
		return time.Time{}, err
	}
	if !s.NextRun.IsZero() && s.NextRun.After(now) {
		return s.NextRun, nil
	}
	return nextDailyRun(now, hour, minute)
}

func (s Schedule) nextAfterInterval(now time.Time) (time.Time, error) {
	interval, err := time.ParseDuration(s.Every)
	if err != nil {
		return time.Time{}, fmt.Errorf("schedule: invalid every %q: %w", s.Every, err)
	}
	if interval < time.Second {
		return time.Time{}, fmt.Errorf("schedule: every must be at least 1s, got %s", interval)
	}

	if s.NextRun.IsZero() {
		return addDuration(now, interval)
	}
	if s.NextRun.After(now) {
		return s.NextRun, nil
	}

	// 时间以有符号纳秒存储。相减前转为无符号，跨越 Unix 纪元也可取余。
	if !FitsUnixNano(now) || !FitsUnixNano(s.NextRun) {
		return time.Time{}, fmt.Errorf("schedule: time outside nanosecond range")
	}
	elapsed := uint64(now.UnixNano()) - uint64(s.NextRun.UnixNano())
	return addDuration(now, interval-time.Duration(elapsed%uint64(interval)))
}

func parseDailyAt(value string) (hour, minute int, err error) {
	if len(value) != len("15:04") || value[2] != ':' {
		return 0, 0, fmt.Errorf("schedule: daily_at must use strict HH:MM, got %q", value)
	}
	for i := range len(value) {
		if i == 2 {
			continue
		}
		if value[i] < '0' || value[i] > '9' {
			return 0, 0, fmt.Errorf("schedule: daily_at must use strict HH:MM, got %q", value)
		}
	}

	hour = int(value[0]-'0')*10 + int(value[1]-'0')
	minute = int(value[3]-'0')*10 + int(value[4]-'0')
	if hour > 23 || minute > 59 {
		return 0, 0, fmt.Errorf("schedule: daily_at is out of range: %q", value)
	}
	return hour, minute, nil
}

func nextDailyRun(now time.Time, hour, minute int) (time.Time, error) {
	localNow := now.In(time.Local)
	year, month, day := localNow.Date()

	next := time.Date(year, month, day, hour, minute, 0, 0, time.Local)
	if !next.After(now) {
		next = time.Date(year, month, day+1, hour, minute, 0, 0, time.Local)
	}
	if !next.After(now) || !FitsUnixNano(next) {
		return time.Time{}, fmt.Errorf("schedule: next daily run is outside the supported time range")
	}
	return next, nil
}

func addDuration(at time.Time, duration time.Duration) (time.Time, error) {
	next := at.Add(duration)
	if !next.After(at) || !FitsUnixNano(next) {
		return time.Time{}, fmt.Errorf("schedule: next run is outside the supported time range")
	}
	return next, nil
}

// FitsUnixNano 校验 SQLite 纳秒列能否无损保存该时刻。
func FitsUnixNano(t time.Time) bool {
	return time.Unix(0, t.UnixNano()).Equal(t)
}

// ParseCaptureTime 统一历史查询与导出的时间范围校验。
func ParseCaptureTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	if !FitsUnixNano(t) {
		return time.Time{}, fmt.Errorf("time outside nanosecond range")
	}
	return t, nil
}
