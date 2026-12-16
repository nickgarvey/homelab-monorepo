package main

import (
	"net/url"
	"strings"
	"time"
)

// Settings are the page's choices, all in its query string so a view can
// be bookmarked.
type Settings struct {
	Interval  Interval
	WeekStart time.Weekday
	Range     string // 7d, 30d, 12w, month, all or custom
	From, To  time.Time
	Oldest    bool // columns oldest first
}

// Option is a choice in a settings drop-down.
type Option struct {
	Value, Label string
	Selected     bool
}

var weekdayKeys = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// parseSettings reads the settings from a query; the days default to every
// day of the books, [first, last or today].
func parseSettings(q url.Values, first, last, today time.Time) Settings {
	s := Settings{Interval: Interval(q.Get("interval")), WeekStart: time.Monday}
	if s.Interval != Daily && s.Interval != Monthly {
		s.Interval = Weekly
	}
	for i, k := range weekdayKeys {
		if strings.EqualFold(q.Get("week_start"), k) {
			s.WeekStart = time.Weekday(i)
		}
	}
	s.Oldest = q.Get("order") == "oldest"

	if today.After(last) {
		last = today
	}
	s.From, s.To = first, last
	s.Range = q.Get("range")
	switch s.Range {
	case "7d":
		s.From = last.AddDate(0, 0, -6)
	case "30d":
		s.From = last.AddDate(0, 0, -29)
	case "12w":
		s.From = Weekly.start(last, s.WeekStart).AddDate(0, 0, -7*11)
	case "month":
		s.From = Monthly.start(last, s.WeekStart)
	case "custom":
		if f, err := time.Parse(dateLayout, q.Get("from")); err == nil {
			s.From = f
		}
		if t, err := time.Parse(dateLayout, q.Get("to")); err == nil {
			s.To = t
		}
	default:
		s.Range = "all"
		// Old links: from and to without range=custom.
		if f, err := time.Parse(dateLayout, q.Get("from")); err == nil {
			s.From, s.Range = f, "custom"
		}
		if t, err := time.Parse(dateLayout, q.Get("to")); err == nil {
			s.To, s.Range = t, "custom"
		}
	}
	if s.From.Before(first) {
		s.From = first
	}
	if s.To.Before(s.From) {
		s.To = s.From
	}
	return s
}

func options(selected string, pairs ...string) []Option {
	var out []Option
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, Option{pairs[i], pairs[i+1], pairs[i] == selected})
	}
	return out
}

// SettingsView is the settings bar's drop-downs.
type SettingsView struct {
	Interval, WeekStart, Range, Order []Option
	From, To, Min, Max                string
}

func (s Settings) view(min, max time.Time) SettingsView {
	order := "newest"
	if s.Oldest {
		order = "oldest"
	}
	var week []string
	for _, d := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		week = append(week, weekdayKeys[d], d.String())
	}
	return SettingsView{
		Interval:  options(string(s.Interval), "day", "Daily", "week", "Weekly", "month", "Monthly"),
		WeekStart: options(weekdayKeys[s.WeekStart], week...),
		Range: options(s.Range, "7d", "Last 7 days", "30d", "Last 30 days", "12w", "Last 12 weeks",
			"month", "This month", "all", "All dates", "custom", "Custom"),
		Order: options(order, "newest", "Newest first", "oldest", "Oldest first"),
		From:  s.From.Format(dateLayout), To: s.To.Format(dateLayout),
		Min: min.Format(dateLayout), Max: max.Format(dateLayout),
	}
}
