package app

import (
	"net/http"
	"net/url"
	"time"

	"stairs-challenge/internal/fun"
)

// period is what the leaderboard shows: all time, or one week (Monday to Sunday).
type period struct {
	Key   string     // "" for all time, else the Monday as 2006-01-02 (the ?week= value)
	From  *time.Time // nil for all time
	To    *time.Time
	Tab   string // tab text: "Overall", "This week", "Last week" or "30 Nov – 6 Dec"
	Range string // "14 – 20 Dec", empty for all time
	When  string // "this week", "last week", "that week"; empty for all time
}

func (p period) Week() bool { return p.Key != "" }

// Query is the URL query that selects this period, starting with "?" or "&" as given; empty for
// all time.
func (p period) Query(sep string) string {
	if !p.Week() {
		return ""
	}
	return sep + "week=" + url.QueryEscape(p.Key)
}

const weekKey = "2006-01-02"

// weekPeriod describes the week starting on Monday start.
func weekPeriod(start, thisWeek time.Time) period {
	end := start.AddDate(0, 0, 7)
	p := period{Key: start.Format(weekKey), From: &start, To: &end, Range: weekRange(start), When: "that week"}
	p.Tab = p.Range
	switch {
	case start.Equal(thisWeek):
		p.Tab, p.When = "This week", "this week"
	case start.Equal(thisWeek.AddDate(0, 0, -7)):
		p.Tab, p.When = "Last week", "last week"
	}
	return p
}

// weekRange is "14 – 20 Dec", or "29 Dec – 4 Jan" across months.
func weekRange(start time.Time) string {
	end := start.AddDate(0, 0, 6)
	if start.Month() == end.Month() {
		return start.Format("2") + " – " + end.Format("2 Jan")
	}
	return start.Format("2 Jan") + " – " + end.Format("2 Jan")
}

// periods lists the tabs: all time, then every week from this one back to the week of the
// first climb.
func periods(days map[string][]fun.Day, now time.Time) []period {
	thisWeek := fun.WeekStart(now)
	first := thisWeek
	for _, ds := range days {
		if len(ds) > 0 { // sorted by date
			if w := fun.WeekStart(ds[0].Date.In(now.Location())); w.Before(first) {
				first = w
			}
		}
	}
	out := []period{{Tab: "Overall"}}
	for w := thisWeek; !w.Before(first); w = w.AddDate(0, 0, -7) {
		out = append(out, weekPeriod(w, thisWeek))
	}
	return out
}

// requestedPeriod reads ?week=2026-12-14 (or the older ?view=week, for this week). Anything else,
// including weeks in the future or a date that isn't a Monday, means all time.
func (a *App) requestedPeriod(r *http.Request, now time.Time) period {
	thisWeek := fun.WeekStart(now)
	q := r.URL.Query()
	if q.Get("view") == "week" {
		return weekPeriod(thisWeek, thisWeek)
	}
	if s := q.Get("week"); s != "" {
		d, err := time.ParseInLocation(weekKey, s, a.cfg.Location)
		if err == nil && fun.WeekStart(d).Equal(d) && !d.After(thisWeek) {
			return weekPeriod(d, thisWeek)
		}
	}
	return period{Tab: "Overall"}
}
