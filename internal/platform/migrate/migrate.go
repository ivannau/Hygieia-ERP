// Package migrate applies module-owned migrations in dependency order against a
// single ledger.
//
// A module owns its files. The runner owns ordering, up/down pairing, and
// idempotency. The driver-specific store lives in the database adapter, so this
// package never imports a driver.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
)

const (
	keyLayout  = "20060102T150405"
	upSuffix   = ".up.sql"
	downSuffix = ".down.sql"
)

// Version is one migration file pair.
type Version struct {
	Module  string
	Key     string // sortable timestamp prefix
	Name    string // file name without a suffix
	UpSQL   string
	DownSQL string
}

// Source is one owner of migrations: a module, or the platform itself. The
// runner only needs identity, schema, and the embedded files.
type Source interface {
	ID() string
	Schema() string
	Migrations() fs.FS
}

// SourcesFromModules adapts the module graph to the migration runner.
func SourcesFromModules(modules []contracts.Module) []Source {
	sources := make([]Source, 0, len(modules))
	for _, module := range modules {
		sources = append(sources, module)
	}
	return sources
}

// Store persists the ledger and applies migration SQL.
type Store interface {
	EnsureLedger(ctx context.Context) error
	Applied(ctx context.Context, module string) ([]string, error)
	Apply(ctx context.Context, version Version) error
}

// Runner applies migrations for a fixed module graph.
type Runner struct {
	store Store
}

// NewRunner validates the store and returns a runner.
func NewRunner(store Store) (*Runner, error) {
	if store == nil {
		return nil, errors.New("migrate: nil store")
	}
	return &Runner{store: store}, nil
}

// Plan reads and validates every migration in module order.
func Plan(sources []Source) ([]Version, error) {
	var plan []Version
	seen := make(map[string]bool)
	for _, source := range sources {
		versions, err := planModule(source)
		if err != nil {
			return nil, err
		}
		for _, version := range versions {
			if seen[version.Name] {
				return nil, fmt.Errorf("migrate: migration name %q is used by more than one module", version.Name)
			}
			seen[version.Name] = true
		}
		plan = append(plan, versions...)
	}
	return plan, nil
}

// Run applies every migration the store has not recorded yet.
func (r *Runner) Run(ctx context.Context, sources []Source) ([]Version, error) {
	if err := r.store.EnsureLedger(ctx); err != nil {
		return nil, fmt.Errorf("migrate: ensure ledger: %w", err)
	}
	plan, err := Plan(sources)
	if err != nil {
		return nil, err
	}

	byModule := make(map[string][]Version)
	moduleOrder := make([]string, 0, len(sources))
	for _, version := range plan {
		if _, known := byModule[version.Module]; !known {
			moduleOrder = append(moduleOrder, version.Module)
		}
		byModule[version.Module] = append(byModule[version.Module], version)
	}

	var applied []Version
	for _, module := range moduleOrder {
		done, err := r.store.Applied(ctx, module)
		if err != nil {
			return applied, fmt.Errorf("migrate: read applied migrations for %q: %w", module, err)
		}
		doneSet := make(map[string]bool, len(done))
		latest := ""
		for _, name := range done {
			doneSet[name] = true
			if name > latest {
				latest = name
			}
		}
		// A migration that sorts before the newest applied one would interleave
		// history that other environments already passed. Refuse it instead of
		// applying it out of order.
		for _, version := range byModule[module] {
			if version.Name < latest && !doneSet[version.Name] {
				return applied, fmt.Errorf(
					"migrate: %q sorts before already applied %q in module %q; add a migration with a later timestamp",
					version.Name, latest, module,
				)
			}
		}
		for _, version := range byModule[module] {
			if doneSet[version.Name] {
				continue
			}
			if err := r.store.Apply(ctx, version); err != nil {
				return applied, fmt.Errorf("migrate: apply %s/%s: %w", module, version.Name, err)
			}
			applied = append(applied, version)
		}
	}
	return applied, nil
}

func planModule(source Source) ([]Version, error) {
	fsys := source.Migrations()
	if fsys == nil {
		return nil, nil
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("migrate: read migrations for %q: %w", source.ID(), err)
	}

	type pair struct {
		up   string
		down string
	}
	fileNames := make(map[string]*pair)
	order := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		var base string
		var isUp bool
		switch {
		case strings.HasSuffix(name, upSuffix):
			base, isUp = strings.TrimSuffix(name, upSuffix), true
		case strings.HasSuffix(name, downSuffix):
			base = strings.TrimSuffix(name, downSuffix)
		default:
			// Anything else in the directory is not a migration.
			continue
		}
		if err := validateName(source.ID(), base); err != nil {
			return nil, err
		}
		existing := fileNames[base]
		if existing == nil {
			existing = &pair{}
			fileNames[base] = existing
			order = append(order, base)
		}
		if isUp {
			if existing.up != "" {
				return nil, fmt.Errorf("migrate: %q: more than one up file for %q", source.ID(), base)
			}
			existing.up = name
			continue
		}
		if existing.down != "" {
			return nil, fmt.Errorf("migrate: %q: more than one down file for %q", source.ID(), base)
		}
		existing.down = name
	}

	sort.Strings(order)
	versions := make([]Version, 0, len(order))
	for _, base := range order {
		files := fileNames[base]
		if files.up == "" {
			return nil, fmt.Errorf("migrate: %q: migration %q has no %s file", source.ID(), base, upSuffix)
		}
		if files.down == "" {
			return nil, fmt.Errorf("migrate: %q: migration %q has no %s file", source.ID(), base, downSuffix)
		}
		upSQL, err := fs.ReadFile(fsys, files.up)
		if err != nil {
			return nil, fmt.Errorf("migrate: read %q: %w", files.up, err)
		}
		downSQL, err := fs.ReadFile(fsys, files.down)
		if err != nil {
			return nil, fmt.Errorf("migrate: read %q: %w", files.down, err)
		}
		versions = append(versions, Version{
			Module:  source.ID(),
			Key:     base[:len(keyLayout)],
			Name:    base,
			UpSQL:   string(upSQL),
			DownSQL: string(downSQL),
		})
	}
	return versions, nil
}

func validateName(module, base string) error {
	key, slug, found := strings.Cut(base, "_")
	if !found || slug == "" {
		return fmt.Errorf("migrate: %q: %q must look like <timestamp>_<name>", module, base)
	}
	if len(key) != len(keyLayout) {
		return fmt.Errorf("migrate: %q: %q does not start with a %s timestamp", module, base, keyLayout)
	}
	if _, err := time.Parse(keyLayout, key); err != nil {
		return fmt.Errorf("migrate: %q: %q has an invalid timestamp: %w", module, base, err)
	}
	return nil
}
