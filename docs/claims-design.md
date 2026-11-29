# Claims module design

> **Status: Approved design. Slices 1–4 implemented.** The `claims` module, schema, draft create/read/list/update routes, role-gated diagnosis routes, and the submit, decision, and void transitions exist. Payment posting, the payer connector, and full role-based access control remain planned.
>
> **Ships as:** `internal/modules/claims`, schema `claims`, migration pair `20261129T100000_claims_init.up.sql` / `.down.sql`.

## 1. Scope

### First release

A manual claim register for the `office` profile. A facility user records a claim for a patient, submits it to a payer, and records the payer's decision. The module owns submission and adjudication state; it does not call a payer.

- Claim header: patient, payer code, member reference, service period, currency, status, totals, payer reference, timestamps.
- Claim lines: coded billable items with minor-unit amounts and an optional opaque source reference.
- Coded diagnoses: `system` plus `code` only, no narrative, results, notes, or attachments. Separate endpoint and permissions; never part of a POST body.
- Create, read, list, update draft, submit, decide, void.
- Idempotent POSTs through the existing HTTP shell; `If-Match` on every mutation after create.
- Optimistic concurrency on every write.

### Explicitly not in the first release

- Payer connector, FHIR `Claim`/`ClaimResponse`, outbox events, or any outbound call.
- Payment posting, AR settlement, or a `paid` claim state. Payment belongs to billing/AR.
- Invoice or charge validation. `source_ref` is an opaque reference; a read port from billing or chargecapture is a later change.
- Claim resubmission or adjustment after a decision; a rejected claim is terminal and a new claim is created.
- Audit persistence. The audit recorder still logs; a durable claims audit trail is a separate change.
- UI, TLA+ model, or a new dependency.
- Clinical content. Diagnoses are billing codes, not clinical records.

## 2. Sign-off required

| ID | Decision | Recommendation |
| --- | --- | --- |
| A1 | Add the `claims` module and schema (R-ARCH-007: new module boundary and schema). | Approve. Owns one schema, named `claims`; no data migration because the schema is new. |
| A2 | Store claim-required coded diagnoses as `system` + `code` only, behind `claims.diagnosis.read` and `claims.diagnosis.write`; no narrative, results, notes, or attachments. | Approve. The role gate is implemented: both permissions require a role from `CLAIMS_DIAGNOSIS_ROLES` (default `claims-reviewer`; an empty list denies), while every other permission still falls back to `policy.AllowAll`. This is diagnosis role enforcement, not full RBAC; minimum-necessary and break-glass remain planned. |
| A3 | First-release lifecycle: `draft → submitted → accepted \| rejected`, and `draft → void` only. Accepted and rejected are terminal. No payment state. | Approve. Keeps claims about submission/adjudication and leaves AR to billing. |
| A4 | Use the body-less `money` idempotency class for every claim POST; create answers `201` with `Location`/`ETag`, transitions answer `200`/`204` with `ETag`, and no response body is stored in `platform.idempotency`. | Approve. Avoids storing patient/member/claim data in the idempotency table and avoids widening the `business` allowlist beyond `org` and `party`. The client reads the claim with `GET` when it needs the body. |
| A5 | Cross-module references stay opaque: `patient_party_id`, `payer_code`, and `source_ref` are text with no foreign key and no existence check. | Approve with the limitation. Validation needs a caller-owned port; that is a later change once party/billing expose read paths. |
| A6 | API amounts are `amount_minor` integers plus a three-letter uppercase `currency`; `If-Match` is required on update, diagnosis replacement, submit, decision, and void. | Approve. No floats; one version guards the whole aggregate. A stale version is 412 even when the claim status also forbids the mutation; 409 applies only when the version is current and the status forbids it. |

Approval of A1–A6 authorizes the implementation slices in section 9. If any item is rejected, the affected slice waits.

## 3. Domain

### Aggregate

`Claim` is one aggregate: header, lines, and diagnoses. All writes load and mutate it inside one transaction owned by the HTTP shell; the module never opens a transaction.

- Header identity: `id`, `version`, `company_id`, `facility_id`.
- Patient: `patient_party_id` (opaque party reference).
- Payer: `payer_code` (matches `pricing.price.payer_code` and `billing.invoice.payer_code`), optional `payer_member_ref`.
- Service period: `service_start`, `service_end` as civil dates.
- Money: `currency`, `claimed_minor`, optional `approved_minor`.
- Lifecycle: `status`, optional `payer_claim_ref`, `submitted_at`, `decided_at`.
- Lines: ordered `line_no`, `code_system`, `code`, `amount_minor`, `currency`, optional `source_ref`.
- Diagnoses: ordered `sequence`, `system`, `code`, `primary_diagnosis`.

### State machine

```text
draft --submit--> submitted --accept--> accepted
  |                  |
  |                  +--reject--> rejected
  +--void--> void
```

- `draft`: editable. Lines and diagnoses may change. No submission fields.
- `submitted`: frozen. Header, lines, and diagnoses must not change. Awaiting a decision.
- `accepted`: terminal. `approved_minor` is set and is at most `claimed_minor`.
- `rejected`: terminal. `approved_minor` is null. A new claim is the correction path.
- `void`: terminal, reachable only from `draft`. A submitted claim must be decided; cancellation of a submitted claim is a later feature.

### Invariants

1. `service_end >= service_start`.
2. `claimed_minor` is the sum of line `amount_minor` values and is never accepted from the client.
3. Every line currency equals the header currency; all amounts are non-negative minor units.
4. Submit requires at least one line, at least one primary diagnosis, and `claimed_minor > 0`.
5. Exactly one diagnosis is primary; `(claim_id, system, code)` is unique.
6. `approved_minor <= claimed_minor`; accepted requires it, rejected and open states do not.
7. Every mutation increments `version`; a stale `If-Match` is 412 even if the status also forbids the mutation, and 409 applies only when the version is current and the status forbids the mutation.
8. `payer_claim_ref` is unique per `(company_id, payer_code)` when present.
9. Diagnoses are written only through the separate diagnosis endpoint, so they never enter the idempotency table.
10. A principal that submits a claim needs `claims.claim.write` and at least one diagnosis to exist; adding the diagnosis needs `claims.diagnosis.write`. The policy mapping should grant `claims.diagnosis.read` only alongside `claims.claim.read`.

## 4. Schema

The module owns `claims` and nothing else. All foreign keys stay inside the schema; cross-module references are opaque text.

```sql
create schema if not exists claims;

create table if not exists claims.claim (
    id                 text primary key,
    version            bigint not null default 1,
    company_id         text not null,
    facility_id        text not null,
    patient_party_id   text not null,
    payer_code         text not null,
    payer_member_ref   text,
    service_start      date not null,
    service_end        date not null,
    currency           text not null,
    claimed_minor      bigint not null default 0 check (claimed_minor >= 0),
    approved_minor     bigint check (approved_minor >= 0),
    status             text not null check (status in ('draft', 'submitted', 'accepted', 'rejected', 'void')),
    payer_claim_ref    text,
    submitted_at       timestamptz,
    decided_at         timestamptz,
    created_at         timestamptz not null default now(),
    updated_at         timestamptz not null default now(),
    constraint claim_period        check (service_end >= service_start),
    constraint claim_approved      check (approved_minor is null or approved_minor <= claimed_minor),
    constraint claim_amounts       check (
        (status in ('draft', 'submitted', 'void') and approved_minor is null)
        or (status = 'accepted' and approved_minor is not null)
        or (status = 'rejected' and approved_minor is null)
    ),
    constraint claim_submitted     check (
        status not in ('submitted', 'accepted', 'rejected') or submitted_at is not null
    ),
    constraint claim_decided       check (
        (status in ('accepted', 'rejected')) = (decided_at is not null)
    ),
    constraint claim_draft_clean   check (
        status <> 'draft'
        or (payer_claim_ref is null and submitted_at is null and decided_at is null)
    )
);

create table if not exists claims.claim_line (
    id           text primary key,
    version      bigint not null default 1,
    claim_id     text not null references claims.claim (id),
    line_no      integer not null check (line_no >= 1),
    code_system  text not null,
    code         text not null,
    amount_minor bigint not null check (amount_minor >= 0),
    currency     text not null,
    source_ref   text,
    created_at   timestamptz not null default now(),
    unique (claim_id, line_no)
);

create table if not exists claims.claim_diagnosis (
    id                 text primary key,
    version            bigint not null default 1,
    claim_id           text not null references claims.claim (id),
    system             text not null,
    code               text not null,
    sequence           integer not null check (sequence >= 1),
    primary_diagnosis  boolean not null default false,
    created_at         timestamptz not null default now(),
    unique (claim_id, sequence),
    unique (claim_id, system, code)
);

create unique index if not exists claims_claim_diagnosis_one_primary_idx
    on claims.claim_diagnosis (claim_id) where primary_diagnosis;

create index if not exists claims_claim_scope_list_idx
    on claims.claim (company_id, facility_id, created_at, id);
create index if not exists claims_claim_scope_status_idx
    on claims.claim (company_id, facility_id, status, created_at);
create index if not exists claims_claim_patient_idx
    on claims.claim (company_id, facility_id, patient_party_id, created_at);
create unique index if not exists claims_claim_payer_ref_key
    on claims.claim (company_id, payer_code, payer_claim_ref)
    where payer_claim_ref is not null;
```

Down migration: `drop schema if exists claims cascade;`, matching the existing development-only down files.

Notes:

- Child rows inherit the claim's scope; they carry `version` because draft lines and diagnoses are replaced and optimistically guarded through the header version. The topology already records the known limitation that child scope is not independently constrained.
- `created_at` and `updated_at` use database time; `submitted_at` and `decided_at` are set from an injected `clock.Clock` in the service so tests use `clock.Fixed`.
- No PII in errors or logs. Claim responses contain billing identifiers; the design keeps them out of the idempotency table by using the body-less class (A4).

## 5. HTTP API

Base path: `/api/v1/claims/claims`.

| Method | Path | Permission | Idempotency | Success |
| --- | --- | --- | --- | --- |
| `POST` | `/` | `claims.claim.write` | `money` | `201`, `Location`, `ETag`, no body |
| `GET` | `/` | `claims.claim.read` | — | `200` collection |
| `GET` | `/{id}` | `claims.claim.read` | — | `200` claim aggregate, no diagnoses |
| `PUT` | `/{id}` | `claims.claim.write` | — | `200` claim aggregate; `If-Match` required; draft only |
| `POST` | `/{id}/submit` | `claims.claim.write` | `money` | `200`, `ETag`, no body; draft only |
| `POST` | `/{id}/decision` | `claims.claim.write` | `money` | `200`, `ETag`, no body; submitted only |
| `POST` | `/{id}/void` | `claims.claim.write` | `money` | `204`, `ETag`; draft only |
| `GET` | `/{id}/diagnoses` | `claims.diagnosis.read` | — | `200` diagnoses resource; `ETag` = claim version |
| `PUT` | `/{id}/diagnoses` | `claims.diagnosis.write` | — | `200` diagnoses resource; `If-Match` required; draft only |

Collection shape is `{items, next_cursor}`, ordered by `created_at desc, id desc` with a keyset cursor. List items are claim summaries (no lines or diagnoses); `GET /{id}` returns the aggregate with lines.

Create request:

```json
{
  "patient_party_id": "01j...",
  "payer_code": "BPJS",
  "payer_member_ref": "0001234567890",
  "service_start": "2026-11-01",
  "service_end": "2026-11-03",
  "currency": "IDR",
  "lines": [
    {
      "code_system": "INA-CBG",
      "code": "K-1-10-0",
      "amount_minor": 1250000,
      "currency": "IDR",
      "source_ref": "invoice-line-opaque"
    }
  ]
}
```

The update request is the same shape; it replaces the draft header and lines. Diagnoses are not part of either body.

Submit request: `{}` or `{"payer_claim_ref": "..."}`. Decision request:

```json
{
  "decision": "accepted",
  "approved_minor": 1100000,
  "payer_claim_ref": "BPJS-..."
}
```

`decision` is `accepted` or `rejected`; `approved_minor` is required for accepted, forbidden for rejected. `payer_claim_ref` may be supplied here if it was not known at submit.

Diagnoses request and response:

```json
{
  "diagnoses": [
    { "system": "ICD-10", "code": "A09", "primary": true },
    { "system": "ICD-10", "code": "E86", "primary": false }
  ]
}
```

The server assigns `sequence` from the submitted order; the response resource is `{claim_id, version, diagnoses: [{sequence, system, code, primary}]}`. The claim `version` is the ETag for both diagnosis read and write. Both diagnosis routes require a role from `CLAIMS_DIAGNOSIS_ROLES` (default `claims-reviewer`); an empty list denies them. Every other route's permission still falls back to `policy.AllowAll`.

### Errors

Declared codes, no `storage.*`, no driver text, no diagnosis codes in problem details.

| Code | Status | Meaning |
| --- | --- | --- |
| `claims.claim.not_found` | 404 | Claim absent in this tenant scope |
| `claims.claim.version_conflict` | 412 | `If-Match` no longer current |
| `claims.claim.status_conflict` | 409 | Mutation not allowed in this state, at the current version |
| `claims.claim.write_conflict` | 409 | A create or update collided with an existing claim or line identifier |
| `claims.claim.payer_reference_conflict` | 409 | Duplicate payer claim reference |
| `claims.claim.validation_failed` | 422 | One or more invalid fields with JSON pointers |
| `claims.claim.currency_mismatch` | 422 | A line currency differs from the header |
| `claims.claim.line_required` | 422 | Submit with no line or zero claimed total |
| `claims.claim.diagnosis_required` | 422 | Submit with no primary diagnosis |
| `claims.claim.approved_exceeds_claim` | 422 | Approved amount above claimed amount |
| `claims.diagnosis.primary_required` | 422 | Diagnosis list without exactly one primary |
| `claims.diagnosis.duplicate` | 422 | Same `system` + `code` twice |

`If-Match` follows the existing shell rules: missing 428, malformed 400, stale 412, absent 404. A stale version is 412 even when the claim status would also forbid the mutation; 409 applies only when the version is current and the status forbids it. `If-Match` is required on `PUT`, diagnoses `PUT`, submit, decision, and void.

## 6. Module wiring and existing files

- `internal/modules/claims/`: `module.go`, `domain.go`, `errors.go`, `validation.go`, `repository.go`, `service.go`, `http.go`, migrations, unit and integration tests.
- `internal/app/app.go`: construct `claims.New()` and, when `Deps.Querier` is non-nil, `WithHandlers(claims.Deps{Querier, Shell, IDs, Clock})`. `Deps.Clock` is a `clock.Clock`: `cmd/erp-api` supplies `clock.System{}`, and `app.Modules` falls back to `clock.System{}` when nil so the migration planner and worker keep working without a clock.
- `internal/archtest/arch_test.go`: `"claims"` is in the expected module list. This is the module-set update, not a weakened rule.
- `README.md`: the `claims` row is present with dependencies `org`, `party`; `claims` is not in the planned line.
- `cmd/erp-api`: reads `CLAIMS_DIAGNOSIS_ROLES` (comma-separated, default `claims-reviewer`) and passes `policy.NewRoleGate(policy.AllowAll{}, ...)` to `httpapi.Options.Policy`, so the two diagnosis permissions require a configured role while every other permission still falls back to `AllowAll`. The startup log records the roles and states the fallback scope.
- `docs/topology.md`: the Claims row is `authoritative (\`claims\`)`; the claim data-class paragraph states what is implemented (claim header and lines, submission, adjudication, void, coded diagnoses behind role-gated `claims.diagnosis.read`/`claims.diagnosis.write`, `policy.AllowAll` for other permissions) and what remains planned (minimum-necessary, break-glass, connector, retention).
- `contracts/`, `cmd/check-rules`, `docs/rules.md`, `tools/deps.allow`, and the `verify` target do not change. No new Go dependency.
- The registry's `business` allowlist does not change because every claim POST uses the `money` class (A4).
- `postgres.IsUniqueViolation` exists beside the timeout predicates. Draft writes keep the adapter's non-retryable classifications inside the module: unique collisions map to `ErrWriteConflict` (`claims.claim.write_conflict`), database check and foreign-key violations map to `ErrValidation`, and no non-retryable `storage.*` code reaches the transport. Serialization failures and deadlocks pass through unchanged so `postgres.TxManager` retries them; when that retry budget is exhausted the manager returns the platform's `service.unavailable` (503) with the driver cause wrapped for logs, so there is no claims-specific 503 code and no `storage.*` code is client-visible. The submit and decision transitions map the payer-reference index to `ErrPayerReferenceConflict`.
- No events and no background work: `Subscriptions` empty, `Start`/`Stop` no-ops.

## 7. Tests

### `make verify` (no database)

- `validation_test.go`: table tests for period, empty references, currency shape, line currency mismatch, computed total, primary diagnosis exactly once, approved amount bounds, and every allowed/forbidden transition.
- `http_test.go`: fake module API plus the standard stub shell; create 201 + `Location`/`ETag` and no body, missing/invalid `Idempotency-Key`, query string rejection, replay path, update 428/400/412, get 404, list shape and cursor, submit/decision/void status and problem codes, diagnosis permission route shape.
- `registry` tests: the existing route-class checks already reject a POST without a class and accept `money`; no allowlist change and no new registry test is needed beyond the composed route-graph test.
- `internal/app/app_test.go` route-graph test automatically covers the new POST routes: every claim POST must reject a missing key and reach the claim.
- `internal/archtest` expected module list.

### `make test-integration` with `ERP_TEST_DSN`

- `repository_integration_test.go`: create with header/lines/diagnoses, get aggregate, list keyset, draft replacement, diagnosis replacement, status CAS, stale version, cross-tenant isolation, unique payer reference, and a concurrent update test (R-TEST-003).
- `idempotency_integration_test.go`: create through the real shell and database, replay returns 201/`Location`/`ETag` with no body while the row count stays one, eight concurrent identical creates produce one claim and one id, reused key with another body is 422, submit replay is stable, and a stale decision after a submit is 412.
- Migration pair is accepted by `go run ./cmd/erp-migrate -list` and applied by `make migrate-up` on the test database.

### Not added

- No TLA+ model: no existing `specs/` machine covers claims, and the concurrency is a single-row optimistic guard. If the state machine is modeled later, R-SPEC-001 requires the spec and mutant in the same commit.
- No UI tests.

## 8. Migration and rollout

- New schema only; no backfill and no destructive up. The down migration drops the schema and exists for development convenience.
- The module is compiled in; `cmd/erp-api` reads the optional `CLAIMS_DIAGNOSIS_ROLES` (default `claims-reviewer`) for diagnosis role enforcement. `erp-worker` needs no claim work.
- `make migrate-up` applies the pair; `make verify` plus `make test-integration` are the gates.
- Rollback after production use is a forward fix, not the down migration.

## 9. Implementation slices

Each slice is one commit and runs `make verify`; SQL changes also run `make test-integration` with `ERP_TEST_DSN`.

1. **`claims: add the claim register schema and module`** — module.go, migration pair, domain/errors/validation, app wiring, README, archtest expected list. No routes yet. `go run ./cmd/erp-migrate -list` accepts the pair.
2. **`claims: serve draft claims`** — repository, service, create/get/list/update with lines; handler tests; repository integration tests; idempotency e2e for create, replay, reuse, and the eight-way concurrency case.
3. **`claims: expose coded diagnoses`** — diagnosis repository/service/routes behind `claims.diagnosis.read` and `claims.diagnosis.write`, their tests, and the topology update.
4. **`claims: record submission and adjudication`** — adds the submit, decision, and void transitions with state guards, `If-Match`, and handler and integration tests. It depends on slice 3: submit requires at least one primary diagnosis (invariant 4 in section 3).

If A2 is deferred, slices 1–2 ship without the diagnosis table and the submission slice does not require a diagnosis; that is a different, weaker product and must be an explicit decision, not a default.

## 10. Alternatives considered

- **Full-body `business` idempotency with the claim in the replay body.** Rejected for the first release: the replay table would retain patient, member, and claim data for 24 hours, and it would widen the business allowlist beyond the two vetted modules. `money` plus `GET` is the smaller surface.
- **Nested diagnoses in the create body.** Rejected: a claim writer could add diagnosis codes without `claims.diagnosis.write`, bypassing the named-role gate.
- **Diagnoses as a free-text field.** Rejected by the claim data class: system plus code only.
- **`payer_party_id` instead of `payer_code`.** Rejected for consistency with `pricing.price` and `billing.invoice`; `party.party` is facility-scoped, while payer codes are already the cross-module payer reference.
- **Claims as a read-only projection of billing invoices.** Rejected: billing exposes no cross-module read port yet, and submission/adjudication state is claims' own.
- **Payment state in claims.** Rejected: payment posting and AR belong to billing; claims ends at adjudication.

## 11. Open questions

These do not block the first release; each is a later decision or a documented limitation.

- Which policy decider replaces the `AllowAll` fallback for permissions outside claim diagnoses; the two diagnosis permissions are role-gated, the rest still use `policy.AllowAll`.
- Whether a rejected claim may be revised and resubmitted, or always requires a new claim (this design: new claim).
- Whether `payer_member_ref` belongs in claims or in a payer/member master.
- Whether claim lines link to invoices, charges, or both once billing/chargecapture expose read ports.
- Whether a claim submission needs a durable audit entry and an outbox event; the connector is not wired.
- Whether a claim needs an external `ClaimResponse` reference in addition to `payer_claim_ref`.

## 12. Payment posting context (planned)

Claims ends at adjudication. Payment posting belongs to billing/AR and the ledger; the claims module must not invent a second payment ledger.

In the `clinical` profile the platform owns its `ClaimResponse` adjudication and `PaymentReconciliation` remittance records and ERP is not deployed. In `unified`, before the cutover watermark the platform owns its own records; after the watermark ERP owns claims/AR and the platform records are frozen historical references (`docs/topology.md`). ERP keeps references and the minimum financial context, never a copy of the FHIR resource or clinical narrative.

A future payment posting must carry:

- Payer code.
- External `ClaimResponse` reference: payer identifier system and value, raw FHIR outcome (`queued`, `complete`, `partial`, `error`) and the derived adjudication state (`pending`, `accepted`, `partial`, `rejected`), total submitted and total benefit, payment amount and currency, reconciled at.
- External `PaymentReconciliation` reference: payment identifier system and value, payment date, amount and currency, reconciliation state (`unmatched`, `partial`, `reconciled`, `overpaid`), expected amount, signed variance.
- ERP claim id.

Ownership boundary: the design recommends billing/AR as the payment-record owner and ledger-poster; claims keeps the claim/adjudication register; the platform owns the FHIR `ClaimResponse`/`PaymentReconciliation` records in `clinical` and in `unified` before cutover, and they are frozen historical references in `unified` after it. The final payment-record owner remains an open decision below. A connector or projection is planned; no direct FHIR ingestion is implemented here.

Open decisions:

- Owner of the payment record: billing/AR recommended; confirm before implementation.
- How a pre-cutover platform `ClaimResponse`/`PaymentReconciliation` reference is marked historical and reconciled at the watermark.
- Duplicate detection key.
- Whether ingestion is direct FHIR or a connector.

Context sources are the platform documents `phase_2_claim_response_adjudication_engine.md`, `phase_2_payment_reconciliation_remittance_engine.md`, `phase_2_claim_submission_orchestration_engine.md`, and `invoice_posting_claim_preparation_engine.md` in the sibling repository.
