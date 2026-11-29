// Package registry validates the module graph and owns startup order. A module
// never edits the registry; it declares its dependencies and gets validated.
package registry

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
)

// Registry is a validated, immutable module graph plus startup bookkeeping.
type Registry struct {
	order   []contracts.Module
	byID    map[string]contracts.Module
	started []contracts.Module
}

// New validates the graph and resolves a deterministic startup order.
func New(modules []contracts.Module) (*Registry, error) {
	byID := make(map[string]contracts.Module, len(modules))
	for _, module := range modules {
		if module == nil {
			return nil, errors.New("registry: nil module")
		}
		id := module.ID()
		if id == "" {
			return nil, errors.New("registry: module with an empty ID")
		}
		if _, duplicate := byID[id]; duplicate {
			return nil, fmt.Errorf("registry: duplicate module ID %q", id)
		}
		byID[id] = module
	}
	if len(byID) == 0 {
		return nil, errors.New("registry: no modules registered")
	}
	if err := validateSchemas(byID); err != nil {
		return nil, err
	}
	if err := validateRequires(byID); err != nil {
		return nil, err
	}
	if err := validatePermissions(byID); err != nil {
		return nil, err
	}
	if err := validateRoutes(byID); err != nil {
		return nil, err
	}
	order, err := resolveOrder(byID)
	if err != nil {
		return nil, err
	}
	return &Registry{order: order, byID: byID}, nil
}

// Order returns modules in dependency order.
func (r *Registry) Order() []contracts.Module {
	out := make([]contracts.Module, len(r.order))
	copy(out, r.order)
	return out
}

// Get returns a module by ID.
func (r *Registry) Get(id string) (contracts.Module, bool) {
	module, ok := r.byID[id]
	return module, ok
}

// Permissions returns every declared permission, sorted by key.
func (r *Registry) Permissions() []contracts.Permission {
	var out []contracts.Permission
	for _, module := range r.order {
		out = append(out, module.Permissions()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Subscriptions groups consumers by event type.
func (r *Registry) Subscriptions() map[string][]contracts.Subscription {
	out := make(map[string][]contracts.Subscription)
	for _, module := range r.order {
		for _, subscription := range module.Subscriptions() {
			out[subscription.EventType] = append(out[subscription.EventType], subscription)
		}
	}
	return out
}

// Start starts modules in dependency order. When a module fails, every module
// that already started is stopped before the error is returned; no module is
// left half running.
func (r *Registry) Start(ctx context.Context) error {
	r.started = r.started[:0]
	for _, module := range r.order {
		if err := module.Start(ctx); err != nil {
			stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			for i := len(r.started) - 1; i >= 0; i-- {
				// ignore-ok: shutdown is best effort; the start error is what matters.
				_ = r.started[i].Stop(stopCtx)
			}
			cancel()
			r.started = nil
			return fmt.Errorf("registry: start %q: %w", module.ID(), err)
		}
		r.started = append(r.started, module)
	}
	return nil
}

// Stop stops started modules in reverse order. Modules that never started are
// not touched.
func (r *Registry) Stop(ctx context.Context) error {
	var stopErrors []error
	for i := len(r.started) - 1; i >= 0; i-- {
		if err := r.started[i].Stop(ctx); err != nil {
			stopErrors = append(stopErrors, fmt.Errorf("registry: stop %q: %w", r.started[i].ID(), err))
		}
	}
	r.started = nil
	return errors.Join(stopErrors...)
}

func validateSchemas(byID map[string]contracts.Module) error {
	for id, module := range byID {
		if schema := module.Schema(); schema != id {
			return fmt.Errorf("registry: module %q must own the schema named after it, got %q", id, schema)
		}
	}
	return nil
}

func validateRequires(byID map[string]contracts.Module) error {
	for id, module := range byID {
		for _, required := range module.Requires() {
			if required == id {
				return fmt.Errorf("registry: module %q requires itself", id)
			}
			if _, exists := byID[required]; !exists {
				return fmt.Errorf("registry: module %q requires unknown module %q", id, required)
			}
		}
	}
	return nil
}

func validatePermissions(byID map[string]contracts.Module) error {
	owners := make(map[string]string)
	for id, module := range byID {
		for _, permission := range module.Permissions() {
			if permission.Key == "" {
				return fmt.Errorf("registry: module %q declares an empty permission key", id)
			}
			if owner, duplicate := owners[permission.Key]; duplicate {
				return fmt.Errorf("registry: permission %q is declared by both %q and %q", permission.Key, owner, id)
			}
			owners[permission.Key] = id
		}
	}
	return nil
}

func validateRoutes(byID map[string]contracts.Module) error {
	owners := make(map[string]string)
	for id, module := range byID {
		for _, route := range module.Routes() {
			if route.Method == "" || route.Pattern == "" {
				return fmt.Errorf("registry: module %q declares a route without method or pattern", id)
			}
			if route.Handler == nil {
				return fmt.Errorf("registry: module %q route %s %s has no handler", id, route.Method, route.Pattern)
			}
			if err := validateIdempotency(id, route); err != nil {
				return err
			}
			key := route.Method + " " + route.Pattern
			if owner, duplicate := owners[key]; duplicate {
				return fmt.Errorf("registry: route %q is declared by both %q and %q", key, owner, id)
			}
			owners[key] = id
		}
	}
	return nil
}

// validateIdempotency applies R-API-007's route metadata rule: every POST
// declares a class, nothing else does, and a full-body class is limited to the
// module that owns its own prefix.
func validateIdempotency(id string, route contracts.Route) error {
	isPOST := route.Method == "POST"
	if isPOST && route.Idempotency == contracts.IdempotencyNone {
		return fmt.Errorf("registry: module %q route %s %s must declare an idempotency class", id, route.Method, route.Pattern)
	}
	if !isPOST && route.Idempotency != contracts.IdempotencyNone {
		return fmt.Errorf("registry: module %q route %s %s declares an idempotency class on a non-POST route", id, route.Method, route.Pattern)
	}
	switch route.Idempotency {
	case contracts.IdempotencyNone, contracts.IdempotencyMoney:
		return nil
	case contracts.IdempotencyBusiness:
		if id != "org" && id != "party" {
			return fmt.Errorf("registry: module %q may not use the business idempotency class", id)
		}
		if !strings.HasPrefix(route.Pattern, "/api/v1/"+id+"/") {
			return fmt.Errorf("registry: module %q route %s must live under /api/v1/%s/ for the business class", id, route.Pattern, id)
		}
		return nil
	default:
		return fmt.Errorf("registry: module %q route %s declares unknown idempotency class %q", id, route.Pattern, route.Idempotency)
	}
}

func resolveOrder(byID map[string]contracts.Module) ([]contracts.Module, error) {
	const (
		unvisited = 0
		visiting  = 1
		done      = 2
	)
	state := make(map[string]int, len(byID))
	order := make([]contracts.Module, 0, len(byID))

	var visit func(id string, path []string) error
	visit = func(id string, path []string) error {
		switch state[id] {
		case done:
			return nil
		case visiting:
			cycle := append(append([]string(nil), path...), id)
			return fmt.Errorf("registry: dependency cycle: %s", strings.Join(cycle, " -> "))
		}
		state[id] = visiting
		requires := append([]string(nil), byID[id].Requires()...)
		sort.Strings(requires)
		for _, required := range requires {
			if err := visit(required, append(path, id)); err != nil {
				return err
			}
		}
		state[id] = done
		order = append(order, byID[id])
		return nil
	}

	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := visit(id, nil); err != nil {
			return nil, err
		}
	}
	return order, nil
}
