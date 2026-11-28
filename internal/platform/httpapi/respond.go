package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

type problemField struct {
	Pointer string `json:"pointer"`
	Code    string `json:"code"`
}

type problemBody struct {
	Type          string         `json:"type"`
	Title         string         `json:"title"`
	Status        int            `json:"status"`
	Detail        string         `json:"detail"`
	Instance      string         `json:"instance"`
	Code          string         `json:"code"`
	CorrelationID string         `json:"correlation_id"`
	Retryable     bool           `json:"retryable"`
	Errors        []problemField `json:"errors,omitempty"`
}

// WriteProblem writes an RFC 9457 problem document for err.
func WriteProblem(w http.ResponseWriter, r *http.Request, err error) {
	status := statusForKind(errs.KindOf(err))
	code, detail := "internal.error", "An unexpected error occurred; quote the correlation ID when contacting support."
	var classified *errs.Error
	if errors.As(err, &classified) {
		code = classified.Code
		if status != http.StatusInternalServerError {
			detail = classified.Message
		}
	}
	var fields []problemField
	if classified != nil {
		for _, field := range classified.Fields {
			fields = append(fields, problemField{Pointer: field.Pointer, Code: field.Code})
		}
	}
	writeProblem(w, r, status, code, detail, fields)
}

// WriteProblemStatus writes a problem document for a protocol status that no
// errs.Kind models, such as 400, 405, 415, and 428.
func WriteProblemStatus(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	writeProblem(w, r, status, code, detail, nil)
}

// WriteResource writes one resource with its entity tag.
func WriteResource(w http.ResponseWriter, r *http.Request, status int, body any, version int64) {
	if version > 0 {
		SetETag(w, version)
	}
	writeJSON(w, r, status, body)
}

// Collection is the only list shape this API emits.
type Collection struct {
	Items      any     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// WriteCollection writes a collection, never a bare array.
func WriteCollection(w http.ResponseWriter, r *http.Request, items any, nextCursor *string) {
	writeJSON(w, r, http.StatusOK, Collection{Items: items, NextCursor: nextCursor})
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string, fields []problemField) {
	correlationID := RequestID(r.Context())
	if correlationID == "" {
		correlationID = "unavailable"
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Content-Language", "en")
	w.Header().Set("Cache-Control", "no-store")
	if correlationID != "unavailable" {
		w.Header().Set("X-Request-ID", correlationID)
	}
	if status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "5")
	}
	w.WriteHeader(status)
	body := problemBody{
		Type:          "urn:hygieia:problem:" + code,
		Title:         problemTitle(status),
		Status:        status,
		Detail:        detail,
		Instance:      r.URL.Path,
		Code:          code,
		CorrelationID: correlationID,
		Retryable:     status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests,
		Errors:        fields,
	}
	// ignore-ok: the status line is already written; a body write failure cannot be reported.
	_ = json.NewEncoder(w).Encode(body)
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if id := RequestID(r.Context()); id != "" {
		w.Header().Set("X-Request-ID", id)
	}
	w.WriteHeader(status)
	// ignore-ok: the status line is already written; a body write failure cannot be reported.
	_ = json.NewEncoder(w).Encode(body)
}

func statusForKind(kind errs.Kind) int {
	switch kind {
	case errs.KindInvalid:
		return http.StatusUnprocessableEntity
	case errs.KindPrecondition:
		return http.StatusPreconditionFailed
	case errs.KindNotFound:
		return http.StatusNotFound
	case errs.KindConflict:
		return http.StatusConflict
	case errs.KindForbidden:
		return http.StatusForbidden
	case errs.KindUnauthenticated:
		return http.StatusUnauthorized
	case errs.KindUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func problemTitle(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "Bad Request"
	case http.StatusUnauthorized:
		return "Unauthorized"
	case http.StatusForbidden:
		return "Forbidden"
	case http.StatusNotFound:
		return "Not Found"
	case http.StatusMethodNotAllowed:
		return "Method Not Allowed"
	case http.StatusConflict:
		return "Conflict"
	case http.StatusGone:
		return "Gone"
	case http.StatusPreconditionFailed:
		return "Precondition Failed"
	case http.StatusUnsupportedMediaType:
		return "Unsupported Media Type"
	case http.StatusUnprocessableEntity:
		return "Unprocessable Content"
	case http.StatusPreconditionRequired:
		return "Precondition Required"
	case http.StatusTooManyRequests:
		return "Too Many Requests"
	case http.StatusServiceUnavailable:
		return "Service Unavailable"
	default:
		return "Internal Server Error"
	}
}
