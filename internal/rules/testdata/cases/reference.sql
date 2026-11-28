select id from example.record;
select id from billing.invoice;
insert into ledger.journal (id) values ('fixture');
update party.party set display_name = 'fixture';
select 1 from example.record join org.company on true;
