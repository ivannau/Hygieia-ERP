create table if not exists fixture.record (
    id          text primary key,
    occurred_at timestamp not null,
    total       numeric(12, 2) not null,
    ratio       real not null,
    weight      double precision
);

-- Comments are not schema: created_at timestamp and total numeric are fine.
