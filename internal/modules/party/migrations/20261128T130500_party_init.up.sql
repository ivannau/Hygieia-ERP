-- party is the shared identity master: persons and organisations with no
-- clinical meaning. Clinical identity is bound through the HIS integration and
-- stored as external_ref, never copied into this schema.
create schema if not exists party;

create table if not exists party.party (
    id            text primary key,
    version     bigint not null default 1,
    company_id    text not null,
    facility_id   text not null,
    kind          text not null check (kind in ('person', 'organization')),
    display_name  text not null,
    external_ref  text,
    created_at    timestamptz not null default now(),
    updated_at    timestamptz not null default now()
);

create index if not exists party_party_scope_idx
    on party.party (company_id, facility_id);

create unique index if not exists party_party_external_ref_key
    on party.party (company_id, external_ref)
    where external_ref is not null;

create index if not exists party_party_scope_name_idx
    on party.party (company_id, facility_id, display_name, id);
