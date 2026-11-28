package contracts

import "net/http"

// Route is one HTTP endpoint contributed by a module. Pattern uses the Go 1.22
// ServeMux syntax ("GET /api/v1/party/{id}") and is registered by the platform
// router, never by the module itself.
type Route struct {
	Method     string
	Pattern    string
	Permission string
	Handler    http.Handler
}
