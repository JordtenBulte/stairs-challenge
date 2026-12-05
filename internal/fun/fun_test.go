package fun

import (
	"testing"
	"time"
)

func date(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCompare(t *testing.T) {
	h := DefaultHeight // 3.4 m per floor
	cases := []struct {
		floors int
		want   string
	}{
		{0, ""},
		{12, "9% of Menara KL"},    // 40.8 m
		{124, "1× Menara KL"},      // 421.6 m
		{161, "1.2× Petronas"},     // 547.4 m
		{574, "2.3× Burj Khalifa"}, // 1,951.6 m
		{3000, "1.1× Everest"},     // 10,200 m
	}
	for _, c := range cases {
		if got := Compare(h.Metres(c.floors)); got != c.want {
			t.Errorf("Compare(%d floors) = %q, want %q", c.floors, got, c.want)
		}
	}
}

func TestNext(t *testing.T) {
	if got := Next(547).Short; got != "Merdeka 118" {
		t.Errorf("Next(547) = %s", got)
	}
	if got := Next(8849).Short; got != "Everest ×2" {
		t.Errorf("Next(8849) = %s", got)
	}
	if got := Next(20000).Short; got != "Everest ×3" {
		t.Errorf("Next(20000) = %s", got)
	}
	if got := DefaultHeight.FloorsFor(679 - 547.4); got != 39 {
		t.Errorf("FloorsFor = %d, want 39", got)
	}
}

func TestOfficeGoal(t *testing.T) {
	g := OfficeGoal(1951.6) // the office after week one
	if g.Target.Short != "Kinabalu" || g.Reached == nil || g.Reached.Short != "Merdeka 118" || g.Pct != 47 {
		t.Errorf("week one: target %s, reached %v, pct %d", g.Target.Short, g.Reached, g.Pct)
	}
	if len(g.Steps) != 3 || !g.Steps[0].Done || g.Steps[1].Done {
		t.Errorf("week one steps: %+v", g.Steps)
	}
	g = OfficeGoal(100)
	if g.Target.Short != "Merdeka 118" || g.Reached != nil {
		t.Errorf("start: target %s, reached %v", g.Target.Short, g.Reached)
	}
	g = OfficeGoal(9000)
	if g.Target.Short != "Everest ×2" || g.Reached.Short != "Everest" {
		t.Errorf("past Everest: target %s, reached %s", g.Target.Short, g.Reached.Short)
	}
	g = OfficeGoal(8849 * 5.5)
	if g.Target.Short != "Everest ×6" || len(g.Steps) != 4 {
		t.Errorf("Everest laps: target %s, %d steps", g.Target.Short, len(g.Steps))
	}
}

func TestStreak(t *testing.T) {
	days := func(ds ...string) []Day {
		var out []Day
		for _, d := range ds {
			out = append(out, Day{Date: date(d), Climbs: 1, Floors: 12})
		}
		return out
	}
	// Mon 30 Nov 2026 … Fri 4 Dec, then Mon 7 Dec: the weekend doesn't break it.
	week := days("2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-07")
	if l, c := Streak(week, date("2026-12-07")); l != 6 || c != 6 {
		t.Errorf("across weekend: longest %d current %d", l, c)
	}
	// Today (Tue 8 Dec) has no climb yet: the streak is still alive.
	if _, c := Streak(week, date("2026-12-08")); c != 6 {
		t.Errorf("today not over yet: current %d", c)
	}
	// Wed 9 Dec without a climb on Tue: broken.
	if l, c := Streak(week, date("2026-12-09")); l != 6 || c != 0 {
		t.Errorf("broken: longest %d current %d", l, c)
	}
	// On Saturday after a Friday climb, the streak is alive.
	if _, c := Streak(days("2026-12-03", "2026-12-04"), date("2026-12-05")); c != 2 {
		t.Errorf("weekend: current %d", c)
	}
	// A gap on Wednesday splits the run; weekend climbs don't count.
	split := days("2026-11-30", "2026-12-01", "2026-12-03", "2026-12-05", "2026-12-06")
	if l, _ := Streak(split, date("2026-12-10")); l != 2 {
		t.Errorf("split: longest %d", l)
	}
}

func TestBadges(t *testing.T) {
	today := date("2026-12-07")
	var days []Day
	for d := date("2026-11-23"); !d.After(today); d = d.AddDate(0, 0, 1) {
		if isWorkday(d) {
			days = append(days, Day{Date: d, Climbs: 1, Floors: 12})
		}
	}
	days[0].Climbs = 6 // one big day
	got := map[string]bool{}
	for _, b := range Badges(days, DefaultHeight, today) {
		got[b.Name] = b.Earned
	}
	want := map[string]bool{"First climb": true, "On fire": true, "10-day streak": true, "Century": true, "Summit": false}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s earned = %v, want %v", k, got[k], v)
		}
	}
	if len(Earned(Badges(nil, DefaultHeight, today))) != 0 {
		t.Error("no climbs should earn no badges")
	}
}

func TestWeekStart(t *testing.T) {
	kl, _ := time.LoadLocation("Asia/Kuala_Lumpur")
	got := WeekStart(time.Date(2026, 12, 6, 23, 30, 0, 0, kl)) // a Sunday night
	if want := time.Date(2026, 11, 30, 0, 0, 0, 0, kl); !got.Equal(want) {
		t.Errorf("WeekStart = %v, want %v", got, want)
	}
	if got := WeekStart(time.Date(2026, 11, 30, 0, 0, 0, 0, kl)); got.Day() != 30 {
		t.Errorf("Monday midnight = %v", got)
	}
}
