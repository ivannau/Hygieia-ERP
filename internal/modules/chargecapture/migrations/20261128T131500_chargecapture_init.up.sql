-- chargecapture records what was delivered without pricing it. source_event is
-- the idempotency key, so a replayed clinical event can never double a charge.
create schema if not exists chargecapture;

create table if not exists chargecapture.charge (
    id             text primary key,
    version     bigint not null default 1,
    company_id     text not null,
    facility_id    text not null,
    encounter_ref  text not null,
    party_id       text not null,
    code           text not null,
    code_system    text not null,
    quantity       integer not null check (quantity > 0),
    status         text not null check (status in ('unpriced', 'priced', 'invoiced', 'void')),
    source_event   text not null unique,
    occurred_at    timestamptz not null,
    created_at     timestamptz not null default now()
);

create index if not exists chargecapture_charge_scope_status_idx
    on chargecapture.charge (company_id, facility_id, status);
