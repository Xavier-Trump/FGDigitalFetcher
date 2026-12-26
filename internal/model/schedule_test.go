package model

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestScheduleNextAfterEveryValidation(t *testing.T) {
	now := time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		schedule Schedule
	}{
		{name: "neither cadence", schedule: Schedule{}},
		{name: "both cadences", schedule: Schedule{Every: "1m", DailyAt: "10:00"}},
		{name: "malformed duration", schedule: Schedule{Every: "tomorrow"}},
		{name: "zero duration", schedule: Schedule{Every: "0s"}},
		{name: "negative duration", schedule: Schedule{Every: "-1m"}},
		{name: "subsecond duration", schedule: Schedule{Every: "999ms"}},
		{name: "beyond storage range", schedule: Schedule{Every: "2500000h"}},
		{name: "duration overflow", schedule: Schedule{Every: "2562047h47m16.854775808s"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got, err := test.schedule.NextAfter(now); err == nil {
				t.Fatalf("NextAfter() = %v, want error", got)
			}
		})
	}
}

func TestScheduleNextAfterIntervalPhase(t *testing.T) {
	base := time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		schedule Schedule
		now      time.Time
		want     time.Time
	}{
		{
			name:     "initial run starts one interval after now",
			schedule: Schedule{Every: "15m"},
			now:      base.Add(7*time.Minute + 30*time.Second),
			want:     base.Add(22*time.Minute + 30*time.Second),
		},
		{
			name:     "future run is preserved",
			schedule: Schedule{Every: "15m", NextRun: base.Add(20 * time.Minute)},
			now:      base.Add(10 * time.Minute),
			want:     base.Add(20 * time.Minute),
		},
		{
			name:     "exact due time advances one interval",
			schedule: Schedule{Every: "15m", NextRun: base},
			now:      base,
			want:     base.Add(15 * time.Minute),
		},
		{
			name:     "missed runs preserve phase",
			schedule: Schedule{Every: "15m", NextRun: base},
			now:      base.Add(67 * time.Minute),
			want:     base.Add(75 * time.Minute),
		},
		{
			name:     "missed runs at exact slot skip that slot",
			schedule: Schedule{Every: "15m", NextRun: base},
			now:      base.Add(75 * time.Minute),
			want:     base.Add(90 * time.Minute),
		},
		{
			name:     "subsecond interval preserves nanosecond phase",
			schedule: Schedule{Every: "1.5s", NextRun: base.Add(250 * time.Millisecond)},
			now:      base.Add(3*time.Second + 700*time.Millisecond),
			want:     base.Add(4*time.Second + 750*time.Millisecond),
		},
		{
			name:     "gap beyond duration range preserves phase",
			schedule: Schedule{Every: "1s", NextRun: time.Date(1800, time.January, 1, 0, 0, 0, 0, time.UTC)},
			now:      time.Date(2200, time.January, 1, 0, 0, 0, 0, time.UTC),
			want:     time.Date(2200, time.January, 1, 0, 0, 1, 0, time.UTC),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.schedule.NextAfter(test.now)
			if err != nil {
				t.Fatalf("NextAfter() error = %v", err)
			}
			if !got.Equal(test.want) {
				t.Fatalf("NextAfter() = %v, want %v", got, test.want)
			}
			if !got.After(test.now) {
				t.Fatalf("NextAfter() = %v, want time strictly after %v", got, test.now)
			}
		})
	}
}

func TestScheduleNextAfterIntervalOverflow(t *testing.T) {
	maxTime := time.Unix(math.MaxInt64+time.Time{}.Unix(), 0)
	schedule := Schedule{Every: "1s", NextRun: maxTime}
	if got, err := schedule.NextAfter(maxTime); err == nil {
		t.Fatalf("NextAfter() = %v, want overflow error", got)
	}
}

func TestScheduleNextAfterDailyValidation(t *testing.T) {
	now := time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC)
	values := []string{
		"7:30",
		"07:3",
		"7:3",
		"24:00",
		"23:60",
		"12:30:00",
		" 07:30",
		"+7:30",
		"07-30",
	}

	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			schedule := Schedule{DailyAt: value}
			if got, err := schedule.NextAfter(now); err == nil {
				t.Fatalf("NextAfter() = %v, want error for daily_at %q", got, value)
			}
		})
	}
}

func TestScheduleNextAfterDailyCalendar(t *testing.T) {
	oldLocal := time.Local
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation() error = %v", err)
	}
	time.Local = location
	t.Cleanup(func() { time.Local = oldLocal })

	tests := []struct {
		name     string
		schedule Schedule
		now      time.Time
		want     time.Time
	}{
		{
			name:     "later today",
			schedule: Schedule{DailyAt: "08:00"},
			now:      time.Date(2026, time.January, 15, 7, 30, 0, 0, location),
			want:     time.Date(2026, time.January, 15, 8, 0, 0, 0, location),
		},
		{
			name:     "exact due time moves to next day",
			schedule: Schedule{DailyAt: "08:00", NextRun: time.Date(2026, time.January, 15, 8, 0, 0, 0, location)},
			now:      time.Date(2026, time.January, 15, 8, 0, 0, 0, location),
			want:     time.Date(2026, time.January, 16, 8, 0, 0, 0, location),
		},
		{
			name:     "future run is preserved",
			schedule: Schedule{DailyAt: "08:00", NextRun: time.Date(2026, time.January, 16, 8, 0, 0, 0, location)},
			now:      time.Date(2026, time.January, 15, 8, 0, 0, 0, location),
			want:     time.Date(2026, time.January, 16, 8, 0, 0, 0, location),
		},
		{
			name:     "many missed days jump to next local slot",
			schedule: Schedule{DailyAt: "08:00", NextRun: time.Date(2024, time.January, 1, 8, 0, 0, 0, location)},
			now:      time.Date(2026, time.January, 15, 12, 0, 0, 0, location),
			want:     time.Date(2026, time.January, 16, 8, 0, 0, 0, location),
		},
		{
			name:     "spring forward keeps local clock time",
			schedule: Schedule{DailyAt: "09:00", NextRun: time.Date(2026, time.March, 7, 9, 0, 0, 0, location)},
			now:      time.Date(2026, time.March, 7, 9, 0, 0, 0, location),
			want:     time.Date(2026, time.March, 8, 9, 0, 0, 0, location),
		},
		{
			name:     "fall back keeps local clock time",
			schedule: Schedule{DailyAt: "09:00", NextRun: time.Date(2026, time.October, 31, 9, 0, 0, 0, location)},
			now:      time.Date(2026, time.October, 31, 9, 0, 0, 0, location),
			want:     time.Date(2026, time.November, 1, 9, 0, 0, 0, location),
		},
		{
			name:     "now location does not override server local calendar",
			schedule: Schedule{DailyAt: "08:00"},
			now:      time.Date(2026, time.January, 15, 12, 0, 0, 0, time.UTC),
			want:     time.Date(2026, time.January, 15, 13, 0, 0, 0, time.UTC),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.schedule.NextAfter(test.now)
			if err != nil {
				t.Fatalf("NextAfter() error = %v", err)
			}
			if !got.Equal(test.want) {
				t.Fatalf("NextAfter() = %v, want %v", got, test.want)
			}
			if got.Location() != time.Local {
				t.Fatalf("NextAfter() location = %v, want server Local", got.Location())
			}
		})
	}

	spring := tests[4]
	springGot, err := spring.schedule.NextAfter(spring.now)
	if err != nil {
		t.Fatalf("spring NextAfter() error = %v", err)
	}
	if elapsed := springGot.Sub(spring.now); elapsed != 23*time.Hour {
		t.Fatalf("spring elapsed = %v, want 23h", elapsed)
	}

	fall := tests[5]
	fallGot, err := fall.schedule.NextAfter(fall.now)
	if err != nil {
		t.Fatalf("fall NextAfter() error = %v", err)
	}
	if elapsed := fallGot.Sub(fall.now); elapsed != 25*time.Hour {
		t.Fatalf("fall elapsed = %v, want 25h", elapsed)
	}
}

func TestScheduleJSONShape(t *testing.T) {
	lastRun := time.Date(2026, time.January, 14, 8, 0, 0, 0, time.UTC)
	schedule := Schedule{
		ID:           7,
		CrawlRequest: CrawlRequest{Site: "example", Fields: []string{"price"}},
		Every:        "1h",
		NextRun:      lastRun.Add(time.Hour),
		LastRun:      &lastRun,
	}

	data, err := json.Marshal(schedule)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	for _, field := range []string{"id", "site", "province", "all_provinces", "category", "fields", "every", "paused", "next_run", "last_run"} {
		if _, ok := decoded[field]; !ok {
			t.Errorf("JSON missing field %q in %s", field, data)
		}
	}
	if _, ok := decoded["daily_at"]; ok {
		t.Errorf("JSON contains omitted daily_at in %s", data)
	}
}
