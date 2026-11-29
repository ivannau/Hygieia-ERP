// Package archtest enforces the dependency rules that keep the module graph
// acyclic. A written rule decays; this test does not.
package archtest

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"
)

const moduleRoot = "github.com/ivannau/hygieia-erp"

type listedPackage struct {
	ImportPath  string
	Imports     []string
	TestImports []string
	Standard    bool
}

// listPackages runs `go list` for the whole module, independent of the test's
// working directory.
func listPackages(t *testing.T) map[string]listedPackage {
	t.Helper()
	output, err := exec.Command("go", "list", "-json", moduleRoot+"/...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	found := make(map[string]listedPackage)
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var pkg listedPackage
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		found[pkg.ImportPath] = pkg
	}
	if len(found) == 0 {
		t.Fatal("go list returned no packages")
	}
	return found
}

// isStandardLibrary reports whether an import path belongs to the standard
// library. Every standard-library path starts with a segment that has no dot.
func isStandardLibrary(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
}

// under reports whether importPath is prefix or lives below it.
func under(importPath, prefix string) bool {
	return importPath == prefix || strings.HasPrefix(importPath, prefix+"/")
}

// moduleOf returns the bounded-context name for a module package path.
func moduleOf(importPath string) (string, bool) {
	const marker = "/internal/modules/"
	index := strings.Index(importPath, marker)
	if index < 0 {
		return "", false
	}
	rest := importPath[index+len(marker):]
	name, _, _ := strings.Cut(rest, "/")
	return name, name != ""
}

func TestDependencyRules(t *testing.T) {
	packages := listPackages(t)
	for path, pkg := range packages {
		if pkg.Standard {
			continue
		}
		for _, imported := range append(append([]string(nil), pkg.Imports...), pkg.TestImports...) {
			checkRules(t, path, imported)
		}
	}
}

func TestExpectedModulesExist(t *testing.T) {
	packages := listPackages(t)
	wanted := []string{"org", "party", "pricing", "chargecapture", "inventory", "ledger", "billing", "claims"}
	for _, name := range wanted {
		if _, exists := packages[moduleRoot+"/internal/modules/"+name]; !exists {
			t.Errorf("module %q is missing from the composition", name)
		}
	}
}

func checkRules(t *testing.T, path, imported string) {
	t.Helper()

	// Rule 1: contracts is the public surface and depends on nothing internal.
	if under(path, moduleRoot+"/contracts") && under(imported, moduleRoot+"/internal") {
		t.Errorf("%s imports %s: contracts must stay free of internal packages", path, imported)
	}

	// Rule 2: kit is pure. Standard library only, including its own siblings.
	if under(path, moduleRoot+"/internal/kit") && !isStandardLibrary(imported) {
		t.Errorf("%s imports %s: kit must import the standard library only", path, imported)
	}

	// Rule 3: kernel never depends upward.
	if under(path, moduleRoot+"/internal/kernel") {
		for _, forbidden := range []string{"internal/platform", "internal/modules", "internal/app"} {
			if under(imported, moduleRoot+"/"+forbidden) {
				t.Errorf("%s imports %s: kernel must not depend upward", path, imported)
			}
		}
	}

	// Rule 4: platform never depends on a domain module.
	if under(path, moduleRoot+"/internal/platform") && under(imported, moduleRoot+"/internal/modules") {
		t.Errorf("%s imports %s: platform must not depend on a module", path, imported)
	}

	// Rule 5: modules never import another module.
	from, pathIsModule := moduleOf(path)
	if pathIsModule {
		if to, importIsModule := moduleOf(imported); importIsModule && to != from {
			t.Errorf("%s imports %s: modules talk through contracts and events, never through each other", path, imported)
		}
	}

	// Rule 6: only cmd/* may import the composition root.
	if under(imported, moduleRoot+"/internal/app") && !under(path, moduleRoot+"/cmd") {
		t.Errorf("%s imports %s: the composition root is only reachable from cmd/*", path, imported)
	}
}
