package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Result is what a command asks the shell to send on success.
type Result struct {
	Status   int
	Body     any
	Version  int64
	Location string
}

// Command runs inside the shell's transaction.
type Command func(ctx context.Context, q postgres.Querier, body []byte) (Result, error)

// Transactor is the transaction boundary consumed by the shell.
type Transactor interface {
	Run(ctx context.Context, isolation postgres.Isolation, fn postgres.TxFunc) error
}

// TransportError is a protocol failure with an explicit status.
type TransportError struct {
	Status     int
	Code       string
	Detail     string
	Retryable  bool
	RetryAfter int
}

// Error implements the error interface.
func (e *TransportError) Error() string { return e.Code }

// Shell owns one transaction per write and the idempotent replay path.
type Shell struct {
	tx    Transactor
	store idempotency.Store
	keys  *idempotency.Fingerprinter
	ids   ids.Generator
	log   *slog.Logger
	audit audit.Recorder
}

// NewShell wires the transaction boundary, the idempotency store, and the
// request dependencies.
func NewShell(tx Transactor, store idempotency.Store, keys *idempotency.Fingerprinter, generator ids.Generator, logger *slog.Logger, recorder audit.Recorder) *Shell {
	return &Shell{tx: tx, store: store, keys: keys, ids: generator, log: logger, audit: recorder}
}

// Run executes one keyless write in one transaction.
func (s *Shell) Run(w http.ResponseWriter, r *http.Request, cmd Command) {
	body, err := readBody(w, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var result Result
	err = s.tx.Run(r.Context(), postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		res, cmdErr := cmd(ctx, q, body)
		if cmdErr != nil {
			return cmdErr
		}
		result = res
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	stored, err := projectResult(result, contracts.IdempotencyBusiness)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	WriteStored(w, r, stored, false)
}

// RunIdempotent executes one POST under the route's idempotency class.
func (s *Shell) RunIdempotent(w http.ResponseWriter, r *http.Request, cmd Command) {
	class := idempotencyClass(r.Context())
	if class == contracts.IdempotencyNone {
		s.fail(w, r, errors.New("httpapi: route is missing an idempotency class"))
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		s.fail(w, r, &TransportError{Status: http.StatusBadRequest, Code: "http.query_not_allowed", Detail: "A POST request must not carry a query string."})
		return
	}
	key, err := idempotency.ParseKey(r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.fail(w, r, &TransportError{Status: http.StatusBadRequest, Code: "http.idempotency_key_invalid", Detail: "Idempotency-Key must be 8 to 128 characters of [A-Za-z0-9._~-]."})
		return
	}
	principal, ok := auth.From(r.Context())
	if !ok || principal.Issuer == "" {
		s.fail(w, r, errors.New("httpapi: no verified principal"))
		return
	}
	tenant := tenantOf(r)
	scope := idempotency.Scope{
		Company:  tenant.CompanyID,
		Facility: tenant.FacilityID,
		Issuer:   principal.Issuer,
		Subject:  principal.Subject,
		Method:   r.Method,
		Path:     r.URL.EscapedPath(),
	}
	body, err := readBody(w, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	fingerprint := s.keys.Fingerprint(scope, body)
	record := idempotency.Record{
		ID:          s.ids.New(),
		Class:       class,
		Scope:       scope,
		Key:         key,
		Fingerprint: fingerprint,
		KeyID:       s.keys.KeyID(),
		HorizonDays: idempotency.HorizonDays(class),
	}

	var stored idempotency.StoredResponse
	replayed := false
	outcome := "executed"
	err = s.tx.Run(r.Context(), postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		claimed, claimErr := s.store.Claim(ctx, q, record)
		if claimErr != nil {
			return claimErr
		}
		if claimed {
			res, cmdErr := cmd(ctx, q, body)
			if cmdErr != nil {
				return cmdErr
			}
			projected, projectErr := projectResult(res, class)
			if projectErr != nil {
				return projectErr
			}
			if completeErr := s.store.Complete(ctx, q, record.ID, projected, record.HorizonDays); completeErr != nil {
				return completeErr
			}
			stored = projected
			return nil
		}
		found, findErr := s.store.Find(ctx, q, scope, key)
		if findErr != nil {
			return findErr
		}
		if found == nil {
			return idempotency.ErrClaimBusy
		}
		if found.KeyID != s.keys.KeyID() {
			outcome = "expired"
			s.log.Warn("idempotency fingerprint key mismatch", "request_id", RequestID(ctx))
			return &TransportError{Status: http.StatusGone, Code: "http.idempotency_key_expired", Detail: "This idempotency key can no longer be replayed."}
		}
		if !bytes.Equal(found.Fingerprint, fingerprint) {
			outcome = "reused"
			return &TransportError{Status: http.StatusUnprocessableEntity, Code: "http.idempotency_key_reused", Detail: "This idempotency key was used with a different request body."}
		}
		if !found.Replayable {
			outcome = "expired"
			return &TransportError{Status: http.StatusGone, Code: "http.idempotency_key_expired", Detail: "This idempotency key has expired; use a new key."}
		}
		stored = found.Response
		replayed = true
		outcome = "replayed"
		return nil
	})
	if err != nil {
		if errors.Is(err, idempotency.ErrClaimBusy) {
			outcome = "in_progress"
			s.fail(w, r, &TransportError{Status: http.StatusConflict, Code: "http.idempotency_in_progress", Detail: "An identical request is still running; retry shortly.", Retryable: true, RetryAfter: 1})
		} else {
			s.fail(w, r, err)
		}
		s.logOutcome(r, outcome, record)
		return
	}
	if replayed {
		entry := audit.Entry{
			OccurredAt:    time.Now().UTC(),
			Actor:         principal.Subject,
			Action:        "http.replay",
			Resource:      r.URL.Path,
			Tenant:        tenant,
			CorrelationID: RequestID(r.Context()),
		}
		if auditErr := s.audit.Record(r.Context(), entry); auditErr != nil {
			s.fail(w, r, &TransportError{Status: http.StatusServiceUnavailable, Code: "service.unavailable", Detail: "The replay could not be audited; retry later."})
			return
		}
	}
	WriteStored(w, r, stored, replayed)
	s.logOutcome(r, outcome, record)
}

func (s *Shell) logOutcome(r *http.Request, outcome string, record idempotency.Record) {
	s.log.Info("http idempotency",
		"outcome", outcome,
		"request_id", RequestID(r.Context()),
		"key_id", record.KeyID,
	)
}

func (s *Shell) fail(w http.ResponseWriter, r *http.Request, err error) {
	var transport *TransportError
	if errors.As(err, &transport) {
		if transport.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(transport.RetryAfter))
		}
		WriteProblemStatus(w, r, transport.Status, transport.Code, transport.Detail)
		return
	}
	WriteProblem(w, r, err)
}

// projectResult renders a command result into the stored response shape.
func projectResult(result Result, class contracts.IdempotencyClass) (idempotency.StoredResponse, error) {
	stored := idempotency.StoredResponse{Status: result.Status}
	if result.Status < 200 || result.Status > 299 {
		return stored, errors.New("httpapi: command result is not a success")
	}
	if result.Status == http.StatusCreated {
		if result.Location == "" || result.Version <= 0 {
			return stored, errors.New("httpapi: a 201 result needs a location and a version")
		}
		stored.Location = result.Location
	}
	if result.Version > 0 {
		stored.ETag = `"v` + strconv.FormatInt(result.Version, 10) + `"`
	}
	if result.Status == http.StatusNoContent || result.Body == nil {
		if class == contracts.IdempotencyBusiness && result.Status != http.StatusNoContent {
			return stored, errors.New("httpapi: a business result needs a body")
		}
		return stored, nil
	}
	if class == contracts.IdempotencyMoney {
		return stored, nil
	}
	encoded, err := json.Marshal(result.Body)
	if err != nil {
		return stored, err
	}
	if len(encoded) > maxBodyBytes {
		return stored, errors.New("httpapi: rendered response exceeds the stored limit")
	}
	stored.ContentType = "application/json"
	stored.Body = encoded
	return stored, nil
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, &TransportError{Status: http.StatusRequestEntityTooLarge, Code: "http.payload_too_large", Detail: "The request body exceeds 1 MiB."}
		}
		return nil, err
	}
	return body, nil
}

func tenantOf(r *http.Request) contracts.TenantScope {
	scope, _ := tenancy.From(r.Context())
	return scope
}
