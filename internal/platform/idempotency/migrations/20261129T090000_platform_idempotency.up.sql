-- platform.idempotency stores one row per POST idempotency key so a replay can
-- return the original response without re-executing the command. Claim and
-- completion share the command transaction; a committed row always carries a
-- response.
create schema if not exists platform;

create table if not exists platform.idempotency (
    id                     text        primary key,
    version                bigint      not null default 1,
    idempotency_class      text        not null check (idempotency_class in ('business', 'money')),
    scope_digest           bytea       not null,
    idempotency_key        text        not null,
    company_id             text        not null,
    facility_id            text        not null,
    fingerprint            bytea       not null,
    fingerprint_key_id     text        not null,
    response_status        smallint,
    response_location      text,
    response_etag          text,
    response_content_type  text        not null default '',
    response_body          bytea,
    completed_at           timestamptz,
    tombstoned_at          timestamptz,
    created_at             timestamptz not null default now(),
    response_expires_at    timestamptz not null,
    expires_at             timestamptz not null,
    constraint idempotency_scope_size  check (octet_length(scope_digest) = 32),
    constraint idempotency_fingerprint check (octet_length(fingerprint) = 32),
    constraint idempotency_key_shape   check (char_length(idempotency_key) between 8 and 128),
    constraint idempotency_completion  check ((response_status is null) = (completed_at is null)),
    constraint idempotency_status      check (response_status is null or response_status between 200 and 299),
    constraint idempotency_created     check (response_status is distinct from 201
                                              or (response_location is not null and response_etag is not null)),
    constraint idempotency_body        check (idempotency_class <> 'business'
                                              or response_status is null
                                              or response_status = 204
                                              or tombstoned_at is not null
                                              or response_body is not null),
    constraint idempotency_class_body  check (idempotency_class = 'business' or response_body is null),
    constraint idempotency_content_type check ((response_body is null) = (response_content_type = '')),
    constraint idempotency_horizon     check (response_expires_at <= expires_at),
    constraint idempotency_tombstone   check (tombstoned_at is null or (completed_at is not null and response_body is null)),
    constraint idempotency_version     check (completed_at is null or version >= 2)
);

create unique index if not exists platform_idempotency_scope_key
    on platform.idempotency (scope_digest, idempotency_key);
create index if not exists platform_idempotency_response_expiry_idx
    on platform.idempotency (response_expires_at) where tombstoned_at is null;
create index if not exists platform_idempotency_expiry_idx
    on platform.idempotency (expires_at);
