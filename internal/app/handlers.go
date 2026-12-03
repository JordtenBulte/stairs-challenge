package app

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"stairs-challenge/internal/store"
)

// ---------------------------------------------------------------- public

func (a *App) leaderboard(w http.ResponseWriter, r *http.Request) {
	if !a.unlocked(w, r) {
		a.render(w, http.StatusUnauthorized, "gate", map[string]any{
			"Wrong": r.URL.Query().Get("wrong") == "1",
		})
		return
	}
	standings, err := a.db.Leaderboard(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}

	var totalFloors, totalClimbs, climbers int
	for _, s := range standings {
		totalFloors += s.Floors
		totalClimbs += s.Climbs
		if s.Floors > 0 {
			climbers++
		}
	}
	leader := 0
	if len(standings) > 0 {
		leader = standings[0].Floors
	}

	// Podium: the top three, only once they've actually climbed something.
	var podium []store.Standing
	for _, s := range standings {
		if len(podium) == 3 || s.Floors == 0 {
			break
		}
		podium = append(podium, s)
	}

	// Link previews (Teams/Slack) need an absolute image URL they can fetch without a cookie.
	imageURL := a.baseURL(r) + "/leaderboard.png?code=" + url.QueryEscape(a.cfg.AccessCode)
	shareURL := a.baseURL(r) + "/?code=" + url.QueryEscape(a.cfg.AccessCode)

	a.render(w, http.StatusOK, "leaderboard", map[string]any{
		"Standings":   standings,
		"Podium":      podium,
		"Leader":      leader,
		"TotalFloors": totalFloors,
		"TotalClimbs": totalClimbs,
		"Climbers":    climbers,
		"ImageURL":    imageURL,
		"ShareURL":    shareURL,
		"UpdatedAt":   time.Now().In(a.cfg.Location).Format("Mon 2 Jan, 15:04"),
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
	data["TopFlight"] = floors[len(floors)-1].Flight
	data["Climbs"] = climbs
	data["Now"] = time.Now().In(a.cfg.Location).Format("2006-01-02T15:04")
	data["Last"] = r.URL.Query().Get("last") // keep the same contestant selected after adding
	data["Nav"] = "climbs"
	a.render(w, http.StatusOK, "admin", data)
}

func (a *App) adminAddClimb(w http.ResponseWriter, r *http.Request) {
	from, err1 := strconv.Atoi(r.FormValue("from"))
	to, err2 := strconv.Atoi(r.FormValue("to"))
	when, err3 := time.ParseInLocation("2006-01-02T15:04", r.FormValue("climbed_at"), a.cfg.Location)
	contestant := r.FormValue("contestant")
	if err1 != nil || err2 != nil {
		a.redirectWith(w, r, "/admin", store.UserError("Choose a start and end floor."), "")
		return
	}
	if err3 != nil {
		when = time.Now()
	}
	err := a.db.AddAdminClimb(r.Context(), store.NewClimb{
		ContestantID: contestant,
		FromFlight:   from,
		ToFlight:     to,
		ClimbedAt:    when,
		Note:         r.FormValue("note"),
	}, a.cfg.AdminUser)
	target := "/admin"
	if err == nil {
		target = "/admin?last=" + url.QueryEscape(contestant)
	}
	a.redirectWith(w, r, target, err, "Climb added: "+strconv.Itoa(to-from)+" floors.")
}

func (a *App) adminDeleteClimb(w http.ResponseWriter, r *http.Request) {
	err := a.db.DeleteClimb(r.Context(), r.PathValue("id"))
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
	labels := make([]string, len(floors))
	for i, f := range floors {
		labels[i] = f.Label
	}
	data := flash(r)
	data["Floors"] = floors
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
	a.redirectWith(w, r, "/admin/floors", err, "Floors saved: "+strconv.Itoa(len(labels)-1)+" flights from ground to top.")
}
