# Reaching for the Stairs

Admin and leaderboard for the office stairs challenge. Go on Vercel, Supabase Postgres.
See [PLAN.md](PLAN.md) for the phases and design decisions.

## Pages

| Path | Who | What |
|---|---|---|
| `/` | Colleagues with the access code | Leaderboard. `/?code=<code>` skips the code screen and gives Teams/Slack a link preview. |
| `/leaderboard.png` | Same | Leaderboard as an image for email. `?download=1` saves it as a file. |
| `/admin` | Admin (Basic Auth) | Log climbs, edit or delete mistakes |
| `/admin/contestants` | Admin | Add and edit contestants, hide them from the leaderboard |
| `/admin/floors` | Admin | Floor labels as they appear on the wall (B1, G, 1, 2, 3, 3A, 5 …), and the default climb (e.g. G → 12) |
| `/cron/keepalive` | Vercel cron | Daily query so the free Supabase project doesn't pause |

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
cp .env.example .env
```

In `.env`, set `DATABASE_URL=postgres://postgres:dev@localhost:55432/postgres?sslmode=disable`,
`INSECURE_COOKIES=1`, a `SESSION_SECRET` of 32+ characters and an `ADMIN_PASSWORD`. Then:

```bash
go run ./cmd/server
```

Open http://localhost:8080/admin.

## Deploy

1. **Supabase:** create a project (region Singapore is closest to KL). In the SQL editor, run
   `migrations/001_init.sql`. Copy the *Transaction pooler* connection string (port 6543).
2. **Vercel:** import the repository. `vercel.json` selects the Go framework preset, which builds
   `cmd/server` with the Go version from `go.mod`. No other build settings are needed.
3. **Environment variables** in Vercel (see `.env.example`): `DATABASE_URL`, `ACCESS_CODE`,
   `SESSION_SECRET`, `ADMIN_USER`, `ADMIN_PASSWORD`, `CRON_SECRET`, and optionally `BASE_URL`.
   Don't set `INSECURE_COOKIES` in production.
4. Open `/admin/floors` and enter the real floor labels before logging climbs.

Changing `ACCESS_CODE` logs every viewer out; they need the new code.

## Layout

```
cmd/server/           entry point (Vercel and local), reads .env locally
internal/app/         routes, auth, handlers, PNG rendering
internal/config/      environment variables
internal/store/       all SQL (pgx, simple protocol for the Supabase pooler)
web/templates, static embedded HTML templates, CSS, JS
migrations/           SQL to run in Supabase
```
