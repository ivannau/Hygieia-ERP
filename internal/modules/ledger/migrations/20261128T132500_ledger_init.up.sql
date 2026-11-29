-- ledger is the book of record and the sink of the module graph: it depends on
-- no other domain module. Every journal line carries debit or credit, never
-- both, which the per-line check constraint enforces. A journal balances
-- because the posting service enforces equal debit and credit totals; the
-- database enforces only the per-line exclusive-or, never the balance.
create schema if not exists ledger;

create table if not exists ledger.account (
    id          text primary key,
    version     bigint not null default 1,
    company_id  text not null,
    code        text not null,
    name        text not null,
    kind        text not null check (kind in ('asset', 'liability', 'equity', 'revenue', 'expense')),
    created_at  timestamptz not null default now(),
    unique (company_id, code)
);

create table if not exists ledger.fiscal_period (
    company_id  text not null,
    version     bigint not null default 1,
    period      text not null,
    status      text not null check (status in ('open', 'closed')),
    closed_at   timestamptz,
    primary key (company_id, period)
);

create table if not exists ledger.journal (
    id          text primary key,
    company_id  text not null,
    facility_id text not null,
    period      text not null,
    source      text not null,
    source_id   text not null,
    posted_at   timestamptz not null default now(),
    unique (company_id, source, source_id)
);

create table if not exists ledger.journal_line (
    id            text primary key,
    journal_id    text not null references ledger.journal (id),
    account_id    text not null references ledger.account (id),
    debit_minor   bigint not null default 0 check (debit_minor >= 0),
    credit_minor  bigint not null default 0 check (credit_minor >= 0),
    currency      text not null,
    check ((debit_minor = 0) <> (credit_minor = 0))
);
