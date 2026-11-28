package migrate

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ivannau/hygieia-erp/contracts"
)

type testModule struct {
	id         string
	migrations fs.FS
}

func (m testModule) ID() string                              { return m.id }
func (m testModule) Schema() string                          { return m.id }
func (m testModule) Requires() []string                      { return nil }
func (m testModule) Migrations() fs.FS                       { return m.migrations }
func (m testModule) Permissions() []contracts.Permission     { return nil }
func (m testModule) Routes() []contracts.Route               { return nil }
func (m testModule) Subscriptions() []contracts.Subscription { return nil }
func (m testModule) Start(context.Context) error             { return nil }
func (m testModule) Stop(context.Context) error              { return nil }

type fakeStore struct {
	ledger  bool
	applied map[string][]string
	done    []Version
}

func newFakeStore() *fakeStore {
	return &fakeStore{applied: make(map[string][]string)}
}

func (s *fakeStore) EnsureLedger(context.Context) error {
	s.ledger = true
	return nil
}

func (s *fakeStore) Applied(_ context.Context, module string) ([]string, error) {
	return s.applied[module], nil
}

func (s *fakeStore) Apply(_ context.Context, version Version) error {
	s.applied[version.Module] = append(s.applied[version.Module], version.Name)
	s.done = append(s.done, version)
	return nil
}

func migrations(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, content := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return fsys
}

func validModule(t *testing.T) testModule {
	t.Helper()
	return testModule{id: "party", migrations: migrations(map[string]string{
		"20260101T000000_party_init.up.sql":   "create schema if not exists party;",
		"20260101T000000_party_init.down.sql": "drop schema if exists party cascade;",
	})}
}

func TestRunAppliesInOrderAndIsIdempotent(t *testing.T) {
	store := newFakeStore()
	runner, err := NewRunner(store)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	modules := []contracts.Module{validModule(t)}

	applied, err := runner.Run(context.Background(), modules)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(applied) != 1 || applied[0].Name != "20260101T000000_party_init" {
		t.Fatalf("applied = %+v", applied)
	}
	if !store.ledger {
		t.Fatal("ledger was not ensured")
	}

	again, err := runner.Run(context.Background(), modules)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second run applied %d migrations, want 0", len(again))
	}
}

func TestRejectsMissingDownFile(t *testing.T) {
	module := testModule{id: "party", migrations: migrations(map[string]string{
		"20260101T000000_party_init.up.sql": "select 1;",
	})}
	if _, err := Plan([]contracts.Module{module}); err == nil || !strings.Contains(err.Error(), "down") {
		t.Fatalf("err = %v, want a missing down file error", err)
	}
}

func TestRejectsBadTimestamp(t *testing.T) {
	module := testModule{id: "party", migrations: migrations(map[string]string{
		"party_init.up.sql":   "select 1;",
		"party_init.down.sql": "select 1;",
	})}
	if _, err := Plan([]contracts.Module{module}); err == nil || !strings.Contains(err.Error(), "timestamp") {
		t.Fatalf("err = %v, want a timestamp error", err)
	}
}

func TestRejectsInterleavedMigration(t *testing.T) {
	store := newFakeStore()
	store.applied["party"] = []string{"20260201T000000_party_later"}
	runner, err := NewRunner(store)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	module := testModule{id: "party", migrations: migrations(map[string]string{
		"20260101T000000_party_earlier.up.sql":   "select 1;",
		"20260101T000000_party_earlier.down.sql": "select 1;",
	})}
	if _, err := runner.Run(context.Background(), []contracts.Module{module}); err == nil || !strings.Contains(err.Error(), "sorts before") {
		t.Fatalf("err = %v, want an interleaving error", err)
	}
}
