# Engineering rules

These rules are binding for humans and AI agents in this repository. Enforcement is mechanical; a rule with no enforcement path is not a rule.
`make verify` runs build, vet, gofmt, `go test ./...`, and `go run ./cmd/check-rules ./...`; `internal/archtest`, the migration planner, and `internal/rules` fixtures enforce the rest.

## Rule index

| ID | Rule | Enforced by |
| --- | --- | --- |
| R-API-001 | Failures are `application/problem+json` from the single problem writer. | check-rules |
| R-API-002 | Problem text is a declared constant; no error string, SQL, stack, or driver text. | check-rules |
| R-API-003 | `X-Request-ID` is minted by the server and repeated as `correlation_id`. | check-rules |
| R-API-004 | `If-Match`: missing is 428, malformed is 400, stale is 412, absent is 404. | review |
| R-API-005 | Success bodies use `WriteResource` or `WriteCollection`; collections are never bare arrays. | check-rules |
| R-API-006 | Collections use keyset cursors with no `OFFSET` and no total count. | check-rules |
| R-API-007 | Every POST carries an `Idempotency-Key` and a replay is marked. | review |
| R-API-008 | Client-visible codes are declared literals; `storage.*` never escapes. | check-rules |
| R-API-009 | The API never localizes; `Accept-Language` is ignored. | check-rules |
| R-API-010 | Breaking response changes ship as a new path version. | review |
| R-ARCH-001 | A module never imports another module; modules meet through contracts and events. | archtest |
| R-ARCH-002 | The kernel never imports platform or modules. | archtest |
| R-ARCH-003 | The platform never imports a module. | archtest |
| R-ARCH-004 | The kit imports the standard library only. | archtest |
| R-ARCH-005 | Contracts import nothing under internal/. | archtest |
| R-ARCH-006 | Only cmd/* imports the composition root. | archtest |
| R-ARCH-007 | A module owns exactly one PostgreSQL schema, named after its module ID. | registry |
| R-ARCH-008 | Modules share no tables and run no cross-schema joins. | review |
| R-GO-001 | No init functions. | check-rules |
| R-GO-002 | panic requires a `// panic-ok:` justification comment. | check-rules |
| R-GO-003 | No fmt.Print* or log.* under internal/; use the injected logger. | check-rules |
| R-GO-004 | No os.Getenv or os.LookupEnv outside internal/kernel/config. | check-rules |
| R-GO-005 | Domain code never reads the wall clock directly. | check-rules |
| R-GO-006 | No float32 or float64 in money or module packages. | check-rules |
| R-GO-007 | No any or interface{} in contracts. | check-rules |
| R-GO-008 | Every exported function, method, and type has a doc comment. | check-rules |
| R-GO-009 | No TODO, FIXME, XXX, HACK, or nolint markers. | check-rules |
| R-GO-010 | No external module dependency outside tools/deps.allow. | check-rules |
| R-GO-011 | Banned imports: unsafe, math/rand, log, io/ioutil. | check-rules |
| R-GO-012 | No context.Context stored in a struct field. | check-rules |
| R-GO-013 | No mutable package-level state. | check-rules |
| R-GO-014 | Module and contract errors are declared values. | check-rules |
| R-GO-015 | Results that can hide an error are never discarded. | check-rules |
| R-GO-016 | recover() appears only in the HTTP recovery middleware. | check-rules |
| R-DATA-001 | Migrations are paired `<timestamp>_<slug>.up.sql` and `.down.sql`. | migrate |
| R-DATA-002 | Up migrations contain no destructive DDL. | check-rules |
| R-DATA-003 | timestamptz for timestamps, bigint minor units plus text currency for money. | check-rules |
| R-DATA-004 | No cross-schema references and no search_path in SQL. | check-rules |
| R-DATA-005 | SQL text lives only in repository, store, query, or migration code. | check-rules |
| R-DATA-006 | Every mutable table has a `version` column and updates are optimistic. | check-rules |
| R-DATA-007 | Append-only tables are never updated or deleted. | check-rules |
| R-DOC-001 | The README module table matches the modules on disk. | check-rules |
| R-DOC-002 | Every check-rules rule is implemented, and every implemented rule is documented. | check-rules |
| R-TEST-001 | Tests contain no time.Sleep and no real network calls. | check-rules |
| R-TEST-002 | Every check-rules rule has a fixture that triggers it. | go-test |
| R-TEST-003 | Every repository update has a concurrency test. | review |
| R-SPEC-001 | A modeled state machine changes its spec and mutant in the same commit. | review |
| R-WORK-001 | Run make verify before claiming completion. | review |
| R-WORK-002 | Stop and ask before changing a decision that needs human sign-off. | review |
| R-WORK-003 | No speculative abstraction and no unrequested refactor. | review |
| R-WORK-004 | Names describe content, never delivery sequence. | review |
| R-WORK-005 | Documentation describes implemented behavior only. | review |

## R-API

### R-API-001 — One problem writer
**Rule.** Every `/api` failure MUST be `application/problem+json` produced by the transport writer; handlers MUST NOT call `http.Error` or write status text.
**Why.** One writer keeps the member set, the title, and the correlation id identical on every failure path.
**Comply.** Return an error to `WriteProblem`; the shell owns the body.

### R-API-002 — Problem text is a constant
**Rule.** `detail` MUST come from a declared error message. It MUST NOT contain `err.Error()`, SQL, driver text, stack traces, permission keys, or submitted values.
**Why.** An interpolated string is the usual path for a leak, and a log line is the right place for the cause.
**Comply.** Declare the message beside the code; log the cause with the same correlation id.

### R-API-003 — Server-minted correlation
**Rule.** Every response MUST carry `X-Request-ID` minted by the server, and every problem's `correlation_id` MUST equal it.
**Why.** A caller-chosen id lets an attacker join or forge an unrelated trace.
**Comply.** Read the id from the request context; never from an inbound header.

### R-API-004 — Conditional request semantics
**Rule.** A `PUT` MUST require `If-Match`: missing is 428, malformed is 400, a stale version is 412 through `KindPrecondition`, and an absent resource is 404.
**Why.** A client must be able to tell "re-read and retry" from "this does not exist" without parsing prose.
**Review question.** Does every `PUT` resolve a version before writing, and does a zero-row update distinguish absent from stale inside the same transaction?

### R-API-005 — One success shape
**Rule.** Handlers MUST emit success through `WriteResource` or `WriteCollection`; a collection MUST be `{items, next_cursor}` and never a bare array.
**Why.** A bare array cannot grow a cursor or a count later without breaking every client.
**Comply.** Call the shell helper; do not encode JSON in a handler. The shell alone writes a stored response through `WriteStored`, because a replay must return the stored bytes.

### R-API-006 — Keyset collections
**Rule.** A collection MUST page by keyset cursor with `limit` 50 default and 200 maximum; `OFFSET` and `COUNT(*)` MUST NOT appear in list paths.
**Why.** Offset scans grow with depth and shift under concurrent writes; a live count is expensive and stale.
**Comply.** Order by a unique key, read `limit + 1`, and encode the last row in the cursor.

### R-API-007 — Idempotent POST
**Rule.** Every `POST` route MUST declare an idempotency class, and a request MUST carry `Idempotency-Key`. The record MUST commit in the same transaction as the mutation. A replay returns the stored response and is marked; a `business` class replays the full body, a body-less class replays status with `Location`/`ETag` only.
**Why.** A retried create with no key duplicates the record, and parties have no natural key to catch it; a record written after the commit re-executes after a crash.
**Review question.** Does every POST route have a class, does the claim precede the command in the same transaction, and does a replay stay within the full scope? Promotion to `check-rules` needs its own fixture; the registry class check and the route-graph test are the mechanical gate today.

### R-API-008 — Declared codes only
**Rule.** A client-visible code MUST be a declared literal matching `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`, and `storage.*` MUST NOT escape the adapter.
**Why.** A code built at run time cannot be documented, translated, or tested, and a driver code leaks the schema.
**Comply.** Declare the code in the module's `errors.go`; map driver failures to it.

### R-API-009 — No server-side localization
**Rule.** The API MUST NOT branch on `Accept-Language`; problem text stays English and clients map `code` and `errors[].pointer` to their locale.
**Why.** One canonical string per code keeps logs and audit exports comparable, and avoids locale state per request.
**Comply.** Send `Content-Language: en`; add the Indonesian string in the client catalogue.

### R-API-010 — Additive evolution
**Rule.** Within `/api/v1` only optional members, new codes, new routes, and new fields may be added; changing a status, a member, a media type, or a code's meaning requires `/api/v2`.
**Why.** Clients code against the published contract; a silent status change turns a handled case into an outage.
**Review question.** Does the diff change a published member, status, or code meaning without a new path version and a retirement note?

## R-ARCH

### R-ARCH-001 — Modules never import modules
**Rule.** A package under `internal/modules/<id>` MUST NOT import another module; cross-module facts travel through `contracts` types and `contracts.Event` values.
**Why.** `internal/archtest` fails any import whose module name differs from the importing module, while `Module.Requires` and `Module.Subscriptions` already declare the dependency at the contract level.
**Comply.** Declare the needed fact as a `contracts` payload or a local port, register the dependency in `Requires()`, and run `go test ./internal/archtest`.

### R-ARCH-002 — Kernel stays below platform and modules
**Rule.** `internal/kernel` MUST NOT import `internal/platform`, `internal/modules`, or `internal/app`.
**Why.** `internal/archtest` rejects those paths from kernel, and platform packages already import kernel packages such as `ids`, `tenancy`, and `registry`, so an upward edge would close a cycle.
**Comply.** Keep kernel imports to the standard library, `contracts`, and other kernel packages; move orchestration into platform or the composition root.

### R-ARCH-003 — Platform never imports a module
**Rule.** `internal/platform` MUST NOT import `internal/modules`.
**Why.** `httpapi.New` receives a `*registry.Registry` and iterates `contracts.Route` values, so the platform needs no concrete module, and archtest enforces that absence.
**Comply.** Accept `contracts` values, the registry, or a local interface; construct concrete modules only in `internal/app/app.go`.

### R-ARCH-004 — Kit imports the standard library only
**Rule.** `internal/kit` MUST import nothing outside the Go standard library.
**Why.** `money` and `temporal` import only `errors`, `fmt`, `strconv`, `strings`, and `time`, while archtest rejects `contracts`, kernel, platform, modules, and app from kit.
**Comply.** Keep kit imports to the standard library; pass `time.Location`, integer minor units, and strings as arguments instead of importing another layer.

### R-ARCH-005 — Contracts import nothing internal
**Rule.** `contracts` MUST NOT import any path under `internal/`.
**Why.** `contracts` is the module SPI that third-party modules compile against, and archtest rejects every internal import from it.
**Comply.** Keep `Event`, `Module`, `Permission`, `Route`, and `TenantScope` free of internal types; put behaviour behind them in `internal/`.

### R-ARCH-006 — Composition root only from cmd
**Rule.** A package outside `cmd/` MUST NOT import `internal/app`.
**Why.** `internal/app` is the only package that lists concrete modules, and archtest rejects every importer outside `cmd/`.
**Comply.** Put binaries in `cmd/erp-api`, `cmd/erp-worker`, or `cmd/erp-migrate`; build a registry from fake modules in tests.

### R-ARCH-007 — One schema per module, named by ID
**Rule.** A module MUST own exactly one PostgreSQL schema, and `Schema()` MUST equal `ID()`.
**Why.** `registry.validateSchemas` rejects an empty or duplicated schema, and every module in `internal/modules` returns its ID from `Schema()` while its migration creates `create schema if not exists <id>`.
**Comply.** Return `ID()` from `Schema()`, create the schema once in `<module>/migrations/*.up.sql`, and never name another module's schema.

### R-ARCH-008 — No shared tables or cross-schema joins
**Rule.** A module MUST NOT read or write another module's tables, and SQL MUST NOT join across schemas.
**Why.** The migrations create one schema per module with only intra-schema foreign keys, so ownership is already the physical boundary and a cross-schema query would bypass it.
**Review question.** Does the diff contain a query or foreign key that names two module schemas, or a table that belongs to another module?

## R-GO

### R-GO-001 — No init functions
**Rule.** Package code MUST NOT declare `init` functions; construction belongs in a `New` function or the composition root.
**Why.** `registry.New` resolves startup order from `Module.Requires`, and an `init` function would run before that graph is validated.
**Comply.** Add constructors beside the type and register the module in `internal/app/app.go`; there is no `init` in the tree today.

### R-GO-002 — Panics carry a justification
**Rule.** A `panic` MUST be preceded by a `// panic-ok: <reason>` comment; otherwise the code MUST return an error.
**Why.** The current panics mark unrecoverable construction failures in `Module.Migrations`, `httpapi.New`, and `ids.TimeOrdered.New`, and the marker makes each one a deliberate exception rather than an accident.
**Comply.** Add the marker above each panic in `internal/modules/*/module.go`, `internal/platform/httpapi/server.go`, and `internal/kernel/ids/ids.go`, or return an error instead.

### R-GO-003 — Injected logger only
**Rule.** Code under `internal/` MUST NOT call `fmt.Print`, `fmt.Printf`, `fmt.Println`, or the `log` package; it MUST use the injected `*slog.Logger`.
**Why.** `cmd/erp-api` and `cmd/erp-worker` build one logger with `obs.NewLogger`, and `httpapi.Options` plus `audit.LogRecorder` receive it as a field, so package-level output would escape that wiring.
**Comply.** Pass `*slog.Logger` from `cmd/erp-api` and `cmd/erp-worker` through constructors and call its methods; do not call `fmt.Print*` or the `log` package inside `internal/`.

### R-GO-004 — Environment reads only in config
**Rule.** `os.Getenv` and `os.LookupEnv` MUST NOT appear outside `internal/kernel/config`; callers MUST pass `os.Environ()` to `config.Load`.
**Why.** `config.Load` parses a supplied slice into an immutable `Config` with `String`, `Required`, `Int`, `Bool`, and `Duration`, so no package needs a process-global environment read.
**Comply.** In `cmd/erp-api` and `cmd/erp-worker`, call `config.Load(os.Environ())` once and pass the values down; tests pass a literal `[]string`.

### R-GO-005 — Injected clock
**Rule.** Domain and business code MUST NOT call `time.Now`; it MUST read time through an injected `clock.Clock`.
**Why.** `internal/kernel/clock` exists so tests can use `Fixed` and `Advance` instead of sleeping, and its package doc states business rules never read the wall clock directly.
**Comply.** Add a `clock.Clock` field or parameter and call `Now()`; `clock.System` is the adapter that reads the wall clock.

### R-GO-006 — No floats for money
**Rule.** `float32` and `float64` MUST NOT appear in `internal/kit/money` or a module package.
**Why.** `money.Amount` stores `Minor int64` plus `Currency`, and `Parse` and `Format` take explicit minor digits instead of inferring precision from a floating-point value.
**Comply.** Use `money.Amount` and `money.Parse`, and keep money columns as `bigint` minor units plus `text` currency.

### R-GO-007 — No empty interfaces in contracts
**Rule.** `contracts` MUST NOT use `any` or `interface{}` in a field, parameter, or return.
**Why.** Every declaration in `contracts` is an API commitment, and the package already expresses boundaries with typed `Event`, `Module`, `Route`, and `TenantScope` values.
**Comply.** Add a named contract type; use `json.RawMessage` for opaque payloads as `Event.Payload` does.

### R-GO-008 — Exported declarations are documented
**Rule.** Every exported function, method, and type MUST have a doc comment that begins with the declared name.
**Why.** Exported names form the API that `cmd/*` and third-party modules compile against, and `go doc` derives its reference from these comments, so an undocumented declaration is an undocumented commitment.
**Comply.** Write the comment immediately above the declaration and inspect it with `go doc ./contracts`; the checker flags an exported name without one.

### R-GO-009 — No debt markers
**Rule.** Go source, Go tests, and SQL migrations MUST NOT contain `TODO`, `FIXME`, `XXX`, `HACK`, or `nolint` markers.
**Why.** The tree records deferred work as explicit current-state comments, such as `Routes` staying empty until a handler lands, so a marker would duplicate the comment without naming the missing work.
**Comply.** State the limitation in the doc comment or a tracked issue, or add the missing capability in the same change.

### R-GO-010 — Dependency allowlist
**Rule.** `go.mod` MUST NOT require a module that is not listed in `tools/deps.allow`.
**Why.** The module has zero `require` directives and every import is standard library, so any future dependency is a deliberate allowlist entry rather than an incidental `go get`.
**Comply.** Add the module path to `tools/deps.allow` in the same commit as the `require`, and run `go mod tidy`.

### R-GO-011 — Banned imports
**Rule.** Go code MUST NOT import `unsafe`, `math/rand`, the `log` package, or `io/ioutil`.
**Why.** `ids` already uses `crypto/rand`, `obs` already uses `log/slog`, and `os` plus `io` cover file reads, so every banned package has a sanctioned replacement in the tree.
**Comply.** Use `crypto/rand`, `log/slog`, and `os.ReadFile` or `io.ReadAll`; if none fits, change this rule through the process in "Changing these rules".

### R-GO-012 — No context in structs
**Rule.** A struct MUST NOT store a `context.Context`; the context MUST be passed to each call.
**Why.** `Module.Start`, `Module.Stop`, `Recorder.Record`, `Store.Applied`, and `Decider.Allowed` all take `ctx` per call, so a stored context would outlive the request or startup phase it belongs to.
**Comply.** Pass `ctx` down the call chain and store the logger, clock, or decider instead.

### R-GO-013 — No mutable package state
**Rule.** A package-level variable MUST be an error, a basic value, or `embed.FS`; any other type needs a `// package-var-ok: <reason>` annotation.
**Why.** Shared mutable state is the cheapest way to introduce a data race and the hardest defect to reproduce later.
**Comply.** Pass dependencies through constructors; keep lookup tables read-only and annotate them.

### R-GO-014 — Module errors are declared
**Rule.** Code under `internal/modules/` and `contracts/` MUST NOT build errors with `errors.New` or `fmt.Errorf`; it MUST return declared values from `errors.go`.
**Why.** A declared error set can be mapped to a transport, tested, and documented; an inline string cannot.
**Comply.** Declare the sentinel or typed error in `errors.go` and wrap it with `%w` where context is added.

### R-GO-015 — No discarded results
**Rule.** `_ = f()` where `f` returns a value MUST NOT appear unless annotated `// ignore-ok: <reason>`.
**Why.** A dropped error is a silent failure path, and the annotation forces the reason to be reviewed.
**Comply.** Handle the error, or annotate why it cannot be handled at that point.

### R-GO-016 — recover only at the edge
**Rule.** `recover()` MUST appear only in `internal/platform/httpapi/middleware.go`.
**Why.** Recovery inside a domain function hides a panic and can leave a half-written transaction.
**Comply.** Let the panic reach the HTTP middleware, which logs it and returns a 500.

## R-DATA

### R-DATA-001 — Paired migrations
**Rule.** Each migration MUST ship as `<timestamp>_<slug>.up.sql` and `<timestamp>_<slug>.down.sql`, where the timestamp is `YYYYMMDDTHHMMSS`.
**Why.** `migrate.planModule` rejects a missing up or down half and rejects a prefix that does not parse with `20060102T150405`, and every file under `internal/modules/*/migrations` is paired.
**Comply.** Add both files together, embed them with `//go:embed migrations/*.sql`, and confirm the plan with `go run ./cmd/erp-migrate -list`.

### R-DATA-002 — Up migrations are non-destructive
**Rule.** An up migration MUST NOT contain `DROP`, `TRUNCATE`, or any other destructive DDL.
**Why.** Each down migration owns reversal by dropping its module schema, so a destructive up would remove data while the ledger records a forward step.
**Comply.** Put teardown in the `.down.sql` and use `create ... if not exists` in the `.up.sql`, as all eight module migrations do.

### R-DATA-003 — Temporal and money column types
**Rule.** Timestamp columns MUST be `timestamptz`, and money MUST be `bigint` minor units plus a `text` currency column.
**Why.** `money.Amount` is `int64` minor units with a currency string and `temporal` keeps civil dates separate from instants, which the migrations mirror with `timestamptz`, `bigint`, `text`, and `date`.
**Comply.** Follow `billing.invoice` (`total_minor bigint`, `currency text`, `issued_at timestamptz`) and use `date` only for a civil day such as `inventory.batch.expires_on`.

### R-DATA-004 — No cross-schema SQL
**Rule.** SQL MUST NOT reference a table outside the owning module's schema, and MUST NOT set or depend on `search_path`.
**Why.** The migrations qualify every table with its own schema and every foreign key points inside that schema, so a cross-schema name would break the one-owner rule before it broke a query.
**Comply.** Qualify every table as `<module>.<table>`; exchange identifiers with other modules through `contracts.Event` payloads or opaque references. The `platform` schema is reserved for cross-cutting platform state such as the migration ledger, and only code under `internal/platform/` may name it.

### R-DATA-005 — SQL placement
**Rule.** SQL text MUST live only in migration files or in repository, store, or query code; handlers and engines MUST NOT contain SQL.
**Why.** `internal/platform/migrate` reads SQL only from module-embedded migration files and hands each `Version` to `migrate.Store`, and no HTTP handler or module engine in the tree holds a query.
**Comply.** Add queries to the owning module's repository or store package, and keep `internal/platform/httpapi` and module engines free of SQL.

### R-DATA-006 — Mutable tables carry a version
**Rule.** Every table that is updated MUST have a `version bigint not null default 1` column, and updates MUST guard on it.
**Why.** Concurrent requests that read then write silently lose one update, and no test reliably reproduces that after the fact.
**Comply.** Add the column in the module migration and update with `where id = $1 and version = $2`, returning the new version; zero rows is a conflict. One exemption: a bounded, set-based, state-CAS maintenance sweep over a platform-owned table (the idempotency tombstone) may update without a version predicate, because a backfilled version must not make a redaction skip.

### R-DATA-007 — Append-only tables stay append-only
**Rule.** `ledger.journal`, `ledger.journal_line`, and `inventory.movement` MUST NOT be updated or deleted.
**Why.** Corrections are new rows, so history stays reconstructable and the audit trail cannot be rewritten.
**Comply.** Post a reversing entry or a new movement; never edit the original row.

## R-DOC

### R-DOC-001 — README module map
**Rule.** The README module table MUST list every module under `internal/modules`, with its declared dependencies, and MUST NOT list a module that is not compiled in.
**Why.** The table names eight modules, `internal/app/app.go` constructs the same eight, and `archtest.TestExpectedModulesExist` fails when one is missing.
**Comply.** Update `README.md` and `internal/app/app.go` in the same change; list unbuilt modules in the Planned line, not the table.

### R-DOC-002 — Checker and index stay in step
**Rule.** Every `check-rules` row MUST have an implementation in `cmd/check-rules`, and every implemented check MUST have a row in `docs/rules.md`.
**Why.** The index is the machine-readable contract the checker is built against, and a one-sided change would leave either a documented rule that never fails or a failing check nobody can find.
**Comply.** Change `cmd/check-rules`, the row, and its `internal/rules` fixture in one commit; adding an ID means adding a section and a fixture.

## R-TEST

### R-TEST-001 — Tests are deterministic and offline
**Rule.** Tests MUST NOT call `time.Sleep` or reach a real network endpoint.
**Why.** `clock.Fixed` supplies deterministic time and the `httpapi` tests drive handlers through `httptest.NewRecorder`, so a sleep or a live socket would add a failure mode the suite does not need.
**Comply.** Use `clock.Fixed` or `Advance` for time and `httptest` for HTTP; synchronize with a channel or an injected signal rather than sleeping.

### R-TEST-002 — Every rule has a failing fixture
**Rule.** Every rule enforced by `check-rules` MUST have a fixture that violates it and a test asserting that the checker reports the violation.
**Why.** `internal/archtest` records that a written rule decays while its test does not, and a checker without a failing fixture can stop matching without any test turning red.
**Comply.** Add the violating snippet and the expected diagnostic to the `internal/rules` fixture table; `go test ./internal/rules` is the gate.

### R-TEST-003 — Repository updates have a concurrency test
**Rule.** A repository method that updates a versioned row MUST have a test that runs concurrent writers and asserts exactly one succeeds.
**Why.** Optimistic concurrency that is never exercised regresses silently the first time someone writes a plain update.
**Review question.** Does the diff add a concurrent update test for every new update path, and does it assert the conflict?

## R-SPEC

### R-SPEC-001 — Modeled state machines change their spec
**Rule.** A change to a state machine covered by `specs/` MUST change the TLA+ model and its mutant in the same commit.
**Why.** The model is the exhaustive argument that tests cannot make, and a stale model is worse than none.
**Review question.** Does the diff change a modeled transition, and does `specs/` change with it, including a mutant that still fails?

## R-WORK

### R-WORK-001 — Run the gate
**Rule.** A change MUST run `make verify` on the final tree and report the result before it is called complete.
**Why.** CI runs build, vet, tests, and gofmt as separate steps while the Makefile `check` target runs only vet and test, so a completion claim needs one command that runs the full set.
**Review question.** Did the author run `make verify` after the last edit, and where is the exact output?

### R-WORK-002 — Human sign-off
**Rule.** Work MUST stop and ask a human before changing a decision that requires sign-off, and MUST NOT assume the answer.
**Why.** `README.md` records the license, the OIDC provider and audience split, and the PostgreSQL adapter as open decisions that block release or integration, so a silent change would settle them without the owner.
**Review question.** Does this diff change an open decision in README or another recorded sign-off, and is the approval linked in the change?

### R-WORK-003 — No speculative abstraction
**Rule.** A change MUST NOT add an abstraction without a current second caller or a stated requirement, and MUST NOT refactor code outside the request.
**Why.** The tree stays small with eight modules, one HTTP shell, and narrow ports such as `policy.Decider` and `migrate.Store`, so unused generality would be visible in review.
**Review question.** Does every new package, interface, or option have a second caller or a requirement in this change, and is every edited file needed for the request?

### R-WORK-004 — Content-bearing names
**Rule.** File, package, schema, migration, and identifier names MUST describe their content or behaviour, never a delivery sequence.
**Why.** The tree names modules by bounded context and migrations by what they establish, such as `20261128T132000_inventory_init`, with no sequencing word in any file or package name.
**Review question.** Does any changed name use a sequencing word such as batch, phase, stage, wave, part 2, or pilot instead of the content it holds?

### R-WORK-005 — Docs describe what exists
**Rule.** Documentation MUST describe behavior implemented in this tree, and MUST label planned behavior as planned.
**Why.** `README.md` says there is no database adapter, that nothing is persisted, and that `-apply` refuses to run, and `cmd/erp-migrate` returns an error without touching a database.
**Review question.** Does every changed claim point to code in this tree, and is anything unbuilt labeled planned or open?

## Review checklist

1. `make verify` passes: build, vet, gofmt, `go test ./...`, and `go run ./cmd/check-rules ./...`.
2. `go test ./internal/archtest` passes, and the diff adds no module-to-module, kernel-upward, platform-to-module, kit, contracts-to-internal, or composition-root import.
3. `go run ./cmd/erp-migrate -list` accepts every added migration as a paired up/down file.
4. `go test ./internal/rules` passes, and each new `check-rules` row has a violating fixture.
5. `go test ./internal/kernel/registry` passes, and every module's `Schema()` equals its `ID()` by inspection.
6. R-ARCH-008: no SQL or foreign key in the diff names two module schemas.
7. R-WORK-001: the author ran `make verify` after the last edit and reported the exact result.
8. R-WORK-002: any changed open decision has linked human approval.
9. R-WORK-003: every new abstraction has a second caller or a stated requirement, and no unrelated refactor is included.
10. R-WORK-004: no changed name encodes a delivery sequence.
11. R-WORK-005: every documentation claim matches code in this tree, and planned behavior is labeled planned.

## Changing these rules

A rule, its enforcement token, `cmd/check-rules`, `tools/deps.allow`, or the `verify` target may only change with human approval, in a single-purpose commit, and never to make a failing change pass. Removing or weakening a check to green a failing change is a rule change, not a fix, and needs the same approval.
Add a new ID instead of reusing or renumbering an existing one. A rule change updates the index row, its section, the checker, and the fixture in the same commit; if no enforcement path can be written, the rule does not land.
