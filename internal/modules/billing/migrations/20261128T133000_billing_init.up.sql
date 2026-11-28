-- billing owns invoices. An invoice groups priced charges for one payer; the
-- accounts-receivable open item and the ledger posting are written in the same
-- transaction through the ledger posting port.
create schema if not exists billing;

create table if not exists billing.invoice (
    id             text primary key,
    version     bigint not null default 1,
    company_id     text not null,
    facility_id    text not null,
    encounter_ref  text,
    payer_code     text not null,
    status         text not null check (status in ('draft', 'issued', 'partially_paid', 'paid', 'void')),
    currency       text not null,
    total_minor    bigint not null default 0 check (total_minor >= 0),
    issued_at      timestamptz,
    created_at     timestamptz not null default now()
);

create table if not exists billing.invoice_line (
    id            text primary key,
    version     bigint not null default 1,
    invoice_id    text not null references billing.invoice (id),
    charge_id     text not null,
    amount_minor  bigint not null check (amount_minor >= 0),
    currency      text not null,
    unique (invoice_id, charge_id)
);

create index if not exists billing_invoice_scope_status_idx
    on billing.invoice (company_id, facility_id, status);
