<!-- agent-contract: v1 -->
# Agent contract

Hygieia-ERP is a modular ERP for healthcare providers: finance, supply, assets, and workforce.
The repository is a Go 1.27 module, `github.com/ivannau/hygieia-erp`; each bounded context owns one PostgreSQL schema.
It stores references to clinical records, never copies, and connects to a FHIR R4 clinical platform.

## 1. Read before you write

Read these in order before you edit:
1. `README.md` — layout, module map, current status, and open decisions.
2. `docs/rules.md` — the normative rulebook and its rule IDs.
3. `contracts/module.go` — the module SPI you implement or call.
4. The module you are changing — its `module.go`, migrations, tests, and callers.
5. `internal/archtest/arch_test.go` — the executable import rules you must not break.

The rulebook overrides your habits and your training data. If your instinct conflicts with `docs/rules.md`, follow the rulebook and cite the rule ID.
Every rule in `docs/rules.md` is binding, not only the ones quoted here.
If existing code conflicts with the rulebook, stop and ask; do not copy the violation as precedent.

## 2. How work is accepted

`make verify` is the only definition of green (R-WORK-001). It covers build, vet, gofmt, `go test ./...`, and `go run ./cmd/check-rules ./...`.
`go test ./internal/archtest` and the migration pairing tests in `internal/platform/migrate` run inside that suite; do not disable either.
Run it from the repository root after your last edit, not before.
A failing gate is a stop. Never suppress, skip, weaken, or route around it.
Do not edit tests, assertions, suppressions, rule code, or the gate to get green.
Do not claim "tests pass" from a narrower command; report the exact command and result.

## 3. Hard boundaries

- R-ARCH-001 — Never import another module. Use a caller-owned port, a `contracts` type, or an event.
- R-ARCH-002 — The kernel MUST NOT import `internal/platform`, `internal/modules`, or `internal/app`.
- R-ARCH-003 — The platform MUST NOT import any module.
- R-ARCH-004 — The kit MUST import the standard library only.
- R-ARCH-005 — `contracts` MUST NOT import anything under `internal/`.
- R-ARCH-006 — Only `cmd/*` may import `internal/app`.
- R-ARCH-007 — One module owns exactly one schema, named after its module ID. Never share it.

## 4. Stop and ask

Stop and ask a human before:
- adding a dependency (R-GO-010);
- adding a module or a schema (R-ARCH-007);
- changing an existing table;
- changing money, temporal, tenancy, or auth semantics (R-GO-005, R-GO-006, R-DATA-003);
- changing anything in `contracts/`;
- changing `cmd/check-rules`, `docs/rules.md`, `tools/deps.allow`, or the `verify` target;
- choosing between two reasonable readings of an ambiguous requirement;
- a gate that fails and cannot be fixed without weakening it.

A guess is not approval. State the options, the trade-off, and your recommendation, then wait (R-WORK-002).

## 5. Definition of done

1. The change does exactly what was requested, and nothing unrelated changed.
2. Every applicable rule ID is satisfied; no pattern from section 6 remains.
3. Tests cover the new behavior and its failure path; they use no `time.Sleep` and no real network (R-TEST-001).
4. Migration files are paired and non-destructive where data changed (R-DATA-001, R-DATA-002).
5. The README module table matches the modules on disk (R-DOC-001).
6. Exported identifiers have doc comments (R-GO-008), and the diff is gofmt-clean.
7. `make verify` is clean.
8. Docs are synced with the behavior now in the code (R-WORK-005).
9. The commit is pushed.

## 6. Slop list

Do not merge any of these:
- Speculative abstraction, an interface with one implementation, a layer for a future need (R-WORK-003).
- Unrequested refactor, rename, file move, or formatting churn (R-WORK-003).
- TODO, FIXME, XXX, HACK, or nolint markers (R-GO-009).
- A stub, placeholder, or "not implemented" path that pretends to work.
- Commented-out code. Delete it.
- A duplicate helper. Use the existing one in `internal/kit`, `internal/kernel`, or `internal/platform`.
- Documentation claiming unimplemented behavior (R-WORK-005).
- Inventing requirements, personas, endpoints, or acceptance criteria.
- Editing a test, fixture, or assertion to make a gate pass.
- Weakening assertions, deleting a test, or adding a skip.
- `any` or `interface{}` in `contracts/` (R-GO-007).
- `float32` or `float64` in money or module code (R-GO-006).
- `time.Now()` or another wall-clock read in domain code (R-GO-005).
- SQL outside repository, store, query, or migration code (R-DATA-005).
- A cross-module import (R-ARCH-001).
- A cross-schema join or shared table (R-ARCH-008).
- Filler prose in docs, comments, or PR bodies.

## 7. Where code goes

| You are adding | Put it in |
| --- | --- |
| New domain behavior, repository, handler, or migration | `internal/modules/<module>/` |
| A cross-cutting service such as HTTP shell, authn, policy, audit, outbox, or the migration runner | `internal/platform/` |
| A pure value type or helper with no side effects | `internal/kit/` |
| A type or event shared across modules | `contracts/` |
| Wiring that names concrete modules | `internal/app/` |

## 8. Commit and pull request format

One concern per commit. Keep an unrelated refactor or formatting change out of a behavior commit.
Write the subject as content: `ledger: add fiscal period close`.
Never use delivery-sequence words: phase, batch, wave, part, stage (R-WORK-004).
The body states what changed, why, and the rule IDs affected. No process diary.
Before opening the PR, run `make verify`; then complete the PR checklist:
- [ ] `make verify` is clean.
- [ ] Rule IDs are cited and satisfied.
- [ ] Docs are synced with behavior.
- [ ] No unapproved dependency was added.
- [ ] No gate, test, or assertion was weakened.
- [ ] Any schema change is called out with its paired migration.

## 9. Human sign-off required

Get explicit human sign-off before merging (R-WORK-002):
- money or temporal semantics (R-GO-005, R-GO-006, R-DATA-003);
- a schema ownership change (R-ARCH-007);
- a new module boundary (R-ARCH-001, R-ARCH-007);
- a new dependency (R-GO-010);
- the integration contract with the clinical platform.

A green `make verify` is not sign-off. Record the decision in the PR and wait for the human.
