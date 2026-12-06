package app

// Phase 4: personal Teams messages. Events (approved, rejected, passed on the leaderboard) are
// queued in the database; they're sent during KL office hours on working days, right away
// when the event happens then, otherwise by the scheduled call to /cron/notify. Each message
// is written when it's sent, from the current leaderboard, so it's never stale.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"stairs-challenge/internal/fun"
	"stairs-challenge/internal/notify"
	"stairs-challenge/internal/store"
)

// sendBudget keeps sending within a request well inside Vercel's function time limit.
// Whatever doesn't fit goes with the next scheduled run.
const sendBudget = 6 * time.Second

// sendDue sends the messages that are due, if it's office hours. Failures are only logged:
// they never get in the way of the approval or upload that triggered them.
func (a *App) sendDue(r *http.Request) {
	if a.teams == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), sendBudget)
	defer cancel()
	if _, err := a.flush(ctx, a.baseURL(r), false); err != nil {
		slog.Error("send messages", "err", err)
	}
}

type flushResult struct {
	Closed       bool      // outside office hours, nothing sent
	NextOpen     time.Time // when office hours start again
	Sent, Failed int       // personal messages
	Skipped      int       // dropped: opted out, back ahead, no email …
	Review       bool      // a review alert went out
	Left         int       // still waiting (ran out of time)
}

func (a *App) flush(ctx context.Context, base string, force bool) (flushResult, error) {
	var res flushResult
	if a.teams == nil {
		return res, nil
	}
	hol, err := a.db.Holidays(ctx)
	if err != nil {
		return res, err
	}
	now := time.Now().In(a.cfg.Location)
	if !force && !a.cfg.NotifyAnyTime && !hol.OfficeHours(now) {
		res.Closed, res.NextOpen = true, hol.NextOfficeHours(now)
		return res, nil
	}
	if err := a.sendQueued(ctx, base, now, &res); err != nil {
		return res, err
	}
	return res, a.sendReviewAlert(ctx, base, now, &res)
}

// sendQueued sends the waiting personal messages, one chat message per contestant.
func (a *App) sendQueued(ctx context.Context, base string, now time.Time, res *flushResult) error {
	items, err := a.db.ClaimNotifications(ctx)
	if err != nil || len(items) == 0 {
		return err
	}
	// Marking must still work after the send budget runs out.
	bg := context.WithoutCancel(ctx)
	var order []string
	byContestant := map[string][]store.Notification{}
	for _, n := range items {
		if _, ok := byContestant[n.ContestantID]; !ok {
			order = append(order, n.ContestantID)
		}
		byContestant[n.ContestantID] = append(byContestant[n.ContestantID], n)
	}
	w, err := a.loadWorld(ctx, now)
	if err != nil {
		a.db.Unclaim(bg, ids(items))
		return err
	}
	for i, cid := range order {
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 2*time.Second {
			var rest []store.Notification
			for _, id := range order[i:] {
				rest = append(rest, byContestant[id]...)
			}
			res.Left += len(rest)
			return a.db.Unclaim(bg, ids(rest))
		}
		msg, send, drops, err := a.compose(ctx, w, base, w.contacts[cid], byContestant[cid])
		if err != nil {
			a.db.Unclaim(bg, ids(byContestant[cid]))
			return err
		}
		for reason, list := range drops {
			res.Skipped += len(list)
			if err := a.db.MarkDropped(bg, list, reason); err != nil {
				return err
			}
		}
		if len(send) == 0 {
			continue
		}
		if err := a.teams.Send(ctx, msg); err != nil {
			slog.Error("teams message", "to", cid, "err", err)
			res.Failed++
			a.db.MarkFailed(bg, send, err.Error())
			continue
		}
		res.Sent++
		if err := a.db.MarkSent(bg, send, msg.To); err != nil {
			return err
		}
	}
	return nil
}

func ids(ns []store.Notification) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.ID
	}
	return out
}

// world is what the messages are written from.
type world struct {
	now       time.Time
	contacts  map[string]store.NotifyContact
	standings map[string]store.Standing
	ranked    []store.Standing
	height    fun.Height
	oneClimb  int // floors in the default climb, e.g. G → 12
}

func (a *App) loadWorld(ctx context.Context, now time.Time) (*world, error) {
	w := &world{now: now, standings: map[string]store.Standing{}}
	var err error
	if w.contacts, err = a.db.NotifyContacts(ctx); err != nil {
		return nil, err
	}
	if w.ranked, err = a.db.Leaderboard(ctx); err != nil {
		return nil, err
	}
	for _, s := range w.ranked {
		w.standings[s.ID] = s
	}
	if w.height, err = a.db.Height(ctx); err != nil {
		return nil, err
	}
	floors, err := a.db.Floors(ctx)
	if err != nil {
		return nil, err
	}
	d, err := a.db.DefaultFloors(ctx, floors)
	if err != nil {
		return nil, err
	}
	w.oneClimb = d.To - d.From
	return w, nil
}

// compose writes one contestant's message from their queued events. It returns the ids to
// mark as sent with it, and the ids to skip, by reason.
func (a *App) compose(ctx context.Context, w *world, base string, c store.NotifyContact, items []store.Notification) (
	notify.Message, []string, map[string][]string, error) {
	drops := map[string][]string{}
	drop := func(reason string, n store.Notification) { drops[reason] = append(drops[reason], n.ID) }
	switch {
	case c.ID == "":
		for _, n := range items {
			drop("contestant removed", n)
		}
		return notify.Message{}, nil, drops, nil
	case !c.Active:
		for _, n := range items {
			drop("hidden from the leaderboard", n)
		}
		return notify.Message{}, nil, drops, nil
	case c.Email == "":
		for _, n := range items {
			drop("no email address", n)
		}
		return notify.Message{}, nil, drops, nil
	}

	if !c.Prefs.All {
		for _, n := range items {
			drop("all messages turned off", n)
		}
		return notify.Message{}, nil, drops, nil
	}

	var send []string
	var approved, rejected []store.Climb
	passers := map[string]bool{}
	var passerOrder []string
	checkedToday := false
	for _, n := range items {
		switch n.Kind {
		case "approved", "rejected":
			if !c.Prefs.Wants(n.Kind) {
				drop("turned off by the climber", n)
				continue
			}
			cl, err := a.db.Climb(ctx, n.ClimbID)
			if err != nil || cl.Status != n.Kind {
				drop("climb changed since", n)
				continue
			}
			if n.Kind == "approved" {
				approved = append(approved, cl)
			} else {
				rejected = append(rejected, cl)
			}
			send = append(send, n.ID)
		case "overtaken":
			if !c.Prefs.Wants(n.Kind) {
				drop("turned off by the climber", n)
				continue
			}
			if !checkedToday {
				checkedToday = true
				y, m, d := w.now.Date()
				told, err := a.db.OvertakenToldSince(ctx, c.ID, time.Date(y, m, d, 0, 0, 0, 0, w.now.Location()))
				if err != nil {
					return notify.Message{}, nil, nil, err
				}
				if told {
					drop("already told today", n)
					continue
				}
			}
			me, passer := w.standings[c.ID], w.standings[n.AboutID]
			if passer.ID == "" || passer.Floors <= me.Floors {
				drop("back ahead", n)
				continue
			}
			if !passers[passer.ID] {
				passers[passer.ID] = true
				passerOrder = append(passerOrder, passer.Name)
			}
			send = append(send, n.ID)
		default:
			drop("unknown kind", n)
		}
	}
	if len(send) == 0 {
		return notify.Message{}, nil, drops, nil
	}

	day := func(t time.Time) string { return t.In(a.cfg.Location).Format("Mon 2 Jan") }
	var lines []string
	switch len(approved) {
	case 0:
	case 1:
		lines = append(lines, fmt.Sprintf("✅ Your climb of %d floors on %s is approved.", approved[0].Floors, day(approved[0].ClimbedAt)))
	default:
		total := 0
		for _, cl := range approved {
			total += cl.Floors
		}
		lines = append(lines, fmt.Sprintf("✅ %d climbs approved: %d floors.", len(approved), total))
	}
	for _, cl := range rejected {
		reason := strings.TrimSpace(cl.RejectReason)
		if reason != "" && !strings.ContainsAny(reason[len(reason)-1:], ".!?") {
			reason += "."
		}
		lines = append(lines, fmt.Sprintf("Your climb of %d floors on %s wasn't approved: %s You can log it again with new photos.",
			cl.Floors, day(cl.ClimbedAt), reason))
	}
	if len(passerOrder) > 0 {
		lines = append(lines, "🏃 "+joinNames(passerOrder)+" passed you on the leaderboard.")
	}
	me := w.standings[c.ID]
	if me.ID != "" && (len(approved) > 0 || len(passerOrder) > 0) {
		where := fmt.Sprintf("You're #%d with %d floors", me.Rank, me.Floors)
		if cmp := fun.Compare(w.height.Metres(me.Floors)); cmp != "" {
			where += " (" + cmp + ")"
		}
		lines = append(lines, where+".")
		if len(passerOrder) > 0 {
			if above, ok := nextAbove(w.ranked, me); ok {
				gap := above.Floors - me.Floors + 1
				line := fmt.Sprintf("%d more floors puts you back ahead of %s", gap, above.Name)
				if gap <= w.oneClimb {
					line += ": one climb does it! 💪"
				} else {
					line += ". 💪"
				}
				lines = append(lines, line)
			}
		}
	}
	return notify.Message{
		To:         c.Email,
		Title:      "Hi " + firstWord(c.Name) + "!",
		Lines:      lines,
		ButtonText: "Open my climbs",
		ButtonURL:  base + "/me",
	}, send, drops, nil
}

// nextAbove is the climber just ahead of me (the lowest score above mine).
func nextAbove(ranked []store.Standing, me store.Standing) (store.Standing, bool) {
	var best store.Standing
	found := false
	for _, s := range ranked {
		if s.Floors > me.Floors && (!found || s.Floors < best.Floors) {
			best, found = s, true
		}
	}
	return best, found
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func firstWord(name string) string {
	if f := strings.Fields(name); len(f) > 0 {
		return f[0]
	}
	return name
}

// sendReviewAlert tells the admin about climbs sent for review since the last alert, at
// most once per the chosen number of hours.
func (a *App) sendReviewAlert(ctx context.Context, base string, now time.Time, res *flushResult) error {
	ra, last, err := a.db.ReviewAlerts(ctx)
	if err != nil || ra.Hours < 0 || ra.Email == "" {
		return err
	}
	if !last.IsZero() && now.Sub(last) < time.Duration(ra.Hours)*time.Hour {
		return nil
	}
	news, err := a.db.PendingSince(ctx, last)
	if err != nil || len(news) == 0 {
		return err
	}
	ok, err := a.db.ClaimReviewAlert(ctx, last, now)
	if err != nil || !ok {
		return err // another sender got there first
	}
	total, err := a.db.PendingCount(ctx)
	if err != nil {
		a.db.ReleaseReviewAlert(context.WithoutCancel(ctx), last, now)
		return err
	}
	var order []string
	count, floors := map[string]int{}, map[string]int{}
	for _, p := range news {
		if count[p.Name] == 0 {
			order = append(order, p.Name)
		}
		count[p.Name]++
		floors[p.Name] += p.Floors
	}
	var who []string
	for _, n := range order {
		s := n
		if count[n] > 1 {
			s += " ×" + strconv.Itoa(count[n])
		}
		who = append(who, fmt.Sprintf("%s (%d floors)", s, floors[n]))
	}
	title := "📥 1 new climb to review"
	if len(news) > 1 {
		title = fmt.Sprintf("📥 %d new climbs to review", len(news))
	}
	msg := notify.Message{
		To:         ra.Email,
		Title:      title,
		Lines:      []string{joinNames(who) + ".", fmt.Sprintf("%d waiting in total.", total)},
		ButtonText: "Review",
		ButtonURL:  base + "/admin/review",
	}
	sendErr := a.teams.Send(ctx, msg)
	bg := context.WithoutCancel(ctx)
	if err := a.db.LogNotification(bg, "review", ra.Email, sendErr); err != nil {
		slog.Error("log review alert", "err", err)
	}
	if sendErr != nil {
		res.Failed++
		slog.Error("review alert", "err", sendErr)
		return a.db.ReleaseReviewAlert(bg, last, now)
	}
	res.Review = true
	return nil
}

// ---------------------------------------------------------------- handlers

// cronNotify is called every 15 minutes during office hours by Supabase's scheduler (pg_cron).
func (a *App) cronNotify(w http.ResponseWriter, r *http.Request) {
	if !a.cronAuthorized(w, r) {
		return
	}
	if a.teams == nil {
		fmt.Fprintln(w, "ok, Teams messages are off (no TEAMS_WEBHOOK_URL)")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	res, err := a.flush(ctx, a.baseURL(r), false)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if res.Closed {
		fmt.Fprintf(w, "ok, outside office hours until %s\n", res.NextOpen.Format("Mon 2 Jan 15:04"))
		return
	}
	fmt.Fprintf(w, "ok, sent %d, failed %d, skipped %d, review alert %v, left %d\n",
		res.Sent, res.Failed, res.Skipped, res.Review, res.Left)
}

func (a *App) adminMessages(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ra, last, err := a.db.ReviewAlerts(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	hol, err := a.db.Holidays(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	waiting, err := a.db.WaitingNotifications(ctx)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	recent, err := a.db.RecentNotifications(ctx, 30)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	now := time.Now().In(a.cfg.Location)
	data := flash(r)
	data["On"] = a.teams != nil
	data["AnyTime"] = a.cfg.NotifyAnyTime
	data["OfficeNow"] = hol.OfficeHours(now)
	data["NextOpen"] = hol.NextOfficeHours(now).Format("Mon 2 Jan, 15:04")
	data["OfficeStart"], data["OfficeEnd"] = fun.OfficeStart, fun.OfficeEnd
	data["Alerts"] = ra
	if !last.IsZero() {
		data["LastAlert"] = last
	}
	data["Choices"] = store.ReviewAlertChoices
	data["Waiting"] = waiting
	data["Recent"] = recent
	data["Nav"] = "messages"
	a.render(w, http.StatusOK, "messages", data)
}

func (a *App) adminSaveMessages(w http.ResponseWriter, r *http.Request) {
	hours, err := strconv.Atoi(r.FormValue("hours"))
	if err == nil {
		err = a.db.SetReviewAlerts(r.Context(), store.ReviewAlerts{Email: r.FormValue("email"), Hours: hours})
	} else {
		err = store.UserError("Pick how often you'd like review alerts.")
	}
	a.redirectWith(w, r, "/admin/messages", err, "Saved.")
}

// adminTestMessage sends a test message to the review alert email right away, even outside
// office hours, so the workflow can be checked from anywhere.
func (a *App) adminTestMessage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ra, _, err := a.db.ReviewAlerts(ctx)
	switch {
	case err != nil:
	case a.teams == nil:
		err = store.UserError("Teams messages are off: set TEAMS_WEBHOOK_URL in Vercel and redeploy.")
	case ra.Email == "":
		err = store.UserError("Save the email for review alerts first; the test goes there.")
	default:
		sendErr := a.teams.Send(ctx, notify.Message{
			To:    ra.Email,
			Title: "👋 Test from Reaching for the Stairs",
			Lines: []string{
				"Teams messages work. Climbers get theirs as a chat like this one, from the Workflows bot.",
				fmt.Sprintf("Messages only go out on working days from %d:00 to %d:00, KL time.", fun.OfficeStart, fun.OfficeEnd),
			},
			ButtonText: "Open messages",
			ButtonURL:  a.baseURL(r) + "/admin/messages",
		})
		if logErr := a.db.LogNotification(ctx, "test", ra.Email, sendErr); logErr != nil {
			slog.Error("log test message", "err", logErr)
		}
		if sendErr != nil {
			slog.Error("test message", "err", sendErr)
			err = store.UserError("Teams didn't accept the message: %s", sendErr)
		}
	}
	a.redirectWith(w, r, "/admin/messages", err,
		"Test sent to "+ra.Email+". It should appear in Teams within a minute; if not, check the workflow's run history.")
}

func (a *App) adminSendMessages(w http.ResponseWriter, r *http.Request) {
	if a.teams == nil {
		a.redirectWith(w, r, "/admin/messages", store.UserError("Teams messages are off."), "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), sendBudget)
	defer cancel()
	res, err := a.flush(ctx, a.baseURL(r), false)
	msg := fmt.Sprintf("Sent %d %s.", res.Sent, map[bool]string{true: "message", false: "messages"}[res.Sent == 1])
	switch {
	case res.Closed:
		msg = "It's outside office hours, so nothing was sent. Waiting messages go out " + res.NextOpen.Format("Mon 2 Jan, 15:04") + "."
	case res.Failed > 0:
		msg += fmt.Sprintf(" %d failed; see below.", res.Failed)
	}
	if res.Left > 0 {
		msg += fmt.Sprintf(" %d still waiting; they go with the next run.", res.Left)
	}
	a.redirectWith(w, r, "/admin/messages", err, msg)
}

// prefsFromForm reads the message switches (checkboxes: present means on).
func prefsFromForm(r *http.Request) store.NotifyPrefs {
	on := func(k string) bool { return r.FormValue(k) == "1" }
	return store.NotifyPrefs{All: on("notify_all"), Approved: on("notify_approved"),
		Rejected: on("notify_rejected"), Overtaken: on("notify_overtaken")}
}

func (a *App) mySaveNotify(w http.ResponseWriter, r *http.Request) {
	if err := a.db.SetNotifyPrefs(r.Context(), me(r).ID, prefsFromForm(r)); err != nil {
		a.redirectWith(w, r, "/me#teams", err, "")
		return
	}
	// The card shows "Saved ✓" next to its button (see myPage).
	http.Redirect(w, r, "/me?teams=saved#teams", http.StatusSeeOther)
}
