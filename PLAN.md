# Reaching for the Stairs — plan

The lift to our 12th-floor office is being renovated. The challenge: whoever climbs the most
floors (ground → office, or any part of it) and can prove it, wins. This app is the admin and
leaderboard for that challenge.

- **Contestants:** ~8 now, at most ~40 (the whole office).
- **End date:** none fixed yet. Settable later; the leaderboard then freezes and shows the winner.
- **Admin availability:** on leave from mid-December until 11 January, in Europe. Reviews are
  done from a phone, so the admin pages must work well on mobile.

## Architecture

```
Browser (phone or desktop)
   │  server-rendered HTML (html/template, no JS build step)
   ▼
Vercel: Go server (Go framework preset) cmd/server → internal/app (net/http ServeMux)
   │  pgx through the Supabase transaction pooler (port 6543, simple protocol)
   ▼
Supabase Postgres   (RLS on, no policies, anon/authenticated revoked → only the Go backend reads it)

Phase 2:  Browser ──signed upload URL, direct upload──► Supabase Storage (private bucket "proofs")
```

- **Go on Vercel.** `vercel.json` selects Vercel's Go framework preset (beta), which builds
  `cmd/server` and runs it as a normal HTTP server on `PORT`. The same binary runs locally. If it gets in the way,
  the same code runs unchanged in a container (Fly.io, Cloud Run).
- **Uploads bypass Vercel.** Vercel limits request bodies to ~4.5 MB, so proof files go straight
  from the browser to Supabase Storage using a signed upload URL.
- **Keep-alive.** Supabase free projects pause after ~7 days without activity. A daily Vercel cron
  hits `/cron/keepalive`, which runs a query.
- **Time zone.** All dates are shown and entered in `Asia/Kuala_Lumpur`.

## Access

| Who | How |
|---|---|
| Leaderboard viewers | Shared access code, entered once → signed cookie (90 days). Links may carry `?code=…` for one-click access. Changing the code logs everyone out. `noindex` everywhere. |
| Admin (and later a deputy reviewer) | HTTP Basic Auth, credentials in environment variables. Cross-origin POSTs are rejected. |
| Contestants (Phase 2) | Personal login link per contestant, created by the admin and pasted into Teams. Only a hash of the token is stored. Regenerate the link if a phone is lost. |
| Later, optional | Entra ID SSO (our tenant allows our own app registrations, no cost). Could replace the shared code and the personal links. Email notifications likewise optional. |

## Data model

- **contestants** — name, email, department, active flag; `login_token_hash` for Phase 2.
- **floors** — maps the *real flight number* (0 = lowest basement) to the *label* people see on the wall
  (G, 1, 2, 3, 3A, 5 …). KL buildings often skip 4/13/14 or add mezzanines, so labels and flights
  differ. Climbs store flights, so when floors are added below or in between, saving the floor
  list moves logged climbs along with their labels.
- **climbs** — a log, never a running total. `from_flight` → `to_flight`, `floors` is computed.
  Partial climbs are normal (toilet on 6, walk back 6 → 12 = 6 floors). Only climbing up counts.
  `status` is pending / approved / rejected; climbs entered by the admin are approved immediately.
- **proofs** (Phase 2) — metadata of uploaded photos/videos. The file is deleted from Storage as
  soon as the climb is reviewed; the row stays as a record that proof existed.
- **settings** — key/value: default climb floors (stored as labels), later the end date and the
  floor height for landmarks.
- **leaderboard** view — sum of approved floors per active contestant.

## Phases

### Phase 1 — admin and shareable leaderboard
- [x] Admin login (Basic Auth)
- [x] Add / deactivate contestants
- [x] Log climbs with start and end floor (approved immediately), delete mistakes
- [x] Editable floor-label list
- [x] Leaderboard page behind the shared access code, nice on phone and desktop
- [x] `/leaderboard.png` image for email; link previews in Teams when the link carries `?code=`
- [x] Daily keep-alive cron
- [x] Deploy: Supabase project, run migration, Vercel project + environment variables

### Phase 1.1 — first feedback
- [x] Edit contestants (name, email, team)
- [x] Edit logged climbs (contestant, floors, time, note)
- [x] Basement floors and floors above the office; choose the default climb (G → 12)

### Phase 2 — self-service with proof and review
- [x] Personal login links (create / regenerate from the admin page); a new link logs out the old one
- [x] Contestant page: submit a climb (from/to floor, time) with proof, edit or withdraw it while in review
  - Default proof: photo at start floor + photo at end floor, scaled down on the phone before upload
  - Or one short video, at most 50 MB (Supabase free plan limit per file)
  - The photos' original "date taken" (EXIF) is read on the phone and shown to the reviewer. A
    swapped order or more than 10 minutes between the photos gives a warning (with a swap button),
    never a block. Without EXIF, the file date is used and labelled as such.
  - The climb time is filled in from the start photo until the contestant changes it
- [x] Review queue that works well on a phone: approve / reject with reason, approve in batches
- [x] Proof files deleted from Storage immediately after review; daily cleanup of unused uploads
- [x] Storage usage shown on the admin page; uploads refused near the 1 GB limit, asking the
  contestant to tell the challenge host
- [x] 🔥 next to a contestant with 6+ climbs in a day (leaderboard, admin, review) — a streak, not a warning
- Later: deputy reviewer role, notifications

### Phase 3 — fun ✅
- [x] Height comparisons, using a configurable floor height (steps per flight × step height, default
  20 × 17 cm = 3.4 m, set on `/admin/floors`): Menara KL 421 m · Petronas 452 m · Merdeka 118 679 m ·
  Burj Khalifa 828 m · Gunung Tahan 2,187 m · Mount Fuji 3,776 m · Mount Kinabalu 4,095 m ·
  Mount Everest 8,849 m. "1.2× Petronas" on the leaderboard and "My climbs".
- [x] Shared office goal: one progress bar, Merdeka 118 → Kinabalu → Everest → Everest ×2 …
- [x] "This week" tab (Monday–Sunday, Malaysian time) and climber of the week (last week's winner; ties share)
- [x] Badges: 🥾 first climb · 🔥 6 climbs in a day · 📅 10 working days in a row (weekends don't break it) ·
  💯 100 floors · 🏔️ the height of Kinabalu on your own
- [x] Public holidays (`/admin/holidays`) don't break a streak, like weekends
- [x] Share image shows metres and the office goal

### Phase 4 — personal Teams messages
- [x] One Teams workflow (webhook → chat from the Workflows bot); `TEAMS_WEBHOOK_URL` in Vercel
- [x] Messages only on working days, 09:00–18:00 KL, not on public holidays; otherwise they wait in a queue
  (`notifications` table) and Supabase pg_cron calls `/cron/notify` every 15 minutes in office hours
- [x] Climbers: ✅ approved (with rank), not approved (with reason), 🏃 someone passed you (anyone,
  at most once a day, dropped if they're back ahead by then; can be turned off on their page).
  Messages are written at send time and combined into one chat per person.
- [x] Admin: review alerts for every climb or at most every 1/2/4/8/24 hours, test message, message log
- [x] Phase 4.1: switches for all messages and per type (approved, not approved, passed), on the climber's page
  (saved right away) and on the admin's Edit contestant page — migration 004
- No channel posts: group updates are written by hand

### Later
- End date → freeze leaderboard, show winner
- Deputy reviewer
- Optional: Entra ID SSO, audit log of admin edits

## Plan limits to keep in mind
- **Supabase free:** 500 MB database, 1 GB storage, 50 MB per file, pauses after ~7 idle days.
- **Vercel Hobby:** intended for personal, non-commercial use — an office challenge is a grey area.
  Body limit ~4.5 MB per request; one cron run per day.
