-- Reaching for the Stairs — Phase 2: contestants log their own climbs with proof, the admin reviews.
-- Run once in the Supabase SQL editor, before deploying the Phase 2 code.
-- Only adds columns and indexes, so the Phase 1 code keeps working after running it.

-- When the current personal login link was made (the link itself is only stored as a hash).
alter table contestants add column if not exists login_link_created_at timestamptz;

-- Contestants may edit a climb while it waits for review.
alter table climbs add column if not exists updated_at timestamptz not null default now();

-- One row per proof file. The file is deleted from Storage after review; the row stays.
alter table proofs add column if not exists role text check (role in ('start', 'end', 'video'));
alter table proofs add column if not exists content_type text;
-- When the photo or video was taken: from the file's own metadata ('photo'), or only the
-- file date the phone reported ('file'), which is less reliable.
alter table proofs add column if not exists taken_at timestamptz;
alter table proofs add column if not exists taken_at_source text check (taken_at_source in ('photo', 'file'));

create index if not exists proofs_climb_idx on proofs (climb_id);
create unique index if not exists proofs_live_path_idx on proofs (storage_path) where deleted_at is null;
create unique index if not exists contestants_login_token_idx on contestants (login_token_hash);
