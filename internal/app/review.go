package app

// Admin side of Phase 2: login links for contestants and the review queue.

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"stairs-challenge/internal/storage"
	"stairs-challenge/internal/store"
)

// RejectReasons are the quick picks when rejecting a climb.
var RejectReasons = []string{
	"The floor number isn't visible in the photos.",
	"The photos don't show the start and end floor.",
	"The photos were taken too far apart.",
	"The photo times don't match the climb.",
}

func (a *App) adminLoginLink(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := a.db.Contestant(ctx, r.PathValue("id"))
	if err == nil && !c.Active {
		err = store.UserError("Show %s on the leaderboard again before making a login link.", c.Name)
	}
	token, hash := newLoginToken()
	if err == nil {
		err = a.db.SetLoginHash(ctx, c.ID, hash)
	}
	if err != nil {
		a.redirectWith(w, r, "/admin/contestants", err, "")
		return
	}
	data := map[string]any{}
	data["Contestant"] = c
	data["Link"] = a.baseURL(r) + "/login/" + token
	data["Nav"] = "contestants"
	a.render(w, http.StatusOK, "login_link", data)
}

func (a *App) adminReview(w http.ResponseWriter, r *http.Request) {
	climbs, err := a.db.PendingClimbs(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.attachViewURLs(r, climbs, "/admin/proof/")
	data := flash(r)
	data["Climbs"] = climbs
	data["Reasons"] = RejectReasons
	data["MaxGapMinutes"] = int(store.MaxPhotoGap.Minutes())
	data["Nav"] = "review"
	a.render(w, http.StatusOK, "review", data)
}

func (a *App) adminApprove(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	n, paths, err := a.db.Review(r.Context(), r.Form["id"], true, "", a.cfg.AdminUser)
	if err == nil {
		a.deleteFiles(r.Context(), paths)
		a.sendDue(r)
	}
	a.redirectWith(w, r, "/admin/review", err, "Approved "+strconv.Itoa(n)+" "+map[bool]string{true: "climb", false: "climbs"}[n == 1]+".")
}

func (a *App) adminReject(w http.ResponseWriter, r *http.Request) {
	reason := strings.TrimSpace(r.FormValue("reason_text"))
	if reason == "" {
		reason = r.FormValue("reason")
	}
	_, paths, err := a.db.Review(r.Context(), []string{r.PathValue("id")}, false, reason, a.cfg.AdminUser)
	if err == nil {
		a.deleteFiles(r.Context(), paths)
		a.sendDue(r)
	}
	a.redirectWith(w, r, "/admin/review", err, "Climb rejected. The climber sees your reason.")
}

// storageStatus is the proof storage meter on the admin page.
type storageStatus struct {
	Used, Limit int64
	Pct         int
	Warn        bool
}

func (a *App) storageStatus(r *http.Request) *storageStatus {
	used, err := storage.Usage(r.Context(), a.files)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		slog.Error("storage usage", "err", err)
		return nil
	}
	pct := int(used * 100 / storage.LimitBytes)
	return &storageStatus{Used: used, Limit: storage.LimitBytes, Pct: pct, Warn: used > storage.LimitBytes*3/4}
}
