# Hygieia-ERP

Open-source ERP for healthcare providers. It runs standalone — a clinic or a
hospital can use it for finance, supply, assets, and workforce without any
clinical system — and it connects to a FHIR R4 clinical platform (Hygieia or any
other) when one exists.

Repository: `Hygieia-ERP`. Go module path: `github.com/ivannau/hygieia-erp`.

## What this is not

- **Not a clinical system.** Patient, Encounter, and clinical records belong to
  the HIS. This service stores references, never clinical copies.
- **Not a monolith with folders.** Boundaries are enforced by tests, not by
  convention (see `internal/archtest`).
- **Not runtime-loadable.** Go links modules at build time. "Installing" a
  module means adding it to the composition root, enabling it, and running its
  migrations.

## Layout

```text
cmd/                one binary per role: api, worker, migrate
contracts/          the only public surface: module SPI, event envelope, route, permission
internal/kernel/    graph-independent foundation: errors, clock, ids, tenancy, config, registry
internal/kit/       pure helpers: money, temporal (stdlib only, no side effects)
internal/platform/  cross-cutting services: http shell, authn, policy, audit, outbox, migrations
internal/modules/   bounded contexts; each owns one PostgreSQL schema
internal/rules/     the rule checker behind cmd/check-rules
internal/app/       composition root: the only place that lists concrete modules
```

## Boundary rules

1. `contracts` imports nothing from `internal/`.
2. `internal/kit` imports the standard library only.
3. `internal/kernel` never imports `internal/platform` or `internal/modules`.
4. `internal/platform` never imports a module.
5. A module never imports another module. Modules talk through `contracts` and
   through events.
6. Every module owns exactly one PostgreSQL schema. There are **no**
   cross-schema foreign keys and **no** cross-module joins.

These rules are executable: `go test ./internal/archtest`.

## Database

`make test-integration` is the manual database gate. It runs the repository and
idempotency suites against a real PostgreSQL server: the claim and replay path
end to end, concurrent identical POSTs that must produce one row and one id, a
reused key, an expired record, the retention sweep, and statement-timeout
classification. Apply the migrations first, then point `ERP_TEST_DSN` at the
database:

```sh
ERP_TEST_DSN='postgres://erp:erp@127.0.0.1:5552/erp?sslmode=disable' make test-integration
```

The suite skips itself when `ERP_TEST_DSN` is unset. `make verify` compiles
those tests but does not run them, because they carry the `integration` build
tag.

## Formal models

`specs/` holds TLA+ models for the concurrent state machines: journal posting
against period close, and the invoice lifecycle. `scripts/tla.sh` pins the model
checker to a version and SHA-256, verifies each model, and also runs a mutant
that must violate its invariant, so a model that stops detecting the bug fails
the build. `make verify` runs them; Java 21 or newer is required.

## Rules for humans and agents

`docs/rules.md` is the normative rulebook: numbered rules, each with the gate
that enforces it. `make verify` runs build, vet, gofmt, tests, and the rule
checker; it is the only definition of green.

Agent-specific instructions are kept out of this repository. A local,
unversioned agent contract may add stricter rules on top of the rulebook; it
must never weaken one.

## Module map

| Module | Owns | Depends on |
| --- | --- | --- |
| `org` | company and facility structure, facility timezone | — |
| `party` | shared identity master (person/organisation) | `org` |
| `pricing` | billable items, price lists, payer contracts | `org` |
| `chargecapture` | clinical charge intents, unpriced queue | `org`, `party`, `pricing` |
| `inventory` | items, batches, expiry, movements (FEFO) | `org` |
| `ledger` | chart of accounts, journals, fiscal periods | `org` |
| `billing` | invoices, invoice lines (AR lands here) | `org`, `party`, `chargecapture`, `ledger` |
| `claims` | claim submission and adjudication (coded diagnoses) | `org`, `party` |

Planned, not created yet: `ap`, `treasury`, `procurement`, `asset`,
`workforce`.

## Topology

`office` (ERP alone) is the default profile; `clinical` runs a FHIR R4 platform
alone; `unified` runs both with exactly one authoritative owner per capability.
[docs/topology.md](docs/topology.md) is the normative plan for the profiles, the
ownership matrix, the FHIR surface rule, and the transition to `unified`; claims
ownership there is authoritative for draft claims, coded diagnoses, submission,
adjudication, and void. Claim diagnosis reads and writes are restricted to a
configured role; payment posting and a payer connector remain `[planned]`.
Payment posting design context lives in [docs/claims-design.md](docs/claims-design.md)
and remains `[planned]`.

## Quickstart

```sh
make verify                   # build, vet, gofmt, tests, rule checker, TLA+ models
DATABASE_URL='postgres://erp:erp@127.0.0.1:5552/erp?sslmode=disable' \
  go run ./cmd/erp-api        # serves /healthz and /readyz on :8080
go run ./cmd/erp-migrate -list
```

`erp-api` needs `DATABASE_URL` and `IDEMPOTENCY_FINGERPRINT_KEY` (base64, at
least 32 bytes; generate with `openssl rand -base64 32`). In development an
unset key falls back to the fixed development key, which is rejected outside
development. `erp-worker` needs `DATABASE_URL` and runs the idempotency
retention sweep every hour. `/readyz` reports the database it is connected to.
Apply migrations with the runner, which records them in
`platform.schema_migrations` and refuses an out-of-order file:

```sh
DATABASE_URL='postgres://erp:erp@127.0.0.1:5552/erp?sslmode=disable' make migrate-up
```

Development requests carry identity through headers while no OIDC verifier is
wired: `X-Dev-Subject`, `X-Dev-Roles`, `X-Dev-Company`, `X-Dev-Facility`.

Claim diagnosis reads and writes require one role from `CLAIMS_DIAGNOSIS_ROLES`,
a comma-separated list that defaults to `claims-reviewer` when unset. Setting it
to an empty value denies all diagnosis access. Every other permission still falls
back to `policy.AllowAll`.

## Status

The module graph, HTTP shell with the permission gate, migration planner, and
money/temporal primitives are in place. A PostgreSQL adapter (pool, transaction
manager, error mapping, retry of serialization failures) backs the `org`,
`party`, `claims`, `ledger`, and `billing` repositories. The `org`, `party`,
`claims`, and `billing` endpoints persist with optimistic concurrency and
`ETag`/`If-Match`. The `claims` module serves draft claims, coded lines,
role-gated diagnosis codes, submission, and adjudication. The `billing` module
serves draft invoices and their lines, issue, and void; payments, accounts
receivable, and ledger posting remain planned. The `ledger` module serves
chart-of-accounts entries and balanced journals as immutable resources, and opens
and closes fiscal periods, guarding the close with `ETag`/`If-Match`. Every other
permission still falls back to `policy.AllowAll`.

`/api/v1` answers failures with RFC 9457 `application/problem+json` and success
with the resource itself; collections are `{items, next_cursor}` with keyset
paging. A stale precondition is 412, an absent resource 404, a semantic failure
422 with per-field `errors[]`. Every POST claims its `Idempotency-Key` in the
same transaction as the mutation; a replay returns the stored response marked
`Idempotency-Replayed`, a reused key with another body is 422, and an expired
record is 410. Handler and shell tests run in `make verify`; the integration
suite needs a database.

`make migrate-up` applies module migrations and records them; `make migrate-list`
prints the plan without a database.

## Decisions

- **Tenancy** — the tenant is the institution and the tenant boundary is a
  database. Self-hosted and dedicated hosted run one database per deployment;
  pooled hosting runs one database per institution on a shared application tier.
- **Identity** — always OIDC; the ERP stores no passwords, and a self-hosted
  deployment ships a reference provider.
- **Frontend** — server-rendered Go with vendored HTMX by default; React only for
  workspaces that need rich client state.
- **Claim diagnoses** — stored as system plus code only; `claims.diagnosis.read`
  and `claims.diagnosis.write` require a role from `CLAIMS_DIAGNOSIS_ROLES`
  (default `claims-reviewer`), and an empty list denies both. Other permissions
  still fall back to `policy.AllowAll`; minimum-necessary and break-glass access
  remain planned.

## Open decisions

- **License** — recommended `AGPL-3.0-only` with a contributor agreement, applied
  only on the owner's explicit confirmation.
- **Transactional outbox and audit persistence** — the pgx adapter and
  `migrate.Store` exist; transactional outbox and audit persistence remain open.
