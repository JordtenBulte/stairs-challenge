-- Reaching for the Stairs — Phase 4.1: contestants choose which Teams messages they get.
-- Run once in the Supabase SQL editor (staging and live), BEFORE deploying the code that uses it:
-- with Teams messages on, that code reads these columns.

-- One switch for all messages, and one per type ("someone passed you" is notify_overtaken, from 003).
alter table contestants add column if not exists notify_enabled  boolean not null default true;
alter table contestants add column if not exists notify_approved boolean not null default true;
alter table contestants add column if not exists notify_rejected boolean not null default true;
