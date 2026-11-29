package registry

import (
	"context"
	"io/fs"
	"net/http"
	"strings"
	"testing"

	"github.com/ivannau/hygieia-erp/contracts"
)

type fakeModule struct {
	id       string
	schema   string
	requires []string
	perms    []contracts.Permission
	routes   []contracts.Route
	startErr error
	journal  *[]string
}

func (m *fakeModule) ID() string { return m.id }
func (m *fakeModule) Schema() string {
	if m.schema != "" {
		return m.schema
	}
	return m.id
}
func (m *fakeModule) Requires() []string                  { return m.requires }
func (m *fakeModule) Migrations() fs.FS                   { return nil }
func (m *fakeModule) Permissions() []contracts.Permission { return m.perms }
func (m *fakeModule) Routes() []contracts.Route           { return m.routes }
func (m *fakeModule) Subscriptions() []contracts.Subscription {
	return nil
}
func (m *fakeModule) Start(context.Context) error {
	if m.journal != nil {
		*m.journal = append(*m.journal, "start:"+m.id)
	}
	return m.startErr
}
func (m *fakeModule) Stop(context.Context) error {
	if m.journal != nil {
		*m.journal = append(*m.journal, "stop:"+m.id)
	}
	return nil
}

func moduleIDs(modules []contracts.Module) string {
	ids := make([]string, 0, len(modules))
	for _, module := range modules {
		ids = append(ids, module.ID())
	}
	return strings.Join(ids, ",")
}

func TestOrderResolvesDependencies(t *testing.T) {
	graph, err := New([]contracts.Module{
		&fakeModule{id: "billing", requires: []string{"ledger", "party"}},
		&fakeModule{id: "party", requires: []string{"org"}},
		&fakeModule{id: "org"},
		&fakeModule{id: "ledger", requires: []string{"org"}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	want := "org,ledger,party,billing"
	if got := moduleIDs(graph.Order()); got != want {
		t.Fatalf("order = %q, want %q", got, want)
	}
}

func TestRejectsUnknownRequirement(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "billing", requires: []string{"ghost"}}})
	if err == nil || !strings.Contains(err.Error(), "unknown module") {
		t.Fatalf("err = %v, want unknown module", err)
	}
}

func TestRejectsDependencyCycle(t *testing.T) {
	_, err := New([]contracts.Module{
		&fakeModule{id: "a", requires: []string{"b"}},
		&fakeModule{id: "b", requires: []string{"a"}},
	})
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err = %v, want cycle", err)
	}
}

func TestRejectsDuplicateID(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "party"}, &fakeModule{id: "party"}})
	if err == nil || !strings.Contains(err.Error(), "duplicate module ID") {
		t.Fatalf("err = %v, want duplicate module ID", err)
	}
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
}

func TestRejectsPOSTWithoutIdempotencyClass(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "org", routes: []contracts.Route{
		{Method: http.MethodPost, Pattern: "/api/v1/org/companies", Handler: okHandler()},
	}}})
	if err == nil || !strings.Contains(err.Error(), "idempotency class") {
		t.Fatalf("err = %v, want an idempotency class error", err)
	}
}

func TestRejectsClassOnNonPOST(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "org", routes: []contracts.Route{
		{Method: http.MethodGet, Pattern: "/api/v1/org/companies", Idempotency: contracts.IdempotencyBusiness, Handler: okHandler()},
	}}})
	if err == nil || !strings.Contains(err.Error(), "non-POST") {
		t.Fatalf("err = %v, want a non-POST class error", err)
	}
}

func TestAcceptsBusinessOnOwnPrefix(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "org", routes: []contracts.Route{
		{Method: http.MethodPost, Pattern: "/api/v1/org/companies", Idempotency: contracts.IdempotencyBusiness, Handler: okHandler()},
	}}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
}

func TestRejectsBusinessOnForeignPrefix(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "party", routes: []contracts.Route{
		{Method: http.MethodPost, Pattern: "/api/v1/org/companies", Idempotency: contracts.IdempotencyBusiness, Handler: okHandler()},
	}}})
	if err == nil || !strings.Contains(err.Error(), "/api/v1/party/") {
		t.Fatalf("err = %v, want an own-prefix error", err)
	}
}

func TestRejectsBusinessOutsideAllowlist(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "billing", routes: []contracts.Route{
		{Method: http.MethodPost, Pattern: "/api/v1/billing/invoices", Idempotency: contracts.IdempotencyBusiness, Handler: okHandler()},
	}}})
	if err == nil || !strings.Contains(err.Error(), "business idempotency class") {
		t.Fatalf("err = %v, want an allowlist error", err)
	}
}

func TestRejectsSchemaNotNamedAfterModule(t *testing.T) {
	_, err := New([]contracts.Module{&fakeModule{id: "party", schema: "shared"}})
	if err == nil || !strings.Contains(err.Error(), "named after it") {
		t.Fatalf("err = %v, want a schema-naming error", err)
	}
}

func TestRejectsDuplicatePermission(t *testing.T) {
	permission := contracts.Permission{Key: "shared.read"}
	_, err := New([]contracts.Module{
		&fakeModule{id: "a", perms: []contracts.Permission{permission}},
		&fakeModule{id: "b", perms: []contracts.Permission{permission}},
	})
	if err == nil || !strings.Contains(err.Error(), "permission") {
		t.Fatalf("err = %v, want permission conflict", err)
	}
}

func TestStartStopsModulesThatAlreadyStarted(t *testing.T) {
	var journal []string
	failing := &fakeModule{id: "b", startErr: context.Canceled, journal: &journal}
	graph, err := New([]contracts.Module{
		&fakeModule{id: "a", journal: &journal},
		failing,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := graph.Start(context.Background()); err == nil {
		t.Fatal("Start: want error")
	}
	want := "start:a,start:b,stop:a"
	if got := strings.Join(journal, ","); got != want {
		t.Fatalf("journal = %q, want %q", got, want)
	}
}
