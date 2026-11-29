package idempotency

import (
	"errors"
	"strconv"
	"strings"
)

// Key parsing errors.
var (
	ErrKeyRequired error = errors.New("idempotency key is required")
	ErrKeyInvalid  error = errors.New("idempotency key is invalid")
)

// ParseKey accepts a bare token or a quoted structured-field string of 8 to 128
// characters from the documented alphabet.
func ParseKey(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ErrKeyRequired
	}
	if strings.HasPrefix(raw, `"`) {
		unquoted, err := strconv.Unquote(raw)
		if err != nil {
			return "", ErrKeyInvalid
		}
		raw = unquoted
	}
	if len(raw) < 8 || len(raw) > 128 {
		return "", ErrKeyInvalid
	}
	for index := 0; index < len(raw); index++ {
		c := raw[index]
		allowed := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '.' || c == '_' || c == '~' || c == '-'
		if !allowed {
			return "", ErrKeyInvalid
		}
	}
	return raw, nil
}
