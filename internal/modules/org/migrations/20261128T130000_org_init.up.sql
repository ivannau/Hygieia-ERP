-- org owns the legal-entity and facility structure. A company is the accounting
-- entity; a facility is the operating site and the owner of the facility
-- timezone that every local-time conversion resolves against.
create schema if not exists org;

create table if not exists org.company (
    id          text primary key,
    version     bigint not null default 1,
    code        text not null unique,
    name        text not null,
    created_at  timestamptz not null default now()
);

create table if not exists org.facility (
    id          text primary key,
    version     bigint not null default 1,
    company_id  text not null references org.company (id),
    code        text not null,
    name        text not null,
    timezone    text not null,
    created_at  timestamptz not null default now(),
    unique (company_id, code)
);
