-- Reaching for the Stairs — Phase 4: personal Teams messages.
-- Run once in the Supabase SQL editor (staging and live), before deploying the Phase 4 code.
-- Only adds a column and a table, so the Phase 3 code keeps working after running it.

-- Contestants can turn off "someone passed you" messages on their own page.
alter table contestants add column if not exists notify_overtaken boolean not null default true;

-- The message queue. Messages are only sent on working days during KL office hours; outside
-- them they wait here. The text is written at send time, so it's never stale.
create table if not exists notifications (
    id            uuid primary key default gen_random_uuid(),
    kind          text not null check (kind in ('approved', 'rejected', 'overtaken', 'review', 'test')),
    contestant_id uuid references contestants (id) on delete cascade, -- who gets it (null: the admin)
    climb_id      uuid references climbs (id) on delete cascade,      -- approved / rejected
    about_id      uuid references contestants (id) on delete cascade, -- overtaken: who passed
    recipient     text,                 -- email it went to, filled in when sent
    created_at    timestamptz not null default now(),
    claimed_at    timestamptz,          -- a sender is working on it
    attempts      int not null default 0,
    sent_at       timestamptz,
    dropped       text,                 -- why it was skipped (opted out, back ahead …)
    error         text                  -- last failure
);
create index if not exists notifications_waiting_idx on notifications (created_at)
    where sent_at is null and dropped is null;

alter table notifications enable row level security;
do $$
begin
    if exists (select 1 from pg_roles where rolname = 'anon') then
        revoke all on notifications from anon, authenticated;
    end if;
end $$;
