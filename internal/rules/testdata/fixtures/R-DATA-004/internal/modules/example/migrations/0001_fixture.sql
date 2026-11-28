create table if not exists example.record (
    id     text primary key,
    other  text references billing.invoice (id)
);

select id from example.record;
select id from billing.invoice;
insert into party.party (id) values ('fixture');
update ledger.journal set source = 'fixture';
select 1 from example.record join org.company on true;
