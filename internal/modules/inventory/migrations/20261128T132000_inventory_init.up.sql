-- inventory owns physical stock truth: batches carry expiry so allocation is
-- first-expired-first-out, and movements are append-only evidence.
create schema if not exists inventory;

create table if not exists inventory.item (
    id          text primary key,
    version     bigint not null default 1,
    company_id  text not null,
    facility_id text not null,
    code        text not null,
    display     text not null,
    uom         text not null,
    created_at  timestamptz not null default now(),
    unique (company_id, facility_id, code)
);

create table if not exists inventory.batch (
    id          text primary key,
    version     bigint not null default 1,
    item_id     text not null references inventory.item (id),
    lot         text not null,
    expires_on  date not null,
    quantity    integer not null default 0 check (quantity >= 0),
    created_at  timestamptz not null default now(),
    unique (item_id, lot)
);

create index if not exists inventory_batch_fefo_idx
    on inventory.batch (item_id, expires_on);

create table if not exists inventory.movement (
    id            text primary key,
    company_id    text not null,
    facility_id   text not null,
    item_id       text not null references inventory.item (id),
    batch_id      text references inventory.batch (id),
    quantity      integer not null check (quantity <> 0),
    reason        text not null,
    source_event  text not null unique,
    occurred_at   timestamptz not null
);
