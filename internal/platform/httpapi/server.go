// Package httpapi owns the HTTP shell: routing, middleware, and the permission
// gate. Modules contribute routes; they never build their own server.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strings"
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

	var routes []contracts.Route
	for _, module := range opts.Registry.Order() {
		routes = append(routes, module.Routes()...)
	}
	index := newRouteIndex(routes)
	index.add(http.MethodGet, "/healthz")
	index.add(http.MethodGet, "/readyz")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if opts.Ready == nil {
			writeJSON(w, r, http.StatusOK, map[string]string{"status": "ready"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := opts.Ready(ctx); err != nil {
			writeJSON(w, r, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "database": "unreachable"})
			return
		}
		writeJSON(w, r, http.StatusOK, map[string]string{"status": "ready", "database": "ok"})
	})
	for _, route := range routes {
		mux.Handle(route.Method+" "+route.Pattern, gate(opts.Policy, route, withClass(route, route.Handler)))
	}
	mux.Handle("/", fallback(index))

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

// routeIndex answers which methods exist for a path that did not match a route,
// so an unknown path is 404 and a known path with the wrong method is 405 with
// Allow.
type routeIndex struct {
	pathMux  *http.ServeMux
	methods  map[string][]string
	patterns []string
}

func newRouteIndex(routes []contracts.Route) *routeIndex {
	index := &routeIndex{pathMux: http.NewServeMux(), methods: make(map[string][]string)}
	for _, route := range routes {
		if _, seen := index.methods[route.Pattern]; !seen {
			index.patterns = append(index.patterns, route.Pattern)
		}
		index.methods[route.Pattern] = append(index.methods[route.Pattern], route.Method)
	}
	sort.Strings(index.patterns)
	for _, pattern := range index.patterns {
		index.pathMux.Handle(pattern, http.NotFoundHandler())
		methods := index.methods[pattern]
		sort.Strings(methods)
		index.methods[pattern] = methods
	}
	return index
}

// add registers a platform route so an unknown method on it answers 405.
func (i *routeIndex) add(method, pattern string) {
	if _, seen := i.methods[pattern]; !seen {
		i.patterns = append(i.patterns, pattern)
		i.pathMux.Handle(pattern, http.NotFoundHandler())
	}
	i.methods[pattern] = append(i.methods[pattern], method)
	sort.Strings(i.methods[pattern])
}

func (i *routeIndex) lookup(r *http.Request) (string, []string) {
	_, pattern := i.pathMux.Handler(r)
	if pattern == "" {
		return "", nil
	}
	return pattern, i.methods[pattern]
}

func fallback(index *routeIndex) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pattern, methods := index.lookup(r)
		if pattern == "" {
			WriteProblemStatus(w, r, http.StatusNotFound, "http.route_not_found", "No route matches this request.")
			return
		}
		w.Header().Set("Allow", strings.Join(methods, ", "))
		WriteProblemStatus(w, r, http.StatusMethodNotAllowed, "http.method_not_allowed", "This method is not allowed for the route.")
	})
}

func withClass(route contracts.Route, next http.Handler) http.Handler {
	if route.Idempotency == contracts.IdempotencyNone {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(WithIdempotencyClass(r.Context(), route.Idempotency)))
	})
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
			w.Header().Set("WWW-Authenticate", "Bearer")
			WriteProblemStatus(w, r, http.StatusUnauthorized, "authentication.required", "Authentication is required.")
			return
		}
		allowed, err := decider.Allowed(r.Context(), principal, route.Permission)
		if err != nil {
			WriteProblem(w, r, errsUnavailable("authorization.unavailable"))
			return
		}
		if !allowed {
			WriteProblemStatus(w, r, http.StatusForbidden, "authorization.denied", "You do not have permission to perform this action.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
