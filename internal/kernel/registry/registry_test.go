package registry

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"github.com/ivannau/hygieia-erp/contracts"
)

type fakeModule struct {
	id       string
	schema   string
	requires []string
	perms    []contracts.Permission
	startErr error
	journal  *[]string
}

func (m *fakeModule) ID() string { return m.id }
func (m *fakeModule) Schema() string {
	if m.schema != "" {
		return m.schema
	}
	return "schema_" + m.id
}
func (m *fakeModule) Requires() []string                  { return m.requires }
func (m *fakeModule) Migrations() fs.FS                   { return nil }
func (m *fakeModule) Permissions() []contracts.Permission { return m.perms }
func (m *fakeModule) Routes() []contracts.Route           { return nil }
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

func TestRejectsSharedSchema(t *testing.T) {
	_, err := New([]contracts.Module{
		&fakeModule{id: "a", schema: "shared"},
		&fakeModule{id: "b", schema: "shared"},
	})
	if err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("err = %v, want schema conflict", err)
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
