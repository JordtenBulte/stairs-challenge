// Package fun holds Phase 3's playful extras: height comparisons with landmarks, the shared
// office goal, badges and streaks. It is plain logic without database access, so it is easy to test.
package fun

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

// ---------------------------------------------------------------- height

// Height describes the stairwell: metres climbed per floor = steps × step height.
type Height struct {
	Steps  int     // steps per flight
	StepCm float64 // height of one step in cm
}

// DefaultHeight is used until the admin counts the steps: 20 steps of 17 cm, 3.4 m per floor.
var DefaultHeight = Height{Steps: 20, StepCm: 17}

func (h Height) PerFloor() float64 { return float64(h.Steps) * h.StepCm / 100 }

func (h Height) Metres(floors int) float64 { return float64(floors) * h.PerFloor() }

// FloorsFor is how many floors it takes to climb m metres, rounded up.
func (h Height) FloorsFor(m float64) int {
	if m <= 0 || h.PerFloor() <= 0 {
		return 0
	}
	return int(math.Ceil(m/h.PerFloor() - 1e-9))
}

// ---------------------------------------------------------------- landmarks

type Landmark struct {
	Name   string
	Short  string
	Emoji  string
	Metres float64
	Goal   bool // a step of the shared office goal
}

// Landmarks, lowest first. The office goal uses only those marked Goal; the others give
// individual climbers something closer to aim for.
var Landmarks = []Landmark{
	{"Menara KL", "Menara KL", "📡", 421, false},
	{"Petronas Twin Towers", "Petronas", "🏙️", 452, false},
	{"Merdeka 118", "Merdeka 118", "🏢", 679, true},
	{"Burj Khalifa", "Burj Khalifa", "🌆", 828, false},
	{"Gunung Tahan", "Gunung Tahan", "⛰️", 2187, false},
	{"Mount Fuji", "Fuji", "🗻", 3776, false},
	{"Mount Kinabalu", "Kinabalu", "⛰️", 4095, true},
	{"Mount Everest", "Everest", "🏔️", 8849, true},
}

// everest returns Everest climbed n times, the endless goal after the list runs out.
func everest(n int) Landmark {
	e := Landmarks[len(Landmarks)-1]
	if n <= 1 {
		return e
	}
	suffix := " ×" + strconv.Itoa(n)
	return Landmark{e.Name + suffix, e.Short + suffix, e.Emoji, e.Metres * float64(n), true}
}

// Compare describes a height against the highest landmark reached: "1.2× Petronas", or
// "68% of Menara KL" before the first one.
func Compare(m float64) string {
	if m <= 0 {
		return ""
	}
	first := Landmarks[0]
	if m < first.Metres {
		return fmt.Sprintf("%d%% of %s", int(m*100/first.Metres), first.Short)
	}
	best := first
	for _, l := range Landmarks {
		if m >= l.Metres {
			best = l
		}
	}
	return fmt.Sprintf("%s× %s", oneDecimal(m/best.Metres), best.Short)
}

// Next is the first landmark above m (Everest ×2, ×3 … after the list).
func Next(m float64) Landmark {
	for _, l := range Landmarks {
		if m < l.Metres {
			return l
		}
	}
	return everest(int(m/everest(1).Metres) + 1)
}

// Goal is the office's shared progress: Merdeka 118 → Kinabalu → Everest → Everest ×2 …
type Goal struct {
	Steps   []GoalStep
	Target  Landmark  // the next goal
	Pct     int       // progress toward Target, from 0 m
	Reached *Landmark // the last goal reached, for the celebration line
}

type GoalStep struct {
	Landmark
	Done bool
}

func OfficeGoal(m float64) Goal {
	var g Goal
	for _, l := range Landmarks {
		if l.Goal {
			g.Steps = append(g.Steps, GoalStep{l, m >= l.Metres})
		}
	}
	// Past Everest: keep adding Everest laps, showing the one in progress.
	for n := 2; m >= g.Steps[len(g.Steps)-1].Metres; n++ {
		g.Steps = append(g.Steps, GoalStep{everest(n), m >= everest(n).Metres})
	}
	for i, s := range g.Steps {
		if !s.Done {
			g.Target = s.Landmark
			if i > 0 {
				prev := g.Steps[i-1].Landmark
				g.Reached = &prev
			}
			break
		}
	}
	g.Pct = int(math.Min(100, m*100/g.Target.Metres))
	// Keep the list short once the office is doing Everest laps.
	if len(g.Steps) > 4 {
		g.Steps = g.Steps[len(g.Steps)-4:]
	}
	return g
}

// ---------------------------------------------------------------- badges and streaks

// OnFireClimbs is how many climbs in one day earn the 🔥.
const OnFireClimbs = 6

// StreakDays is how many working days in a row earn the 📅 badge.
const StreakDays = 10

// Day is one calendar day (local) with approved climbs.
type Day struct {
	Date   time.Time // midnight, local time
	Climbs int
	Floors int
}

type Badge struct {
	Emoji    string
	Name     string
	Desc     string
	Earned   bool
	Progress string // for badges not earned yet, e.g. "4 of 10 days"
}

// Badges returns all badges for one climber, earned or not, in a fixed order.
func Badges(days []Day, h Height, hol Holidays, today time.Time) []Badge {
	floors, maxDay := 0, 0
	for _, d := range days {
		floors += d.Floors
		maxDay = max(maxDay, d.Climbs)
	}
	longest, current := Streak(days, hol, today)
	metres := h.Metres(floors)
	summit := Landmarks[6] // Mount Kinabalu
	return []Badge{
		{"🥾", "First climb", "Logged a first approved climb.", len(days) > 0, ""},
		{"🔥", "On fire", fmt.Sprintf("%d climbs in one day.", OnFireClimbs), maxDay >= OnFireClimbs,
			fmt.Sprintf("best day: %d of %d", maxDay, OnFireClimbs)},
		{"📅", "10-day streak", fmt.Sprintf("Climbed on %d working days in a row (weekends and public holidays don't break it).", StreakDays),
			longest >= StreakDays, fmt.Sprintf("current streak: %d of %d", current, StreakDays)},
		{"💯", "Century", "100 floors in total.", floors >= 100, fmt.Sprintf("%d of 100 floors", floors)},
		{"🏔️", "Summit", fmt.Sprintf("Climbed the height of %s on your own.", summit.Name), metres >= summit.Metres,
			fmt.Sprintf("%d floors to go", h.FloorsFor(summit.Metres-metres))},
	}
}

// Earned filters the badges that were earned.
func Earned(all []Badge) []Badge {
	var out []Badge
	for _, b := range all {
		if b.Earned {
			out = append(out, b)
		}
	}
	return out
}

// Streak counts runs of working days (Monday to Friday, except public holidays) with at least
// one climb. Weekends and holidays neither break nor extend a run. current is the run still
// alive today: it ends today or on the previous working day (today isn't over yet).
func Streak(days []Day, hol Holidays, today time.Time) (longest, current int) {
	var dates []time.Time
	for _, d := range days {
		if d.Climbs > 0 && hol.workday(d.Date) {
			dates = append(dates, dateOnly(d.Date))
		}
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })
	run := 0
	var prev time.Time
	for i, d := range dates {
		if i > 0 && d.Equal(prev) {
			continue
		}
		if i > 0 && hol.nextWorkday(prev).Equal(d) {
			run++
		} else {
			run = 1
		}
		longest = max(longest, run)
		prev = d
	}
	if run > 0 {
		t := dateOnly(today)
		if prev.Equal(t) || hol.nextWorkday(prev).Equal(t) || (!hol.workday(t) && hol.nextWorkday(prev).After(t)) {
			current = run
		}
	}
	return longest, current
}

func dateOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// ---------------------------------------------------------------- public holidays

// Holiday is a public holiday: like a weekend, it neither breaks nor extends a streak.
type Holiday struct {
	Date time.Time // midnight UTC; only the calendar date matters
	Name string
}

// Holidays is the admin's list of public holidays, sorted by date.
type Holidays []Holiday

// DefaultHolidays is the list until the admin changes it.
var DefaultHolidays = Holidays{
	{time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "Sultan of Selangor's Birthday"},
	{time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), "Christmas Day"},
	{time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "New Year's Day"},
}

// On returns the holiday on t's calendar date, if any.
func (hs Holidays) On(t time.Time) (Holiday, bool) {
	d := dateOnly(t)
	for _, h := range hs {
		if dateOnly(h.Date).Equal(d) {
			return h, true
		}
	}
	return Holiday{}, false
}

// Office hours, local time: messages are only sent on working days from OfficeStart to OfficeEnd.
const (
	OfficeStart = 9
	OfficeEnd   = 18
)

// OfficeHours reports whether t (in local time) is during office hours on a working day.
func (hs Holidays) OfficeHours(t time.Time) bool {
	return hs.workday(t) && t.Hour() >= OfficeStart && t.Hour() < OfficeEnd
}

// NextOfficeHours is when office hours next start after t (in t's time zone).
func (hs Holidays) NextOfficeHours(t time.Time) time.Time {
	y, m, d := t.Date()
	start := time.Date(y, m, d, OfficeStart, 0, 0, 0, t.Location())
	if !start.After(t) || !hs.workday(start) {
		for start = start.AddDate(0, 0, 1); !hs.workday(start); start = start.AddDate(0, 0, 1) {
		}
	}
	return start
}

func (hs Holidays) workday(t time.Time) bool {
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return false
	}
	_, holiday := hs.On(t)
	return !holiday
}

func (hs Holidays) nextWorkday(t time.Time) time.Time {
	t = t.AddDate(0, 0, 1)
	for !hs.workday(t) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

// ---------------------------------------------------------------- weeks

// WeekStart is Monday 00:00 of the week containing t, in t's time zone.
func WeekStart(t time.Time) time.Time {
	y, m, d := t.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, t.Location())
	offset := (int(day.Weekday()) + 6) % 7 // Monday = 0
	return day.AddDate(0, 0, -offset)
}

// ---------------------------------------------------------------- formatting

func oneDecimal(f float64) string {
	s := strconv.FormatFloat(math.Floor(f*10)/10, 'f', 1, 64)
	if len(s) > 2 && s[len(s)-2:] == ".0" {
		return s[:len(s)-2]
	}
	return s
}

// Metres formats a height: "1,952 m".
func Metres(m float64) string {
	n := int(math.Round(m))
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s + " m"
}
