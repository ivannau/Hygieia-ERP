// Command check-rules reports engineering-rule violations in Go and SQL
// sources. It prints one line per violation as "path:line: RULE message" and a
// one-line summary on stderr when anything is found.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ivannau/hygieia-erp/internal/rules"
)

const usage = `usage: check-rules [path...]

Scans Go and SQL sources for the engineering rules in docs/rules.md.
Paths default to ".". A trailing "/..." is accepted, for example "./...".
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the command and returns its process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	targets, err := scanTargets(args)
	if err != nil {
		fmt.Fprintln(stderr, "check-rules:", err)
		fmt.Fprint(stderr, usage)
		return 2
	}

	var violations []rules.Violation
	for _, target := range targets {
		found, err := rules.Scan(target.root)
		if err != nil {
			fmt.Fprintln(stderr, "check-rules:", err)
			return 2
		}
		for _, violation := range found {
			violation.Path = displayPath(target.prefix, violation.Path)
			violations = append(violations, violation)
		}
	}
	violations = normalize(violations)

	for _, violation := range violations {
		fmt.Fprintf(stdout, "%s:%d: %s %s\n", violation.Path, violation.Line, violation.Rule, violation.Message)
	}
	if len(violations) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "check-rules: %s in %s (%s)\n",
		countLabel(len(violations), "violation", "violations"),
		countLabel(countFiles(violations), "file", "files"),
		countLabel(countRules(violations), "rule", "rules"),
	)
	return 1
}

// scanTarget is one root to scan plus the prefix that restores the path the
// caller typed.
type scanTarget struct {
	root   string
	prefix string
}

// scanTargets turns command-line arguments into scan roots.
func scanTargets(args []string) ([]scanTarget, error) {
	if len(args) == 0 {
		args = []string{"."}
	}
	targets := make([]scanTarget, 0, len(args))
	for _, argument := range args {
		if strings.HasPrefix(argument, "-") {
			return nil, fmt.Errorf("unknown flag %q", argument)
		}
		root := strings.TrimSuffix(argument, "...")
		root = strings.TrimSuffix(root, "/")
		root = strings.TrimSuffix(root, string(filepath.Separator))
		root = filepath.Clean(root)
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		prefix := ""
		if info.IsDir() {
			if root != "." {
				prefix = root
			}
		} else if directory := filepath.Dir(root); directory != "." && directory != string(filepath.Separator) {
			prefix = directory
		}
		targets = append(targets, scanTarget{root: root, prefix: filepath.ToSlash(prefix)})
	}
	return targets, nil
}

// displayPath joins the caller-visible prefix with the scanned-relative path.
func displayPath(prefix, path string) string {
	if prefix == "" {
		return path
	}
	return filepath.ToSlash(filepath.Join(prefix, path))
}

// normalize orders violations by path, line, rule, then message and drops
// duplicates that overlapping roots produced.
func normalize(violations []rules.Violation) []rules.Violation {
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

// countFiles counts distinct files in the report.
func countFiles(violations []rules.Violation) int {
	seen := make(map[string]bool, len(violations))
	for _, violation := range violations {
		seen[violation.Path] = true
	}
	return len(seen)
}

// countRules counts distinct rules in the report.
func countRules(violations []rules.Violation) int {
	seen := make(map[string]bool, len(violations))
	for _, violation := range violations {
		seen[violation.Rule] = true
	}
	return len(seen)
}

// countLabel renders "<count> <singular-or-plural>".
func countLabel(count int, singular, plural string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, singular)
	}
	return fmt.Sprintf("%d %s", count, plural)
}
