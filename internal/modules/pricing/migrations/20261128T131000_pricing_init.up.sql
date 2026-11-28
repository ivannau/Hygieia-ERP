-- pricing owns what is billable and at what price. An item here is not the same
-- model as an inventory item or a clinical orderable: only the code crosses.
create schema if not exists pricing;

create table if not exists pricing.item (
    id           text primary key,
    version     bigint not null default 1,
    company_id   text not null,
    facility_id  text not null,
    code         text not null,
    code_system  text not null,
    display      text not null,
    billable     boolean not null default true,
    created_at   timestamptz not null default now(),
    unique (company_id, facility_id, code_system, code)
);

create table if not exists pricing.price (
    id            text primary key,
    version     bigint not null default 1,
    item_id       text not null references pricing.item (id),
    payer_code    text not null,
    amount_minor  bigint not null check (amount_minor >= 0),
    currency      text not null,
    valid_from    date not null,
    valid_to      date,
    created_at    timestamptz not null default now(),
    check (valid_to is null or valid_to >= valid_from)
);

create unique index if not exists pricing_price_window_key
    on pricing.price (item_id, payer_code, valid_from);
