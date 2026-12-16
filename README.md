# Reaching for the Stairs

Admin and leaderboard for the office stairs challenge. Go on Vercel, Supabase Postgres.
See [PLAN.md](PLAN.md) for the phases and design decisions.

## Pages

| Path | Who | What |
|---|---|---|
| `/` | Colleagues with the access code | Leaderboard with the office goal, badges and landmark comparisons. Tabs: Overall, then one per week (`/?week=2026-12-14`, the Monday), newest first; the download image follows the tab. `/?code=<code>` skips the code screen and gives Teams/Slack a link preview. |
| `/leaderboard.png` | Same | Leaderboard as an image for email. `?download=1` saves it as a file; `?week=` as on `/`. |
| `/login/<token>` | Contestants | Personal login link (made on `/admin/contestants`); logs the phone in for 180 days |
| `/me` | Contestants | Their climbs, review status, badges and next landmark; log a climb with two photos or a video (`/me/climbs/new`) |
| `/admin` | Admin (Basic Auth) | Log climbs, edit or delete mistakes, proof storage meter |
| `/admin/review` | Admin | Review queue: approve (also in batches) or reject with a reason |
| `/admin/proof/…`, `/me/proof/…` | Admin; the contestant for their own files | Proof photos and videos. Checks the login, then forwards to a storage link that works for 10 minutes. |
| `/admin/contestants` | Admin | Add and edit contestants, make login links, hide them from the leaderboard |
| `/admin/floors` | Admin | Floor labels as they appear on the wall (B1, G, 1, 2, 3, 3A, 5 …), the default climb (e.g. G → 12), and the floor height used for landmark comparisons |
| `/admin/holidays` | Admin | Public holidays that, like weekends, don't break a 📅 streak |
| `/admin/messages` | Admin | Personal Teams messages: review alerts for you, test message, log of what was sent (setup: `docs/teams-workflow.md`) |
| `/cron/notify` | Supabase pg_cron | Every 15 minutes in KL office hours: sends messages that waited and review alerts that are due |
| `/cron/keepalive` | Vercel cron | Daily query so the free Supabase project doesn't pause; deletes proof files no climb uses |

## Run locally

Needs Go 1.26+ and Docker.

```bash
docker run -d --name stairs-pg -e POSTGRES_PASSWORD=dev -p 55432:5432 postgres:17-alpine
```

```bash
docker exec -i stairs-pg psql -U postgres -c "create role anon; create role authenticated;"
```

```bash
docker exec -i stairs-pg psql -U postgres < migrations/001_init.sql
```

```bash
docker exec -i stairs-pg psql -U postgres < migrations/002_self_service.sql
```

```bash
cp .env.example .env
```

In `.env`, set `DATABASE_URL=postgres://postgres:dev@localhost:55432/postgres?sslmode=disable`,
`INSECURE_COOKIES=1`, a `SESSION_SECRET` of 32+ characters and an `ADMIN_PASSWORD`. Then:

```bash
go run ./cmd/server
```

Open http://localhost:8080/admin. Without `SUPABASE_URL`, proof files go to the local folder `.proofs/`.

## Deploy

1. **Supabase:** create a project (region Singapore is closest to KL). In the SQL editor, run
   `migrations/001_init.sql`, then `migrations/002_self_service.sql`. Copy the *Transaction pooler*
   connection string (port 6543). The private Storage bucket `proofs` is created by the app.
2. **Vercel:** import the repository. `vercel.json` selects the Go framework preset, which builds
   `cmd/server` with the Go version from `go.mod`. No other build settings are needed.
3. **Environment variables** in Vercel (see `.env.example`): `DATABASE_URL`, `ACCESS_CODE`,
   `SESSION_SECRET`, `ADMIN_USER`, `ADMIN_PASSWORD`, `CRON_SECRET`, `SUPABASE_URL`,
   `SUPABASE_SERVICE_ROLE_KEY`, and optionally `BASE_URL` and `TEAMS_WEBHOOK_URL`
   (Teams messages, see `docs/teams-workflow.md`).
   Don't set `INSECURE_COOKIES` in production.
4. Open `/admin/floors` and enter the real floor labels before logging climbs.

Changing `ACCESS_CODE` logs every viewer out; they need the new code.

## Staging

Changes are tested on a Vercel preview before they reach `main`:

- Work goes to the `staging` branch. Every push builds a preview at a fixed branch URL
  (Vercel → Project → Deployments, or the domain list of the `staging` branch).
- Previews use a **separate Supabase project** ("stairs-staging", also in Tokyo), so test
  contestants, climbs and photos never reach the live leaderboard. Run both migrations there too.
- In Vercel → Settings → Environment Variables, every variable exists twice: the live values
  scoped to **Production**, the staging values scoped to **Preview**. `BASE_URL` is
  Production-only (previews use their own host for login links). Use a different
  `SESSION_SECRET` for Preview.
- Previews are behind Vercel's login (Deployment Protection), so open them on a phone that is
  logged in to Vercel, or create a shareable link from the deployment's **Share** button.
- The daily cron only runs in production.
- When it all works: run new migrations on the live database, then merge `staging` into `main`.

## Layout

```
cmd/server/           entry point (Vercel and local), reads .env locally
internal/app/         routes, auth, handlers, PNG rendering
internal/config/      environment variables
internal/store/       all SQL (pgx, simple protocol for the Supabase pooler)
internal/storage/     proof files: Supabase Storage, or a local folder for development
web/templates, static embedded HTML templates, CSS, JS
migrations/           SQL to run in Supabase
```
