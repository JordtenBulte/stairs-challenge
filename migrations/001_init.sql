-- Reaching for the Stairs — initial schema.
-- Run once in the Supabase SQL editor (or: psql "$DATABASE_URL" -f migrations/001_init.sql).

create extension if not exists pgcrypto;

create table contestants (
    id               uuid primary key default gen_random_uuid(),
    display_name     text not null check (length(trim(display_name)) > 0),
    email            text unique,
    department       text,
    role             text not null default 'contestant'
                     check (role in ('contestant', 'reviewer', 'admin')),
    login_token_hash bytea,                -- Phase 2: sha256 of the personal login token
    active           boolean not null default true,
    created_at       timestamptz not null default now()
);

-- Real flight number (0 = ground floor) → the label people see on the wall.
-- KL buildings often skip 4/13/14 or add mezzanines, so labels and flights can differ.
create table floors (
    flight smallint primary key check (flight >= 0),
    label  text not null check (length(trim(label)) > 0)
);

insert into floors (flight, label)
select n, case when n = 0 then 'G' else n::text end
from generate_series(0, 12) as n;

create table climbs (
    id            uuid primary key default gen_random_uuid(),
    contestant_id uuid not null references contestants (id) on delete cascade,
    from_flight   smallint not null references floors (flight),
    to_flight     smallint not null references floors (flight),
    floors        smallint generated always as (to_flight - from_flight) stored,
    climbed_at    timestamptz not null default now(),
    status        text not null default 'pending'
                  check (status in ('pending', 'approved', 'rejected')),
    source        text not null default 'self' check (source in ('admin', 'self')),
    note          text,
    reject_reason text,
    reviewed_by   text,
    reviewed_at   timestamptz,
    created_at    timestamptz not null default now(),
    check (from_flight < to_flight)
);

create index climbs_contestant_idx on climbs (contestant_id);
create index climbs_status_idx on climbs (status);
create index climbs_climbed_at_idx on climbs (climbed_at desc);

-- Phase 2: proof files. The Storage object is deleted after review; the row stays.
create table proofs (
    id           uuid primary key default gen_random_uuid(),
    climb_id     uuid not null references climbs (id) on delete cascade,
    storage_path text,
    kind         text not null check (kind in ('photo', 'video')),
    bytes        bigint,
    deleted_at   timestamptz,
    created_at   timestamptz not null default now()
);

create table settings (
    key   text primary key,
    value text not null
);

create view leaderboard with (security_invoker = true) as
select c.id,
       c.display_name,
       c.department,
       coalesce(sum(cl.floors) filter (where cl.status = 'approved'), 0)::int as floors,
       count(cl.id) filter (where cl.status = 'approved')::int               as climbs,
       max(cl.climbed_at) filter (where cl.status = 'approved')               as last_climb_at
from contestants c
left join climbs cl on cl.contestant_id = c.id
where c.active
group by c.id;

-- Only the Go backend (connecting as the database owner) may touch these tables.
-- RLS without policies + revoked grants keeps Supabase's public REST API out.
alter table contestants enable row level security;
alter table floors      enable row level security;
alter table climbs      enable row level security;
alter table proofs      enable row level security;
alter table settings    enable row level security;

revoke all on contestants, floors, climbs, proofs, settings, leaderboard from anon, authenticated;
