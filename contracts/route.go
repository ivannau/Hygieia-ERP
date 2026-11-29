package contracts

import "net/http"

// IdempotencyClass declares how a POST route stores its response for replay.
// The class is route metadata; the registry rejects a POST without one.
type IdempotencyClass string

const (
	// IdempotencyNone is the only legal value for a non-POST route.
	IdempotencyNone IdempotencyClass = ""
	// IdempotencyBusiness stores the full response body for 24 hours.
	IdempotencyBusiness IdempotencyClass = "business"
	// IdempotencyMoney stores status and Location/ETag only, never a body.
	IdempotencyMoney IdempotencyClass = "money"
)

// Route is one HTTP endpoint contributed by a module. Pattern uses the Go 1.22
// ServeMux syntax ("GET /api/v1/party/{id}") and is registered by the platform
// router, never by the module itself.
type Route struct {
	Method      string
	Pattern     string
	Permission  string
	Idempotency IdempotencyClass
	Handler     http.Handler
}
