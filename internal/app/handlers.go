package app

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"stairs-challenge/internal/fun"
	"stairs-challenge/internal/store"
)

// ---------------------------------------------------------------- public

// boardRow is one leaderboard line with its Phase 3 extras.
type boardRow struct {
	store.Standing
	Compare string      // e.g. "1.2× Petronas"
	Badges  []fun.Badge // earned badges, all time
}

func (a *App) leaderboard(w http.ResponseWriter, r *http.Request) {
	if !a.unlocked(w, r) {
		a.render(w, http.StatusUnauthorized, "gate", map[string]any{
			"Wrong": r.URL.Query().Get("wrong") == "1",
		})
		return
	}
	ctx := r.Context()
	now := time.Now().In(a.cfg.Location)
	week := r.URL.Query().Get("view") == "week"
	thisWeek := fun.WeekStart(now)
	lastWeek := thisWeek.AddDate(0, 0, -7)

	h, err := a.db.Height(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	allTime, err := a.db.Leaderboard(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	standings := allTime
	if week {
		if standings, err = a.db.LeaderboardBetween(ctx, &thisWeek, nil); err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	prevWeek, err := a.db.LeaderboardBetween(ctx, &lastWeek, &thisWeek)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	hol, err := a.db.Holidays(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	days, err := a.db.ClimbDays(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}

	// Climber of the week: the best of last week (Monday to Sunday). Equal scores share it.
	var champions []store.Standing
	for _, s := range prevWeek {
		if s.Rank == 1 && s.Floors > 0 {
			champions = append(champions, s)
		}
	}

	var totalFloors, totalClimbs, climbers, allFloors int
	rows := make([]boardRow, len(standings))
	for i, s := range standings {
		totalFloors += s.Floors
		totalClimbs += s.Climbs
		if s.Floors > 0 {
			climbers++
		}
		rows[i] = boardRow{s, fun.Compare(h.Metres(s.Floors)), fun.Earned(fun.Badges(days[s.ID], h, hol, now))}
	}
	for _, s := range allTime {
		allFloors += s.Floors
	}
	leader := 0
	if len(standings) > 0 {
		leader = standings[0].Floors
	}

	// Podium: the top three, only once they've actually climbed something.
	var podium []boardRow
	for _, s := range rows {
		if len(podium) == 3 || s.Floors == 0 {
			break
		}
		podium = append(podium, s)
	}

	// Link previews (Teams/Slack) need an absolute image URL they can fetch without a cookie.
	imageURL := a.baseURL(r) + "/leaderboard.png?code=" + url.QueryEscape(a.cfg.AccessCode)
	shareURL := a.baseURL(r) + "/?code=" + url.QueryEscape(a.cfg.AccessCode)

	var meName string
	if m, ok := a.currentContestant(r); ok {
		meName = m.Name
	}
	a.render(w, http.StatusOK, "leaderboard", map[string]any{
		"MeName":       meName,
		"Week":         week,
		"WeekLabel":    thisWeek.Format("2 Jan") + " – " + thisWeek.AddDate(0, 0, 6).Format("2 Jan"),
		"LastWeek":     lastWeek.Format("2 Jan") + " – " + lastWeek.AddDate(0, 0, 6).Format("2 Jan"),
		"Champions":    champions,
		"Standings":    rows,
		"Podium":       podium,
		"Leader":       leader,
		"TotalFloors":  totalFloors,
		"TotalMetres":  fun.Metres(h.Metres(totalFloors)),
		"TotalClimbs":  totalClimbs,
		"Climbers":     climbers,
		"OfficeMetres": fun.Metres(h.Metres(allFloors)),
		"Goal":         fun.OfficeGoal(h.Metres(allFloors)),
		"ImageURL":     imageURL,
		"ShareURL":     shareURL,
		"UpdatedAt":    now.Format("Mon 2 Jan, 15:04"),
	})
}

func (a *App) unlock(w http.ResponseWriter, r *http.Request) {
	if !a.codeMatches(r.FormValue("code")) {
		http.Redirect(w, r, "/?wrong=1", http.StatusSeeOther)
		return
	}
	a.setGateCookie(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---------------------------------------------------------------- admin: climbs

func (a *App) adminDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	contestants, err := a.db.Contestants(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	floors, err := a.db.Floors(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	defaults, err := a.db.DefaultFloors(ctx, floors)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	climbs, err := a.db.RecentClimbs(ctx, 50)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	var active []store.Contestant
	for _, c := range contestants {
		if c.Active {
			active = append(active, c)
		}
	}
	data := flash(r)
	data["Contestants"] = active
	data["Floors"] = floors
	data["Defaults"] = defaults
	data["TopFlight"] = floors[len(floors)-1].Flight
	data["Climbs"] = climbs
	data["Storage"] = a.storageStatus(r)
	data["Now"] = a.inputTime(time.Now())
	data["Last"] = r.URL.Query().Get("last") // keep the same contestant selected after adding
	data["Nav"] = "climbs"
	a.render(w, http.StatusOK, "admin", data)
}

// climbForm reads the climb fields shared by the add and edit forms.
func (a *App) climbForm(r *http.Request) (store.NewClimb, error) {
	from, err1 := strconv.Atoi(r.FormValue("from"))
	to, err2 := strconv.Atoi(r.FormValue("to"))
	if err1 != nil || err2 != nil {
		return store.NewClimb{}, store.UserError("Choose a start and end floor.")
	}
	when, err := time.ParseInLocation(inputTimeLayout, r.FormValue("climbed_at"), a.cfg.Location)
	if err != nil {
		return store.NewClimb{}, store.UserError("Enter the date and time of the climb.")
	}
	return store.NewClimb{
		ContestantID: r.FormValue("contestant"),
		FromFlight:   from,
		ToFlight:     to,
		ClimbedAt:    when,
		Note:         r.FormValue("note"),
	}, nil
}

func (a *App) adminAddClimb(w http.ResponseWriter, r *http.Request) {
	if r.FormValue("climbed_at") == "" {
		r.Form.Set("climbed_at", a.inputTime(time.Now()))
	}
	c, err := a.climbForm(r)
	if err == nil {
		err = a.db.AddAdminClimb(r.Context(), c, a.cfg.AdminUser)
	}
	if err == nil {
		a.sendDue(r) // "someone passed you" messages
	}
	target := "/admin"
	if err == nil {
		target = "/admin?last=" + url.QueryEscape(c.ContestantID)
	}
	a.redirectWith(w, r, target, err, "Climb added: "+strconv.Itoa(c.ToFlight-c.FromFlight)+" floors.")
}

func (a *App) adminEditClimb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	climb, err := a.db.Climb(ctx, r.PathValue("id"))
	if errors.Is(err, store.ErrUser) {
		a.redirectWith(w, r, "/admin", err, "")
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	contestants, err := a.db.Contestants(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	floors, err := a.db.Floors(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	data := flash(r)
	data["Climb"] = climb
	data["Contestants"] = contestants
	data["Floors"] = floors
	data["TopFlight"] = floors[len(floors)-1].Flight
	data["Nav"] = "climbs"
	a.render(w, http.StatusOK, "climb_edit", data)
}

func (a *App) adminUpdateClimb(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c, err := a.climbForm(r)
	if err == nil {
		err = a.db.UpdateClimb(r.Context(), id, c)
	}
	if err != nil {
		a.redirectWith(w, r, "/admin/climbs/"+url.PathEscape(id)+"/edit", err, "")
		return
	}
	a.redirectWith(w, r, "/admin", nil, "Climb updated: "+strconv.Itoa(c.ToFlight-c.FromFlight)+" floors.")
}

func (a *App) adminDeleteClimb(w http.ResponseWriter, r *http.Request) {
	paths, err := a.db.DeleteClimb(r.Context(), r.PathValue("id"))
	a.deleteFiles(r.Context(), paths)
	a.redirectWith(w, r, "/admin", err, "Climb deleted.")
}

// ---------------------------------------------------------------- admin: contestants

func (a *App) adminContestants(w http.ResponseWriter, r *http.Request) {
	contestants, err := a.db.Contestants(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	data := flash(r)
	data["Contestants"] = contestants
	data["Nav"] = "contestants"
	a.render(w, http.StatusOK, "contestants", data)
}

func (a *App) adminAddContestant(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	err := a.db.AddContestant(r.Context(), name, r.FormValue("email"), r.FormValue("department"))
	a.redirectWith(w, r, "/admin/contestants", err, strings.TrimSpace(name)+" joined the challenge.")
}

func (a *App) adminEditContestant(w http.ResponseWriter, r *http.Request) {
	c, err := a.db.Contestant(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrUser) {
		a.redirectWith(w, r, "/admin/contestants", err, "")
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	data := flash(r)
	if a.teams != nil {
		prefs, err := a.db.NotifyPrefs(r.Context(), c.ID)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		data["Teams"] = true
		data["Prefs"] = prefs
	}
	data["Contestant"] = c
	data["Nav"] = "contestants"
	a.render(w, http.StatusOK, "contestant_edit", data)
}

func (a *App) adminUpdateContestant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := r.FormValue("name")
	err := a.db.UpdateContestant(r.Context(), id, name, r.FormValue("email"), r.FormValue("department"))
	if err == nil && a.teams != nil && r.FormValue("notify_form") == "1" {
		err = a.db.SetNotifyPrefs(r.Context(), id, prefsFromForm(r))
	}
	if err != nil {
		a.redirectWith(w, r, "/admin/contestants/"+url.PathEscape(id)+"/edit", err, "")
		return
	}
	a.redirectWith(w, r, "/admin/contestants", nil, strings.TrimSpace(name)+" updated.")
}

func (a *App) adminSetActive(w http.ResponseWriter, r *http.Request) {
	active := r.FormValue("active") == "1"
	err := a.db.SetContestantActive(r.Context(), r.PathValue("id"), active)
	msg := "Contestant hidden from the leaderboard."
	if active {
		msg = "Contestant is back on the leaderboard."
	}
	a.redirectWith(w, r, "/admin/contestants", err, msg)
}

// ---------------------------------------------------------------- admin: floors

func (a *App) adminFloors(w http.ResponseWriter, r *http.Request) {
	floors, err := a.db.Floors(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	defaults, err := a.db.DefaultFloors(r.Context(), floors)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	labels := make([]string, len(floors))
	for i, f := range floors {
		labels[i] = f.Label
	}
	data := flash(r)
	data["Floors"] = floors
	h, err := a.db.Height(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	data["Height"] = h
	data["PerFloor"] = strconv.FormatFloat(h.PerFloor(), 'f', 2, 64)
	data["DefaultClimb"] = fun.Metres(h.Metres(defaults.To - defaults.From))
	data["Defaults"] = defaults
	data["TopFlight"] = floors[len(floors)-1].Flight
	data["Labels"] = strings.Join(labels, ", ")
	data["Nav"] = "floors"
	a.render(w, http.StatusOK, "floors", data)
}

func (a *App) adminSaveFloors(w http.ResponseWriter, r *http.Request) {
	var labels []string
	for _, l := range strings.FieldsFunc(r.FormValue("labels"), func(c rune) bool { return c == ',' || c == '\n' }) {
		if l = strings.TrimSpace(l); l != "" {
			labels = append(labels, l)
		}
	}
	err := a.db.SetFloorLabels(r.Context(), labels)
	a.redirectWith(w, r, "/admin/floors", err, "Floors saved: "+strconv.Itoa(len(labels)-1)+" flights from bottom to top.")
}

func (a *App) adminSaveDefaultFloors(w http.ResponseWriter, r *http.Request) {
	from, err1 := strconv.Atoi(r.FormValue("from"))
	to, err2 := strconv.Atoi(r.FormValue("to"))
	err := store.UserError("Choose a start and end floor.")
	if err1 == nil && err2 == nil {
		err = a.db.SetDefaultFloors(r.Context(), from, to)
	}
	a.redirectWith(w, r, "/admin/floors", err, "Default floors saved.")
}

type holidayRow struct {
	Date, Label, Name string
	Past, Weekend     bool
}

func (a *App) adminHolidays(w http.ResponseWriter, r *http.Request) {
	hs, err := a.db.Holidays(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	now := time.Now().In(a.cfg.Location)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var upcoming, past []holidayRow
	for _, h := range hs {
		row := holidayRow{Date: h.Date.Format(time.DateOnly), Label: h.Date.Format("Mon 2 Jan 2006"), Name: h.Name,
			Past: h.Date.Before(today), Weekend: h.Date.Weekday() == time.Saturday || h.Date.Weekday() == time.Sunday}
		if row.Past {
			past = append([]holidayRow{row}, past...) // most recent first
		} else {
			upcoming = append(upcoming, row)
		}
	}
	data := flash(r)
	data["Upcoming"] = upcoming
	data["Past"] = past
	data["Today"] = today.Format(time.DateOnly)
	data["Nav"] = "holidays"
	a.render(w, http.StatusOK, "holidays", data)
}

func (a *App) adminAddHoliday(w http.ResponseWriter, r *http.Request) {
	h, err := a.db.AddHoliday(r.Context(), r.FormValue("date"), r.FormValue("name"))
	msg := h.Name + " added: " + h.Date.Format("Mon 2 Jan 2006") + "."
	if wd := h.Date.Weekday(); wd == time.Saturday || wd == time.Sunday {
		msg += " It's on a weekend, so it doesn't change any streaks."
	}
	a.redirectWith(w, r, "/admin/holidays", err, msg)
}

func (a *App) adminDeleteHoliday(w http.ResponseWriter, r *http.Request) {
	err := a.db.DeleteHoliday(r.Context(), r.PathValue("date"))
	a.redirectWith(w, r, "/admin/holidays", err, "Holiday removed.")
}

func (a *App) adminSaveHeight(w http.ResponseWriter, r *http.Request) {
	steps, err1 := strconv.Atoi(strings.TrimSpace(r.FormValue("steps")))
	cm, err2 := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(r.FormValue("step_cm")), ",", "."), 64)
	err := store.UserError("Enter the number of steps and the step height in cm.")
	if err1 == nil && err2 == nil {
		err = a.db.SetHeight(r.Context(), fun.Height{Steps: steps, StepCm: cm})
	}
	a.redirectWith(w, r, "/admin/floors#height", err, "Floor height saved.")
}
