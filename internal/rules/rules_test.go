package rules

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// writeTree creates a temporary tree from slash-separated relative paths.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create directory for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return root
}

// readCase reads a source snippet that cannot live in this package's own
// source: the scanner would otherwise report the snippet as a violation.
func readCase(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "cases", name))
	if err != nil {
		t.Fatalf("read case %s: %v", name, err)
	}
	return string(content)
}

// filterRule returns the violations of one rule.
func filterRule(violations []Violation, rule string) []Violation {
	var found []Violation
	for _, violation := range violations {
		if violation.Rule == rule {
			found = append(found, violation)
		}
	}
	return found
}

// ruleViolations scans root and returns the violations of one rule.
func ruleViolations(t *testing.T, root, rule string) []Violation {
	t.Helper()
	violations, err := Scan(root)
	if err != nil {
		t.Fatalf("Scan(%s): %v", root, err)
	}
	return filterRule(violations, rule)
}

// messageContains reports whether any violation mentions substring.
func messageContains(violations []Violation, substring string) bool {
	for _, violation := range violations {
		if strings.Contains(violation.Message, substring) {
			return true
		}
	}
	return false
}

// lessViolation orders violations the way Scan and the command report them.
func lessViolation(left, right Violation) bool {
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
}

func TestScanIsDeterministicAndSorted(t *testing.T) {
	root := writeTree(t, map[string]string{
		"a/first.go":  "package first\n\nfunc Exported() {}\n",
		"b/second.go": "package second\n\nfunc init() {}\n\nfunc Exported() {}\n",
	})
	first, err := Scan(root)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	second, err := Scan(root)
	if err != nil {
		t.Fatalf("second Scan: %v", err)
	}
	if len(first) != len(second) {
		t.Fatalf("scan lengths differ: %d != %d", len(first), len(second))
	}
	for index := range first {
		if first[index] != second[index] {
			t.Fatalf("scan is not deterministic at %d: %v != %v", index, first[index], second[index])
		}
	}
	if !sort.SliceIsSorted(first, func(i, j int) bool { return lessViolation(first[i], first[j]) }) {
		t.Fatalf("violations are not sorted: %v", first)
	}
	if len(first) != 4 {
		t.Fatalf("violations = %d, want 4: %v", len(first), first)
	}
}

func TestScanSingleFile(t *testing.T) {
	root := writeTree(t, map[string]string{
		"pkg/init.go": "package pkg\n\nfunc init() {}\n",
	})
	violations, err := Scan(filepath.Join(root, "pkg", "init.go"))
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if got := len(filterRule(violations, "R-GO-001")); got != 1 {
		t.Fatalf("R-GO-001 violations = %d, want 1: %v", got, violations)
	}
}

func TestRuleGO001InitFunction(t *testing.T) {
	root := writeTree(t, map[string]string{
		"init.go":   "package p\n\nfunc init() {}\n",
		"method.go": "package p\n\ntype thing struct{}\n\nfunc (thing) init() {}\n",
	})
	if got := len(ruleViolations(t, root, "R-GO-001")); got != 1 {
		t.Fatalf("R-GO-001 violations = %d, want 1", got)
	}
}

func TestRuleGO002PanicJustification(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   int
	}{
		{
			name:   "missing",
			source: "package p\n\nfunc fail() {\n\tpanic(\"boom\")\n}\n",
			want:   1,
		},
		{
			name:   "same line",
			source: "package p\n\nfunc fail() {\n\tpanic(\"boom\") // panic-ok: startup invariant\n}\n",
			want:   0,
		},
		{
			name:   "line above",
			source: "package p\n\nfunc fail() {\n\t// panic-ok: startup invariant\n\tpanic(\"boom\")\n}\n",
			want:   0,
		},
		{
			name:   "blank line between",
			source: "package p\n\nfunc fail() {\n\t// panic-ok: startup invariant\n\n\tpanic(\"boom\")\n}\n",
			want:   1,
		},
		{
			name:   "marker two lines above",
			source: "package p\n\nfunc fail() {\n\t// panic-ok: startup invariant\n\t// continued justification\n\tpanic(\"boom\")\n}\n",
			want:   1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{"input.go": test.source})
			if got := len(ruleViolations(t, root, "R-GO-002")); got != test.want {
				t.Fatalf("R-GO-002 violations = %d, want %d", got, test.want)
			}
		})
	}
}

func TestRuleGO003PrintUnderInternal(t *testing.T) {
	root := writeTree(t, map[string]string{
		"internal/report/report.go": "package report\n\nimport \"fmt\"\n\nfunc report() {\n\tfmt.Println(\"fixture\")\n}\n",
		"cmd/tool/main.go":          "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"fixture\")\n}\n",
	})
	found := ruleViolations(t, root, "R-GO-003")
	if len(found) != 1 || found[0].Path != "internal/report/report.go" {
		t.Fatalf("R-GO-003 violations = %v, want one under internal/", found)
	}
}

func TestRuleGO004EnvironmentAccess(t *testing.T) {
	root := writeTree(t, map[string]string{
		"internal/kernel/config/config.go": "package config\n\nimport \"os\"\n\nfunc value() string {\n\treturn os.Getenv(\"FIXTURE\")\n}\n",
		"internal/app/app.go":              "package app\n\nimport \"os\"\n\nfunc value() (string, bool) {\n\treturn os.LookupEnv(\"FIXTURE\")\n}\n",
	})
	found := ruleViolations(t, root, "R-GO-004")
	if len(found) != 1 || found[0].Path != "internal/app/app.go" {
		t.Fatalf("R-GO-004 violations = %v, want one outside the config package", found)
	}
}

func TestRuleGO005WallClock(t *testing.T) {
	root := writeTree(t, map[string]string{
		"internal/modules/org/service.go":     "package org\n\nimport \"time\"\n\nfunc now() time.Time {\n\treturn time.Now()\n}\n",
		"internal/kit/temporal/now.go":        "package temporal\n\nimport \"time\"\n\nfunc now() time.Time {\n\treturn time.Now()\n}\n",
		"internal/kernel/registry/now.go":     "package registry\n\nimport \"time\"\n\nfunc now() time.Time {\n\treturn time.Now()\n}\n",
		"internal/kernel/clock/clock.go":      "package clock\n\nimport \"time\"\n\nfunc now() time.Time {\n\treturn time.Now()\n}\n",
		"internal/kernel/ids/ids.go":          "package ids\n\nimport \"time\"\n\nfunc now() time.Time {\n\treturn time.Now()\n}\n",
		"internal/platform/httpapi/server.go": "package httpapi\n\nimport \"time\"\n\nfunc elapsed(start time.Time) time.Duration {\n\treturn time.Since(start)\n}\n",
	})
	found := ruleViolations(t, root, "R-GO-005")
	want := map[string]bool{
		"internal/modules/org/service.go": true,
		"internal/kit/temporal/now.go":    true,
		"internal/kernel/registry/now.go": true,
	}
	if len(found) != len(want) {
		t.Fatalf("R-GO-005 violations = %v, want %d", found, len(want))
	}
	for _, violation := range found {
		if !want[violation.Path] {
			t.Fatalf("unexpected R-GO-005 violation at %s", violation.Path)
		}
	}
}

func TestRuleGO006FloatingPoint(t *testing.T) {
	root := writeTree(t, map[string]string{
		"internal/kit/money/money.go": "package money\n\nvar total float64\n",
		"internal/modules/org/x.go":   "package org\n\nvar total float32\n",
		"internal/kit/temporal/x.go":  "package temporal\n\nvar total float64\n",
	})
	if got := len(ruleViolations(t, root, "R-GO-006")); got != 2 {
		t.Fatalf("R-GO-006 violations = %d, want 2", got)
	}
}

func TestRuleGO007ContractsTypes(t *testing.T) {
	root := writeTree(t, map[string]string{
		"contracts/event.go":      "package contracts\n\ntype payload any\n\ntype envelope interface{}\n",
		"internal/other/other.go": "package other\n\nvar value any\n",
		"internal/contracts/x.go": "package other\n\nvar value any\n",
	})
	if got := len(ruleViolations(t, root, "R-GO-007")); got != 2 {
		t.Fatalf("R-GO-007 violations = %d, want 2", got)
	}
}

func TestRuleGO008DocComments(t *testing.T) {
	tests := []struct {
		name string
		file string
		want int
	}{
		{name: "exported function", file: "input.go", want: 1},
		{name: "documented function", file: "clean.go", want: 0},
		{name: "unexported function", file: "hidden.go", want: 0},
		{name: "exported method", file: "method.go", want: 1},
		{name: "exported type", file: "type.go", want: 1},
		{name: "fields constants and variables", file: "members.go", want: 0},
		{name: "test file", file: "sample_test.go", want: 0},
	}
	sources := map[string]string{
		"input.go":       "package p\n\nfunc Exported() {}\n",
		"clean.go":       "package p\n\n// Exported does nothing.\nfunc Exported() {}\n",
		"hidden.go":      "package p\n\nfunc hidden() {}\n",
		"method.go":      "package p\n\ntype thing struct{}\n\nfunc (thing) Value() int { return 0 }\n",
		"type.go":        "package p\n\ntype Config struct{}\n",
		"members.go":     "package p\n\n// Config is documented.\ntype Config struct {\n\tValue int\n}\n\nconst Exported = 1\n\nvar ExportedValue = 2\n",
		"sample_test.go": "package p\n\nfunc Exported() {}\n",
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{test.file: sources[test.file]})
			if got := len(ruleViolations(t, root, "R-GO-008")); got != test.want {
				t.Fatalf("R-GO-008 violations = %d, want %d", got, test.want)
			}
		})
	}
}

func TestRuleGO009CommentMarkers(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   int
	}{
		{name: "marker", source: "package p\n\nfunc run() {\n\t// TODO: pending work.\n}\n", want: 1},
		{name: "second marker", source: "package p\n\nfunc run() {\n\t// FIXME: pending work.\n}\n", want: 1},
		{name: "directive", source: "package p\n\nfunc run() {\n\t// nolint: fixture directive.\n}\n", want: 1},
		{name: "block comment", source: "package p\n\nfunc run() {\n\t/* HACK: fixture block comment. */\n}\n", want: 1},
		{name: "clean", source: "package p\n\nfunc run() {\n\t// ordinary comment.\n}\n", want: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{"input.go": test.source})
			if got := len(ruleViolations(t, root, "R-GO-009")); got != test.want {
				t.Fatalf("R-GO-009 violations = %d, want %d", got, test.want)
			}
		})
	}
}

func TestRuleGO010DependencyAllowlist(t *testing.T) {
	goMod := "module example.com/fixture\n\ngo 1.27.0\n\nrequire (\n\texample.com/one v1.0.0\n\texample.com/two v1.0.0 // indirect\n)\n\nrequire example.com/three v0.3.0\n"
	t.Run("listed modules", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"go.mod":           "module example.com/fixture\n\ngo 1.27.0\n\nrequire example.com/one v1.0.0\n",
			"tools/deps.allow": "# allowlist\n\nexample.com/one\n",
		})
		if got := len(ruleViolations(t, root, "R-GO-010")); got != 0 {
			t.Fatalf("R-GO-010 violations = %d, want 0", got)
		}
	})
	t.Run("unlisted requirements and stale entries", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"go.mod":           goMod,
			"tools/deps.allow": "# allowlist\n\nexample.com/one\nexample.com/four\n",
		})
		found := ruleViolations(t, root, "R-GO-010")
		if len(found) != 3 {
			t.Fatalf("R-GO-010 violations = %d, want 3: %v", len(found), found)
		}
		if !messageContains(found, "example.com/two") || !messageContains(found, "example.com/three") {
			t.Fatalf("missing unlisted requirement violations: %v", found)
		}
		if !messageContains(found, "example.com/four") {
			t.Fatalf("missing stale allowlist violation: %v", found)
		}
	})
}

func TestRuleGO011BannedImports(t *testing.T) {
	root := writeTree(t, map[string]string{
		"banned.go": "package p\n\nimport (\n\t\"io/ioutil\"\n\t\"log\"\n\t\"math/rand\"\n\t\"unsafe\"\n)\n",
		"clean.go":  "package p\n\nimport \"log/slog\"\n\nvar _ = slog.Default\n",
	})
	found := ruleViolations(t, root, "R-GO-011")
	if len(found) != 4 {
		t.Fatalf("R-GO-011 violations = %d, want 4: %v", len(found), found)
	}
	for _, violation := range found {
		if violation.Path != "banned.go" {
			t.Fatalf("unexpected R-GO-011 violation at %s", violation.Path)
		}
	}
}

func TestRuleGO012ContextField(t *testing.T) {
	root := writeTree(t, map[string]string{
		"stored.go": "package p\n\nimport \"context\"\n\ntype worker struct {\n\tctx context.Context\n}\n",
		"passed.go": "package p\n\nimport \"context\"\n\ntype runner struct{}\n\nfunc (r runner) run(ctx context.Context) {}\n",
	})
	found := ruleViolations(t, root, "R-GO-012")
	if len(found) != 1 || found[0].Path != "stored.go" {
		t.Fatalf("R-GO-012 violations = %v, want one in stored.go", found)
	}
}

func TestRuleTEST001TestCalls(t *testing.T) {
	source := "package p\n\nimport (\n\t\"net\"\n\t\"net/http\"\n\t\"time\"\n)\n\nfunc waits() {\n\ttime.Sleep(time.Second)\n\t_, _ = http.Get(\"http://example.invalid\")\n\t_, _ = http.Post(\"http://example.invalid\", \"text/plain\", nil)\n\t_, _ = net.Dial(\"tcp\", \"example.invalid:80\")\n\t_, _ = net.DialTimeout(\"tcp\", \"example.invalid:80\", time.Second)\n}\n"
	tests := []struct {
		name string
		file string
		want int
	}{
		{name: "test file", file: "pkg/waits_test.go", want: 5},
		{name: "production file", file: "pkg/waits.go", want: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{test.file: source})
			if got := len(ruleViolations(t, root, "R-TEST-001")); got != test.want {
				t.Fatalf("R-TEST-001 violations = %d, want %d", got, test.want)
			}
		})
	}
}

func TestRuleDATA002DestructiveDDL(t *testing.T) {
	root := writeTree(t, map[string]string{
		"migrations/0001_clean.down.sql":     "drop schema if exists fixture cascade;\n",
		"migrations/0002_destructive.up.sql": "drop table if exists fixture.retired;\nTRUNCATE fixture.record;\nalter table fixture.current drop column legacy;\n",
		"migrations/0003_clean.up.sql":       "alter table fixture.current add column note text;\n",
	})
	if got := len(ruleViolations(t, root, "R-DATA-002")); got != 3 {
		t.Fatalf("R-DATA-002 violations = %d, want 3", got)
	}
}

func TestRuleDATA003ColumnTypes(t *testing.T) {
	root := writeTree(t, map[string]string{
		"migrations/0001_types.sql": "alter table fixture.record add column occurred_at timestamp not null;\n" +
			"alter table fixture.record add column paid_on timestamp with time zone;\n" +
			"alter table fixture.record add column total numeric(12, 2) not null;\n" +
			"alter table fixture.record add column precise decimal(10, 2);\n" +
			"alter table fixture.record add column ratio real;\n" +
			"alter table fixture.record add column weight double precision;\n",
		"migrations/0002_clean.sql": "alter table fixture.other add column occurred_at timestamptz not null;\n" +
			"-- occurred_at timestamp and total numeric are only text here.\n",
	})
	if got := len(ruleViolations(t, root, "R-DATA-003")); got != 6 {
		t.Fatalf("R-DATA-003 violations = %d, want 6", got)
	}
}

func TestRuleDATA004SchemaOwnership(t *testing.T) {
	reference := readCase(t, "reference.sql")
	t.Run("own schema inside a module", func(t *testing.T) {
		root := writeTree(t, map[string]string{"internal/modules/example/migrations/0001.sql": reference})
		if got := len(ruleViolations(t, root, "R-DATA-004")); got != 4 {
			t.Fatalf("R-DATA-004 violations = %d, want 4", got)
		}
	})
	t.Run("any schema outside a module", func(t *testing.T) {
		root := writeTree(t, map[string]string{"db/migrations/0001.sql": reference})
		if got := len(ruleViolations(t, root, "R-DATA-004")); got != 6 {
			t.Fatalf("R-DATA-004 violations = %d, want 6", got)
		}
	})
	t.Run("go literal own schema inside a module", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"internal/modules/billing/repository/query.go": readCase(t, "query_repository.go.txt"),
		})
		if got := len(ruleViolations(t, root, "R-DATA-004")); got != 0 {
			t.Fatalf("R-DATA-004 violations = %d, want 0", got)
		}
	})
	t.Run("go literal across modules", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"internal/modules/example/repository/query.go": readCase(t, "query_repository.go.txt"),
		})
		if got := len(ruleViolations(t, root, "R-DATA-004")); got != 1 {
			t.Fatalf("R-DATA-004 violations = %d, want 1", got)
		}
	})
	t.Run("search path", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"migrations/0001.sql":                        readCase(t, "session_reset.sql"),
			"internal/modules/billing/repository/run.go": readCase(t, "session_reset.go.txt"),
		})
		if got := len(ruleViolations(t, root, "R-DATA-004")); got != 2 {
			t.Fatalf("R-DATA-004 violations = %d, want 2", got)
		}
	})
}

func TestRuleDATA005SQLPlacement(t *testing.T) {
	statement := readCase(t, "query_plain.go.txt")
	tests := []struct {
		name string
		file string
		want int
	}{
		{name: "repository", file: "internal/modules/billing/repository/query.go", want: 0},
		{name: "store", file: "internal/modules/billing/store/query.go", want: 0},
		{name: "queries", file: "internal/modules/billing/queries/query.go", want: 0},
		{name: "migration runner", file: "internal/platform/migrate/query.go", want: 0},
		{name: "service", file: "internal/modules/billing/service/query.go", want: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{test.file: statement})
			if got := len(ruleViolations(t, root, "R-DATA-005")); got != test.want {
				t.Fatalf("R-DATA-005 violations = %d, want %d", got, test.want)
			}
		})
	}
}

// TestRuleDATA007AppendOnlyTargets pins the table set R-DATA-007 names. A
// fiscal period and an account are mutable, so updating them is clean; a
// journal, a journal line, and an inventory movement are append-only, so a
// write to one stays rejected.
func TestRuleDATA007AppendOnlyTargets(t *testing.T) {
	t.Run("mutable ledger tables are clean", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"internal/modules/ledger/repository.go": readCase(t, "append_only_mutable.go.txt"),
		})
		if found := ruleViolations(t, root, "R-DATA-007"); len(found) != 0 {
			t.Fatalf("R-DATA-007 violations = %v, want none for mutable ledger tables", found)
		}
	})
	t.Run("append-only tables stay rejected", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"internal/modules/ledger/repository.go":    readCase(t, "append_only_ledger.go.txt"),
			"internal/modules/inventory/repository.go": readCase(t, "append_only_movement.go.txt"),
		})
		found := ruleViolations(t, root, "R-DATA-007")
		byPath := make(map[string]int, len(found))
		for _, violation := range found {
			byPath[violation.Path]++
		}
		if got := byPath["internal/modules/ledger/repository.go"]; got != 3 {
			t.Fatalf("ledger R-DATA-007 violations = %d, want 3: %v", got, found)
		}
		if got := byPath["internal/modules/inventory/repository.go"]; got != 1 {
			t.Fatalf("inventory R-DATA-007 violations = %d, want 1: %v", got, found)
		}
	})
	t.Run("existing fixture stays red", func(t *testing.T) {
		if found := ruleViolations(t, filepath.Join(fixtureRoot, "R-DATA-007"), "R-DATA-007"); len(found) == 0 {
			t.Fatal("the R-DATA-007 fixture no longer triggers the rule")
		}
	})
}

// readmeTable renders a README module table.
func readmeTable(rows ...string) string {
	var builder strings.Builder
	builder.WriteString("# Fixture\n\n| Module | Owns | Depends on |\n| --- | --- | --- |\n")
	for _, row := range rows {
		builder.WriteString(row + "\n")
	}
	return builder.String()
}

// moduleSource renders a module.go with the given Requires body.
func moduleSource(packageName, requires string) string {
	return "package " + packageName + "\n\n" +
		"// Module is a fixture module.\n" +
		"type Module struct{}\n\n" +
		"// Requires lists the modules that must start before this one.\n" +
		"func (m *Module) Requires() []string { " + requires + " }\n"
}

func TestRuleDOC001ModuleTable(t *testing.T) {
	tests := []struct {
		name     string
		readme   string
		requires string
		want     int
	}{
		{
			name:     "matching",
			readme:   readmeTable("| `billing` | invoices | `org` |"),
			requires: "return []string{\"org\"}",
			want:     0,
		},
		{
			name:     "order insensitive",
			readme:   readmeTable("| `billing` | invoices | `org`, `party` |"),
			requires: "return []string{\"party\", \"org\"}",
			want:     0,
		},
		{
			name:     "no dependencies",
			readme:   readmeTable("| `billing` | invoices | — |"),
			requires: "return nil",
			want:     0,
		},
		{
			name:     "documented dependency missing from source",
			readme:   readmeTable("| `billing` | invoices | `org` |"),
			requires: "return []string{\"org\", \"party\"}",
			want:     1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{
				"README.md":                          test.readme,
				"internal/modules/billing/module.go": moduleSource("billing", test.requires),
			})
			if got := len(ruleViolations(t, root, "R-DOC-001")); got != test.want {
				t.Fatalf("R-DOC-001 violations = %d, want %d", got, test.want)
			}
		})
	}
}

func TestRuleDOC001UnreadableRequiresFailsClosed(t *testing.T) {
	tests := []struct {
		name     string
		requires string
	}{
		{name: "computed return", requires: "return dependencies"},
		{name: "call return", requires: "return readDependencies()"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{
				"README.md":                          readmeTable("| `billing` | invoices | — |"),
				"internal/modules/billing/module.go": moduleSource("billing", test.requires),
			})
			found := ruleViolations(t, root, "R-DOC-001")
			if len(found) != 1 || !messageContains(found, "Requires") {
				t.Fatalf("R-DOC-001 violations = %v, want one fail-closed violation", found)
			}
		})
	}
}

func TestRuleDOC001MissingRequiresFailsClosed(t *testing.T) {
	root := writeTree(t, map[string]string{
		"README.md":                          readmeTable("| `billing` | invoices | — |"),
		"internal/modules/billing/module.go": "package billing\n\n// Module is a fixture module.\ntype Module struct{}\n",
	})
	found := ruleViolations(t, root, "R-DOC-001")
	if len(found) != 1 || !messageContains(found, "Requires") {
		t.Fatalf("R-DOC-001 violations = %v, want one fail-closed violation", found)
	}
}

func TestRuleDOC001RowSetMismatch(t *testing.T) {
	t.Run("extra row", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"README.md":                          readmeTable("| `billing` | invoices | — |", "| `ghost` | nothing | — |"),
			"internal/modules/billing/module.go": moduleSource("billing", "return nil"),
		})
		found := ruleViolations(t, root, "R-DOC-001")
		if len(found) != 1 || !messageContains(found, "ghost") {
			t.Fatalf("R-DOC-001 violations = %v, want one about ghost", found)
		}
	})
	t.Run("missing row", func(t *testing.T) {
		root := writeTree(t, map[string]string{
			"README.md":                          readmeTable("| `billing` | invoices | — |"),
			"internal/modules/billing/module.go": moduleSource("billing", "return nil"),
			"internal/modules/party/module.go":   moduleSource("party", "return nil"),
		})
		found := ruleViolations(t, root, "R-DOC-001")
		if len(found) != 1 || !messageContains(found, "party") {
			t.Fatalf("R-DOC-001 violations = %v, want one about party", found)
		}
	})
}

func TestRuleDOC001MissingReadmeIsIgnored(t *testing.T) {
	root := writeTree(t, map[string]string{"input.go": "package p\n"})
	if got := len(ruleViolations(t, root, "R-DOC-001")); got != 0 {
		t.Fatalf("R-DOC-001 violations = %d, want 0", got)
	}
}

// rulesDocument renders docs/rules.md for every implemented rule.
func rulesDocument(rows ...string) string {
	var builder strings.Builder
	builder.WriteString("# Fixture rules\n\n| ID | Rule | Enforced by |\n| --- | --- | --- |\n")
	for _, rule := range Registry {
		builder.WriteString("| " + rule + " | Fixture rule. | check-rules |\n")
	}
	for _, row := range rows {
		builder.WriteString(row + "\n")
	}
	return builder.String()
}

func TestRuleDOC002RegistryDocument(t *testing.T) {
	t.Run("matching registry", func(t *testing.T) {
		root := writeTree(t, map[string]string{"docs/rules.md": rulesDocument()})
		if got := len(ruleViolations(t, root, "R-DOC-002")); got != 0 {
			t.Fatalf("R-DOC-002 violations = %d, want 0", got)
		}
	})
	t.Run("documented but not implemented", func(t *testing.T) {
		root := writeTree(t, map[string]string{"docs/rules.md": rulesDocument("| R-GO-999 | Imaginary. | check-rules |")})
		found := ruleViolations(t, root, "R-DOC-002")
		if len(found) != 1 || !messageContains(found, "R-GO-999") {
			t.Fatalf("R-DOC-002 violations = %v, want one about R-GO-999", found)
		}
	})
	t.Run("invalid enforcement token", func(t *testing.T) {
		var builder strings.Builder
		builder.WriteString("# Fixture rules\n\n| ID | Rule | Enforced by |\n| --- | --- | --- |\n")
		for index, rule := range Registry {
			token := "check-rules"
			if index == 0 {
				token = "manual"
			}
			builder.WriteString("| " + rule + " | Fixture rule. | " + token + " |\n")
		}
		root := writeTree(t, map[string]string{"docs/rules.md": builder.String()})
		found := ruleViolations(t, root, "R-DOC-002")
		if len(found) != 2 {
			t.Fatalf("R-DOC-002 violations = %d, want 2: %v", len(found), found)
		}
		if !messageContains(found, "manual") || !messageContains(found, Registry[0]) {
			t.Fatalf("R-DOC-002 violations = %v, want token and missing-row reports", found)
		}
	})
	t.Run("missing document", func(t *testing.T) {
		root := writeTree(t, map[string]string{"input.go": "package p\n"})
		found := ruleViolations(t, root, "R-DOC-002")
		if len(found) != 1 || found[0].Path != "docs/rules.md" || found[0].Line != 1 {
			t.Fatalf("R-DOC-002 violations = %v, want one at docs/rules.md:1", found)
		}
	})
}

func TestRepositoryTreeIsClean(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skipf("repository root not found: %v", err)
	}
	violations, err := Scan(root)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for _, violation := range violations {
		t.Errorf("%s:%d: %s %s", violation.Path, violation.Line, violation.Rule, violation.Message)
	}
}
