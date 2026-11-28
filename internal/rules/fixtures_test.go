package rules

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// fixtureRoot holds one directory per implemented rule. The scanner skips
// every directory named testdata, so these fixtures never trip a real run.
const fixtureRoot = "testdata/fixtures"

func TestRegistryIsSortedAndUnique(t *testing.T) {
	if !sort.StringsAreSorted(Registry) {
		t.Fatalf("Registry is not sorted: %v", Registry)
	}
	seen := make(map[string]bool, len(Registry))
	for _, rule := range Registry {
		if seen[rule] {
			t.Errorf("rule %s is registered twice", rule)
		}
		seen[rule] = true
	}
}

func TestFixturesCoverRegistry(t *testing.T) {
	entries, err := os.ReadDir(fixtureRoot)
	if err != nil {
		t.Fatalf("read %s: %v", fixtureRoot, err)
	}
	covered := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		rule := entry.Name()
		if !registryHas(rule) {
			t.Errorf("fixture %q targets unknown rule %q", rule, rule)
			continue
		}
		covered[rule] = true
		violations, err := Scan(filepath.Join(fixtureRoot, rule))
		if err != nil {
			t.Errorf("Scan(%s): %v", rule, err)
			continue
		}
		triggered := false
		for _, violation := range violations {
			if violation.Rule == rule {
				triggered = true
				break
			}
		}
		if !triggered {
			t.Errorf("fixture %q does not trigger %s: %v", rule, rule, violations)
		}
	}
	for _, rule := range Registry {
		if !covered[rule] {
			t.Errorf("rule %s has no fixture under %s", rule, fixtureRoot)
		}
	}
}
