drop table if exists fixture.retired;
drop schema if exists fixture_old cascade;
alter table fixture.current drop column legacy;
truncate fixture.current;
