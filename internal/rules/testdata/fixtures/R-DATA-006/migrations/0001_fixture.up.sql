create table if not exists example.thing (
    id text primary key,
    created_at timestamptz not null default now()
);
