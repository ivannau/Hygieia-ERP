package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
)

// Transport errors model protocol failures that no domain kind covers.
var (
	ErrPreconditionRequired error = errs.New(errs.KindInvalid, "http.precondition_required", "If-Match is required for this request")
	ErrPreconditionInvalid  error = errs.New(errs.KindInvalid, "http.precondition_invalid", "If-Match must carry a row version")
	ErrCursorInvalid        error = errs.New(errs.KindInvalid, "http.cursor_invalid", "The cursor is not valid for this collection")
)

const maxBodyBytes = 1 << 20

// DecodeJSON reads exactly one JSON value from the body. Malformed syntax is a
// 400; a well-formed body with an unknown field or wrong type is a 422.
func DecodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	if !jsonMediaType(r.Header.Get("Content-Type")) {
		WriteProblemStatus(w, r, http.StatusUnsupportedMediaType,
			"http.media_type_unsupported", "Content-Type must be application/json.")
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeDecodeProblem(w, r, err)
		return false
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		WriteProblemStatus(w, r, http.StatusBadRequest,
			"http.body_invalid", "The request body must contain exactly one JSON value.")
		return false
	}
	return true
}

func writeDecodeProblem(w http.ResponseWriter, r *http.Request, err error) {
	var typeError *json.UnmarshalTypeError
	if errors.As(err, &typeError) {
		pointer := ""
		if typeError.Field != "" {
			pointer = "/" + jsonPointer(typeError.Field)
		}
		writeProblem(w, r, http.StatusUnprocessableEntity, "http.field_type_invalid",
			"A field has the wrong JSON type.", []problemField{{Pointer: pointer, Code: "http.field_type_invalid"}})
		return
	}
	// api-text-ok: encoding/json reports an unknown field only in the error text.
	if strings.Contains(err.Error(), "unknown field") {
		writeProblem(w, r, http.StatusUnprocessableEntity, "http.field_unknown",
			"The request body contains a field this server does not accept.", []problemField{{Pointer: "", Code: "http.field_unknown"}})
		return
	}
	WriteProblemStatus(w, r, http.StatusBadRequest, "http.body_invalid", "The request body is not valid JSON.")
}

func jsonMediaType(value string) bool {
	mediaType, _, _ := strings.Cut(value, ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "application/json")
}

func jsonPointer(field string) string {
	field = strings.ReplaceAll(field, "~", "~0")
	return strings.ReplaceAll(field, "/", "~1")
}

// DecodeBody parses exactly one JSON value from an already-read body.
func DecodeBody(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return decodeError(err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return &TransportError{Status: http.StatusBadRequest, Code: "http.body_invalid", Detail: "The request body must contain exactly one JSON value."}
	}
	return nil
}

func decodeError(err error) error {
	var typeError *json.UnmarshalTypeError
	if errors.As(err, &typeError) {
		return &TransportError{Status: http.StatusUnprocessableEntity, Code: "http.field_type_invalid", Detail: "A field has the wrong JSON type."}
	}
	// api-text-ok: encoding/json reports an unknown field only in the error text.
	if strings.Contains(err.Error(), "unknown field") {
		return &TransportError{Status: http.StatusUnprocessableEntity, Code: "http.field_unknown", Detail: "The request body contains a field this server does not accept."}
	}
	return &TransportError{Status: http.StatusBadRequest, Code: "http.body_invalid", Detail: "The request body is not valid JSON."}
}

// WriteStored writes a stored response with a fresh request id. A replay is
// marked; the body and headers are the stored ones.
func WriteStored(w http.ResponseWriter, r *http.Request, response idempotency.StoredResponse, replayed bool) {
	w.Header().Set("Cache-Control", "no-store")
	if id := RequestID(r.Context()); id != "" {
		w.Header().Set("X-Request-ID", id)
	}
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if response.Status == http.StatusCreated && response.Location != "" {
		w.Header().Set("Location", response.Location)
	}
	if response.ETag != "" {
		w.Header().Set("ETag", response.ETag)
	}
	if response.ContentType != "" {
		w.Header().Set("Content-Type", response.ContentType)
	}
	w.WriteHeader(response.Status)
	if response.Body != nil {
		// ignore-ok: the status line is already written; a body write failure cannot be reported.
		_, _ = w.Write(response.Body)
	}
}

// SetETag publishes the row version as a strong entity tag.
func SetETag(w http.ResponseWriter, version int64) {
	w.Header().Set("ETag", `"v`+strconv.FormatInt(version, 10)+`"`)
}

// IfMatchVersion reads the row version from If-Match. A wildcard, weak tag, or
// list is malformed: this API's precondition is one concrete row version.
func IfMatchVersion(r *http.Request) (int64, error) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		return 0, ErrPreconditionRequired
	}
	if strings.Contains(raw, ",") || strings.HasPrefix(raw, "W/") || raw == "*" {
		return 0, ErrPreconditionInvalid
	}
	raw = strings.Trim(raw, `"`)
	raw = strings.TrimPrefix(raw, "v")
	version, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || version < 1 {
		return 0, ErrPreconditionInvalid
	}
	return version, nil
}

type cursorPayload struct {
	Version int    `json:"v"`
	Route   string `json:"r"`
	Key     string `json:"k"`
	ID      string `json:"id"`
}

// EncodeCursor renders an opaque keyset cursor bound to one route.
func EncodeCursor(route, key, id string) string {
	payload := cursorPayload{Version: 1, Route: route, Key: key, ID: id}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(encoded)
}

// DecodeCursor reads a cursor and refuses one issued for another route.
func DecodeCursor(route, raw string) (string, string, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return "", "", ErrCursorInvalid
	}
	var payload cursorPayload
	if err := json.Unmarshal(decoded, &payload); err != nil || payload.Version != 1 || payload.Route != route {
		return "", "", ErrCursorInvalid
	}
	return payload.Key, payload.ID, nil
}

// ParseLimit reads the collection page size: default 50, maximum 200.
func ParseLimit(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 50, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 200 {
		return 0, errs.New(errs.KindInvalid, "http.limit_invalid", "limit must be an integer between 1 and 200")
	}
	return limit, nil
}
