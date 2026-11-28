// Package httpapi owns the HTTP shell: routing, middleware, and the permission
// gate. Modules contribute routes; they never build their own server.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/registry"
	"github.com/ivannau/hygieia-erp/internal/platform/policy"
)

// Options configures the HTTP shell.
type Options struct {
	Addr     string
	Logger   *slog.Logger
	Registry *registry.Registry
	Policy   policy.Decider
	DevMode  bool
	// Ready is optional; when set, /readyz reports its result.
	Ready func(context.Context) error
}

// Server is the process HTTP shell.
type Server struct {
	srv    *http.Server
	logger *slog.Logger
}

// New builds the router from the module graph. Platform routes stay here;
// module routes are wrapped with the permission gate.
func New(opts Options) *Server {
	if opts.Registry == nil {
		// panic-ok: the composition root always supplies the registry; nil means a wiring bug.
		panic("httpapi: registry is required")
	}
	if opts.Policy == nil {
		// panic-ok: the composition root always supplies the decider; nil means a wiring bug.
		panic("httpapi: policy decider is required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	idGenerator := ids.New()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if opts.Ready == nil {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := opts.Ready(ctx); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "database": "unreachable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "database": "ok"})
	})
	for _, module := range opts.Registry.Order() {
		for _, route := range module.Routes() {
			mux.Handle(route.Method+" "+route.Pattern, gate(opts.Policy, route, route.Handler))
		}
	}

	handler := chain(mux,
		withRecovery(logger),
		withRequestID(idGenerator),
		withLogging(logger),
		withDevScope(opts.DevMode),
	)

	return &Server{
		srv: &http.Server{
			Addr:              opts.Addr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		},
		logger: logger,
	}
}

// Handler exposes the composed handler for tests and embedding.
func (s *Server) Handler() http.Handler { return s.srv.Handler }

// Addr returns the configured listen address.
func (s *Server) Addr() string { return s.srv.Addr }

// ListenAndServe blocks until the server stops.
func (s *Server) ListenAndServe() error { return s.srv.ListenAndServe() }

// Shutdown stops the server gracefully.
func (s *Server) Shutdown(ctx context.Context) error { return s.srv.Shutdown(ctx) }

func chain(handler http.Handler, middleware ...func(http.Handler) http.Handler) http.Handler {
	for i := len(middleware) - 1; i >= 0; i-- {
		handler = middleware[i](handler)
	}
	return handler
}

// gate rejects anonymous callers and callers without the route permission. A
// route without a permission is public and skips the gate entirely.
func gate(decider policy.Decider, route contracts.Route, next http.Handler) http.Handler {
	if route.Permission == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := principalOf(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication.required", "authentication is required")
			return
		}
		allowed, err := decider.Allowed(r.Context(), principal, route.Permission)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "authorization.unavailable", "authorization check failed")
			return
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "authorization.denied", "permission "+route.Permission+" is not granted")
			return
		}
		next.ServeHTTP(w, r)
	})
}
