package service

import (
	"cmp"
	"slices"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

// 统计本次进程内的实际采集，不把缓存复用算作新样本。
type siteHealth struct {
	Site                string     `json:"site"`
	Successes           int64      `json:"successes"`
	Failures            int64      `json:"failures"`
	ConsecutiveFailures int64      `json:"consecutive_failures"`
	CheckedFields       int64      `json:"checked_fields"`
	MissingFields       int64      `json:"missing_fields"`
	AverageMS           int64      `json:"avg_ms"`
	LastSuccess         *time.Time `json:"last_success,omitempty"`
	LastCount           *int       `json:"last_count,omitempty"`
	Warnings            []string   `json:"warnings"`
	elapsed             time.Duration
}

type series struct {
	url, field string
	pages      int
}
type baseline struct {
	count int
	at    time.Time
}

// 调用者持有 Scheduler.mu。每次替换整个告警切片，状态接口可安全读取快照。
func (s *Scheduler) observe(t *model.Task, r *model.ScrapeResult, err error, elapsed time.Duration) {
	key := task.SiteKey(t.URL)
	h := s.health[key]
	if h == nil {
		h = &siteHealth{Site: key}
		s.health[key] = h
	}
	h.Warnings = []string{}
	h.elapsed += elapsed
	if r != nil {
		before := h.MissingFields
		for _, name := range t.Fields {
			h.CheckedFields++
			value := r.Fields[name].Value
			if value == nil || value == "" {
				h.MissingFields++
			}
		}
		if h.MissingFields > before {
			h.Warnings = append(h.Warnings, "missing_fields")
		}
	}
	if err != nil {
		h.Failures++
		h.ConsecutiveFailures++
		if h.ConsecutiveFailures >= 3 {
			h.Warnings = append(h.Warnings, "failures")
		}
	} else {
		h.Successes++
		h.ConsecutiveFailures = 0
		now := time.Now().UTC()
		h.LastSuccess = &now
		h.LastCount = nil
		for _, name := range []string{"price_list", "item_list", "quotes"} {
			var count int
			switch rows := r.Fields[name].Value.(type) {
			case []map[string]any:
				count = len(rows)
			case []any:
				count = len(rows)
			default:
				continue
			}
			h.LastCount = &count
			k := series{t.URL, name, max(1, t.MaxPages)}
			prev := s.baselines[k]
			if count == 0 {
				h.Warnings = append(h.Warnings, "empty")
			} else if count*2 < prev.count {
				h.Warnings = append(h.Warnings, "row_drop")
			}
			// 只保存最近 1024 组同 URL、同字段和同页数上限的对比值。
			if len(s.baselines) >= 1024 && prev.at.IsZero() {
				oldest := k
				oldestAt := now
				for row, b := range s.baselines {
					if b.at.Before(oldestAt) {
						oldest, oldestAt = row, b.at
					}
				}
				delete(s.baselines, oldest)
			}
			s.baselines[k] = baseline{count, now}
			break
		}
	}
	h.AverageMS = h.elapsed.Milliseconds() / (h.Successes + h.Failures)
}

func (s *Scheduler) siteHealth() []siteHealth {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]siteHealth, 0, len(s.health))
	for _, h := range s.health {
		out = append(out, *h)
	}
	slices.SortFunc(out, func(a, b siteHealth) int { return cmp.Compare(a.Site, b.Site) })
	return out
}
