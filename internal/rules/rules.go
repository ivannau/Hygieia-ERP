// Package rules implements the engineering-rule checks behind cmd/check-rules.
//
// The package is repository tooling: it depends on the standard library only
// and never imports another package from this module. Scan is deterministic so
// two runs over the same tree always produce the same report.
package rules

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Violation is one rule breach found while scanning a tree.
type Violation struct {
	// Path is the slash-separated file path relative to the scanned root.
	Path string
	// Line is the one-based source line the breach starts on.
	Line int
	// Rule is the identifier of the broken rule, for example R-GO-002.
	Rule string
	// Message explains the breach in one sentence.
	Message string
}

// Registry lists every rule identifier Scan implements, sorted by identifier.
// package-var-ok: read-only lookup table.
var Registry = []string{
	"R-API-001",
	"R-API-002",
	"R-API-003",
	"R-API-005",
	"R-API-006",
	"R-API-008",
	"R-API-009",
	"R-DATA-002",
	"R-DATA-003",
	"R-DATA-004",
	"R-DATA-005",
	"R-DATA-006",
	"R-DATA-007",
	"R-DOC-001",
	"R-DOC-002",
	"R-GO-001",
	"R-GO-002",
	"R-GO-003",
	"R-GO-004",
	"R-GO-005",
	"R-GO-006",
	"R-GO-007",
	"R-GO-008",
	"R-GO-009",
	"R-GO-010",
	"R-GO-011",
	"R-GO-012",
	"R-GO-013",
	"R-GO-014",
	"R-GO-015",
	"R-GO-016",
	"R-TEST-001",
}

// Scan reports every violation of the engineering rules below root. root may
// name a directory or a single file. Reported paths are slash-separated and
// relative to root so the report is stable across operating systems.
func Scan(root string) ([]Violation, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		found, err := scanOneFile(root, filepath.Base(root))
		if err != nil {
			return nil, err
		}
		return sortedViolations(found), nil
	}

	files, err := collectFiles(root)
	if err != nil {
		return nil, err
	}
	var violations []Violation
	for _, path := range files {
		display, err := filepath.Rel(root, path)
		if err != nil {
			return nil, err
		}
		found, err := scanOneFile(path, filepath.ToSlash(display))
		if err != nil {
			return nil, err
		}
		violations = append(violations, found...)
	}

	// The documentation and dependency rules are repository-level: they read
	// files that are not Go or SQL sources.
	repositoryChecks := []func(string) ([]Violation, error){
		checkReadme,
		checkRulesDocument,
		checkDependencies,
	}
	for _, check := range repositoryChecks {
		found, err := check(root)
		if err != nil {
			return nil, err
		}
		violations = append(violations, found...)
	}
	return sortedViolations(violations), nil
}

// scanOneFile dispatches a single file to the checker for its kind.
func scanOneFile(path, display string) ([]Violation, error) {
	switch {
	case strings.HasSuffix(display, ".go"):
		return scanGoFile(path, display)
	case strings.HasSuffix(display, ".sql"):
		return scanSQLFile(path, display)
	default:
		return nil, nil
	}
}

// collectFiles lists the files below root in lexical order, skipping output,
// vendored, VCS, and fixture trees.
func collectFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == root {
				return nil
			}
			if skipDirectory(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// skipDirectory reports whether a directory must not be scanned.
func skipDirectory(name string) bool {
	switch name {
	case ".git", "bin", "vendor", "testdata":
		return true
	default:
		return false
	}
}

// sortedViolations orders violations by path, line, rule, then message and
// drops exact duplicates.
func sortedViolations(violations []Violation) []Violation {
	sort.SliceStable(violations, func(i, j int) bool {
		left, right := violations[i], violations[j]
		switch {
		case left.Path != right.Path:
			return left.Path < right.Path
		case left.Line != right.Line:
			return left.Line < right.Line
		case left.Rule != right.Rule:
			return left.Rule < right.Rule
		default:
			return left.Message < right.Message
		}
	})
	unique := violations[:0]
	for _, violation := range violations {
		if len(unique) > 0 && unique[len(unique)-1] == violation {
			continue
		}
		unique = append(unique, violation)
	}
	return unique
}

// registryHas reports whether rule is implemented.
func registryHas(rule string) bool {
	for _, known := range Registry {
		if known == rule {
			return true
		}
	}
	return false
}

// underPath reports whether path is prefix itself or lives below it.
func underPath(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// containsSegment reports whether path has segment as a whole path element.
func containsSegment(path, segment string) bool {
	return underPath(path, segment) ||
		strings.Contains(path, "/"+segment+"/") ||
		strings.HasSuffix(path, "/"+segment)
}

// moduleSchema returns the module directory name that owns path, if any.
func moduleSchema(path string) (string, bool) {
	segments := strings.Split(path, "/")
	for index := 0; index+2 < len(segments); index++ {
		if segments[index] == "internal" && segments[index+1] == "modules" && segments[index+2] != "" {
			return segments[index+2], true
		}
	}
	return "", false
}
