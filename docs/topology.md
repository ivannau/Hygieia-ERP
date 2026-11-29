# Hygieia-ERP deployment topology

How Hygieia-ERP is deployed alone, beside a FHIR R4 clinical platform, or
connected to one. Normative for deployment shape and capability ownership.
`[planned]` marks a claim no code implements; an unmarked claim is implemented
today.

The clinical platform is any FHIR R4-capable HIS; Hygieia is the reference
implementation. Platform behaviour here is an integration assumption, not a fact
about this repository.

## Status

No profile concept exists today: one deployment serves every facility, and
`internal/app/app.go` compiles in eight modules the registry starts together.
`contracts.Module` declares `ID`, `Schema`, `Requires`, `Migrations`, `Permissions`,
`Routes`, `Subscriptions`, `Start`, and `Stop` — it has no `Capabilities()`. The
registry validates schemas, dependencies, permission keys, and routes, not
capability ownership.

There is no connector, no FHIR client, and no projection store beyond
`party.party.external_ref` and the `encounter_ref` columns on `chargecapture.charge`
and `billing.invoice`. The migration ledger persists through
`internal/platform/migrate/pgstore`, which `erp-migrate` wires; `/readyz` pings the
database when `erp-api` supplies the pool; outbox and audit persistence remain
`[planned]`. `docs/rules.md` has no single-authority rule, and identity is
development headers; policy requires a configured role for claim diagnoses and
falls back to `AllowAll` for every other permission.
Everything later is `[planned]` unless it cites these primitives; today's runtime
is office-shaped only in having no peer.

## Profiles

| Profile | Who runs it | What it is for |
| --- | --- | --- |
| `office` | A clinic, laboratory, pharmacy, or hospital back office with no clinical system. | Finance, supply, assets, workforce as the only records. The default product. `[planned]` |
| `clinical` | An institution running a FHIR R4 clinical platform without this ERP. | The platform keeps patient, clinical, and its own finance and stock records. ERP is not deployed. `[planned]` |
| `unified` | An institution running both, connected. | The platform owns clinical truth; ERP owns financial, stock, asset, procurement, and workforce truth. `[planned]` |

A profile is a deployment property read once at boot, not a per-request mode. One
deployment runs one profile; `office` is the default, not a degraded mode. The
profile is the ceiling; facility type narrows it per facility. `[planned]`

## Capability states

| State | Meaning |
| --- | --- |
| `authoritative` | Owns the truth and may write it. Exactly one owner per capability per deployment. |
| `projected` | Read-only mirror of the peer's truth, bound by external reference. Writes fail closed. |
| `absent` | Not active in this profile. Routes and workflows that need it are off. |

The invariant: exactly one `authoritative` owner per capability per deployment.
Two authorities mean two ledgers, so the condition must be unconfigurable: no
flag, environment value, module option, or migration may produce a second
authority, and startup must refuse a set with zero or two owners. `[planned]`

## Ownership matrix

The matrix is the target ownership design: `authoritative` names the designated
writer and is implemented today when that module has a write path. Capabilities
backed by code name the package; unbuilt ones are `[planned]`. `audit` is a
platform capability, not a module schema; its only recorder logs, so persistence
is `[planned]`. Practitioner identity is the platform's; employment is workforce.

| Capability | `office` | `clinical` | `unified` | Authority in `unified` |
| --- | --- | --- | --- | --- |
| Patient identity and encounter context | absent | authoritative | projected (reference) | clinical platform |
| Clinical records (notes, orders, results) | absent | authoritative | projected (reference) | clinical platform |
| Finance and stock FHIR resources exposed by the platform | absent | authoritative (platform) | projected (frozen historical reads); writes fail closed | ERP |
| Business parties (payers, suppliers) | authoritative (`party`) | absent | authoritative | ERP |
| Pricing, price lists, payer contracts | authoritative (`pricing`) | absent | authoritative | ERP |
| Charge capture | authoritative (`chargecapture`) | absent | authoritative | ERP |
| Invoicing, AR | authoritative (`billing`) | absent | authoritative | ERP |
| Claims | authoritative (`claims`) | absent | authoritative (`claims`) | ERP |
| Company, facility, and facility timezone | authoritative (`org`) | absent | authoritative | ERP |
| General ledger and fiscal period close | authoritative (`ledger`) | absent | authoritative | ERP |
| Document numbering and sequences | `[planned]` | absent | `[planned]` | ERP |
| AP and treasury | `[planned]` | absent | `[planned]` | ERP |
| Stock, batch, expiry | authoritative (`inventory`) | absent | authoritative | ERP |
| Assets and procurement | `[planned]` | absent | `[planned]` | ERP |
| Workforce | `[planned]` | absent | `[planned]` | ERP |
| Audit records for ERP actions | authoritative; persistence `[planned]` | absent | authoritative; persistence `[planned]` | ERP |
| Clinical audit records | absent | authoritative | authoritative | clinical platform |

## FHIR surface rule

In `unified` the platform's finance and stock resources — `Account`, `Invoice`,
`Claim`, `ClaimResponse`, `PaymentReconciliation`, `SupplyDelivery` — are frozen
historical reads at the cutover watermark; ERP is the system of record, serves live
balances, never projects into them, and never serves stale platform records. `[planned]`

`ChargeItem` is clinical intent, not a delegated finance resource: it stays
platform-authored, ERP reads it, and ERP owns the posted charge. `[planned]`

A delegated write fails closed with a proposed `409 capability.delegated` naming
the authority. Code and body are a proposal; no other status code is implied.
There is no silent normalization, no dual write, no compatibility shim. `[planned]`

An ERP resource mirroring a clinical fact stores the external reference and is
marked as a projection; projections are written only by their owning module from a
`contracts.Event` and hold routing fields, never demographics or clinical
narrative, except the claim data class below. Projection marking is not an invented
FHIR extension. `[planned]`

## Data classes, retention, and access

`[planned]` A clinical platform, where deployed, remains the source of clinical
truth.

**Claim data class.** ERP stores claim-required coded diagnoses as billing data:
system plus code only, never narrative, results, notes, or attachments. Claim
headers and lines, submission, adjudication, and void are served today; diagnosis
reads and writes are gated by `claims.diagnosis.read` and
`claims.diagnosis.write`, which require a role from `CLAIMS_DIAGNOSIS_ROLES`
(default `claims-reviewer`) and deny when the configured list is empty. Every
other permission still falls back to `policy.AllowAll`. Minimum-necessary and
break-glass are `[planned]`. A payer connector and FHIR `Claim`/`ClaimResponse`
are `[planned]`. Payment posting is not claims: in `unified` after the cutover
watermark, the platform's `ClaimResponse`/`PaymentReconciliation` are frozen
historical reads; ERP keeps the reference and billing/ledger posts; `[planned]`.

**Idempotency records.** `platform.idempotency` stores, per POST, the class, a
frozen scope digest, the client-chosen key, the tenant pair, a keyed HMAC
fingerprint, and the response. A `business` row keeps its body for 24 hours; a
body-less `money` row keeps status and `Location`/`ETag` only. Subject, issuer,
method, and path are never stored. The tenant pair is retained for the tombstone
horizon (30 days business, 365 money) because every operational row carries its
scope; the sweep nulls the body and content type and purges the row at the end
of the horizon. Only platform code reads the table.

**Retention and deletion.** Financial records follow ERP retention; clinical
retention is the platform's. Platform deletion never deletes ERP financial records;
it marks the reference inactive. Merge or unmerge rebinds the projection, is never
a clinical merge, and never rewrites posted records. **Access.** A right-of-access
request for clinical content is served by the platform; for financial content, by
ERP.

## Identity and sessions

`office`: OIDC through a provider shipped with the deployment. ERP stores no
passwords, and `office` differs from `unified` only in who operates the provider
and how many audiences it serves. `[planned]`

`unified`: SSO through the institution's OIDC provider, one session, two
audiences — clinical application and ERP application. A token for one audience is
not accepted by the other; the provider issues both audiences or separate tokens. `[planned]`

The external identity is the verified `(issuer, subject)` pair, bound to a local
principal by a server-owned binding; `fhirUser`, email, and display name are hints.
`[planned]` Today `auth.Principal` carries only `Subject` and `Roles`.

A service actor — connector, outbox relay, scheduled work — is a registered
client with its own subject and service role. Audit attributes its actions to it,
never to a user, nor the reverse. `[planned]`

## Composite capabilities

These exist only in `unified`, where both authorities are live and the connector
carries the reference; in `office` or `clinical` each is a half. `[planned]`

| Capability | Enabled by |
| --- | --- |
| Charge capture from clinical events | The platform emits order, administration, and dispense events carrying an encounter reference; ERP prices them from `pricing`. |
| Financial clearance in the clinical workflow | The platform asks ERP for coverage and clearance before scheduling, inside the workflow's wait budget. |
| Stock availability and FEFO reservation at order time | The order names item and facility; ERP reserves against `inventory.batch` in expiry order. |
| Credential and licence expiry gating clinical privileges | Workforce holds licence expiry; the platform asks ERP before a privilege is assigned or used. |
| Cost per case | The clinical case reference and ERP cost postings share a stable identifier. |
| Asset downtime affecting slot availability | The asset record publishes downtime that clinical scheduling consumes as an availability constraint. |
| Consumption-driven procurement | Stock movements reference the clinical consumption event that caused them and feed replenishment. |
| Claim rejection traceable to the originating clinical order | Claim line to charge to source event to clinical order reference resolves without a guess. |
| One audit trail across clinical and financial actions | The initiating system mints one correlation id; events and responses carry it; both sides persist immutable entries joined by it, never merged into one store. A service actor and the human it acts for are recorded separately. Persistence is `[planned]`. |

## Transition to `unified`

From `office` to `unified` is an operational procedure with binding ledger
decisions; it is not a data migration. `[planned]`

1. **Record the boundary.** Name the facility, capabilities handed over, effective instant, and open fiscal period; finance owner and clinical owner approve. `[planned]`
2. **Freeze the peer.** The platform must support a read-only freeze; set its finance and stock resources read-only at watermark W and record the last accepted write. `[planned]`
3. **Bind.** Export the platform's finance and stock records at W as the binding statement and back up every ERP schema. `[planned]`
4. **Identity cutover.** Bind `(issuer, subject)` to local principals, map or retire existing local accounts, disable local credentials, configure both audiences, and prove one audience's token is rejected by the other. `[planned]`
5. **Load references.** Populate patient and encounter projections; a row without an external reference is rejected, not defaulted. `[planned]`
6. **Open the books.** Open the ERP fiscal period and post opening balances as the position at W — opening entries, never re-postings of platform history. `[planned]`
7. **Replay.** Replay events in `(W, flip]` as a connector service actor, keyed by the peer's source event id; unmatched events go to a reconciliation queue, never to a guessed encounter. `[planned]`
8. **Flip authority.** Once replay reaches the flip watermark, enable ERP writes and freeze the peer's finance resources as historical; write one delegated mutation against the peer and record its rejection as cutover evidence. `[planned]`
9. **Reconcile and sign off.** Reconcile opening balances against the platform's closing balances at W and ERP records against the replay window; any peer write timestamped after W is a violation, not a difference. `[planned]`
10. **Record evidence.** Store counts, unresolved items, approvers, and the effective instant with the deployment record. `[planned]`

Ledger decisions: one ledger, ERP-owned; no re-posting, no retroactive journal;
opening balances at W; no merging of ledgers; ERP alone closes periods. `[planned]`

Never migrated: clinical content, clinical audit records, patient charts, and
platform finance postings; ERP keeps references and reconciled totals. `[planned]`

Rollback: before step 8, abort — reverse the opening journal, close the cutover
period, then drop or mark the projections stale and unreadable. After step 8,
rollback is new approved work: freeze ERP writes, reverse ERP journals, close the
period, export the signed delta, restate under finance-owner approval, and re-enable
the peer. Detached projections are never current. `[planned]`

## Failure modes

**Peer unreachable.** ERP fails closed for any command needing clinical
validation. It fabricates no reference, caches no clinical record, and posts no
charge against an unverified encounter. `[planned]`

**Partial connectivity.** `[planned]` Connector delivery is authenticated and
idempotent; tenant comes from the authenticated binding, not the payload. The
schema carries a unique source event key on `chargecapture.charge` and
`inventory.movement`; enforcement lands with the store, which does not exist yet.

**Duplicate events.** `[planned]` A repeated source event id is discarded, never
posted twice. A source event id with a differing payload is rejected and
dead-lettered, never applied first-writer-wins.

**Timezone authority.** Clinical event time and clinical record time belong to
the platform; financial posting time belongs to ERP. The facility timezone is per
facility (`org.facility.timezone`), so a group spanning WIB, WITA, and WIT resolves
each facility independently; no process or workstation timezone is ever used.
`temporal` parses offset-bearing instants, returns UTC, and rejects a DST gap or
ambiguous overlap without an explicit offset. The financial posting date is a civil
date in the facility timezone; persisting it with evidence is `[planned]`, and no
repository resolves the timezone column yet.

**Reconciliation.** A scheduled comparison per capability compares by external
reference and classifies each record as matched, pending, or divergent; divergence
and unknown references go to an owned queue, nothing is auto-corrected, and no
unmatched record is attached to a guessed patient. `[planned]`

## Tenancy and facility type

The default is one deployment per institution. A group deployment may cover several
companies and facilities. Every operational row carries the scope it belongs to;
the scope is required and fails closed with `tenant.scope_missing`, and
`contracts.Event` carries the same pair. The `party` and `claims` handlers call
`tenancy.Require`, and their repositories filter every read and write by the
scope. Extending that enforcement to the other modules is `[planned]`.

The tenant is the institution and the tenant boundary is a database. One
institution, or one group, owns one database; companies and facilities are scopes
inside it. Three deployment modes share one application image:

| Mode | Operated by | Isolation |
| --- | --- | --- |
| self-hosted | the institution | one database, one deployment |
| dedicated hosted | the operator | one database, one deployment |
| pooled hosted | the operator | one database per institution, shared application tier |

Institution isolation inside one database — a `tenant_id` predicate on shared
tables — is rejected. One missing predicate would cross institutions, and
per-institution backup, export, deletion, retention, and migration windows would
become application features instead of database operations. One database per
institution also keeps the one-schema-per-module design intact: a pooled cell
holds N databases identical to a self-hosted one, not N times eight schemas.
`[planned]`

Three seams make pooled hosting a deployment choice rather than a rewrite: a
tenant resolver at the edge deriving the tenant from the verified token claim or
the request host and never from the payload; a connection provider keyed by
tenant that returns the only pool in single-tenant mode; and a migration runner
recording versions per tenant database. Provisioning, suspension, export, and
deletion stay operational scripts, not product screens, until a hosted customer
exists. `[planned]`

`org.company` is the company row and has no `facility_id`; `org.facility` carries
`company_id` and the facility `timezone`. Company-scoped facts (`ledger.account`,
`ledger.fiscal_period`) carry only `company_id`; `pricing.item` carries both; child
tables such as `billing.invoice_line`, `ledger.journal_line`, and `inventory.batch`
inherit scope through their parent. Two defects must be corrected before
multi-facility production: child-table scope is not independently constrained, and
`chargecapture.charge.source_event` / `inventory.movement.source_event` are globally
unique rather than per tenant.

Shared multi-institution SaaS isolation is not designed; whether institutions may
share a deployment, and what isolates them, is an open decision.

Facility type — clinic versus hospital — selects enabled capabilities per facility
as configuration, not a Go branch: one binary serves both, and a capability
configured absent is indistinguishable from one never deployed. The profile is the
ceiling; authority is per capability per facility. `[planned]`

## Enforcement plan

Planned mechanism: `Capabilities()` on `contracts.Module`; a boot-time profile; a
startup validator rejecting two owners or a missing required capability; an
authenticated readiness surface; and a write gate answering `capability.delegated`.

A non-`office` profile fails startup when no token verifier is configured, and the
development-header path is refused outside development mode. `/readyz` stays
public and liveness-only; profile and authority detail requires an authenticated
caller. `[planned]`

The single-authority rule does not exist in `docs/rules.md` yet; it needs a new ID
through the rule-change process — human approval, index row, section, checker or
registry validator, and a failing fixture, in one commit. No ID is assigned here.

## Decisions and remaining questions

Decided: the tenant is the institution and the tenant boundary is a database;
identity is always OIDC with no in-application password store; claim diagnoses are
stored as system plus code only and role-gated by `CLAIMS_DIAGNOSIS_ROLES`
(default `claims-reviewer`), with the policy sign-off for the `AllowAll` fallback
and named mappings outside diagnoses still required; the frontend is
server-rendered Go with vendored HTMX by default, and React only for workspaces
that need rich client state.

- **Licence.** Recommended `AGPL-3.0-only` with a contributor licence agreement:
  a hosted service is planned, and the network clause keeps a closed fork from
  competing with upstream while the copyright stays central. Not applied until
  the owner confirms, because it is a legal commitment; a commercial licence
  remains possible.
- **Connector contract.** Shape decided: HTTPS, OAuth2 client credentials, outbox
  events, idempotency keyed by `(tenant, source event id)`, signed payloads, and a
  dead-letter queue. Exact FHIR profiles and the peer event catalogue remain
  open.
