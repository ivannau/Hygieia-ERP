-- claims owns the claim register: one header per claim, its coded billable
-- lines, and its coded diagnoses. Cross-module references (patient, payer, and
-- source) stay opaque text, so every foreign key points inside this schema.
create schema if not exists claims;

create table if not exists claims.claim (
    id                 text primary key,
    version            bigint not null default 1,
    company_id         text not null,
    facility_id        text not null,
    patient_party_id   text not null,
    payer_code         text not null,
    payer_member_ref   text,
    service_start      date not null,
    service_end        date not null,
    currency           text not null,
    claimed_minor      bigint not null default 0 check (claimed_minor >= 0),
    approved_minor     bigint check (approved_minor >= 0),
    status             text not null check (status in ('draft', 'submitted', 'accepted', 'rejected', 'void')),
    payer_claim_ref    text,
    submitted_at       timestamptz,
    decided_at         timestamptz,
    created_at         timestamptz not null default now(),
    updated_at         timestamptz not null default now(),
    constraint claim_period        check (service_end >= service_start),
    constraint claim_approved      check (approved_minor is null or approved_minor <= claimed_minor),
    constraint claim_amounts       check (
        (status in ('draft', 'submitted', 'void') and approved_minor is null)
        or (status = 'accepted' and approved_minor is not null)
        or (status = 'rejected' and approved_minor is null)
    ),
    constraint claim_submitted     check (
        status not in ('submitted', 'accepted', 'rejected') or submitted_at is not null
    ),
    constraint claim_decided       check (
        (status in ('accepted', 'rejected')) = (decided_at is not null)
    ),
    constraint claim_draft_clean   check (
        status <> 'draft'
        or (payer_claim_ref is null and submitted_at is null and decided_at is null)
    )
);

create table if not exists claims.claim_line (
    id           text primary key,
    version      bigint not null default 1,
    claim_id     text not null references claims.claim (id),
    line_no      integer not null check (line_no >= 1),
    code_system  text not null,
    code         text not null,
    amount_minor bigint not null check (amount_minor >= 0),
    currency     text not null,
    source_ref   text,
    created_at   timestamptz not null default now(),
    unique (claim_id, line_no)
);

create table if not exists claims.claim_diagnosis (
    id                 text primary key,
    version            bigint not null default 1,
    claim_id           text not null references claims.claim (id),
    system             text not null,
    code               text not null,
    sequence           integer not null check (sequence >= 1),
    primary_diagnosis  boolean not null default false,
    created_at         timestamptz not null default now(),
    unique (claim_id, sequence),
    unique (claim_id, system, code)
);

create unique index if not exists claims_claim_diagnosis_one_primary_idx
    on claims.claim_diagnosis (claim_id) where primary_diagnosis;

create index if not exists claims_claim_scope_list_idx
    on claims.claim (company_id, facility_id, created_at, id);
create index if not exists claims_claim_scope_status_idx
    on claims.claim (company_id, facility_id, status, created_at);
create index if not exists claims_claim_patient_idx
    on claims.claim (company_id, facility_id, patient_party_id, created_at);
create unique index if not exists claims_claim_payer_ref_key
    on claims.claim (company_id, payer_code, payer_claim_ref)
    where payer_claim_ref is not null;
