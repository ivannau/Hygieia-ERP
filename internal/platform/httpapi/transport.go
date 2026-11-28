package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// Declared transport errors. Handlers return these instead of building strings.
var (
	ErrBodyInvalid          error = errs.New(errs.KindInvalid, "http.body_invalid", "request body is not valid JSON")
	ErrPreconditionRequired error = errs.New(errs.KindInvalid, "http.precondition_required", "If-Match is required for this request")
	ErrPreconditionInvalid  error = errs.New(errs.KindInvalid, "http.precondition_invalid", "If-Match must carry a row version")
)

// WriteJSON writes one JSON body with the given status.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	writeJSON(w, status, body)
}

// WriteKind maps a process error to an HTTP response. It never leaks an
// internal error message.
func WriteKind(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := "internal error"
	switch errs.KindOf(err) {
	case errs.KindInvalid:
		status = http.StatusBadRequest
		message = "request is not valid"
	case errs.KindUnauthenticated:
		status = http.StatusUnauthorized
		message = "authentication is required"
	case errs.KindForbidden:
		status = http.StatusForbidden
		message = "permission denied"
	case errs.KindNotFound:
		status = http.StatusNotFound
		message = "resource not found"
	case errs.KindConflict:
		status = http.StatusConflict
		message = "the request conflicts with the current state"
	case errs.KindUnavailable:
		status = http.StatusServiceUnavailable
		message = "service is unavailable"
	}
	code := "internal.error"
	var classified *errs.Error
	if errors.As(err, &classified) {
		code = classified.Code
		if status != http.StatusInternalServerError {
			message = classified.Message
		}
	}
	writeError(w, status, code, message)
}

// WritePrecondition writes 428 when If-Match is missing.
func WritePrecondition(w http.ResponseWriter) {
	writeError(w, http.StatusPreconditionRequired, "http.precondition_required", ErrPreconditionRequired.Error())
}

// DecodeJSON reads one JSON body, writing 400 and returning false on failure.
func DecodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		WriteKind(w, ErrBodyInvalid)
		return false
	}
	return true
}

// SetETag publishes the row version as an entity tag.
func SetETag(w http.ResponseWriter, version int64) {
	w.Header().Set("ETag", `"v`+strconv.FormatInt(version, 10)+`"`)
}

// IfMatchVersion reads the row version from the If-Match header.
func IfMatchVersion(r *http.Request) (int64, error) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		return 0, ErrPreconditionRequired
	}
	raw = strings.Trim(raw, `"`)
	raw = strings.TrimPrefix(raw, "v")
	version, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || version < 1 {
		return 0, ErrPreconditionInvalid
	}
	return version, nil
}
