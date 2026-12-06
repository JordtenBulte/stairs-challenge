# Teams messages: setup

The app sends personal chat messages in Teams through **one Teams workflow** (Power Automate).
The app posts each message to the workflow's webhook URL; the workflow posts it as a chat from the
**Workflows** bot to the person whose email is in the message.

Messages only go out on working days, 09:00–18:00 KL time, not on weekends or the public holidays
on `/admin/holidays`. Outside those hours they wait in the database, and a scheduled call from
Supabase sends them when office hours start.

## 1. Build the workflow (about 10 minutes)

Use Power Automate in the browser: it's easier than the Workflows app inside Teams.

1. Go to **make.powerautomate.com** and sign in with your work account.
2. **Create** → **Instant cloud flow** → name it `Stairs messages` → pick the trigger
   **When a Teams webhook request is received** → **Create**.
3. Open the trigger and set **Who can trigger the flow** to **Anyone**.
   (The app isn't a Microsoft account; the secret URL is what protects it.)
4. **+ New step** (or the **+** under the trigger) → search **Post card in a chat or channel**
   (Microsoft Teams) and add it. Fill it in:

   | Field | Value |
   |---|---|
   | Post as | **Flow bot** |
   | Post in | **Chat with Flow bot** |
   | Recipient | an **expression** (the *fx* button): `triggerBody()?['recipient']` |
   | Adaptive Card | an **expression**: `triggerBody()?['attachments'][0]['content']` |

   If the Adaptive Card field refuses the expression, use
   `string(triggerBody()?['attachments'][0]['content'])` instead.
5. **Save**. Open the trigger again: it now shows the **HTTP URL**. Copy it.

The URL works like a password: anyone who has it can post messages through your workflow.
Only put it in Vercel.

## 2. Put the URL in Vercel

Vercel → the project → **Settings → Environment Variables**:

| Name | Value | Environments |
|---|---|---|
| `TEAMS_WEBHOOK_URL` | the HTTP URL from step 1.5 | Production and Preview |
| `NOTIFY_ANY_TIME` | `1` | **Preview only**: staging then ignores office hours, so you can test any time |

Redeploy (Deployments → the latest one → ⋯ → Redeploy) for the variables to take effect.

One workflow is enough for both: who gets a message depends on the emails in each database.
On staging, only put your own email on test contestants, so tests never reach colleagues.

## 3. Run the database migration

In the Supabase SQL editor, run `migrations/003_notifications.sql` and
`migrations/004_message_preferences.sql`: first on the staging project, later on the live project
before the code goes to `main`.

## 4. Test

1. `/admin/messages` → enter your work email for review alerts → **Save**.
2. **Send a test message**. It should arrive in Teams within a minute, as a chat from
   **Workflows**. The test goes out right away, also outside office hours.
3. Not arriving? Power Automate → **My flows** → `Stairs messages` → the run history shows each
   call and what went wrong (for example an unknown recipient).

## 5. Schedule the sending (live project only)

Messages caused by an approval or upload during office hours go out right away. Messages that waited
overnight, and review alerts that are due, need a scheduled call. Vercel's free plan only allows one
cron a day, so Supabase does it:

1. Supabase (the **live** project) → **Database → Extensions** → enable **pg_cron** and **pg_net**.
2. SQL editor → run this, with the live site's address and the production `CRON_SECRET`:

```sql
select cron.schedule(
  'stairs-notify',
  '*/15 1-9 * * 1-5',  -- every 15 minutes, 09:00–17:45 KL time (01:00–09:45 UTC), Monday to Friday
  $$
  select net.http_get(
    url     := 'https://stairs-challenge-alpha.vercel.app/cron/notify',
    headers := jsonb_build_object('Authorization', 'Bearer YOUR_CRON_SECRET')
  );
  $$
);
```

The app checks public holidays itself, so the schedule doesn't need to know about them.

To check it's running:

```sql
select status, return_message, start_time from cron.job_run_details order by start_time desc limit 5;
select status_code, content, created from net._http_response order by created desc limit 5;
```

The response should read like `ok, sent 2, failed 0, skipped 0, …` or
`ok, outside office hours until …`. To stop it: `select cron.unschedule('stairs-notify');`

Staging doesn't need the schedule: with `NOTIFY_ANY_TIME=1`, messages go out right away.

## Good to know

- The workflow runs under your Microsoft account. If your account is disabled, messages stop;
  you can add a co-owner to the flow in Power Automate.
- Climbers choose which messages they get on their own page (one switch for all, one per type);
  you can change it for them on **Edit contestant**.
- Climbers without an email address, or hidden from the leaderboard, get no messages; the log on
  `/admin/messages` shows them as skipped.
- If Teams is down, a message is tried up to 3 times (once per scheduled run); approvals and
  uploads never wait for it.
