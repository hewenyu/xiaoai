package openrouter

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	minutesPerDay  = 24 * 60
	hhmmEndOfDay   = 2400
	hhmmHourFactor = 100
)

var weekdayNames = map[string]time.Weekday{
	"sunday": time.Sunday, "sun": time.Sunday,
	"monday": time.Monday, "mon": time.Monday,
	"tuesday": time.Tuesday, "tue": time.Tuesday,
	"wednesday": time.Wednesday, "wed": time.Wednesday,
	"thursday": time.Thursday, "thu": time.Thursday,
	"friday": time.Friday, "fri": time.Friday,
	"saturday": time.Saturday, "sat": time.Saturday,
}

type UTCWindow struct {
	everyDay   bool
	days       [7]bool
	allDay     bool
	start, end int
}

func NewUTCWindow(days []string, start, end *int) (UTCWindow, error) {
	w := UTCWindow{everyDay: len(days) == 0, allDay: start == nil && end == nil}
	for _, name := range days {
		day, ok := weekdayNames[strings.ToLower(strings.TrimSpace(name))]
		if !ok {
			return UTCWindow{}, fmt.Errorf("utc_days 含无法识别的星期 %q", name)
		}
		w.days[day] = true
	}
	if w.allDay {
		return w, nil
	}
	hhmmStart, hhmmEnd := 0, hhmmEndOfDay
	if start != nil {
		hhmmStart = *start
	}
	if end != nil && *end != 0 {
		hhmmEnd = *end
	}
	var err error
	if w.start, err = hhmmToMinutes(hhmmStart); err != nil {
		return UTCWindow{}, fmt.Errorf("utc_start: %w", err)
	}
	if w.end, err = hhmmToMinutes(hhmmEnd); err != nil {
		return UTCWindow{}, fmt.Errorf("utc_end: %w", err)
	}
	return w, nil
}

func hhmmToMinutes(hhmm int) (int, error) {
	hour, minute := hhmm/hhmmHourFactor, hhmm%hhmmHourFactor
	if hhmm < 0 || hhmm > hhmmEndOfDay || minute >= 60 {
		return 0, fmt.Errorf("%d 不是 0 到 2400 之间的 HHMM", hhmm)
	}
	return hour*60 + minute, nil
}

func (w UTCWindow) Unbounded() bool { return w.everyDay && w.allDay }

func (w UTCWindow) WrapsMidnight() bool { return !w.allDay && w.start > w.end }

func (w UTCWindow) Empty() bool { return !w.allDay && w.start == w.end }

func (w UTCWindow) Contains(t time.Time) bool {
	u := t.UTC()
	if !w.everyDay && !w.days[u.Weekday()] {
		return false
	}
	if w.allDay {
		return true
	}
	minute := u.Hour()*60 + u.Minute()
	switch {
	case w.start < w.end:
		return w.start <= minute && minute < w.end
	case w.start > w.end:
		return minute >= w.start || minute < w.end
	default:
		return false
	}
}

func (w UTCWindow) Boundaries(after, until time.Time) []time.Time {
	if w.Unbounded() || !until.After(after) {
		return nil
	}
	var out []time.Time
	first := after.UTC().Truncate(24 * time.Hour)
	for day := first; !day.After(until); day = day.Add(24 * time.Hour) {
		offsets := []int{0}
		if !w.allDay {
			offsets = append(offsets, w.start, w.end%minutesPerDay)
		}
		for _, offset := range offsets {
			at := day.Add(time.Duration(offset) * time.Minute)
			if !at.After(after) || at.After(until) {
				continue
			}
			if w.Contains(at) != w.Contains(at.Add(-time.Minute)) {
				out = append(out, at)
			}
		}
	}
	return sortedUnique(out)
}

func sortedUnique(times []time.Time) []time.Time {
	slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	return slices.CompactFunc(times, func(a, b time.Time) bool { return a.Equal(b) })
}

func GraceSamples(now time.Time, grace time.Duration) []time.Time {
	samples := []time.Time{now}
	if grace <= 0 {
		return samples
	}
	end := now.Add(grace)
	for at := now.Truncate(time.Minute).Add(time.Minute); at.Before(end); at = at.Add(time.Minute) {
		samples = append(samples, at)
	}
	return append(samples, end)
}
