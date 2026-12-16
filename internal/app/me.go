package app

// Contestants' own pages (Phase 2): log a climb with proof, see its review status.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"stairs-challenge/internal/fun"
	"stairs-challenge/internal/storage"
	"stairs-challenge/internal/store"
)

const storageFullMsg = "Proof storage is almost full, so new photos and videos can't be uploaded right now. " +
	"Please let the challenge host know, so they can make room."

// login handles a personal login link: it sets the contestant's cookie and drops the token from the URL.
func (a *App) login(w http.ResponseWriter, r *http.Request) {
	hash := hashToken(r.PathValue("token"))
	c, err := a.db.ContestantByLoginHash(r.Context(), hash)
	if errors.Is(err, store.ErrUser) {
		a.render(w, http.StatusNotFound, "login", map[string]any{"Invalid": true})
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.setMeCookie(w, c.ID, hash)
	a.setGateCookie(w)
	http.Redirect(w, r, "/me", http.StatusSeeOther)
}

func (a *App) myPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m := me(r)
	climbs, err := a.db.MyClimbs(ctx, m.ID)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	standings, err := a.db.Leaderboard(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	data := flash(r)
	for _, s := range standings {
		if s.ID == m.ID {
			data["Standing"] = s
		}
	}
	pending := 0
	for _, c := range climbs {
		if c.Status == "pending" {
			pending++
		}
	}
	h, err := a.db.Height(ctx)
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
	floors := 0
	for _, d := range days[m.ID] {
		floors += d.Floors
	}
	metres := h.Metres(floors)
	next := fun.Next(metres)
	_, streak := fun.Streak(days[m.ID], hol, time.Now().In(a.cfg.Location))
	data["Metres"] = fun.Metres(metres)
	data["Compare"] = fun.Compare(metres)
	data["Next"] = next
	data["NextFloors"] = h.FloorsFor(next.Metres - metres)
	data["Streak"] = streak
	data["Badges"] = fun.Badges(days[m.ID], h, hol, time.Now().In(a.cfg.Location))
	if a.teams != nil {
		prefs, err := a.db.NotifyPrefs(ctx, m.ID)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		data["Teams"] = true
		data["Prefs"] = prefs
		data["TeamsSaved"] = r.URL.Query().Get("teams") == "saved"
	}
	data["Me"] = m
	data["Climbs"] = climbs
	data["Pending"] = pending
	data["Contestants"] = len(standings)
	data["MeNav"] = "climbs"
	a.render(w, http.StatusOK, "me", data)
}

func (a *App) myClimbForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m := me(r)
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
	data := flash(r)
	climb := store.Climb{FromFlight: defaults.From, ToFlight: defaults.To, ClimbedAt: time.Now()}
	if id := r.PathValue("id"); id != "" {
		climb, err = a.db.MyClimb(ctx, m.ID, id)
		if err == nil && climb.Status != "pending" {
			err = store.UserError("This climb was already reviewed, so it can't be changed anymore.")
		}
		if errors.Is(err, store.ErrUser) {
			a.redirectWith(w, r, "/me", err, "")
			return
		}
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		a.attachViewURLs(r, []store.Climb{climb}, "/me/proof/")
		data["Edit"] = true
	}
	data["Me"] = m
	data["Climb"] = climb
	data["Floors"] = floors
	data["TopFlight"] = floors[len(floors)-1].Flight
	data["Video"] = climb.VideoProof() != nil
	data["MaxGapMinutes"] = int(store.MaxPhotoGap.Minutes())
	data["MaxBytes"] = storage.MaxFileBytes
	data["TZ"] = a.cfg.Location.String()
	data["MeNav"] = "new"
	a.render(w, http.StatusOK, "me_climb", data)
}

// attachViewURLs fills in the links to view each climb's proof files. They point at this
// server (prefix is /admin/proof/ or /me/proof/), which checks the login on every request; only
// files that still exist get one.
func (a *App) attachViewURLs(r *http.Request, climbs []store.Climb, prefix string) {
	var paths []string
	for _, c := range climbs {
		for _, p := range c.Proofs {
			if !p.Deleted && p.Path != "" {
				paths = append(paths, p.Path)
			}
		}
	}
	// Signing doubles as an existence check; these storage links are never sent to the browser.
	exists, err := a.files.ViewURLs(r.Context(), paths, time.Minute)
	if err != nil {
		slog.Error("proof view links", "err", err)
	}
	for _, c := range climbs {
		for i := range c.Proofs {
			if p := c.Proofs[i].Path; exists[p] != "" {
				c.Proofs[i].URL = prefix + p
			}
		}
	}
}

// proofLinkTTL is how long the storage link behind /admin/proof/ and /me/proof/ works. It only
// needs to outlast loading the photo or playing the video; copying the page's link elsewhere
// gets nothing without the login.
const proofLinkTTL = 10 * time.Minute

// serveProof sends a logged-in viewer on to a short-lived storage link for one proof file.
// Files are too big to pass through Vercel (responses are limited to ~4.5 MB).
func (a *App) serveProof(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "private, no-store")
	urls, err := a.files.ViewURLs(r.Context(), []string{path}, proofLinkTTL)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	u, ok := urls[path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, u, http.StatusFound)
}

// myProof shows one of the contestant's own proof files; other people's files are not found.
func (a *App) myProof(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("path")
	if !strings.HasPrefix(path, me(r).ID+"/") || strings.Contains(path, "..") {
		http.NotFound(w, r)
		return
	}
	a.serveProof(w, r, path)
}

func (a *App) adminProof(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("path")
	if strings.Contains(path, "..") {
		http.NotFound(w, r)
		return
	}
	a.serveProof(w, r, path)
}

// myUpload hands the browser a one-time URL to upload one proof file straight to storage.
func (a *App) myUpload(w http.ResponseWriter, r *http.Request) {
	m := me(r)
	var req struct {
		Role        string `json:"role"`
		ContentType string `json:"contentType"`
		Size        int64  `json:"size"`
	}
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	fail := func(status int, msg string) { reply(status, map[string]string{"error": msg}) }

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		fail(http.StatusBadRequest, "Bad request.")
		return
	}
	ext, ok := storage.Types[req.ContentType]
	video := storage.IsVideo(req.ContentType)
	switch {
	case !ok || (req.Role == "video") != video || (req.Role != "video" && req.Role != "start" && req.Role != "end"):
		fail(http.StatusBadRequest, "Use a photo (JPEG, PNG, HEIC) or a video (MP4, MOV).")
		return
	case req.Size <= 0 || req.Size > storage.MaxFileBytes:
		fail(http.StatusRequestEntityTooLarge, "That file is too big. Videos can be at most 50 MB — keep them short, about 30 seconds.")
		return
	}
	used, err := storage.Usage(r.Context(), a.files)
	if err != nil {
		slog.Error("storage usage", "err", err) // don't block uploads on a failed count
	} else if used+req.Size > storage.FullBytes {
		slog.Warn("proof storage almost full, upload refused", "used", used)
		fail(http.StatusInsufficientStorage, storageFullMsg)
		return
	}
	b := make([]byte, 6)
	rand.Read(b)
	path := m.ID + "/" + time.Now().In(a.cfg.Location).Format("20060102-150405") + "-" + req.Role + "-" + hex.EncodeToString(b) + ext
	uploadURL, err := a.files.UploadURL(r.Context(), path)
	if err != nil {
		slog.Error("upload link", "err", err)
		fail(http.StatusBadGateway, "Couldn't prepare the upload. Please try again in a moment.")
		return
	}
	reply(http.StatusOK, map[string]string{"path": path, "uploadUrl": uploadURL})
}

func (a *App) mySaveClimb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m := me(r)
	id := r.PathValue("id")
	back := "/me/climbs/new"
	if id != "" {
		back = "/me/climbs/" + url.PathEscape(id) + "/edit"
	}
	c, err := a.climbForm(r)
	var proofs []store.NewProof
	if err == nil {
		proofs, err = a.proofsFromForm(r, m.ID)
	}
	var removed []string
	if err == nil {
		_, removed, err = a.db.SaveMyClimb(ctx, m.ID, id, c, proofs)
	}
	if err != nil {
		a.redirectWith(w, r, back, err, "")
		return
	}
	a.deleteFiles(ctx, removed)
	if id == "" {
		a.sendDue(r) // review alert for the admin, if one is due
	}
	msg := "Climb sent for review: " + strconv.Itoa(c.ToFlight-c.FromFlight) + " floors."
	if id != "" {
		msg = "Changes saved. Your climb is still waiting for review."
	}
	a.redirectWith(w, r, "/me", nil, msg)
}

// proofsFromForm reads the uploaded files the climb form refers to and checks they exist.
func (a *App) proofsFromForm(r *http.Request, contestantID string) ([]store.NewProof, error) {
	roles := []string{"start", "end"}
	missing := store.UserError("Add a photo at the start floor and one at the end floor — or switch to video.")
	if r.FormValue("mode") == "video" {
		roles = []string{"video"}
		missing = store.UserError("Add a video of your climb — or switch to photos.")
	}
	for _, role := range roles {
		if r.FormValue(role+"_path") == "" {
			return nil, missing
		}
	}
	var out []store.NewProof
	seen := map[string]bool{}
	for _, role := range roles {
		path := r.FormValue(role + "_path")
		if !strings.HasPrefix(path, contestantID+"/") || seen[path] {
			return nil, store.UserError("Please choose the photos again.")
		}
		seen[path] = true
		obj, err := a.files.Stat(r.Context(), path)
		if errors.Is(err, storage.ErrNotFound) {
			return nil, store.UserError("A file didn't finish uploading. Please choose it again.")
		}
		if err != nil {
			// Couldn't check (e.g. the file list is unreadable): don't block the climb over it.
			slog.Error("check proof file", "path", path, "err", err)
		}
		out = append(out, store.NewProof{
			Role:        role,
			Path:        path,
			ContentType: storage.TypeOf(path),
			Bytes:       obj.Size,
			TakenAt:     a.parseTakenAt(r.FormValue(role + "_taken_at")),
			TakenSource: map[string]string{"photo": "photo", "file": "file"}[r.FormValue(role+"_taken_source")],
		})
	}
	return out, nil
}

// parseTakenAt reads a photo's time as sent by the browser: RFC 3339, or local time without a
// zone (photo metadata often has no zone; phones here are on local time).
func (a *App) parseTakenAt(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t, err = time.ParseInLocation("2006-01-02T15:04:05", s, a.cfg.Location)
	}
	if err != nil || t.Year() < 2000 || t.After(time.Now().Add(24*time.Hour)) {
		return nil
	}
	return &t
}

func (a *App) myDeleteClimb(w http.ResponseWriter, r *http.Request) {
	paths, err := a.db.DeleteMyClimb(r.Context(), me(r).ID, r.PathValue("id"))
	if err == nil {
		a.deleteFiles(r.Context(), paths)
	}
	a.redirectWith(w, r, "/me", err, "Climb withdrawn.")
}
