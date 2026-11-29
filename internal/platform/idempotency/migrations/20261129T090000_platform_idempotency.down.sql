-- Development convenience only; the platform schema and the migration ledger
-- stay in place.
drop table if exists platform.idempotency;
