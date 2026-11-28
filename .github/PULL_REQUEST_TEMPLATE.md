## Summary

<!-- One concern. Describe the behavior change and why it is needed. -->

## Checklist

- [ ] `make verify` is clean; the exact command and result are in Verification.
- [ ] The change complies with the cited rule IDs in `docs/rules.md`.
- [ ] Docs are synced with behavior and claim nothing unimplemented (R-WORK-005).
- [ ] No new dependency. If approved, it is recorded in `tools/deps.allow` (R-GO-010).
- [ ] No gate or test was weakened: no assertion relaxed, no skip, no suppression.
- [ ] Schema impact is stated below. If present, the migration pair is included (R-DATA-001).
- [ ] Human sign-off is recorded where money, temporal, schema, module, dependency, or integration semantics changed.

## Rule IDs

## Schema and migration impact

## Verification

```
make verify
```
