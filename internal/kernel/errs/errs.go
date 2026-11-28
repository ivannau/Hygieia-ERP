// Package errs defines the transport-agnostic error vocabulary shared by every
// module. Transports map Kind to their own status codes; a module never imports
// HTTP to express a failure.
package errs

import (
	"errors"
	"fmt"
)

// Kind classifies a failure so a transport can map it without inspecting error
// strings.
type Kind int

const (
	KindInternal Kind = iota
	KindInvalid
	KindNotFound
	KindConflict
	KindForbidden
	KindUnauthenticated
	KindUnavailable
	KindPrecondition
)

// String returns a stable token for logs and tests.
func (k Kind) String() string {
	switch k {
	case KindInvalid:
		return "invalid"
	case KindNotFound:
		return "not_found"
	case KindConflict:
		return "conflict"
	case KindForbidden:
		return "forbidden"
	case KindUnauthenticated:
		return "unauthenticated"
	case KindUnavailable:
		return "unavailable"
	case KindPrecondition:
		return "precondition"
	default:
		return "internal"
	}
}

// Field names one invalid request member. Pointer is a JSON Pointer into the
// request body; Code is the declared reason.
type Field struct {
	Pointer string
	Code    string
}

// Error carries a kind, a stable code, a human-readable message, and optional
// field failures.
type Error struct {
	Kind    Kind
	Code    string
	Message string
	Fields  []Field
	Err     error
}

// New builds a classified error without a wrapped cause.
func New(kind Kind, code, message string) *Error {
	return &Error{Kind: kind, Code: code, Message: message}
}

// Wrap builds a classified error that keeps the original cause.
func Wrap(kind Kind, code, message string, err error) *Error {
	return &Error{Kind: kind, Code: code, Message: message, Err: err}
}

// Error renders the stable code, the message, and the wrapped cause.
func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// WithFields returns a copy carrying the field failures, leaving the original
// untouched so declared errors stay immutable.
func WithFields(err error, fields ...Field) error {
	var classified *Error
	if !errors.As(err, &classified) {
		return err
	}
	clone := *classified
	clone.Fields = append(append([]Field(nil), classified.Fields...), fields...)
	return &clone
}

// Unwrap exposes the cause for errors.Is and errors.As.
func (e *Error) Unwrap() error { return e.Err }

// KindOf reports the classification of err, defaulting to KindInternal.
func KindOf(err error) Kind {
	var classified *Error
	if errors.As(err, &classified) {
		return classified.Kind
	}
	return KindInternal
}
