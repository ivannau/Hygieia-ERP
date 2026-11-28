package rules

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const checkRulesEnforcement = "check-rules"

// package-var-ok: read-only lookup table.
var enforcementTokens = []string{"archtest", "registry", "migrate", checkRulesEnforcement, "go-test", "review"}

// markdownRow is one data row of a Markdown table.
type markdownRow struct {
	line  int
	cells []string
}

// checkReadme verifies the README module table against internal/modules.
func checkReadme(root string) ([]Violation, error) {
	content, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "internal", "modules"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	present := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			present[entry.Name()] = true
		}
	}

	var violations []Violation
	documented := make(map[string]bool, len(present))
	headerLine := 0
	for _, row := range markdownRows(string(content)) {
		if len(row.cells) == 0 {
			continue
		}
		name, ok := backtickedName(row.cells[0])
		if !ok {
			continue
		}
		if headerLine == 0 {
			headerLine = row.line
		}
		if !present[name] {
			violations = append(violations, Violation{
				Path:    "README.md",
				Line:    row.line,
				Rule:    "R-DOC-001",
				Message: "module " + strconv.Quote(name) + " has no directory under internal/modules",
			})
			continue
		}
		documented[name] = true
		documentedDependencies, err := parseDependenciesCell(row)
		if err != nil {
			violations = append(violations, Violation{
				Path:    "README.md",
				Line:    row.line,
				Rule:    "R-DOC-001",
				Message: "module " + strconv.Quote(name) + " " + err.Error(),
			})
			continue
		}
		declaredDependencies, err := moduleRequires(root, name)
		if err != nil {
			violations = append(violations, Violation{
				Path:    "README.md",
				Line:    row.line,
				Rule:    "R-DOC-001",
				Message: "module " + strconv.Quote(name) + " dependencies cannot be read: " + err.Error(),
			})
			continue
		}
		if sameModuleSet(documentedDependencies, declaredDependencies) {
			continue
		}
		violations = append(violations, Violation{
			Path: "README.md",
			Line: row.line,
			Rule: "R-DOC-001",
			Message: "module " + strconv.Quote(name) +
				" documents dependencies " + quoteList(documentedDependencies) +
				" but Requires returns " + quoteList(declaredDependencies),
		})
	}
	if headerLine == 0 {
		headerLine = 1
	}
	names := make([]string, 0, len(present))
	for name := range present {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if documented[name] {
			continue
		}
		violations = append(violations, Violation{
			Path:    "README.md",
			Line:    headerLine,
			Rule:    "R-DOC-001",
			Message: "module " + strconv.Quote(name) + " has no row in the README module table",
		})
	}
	return violations, nil
}

// parseDependenciesCell reads the Depends on cell of a module-table row.
func parseDependenciesCell(row markdownRow) ([]string, error) {
	if len(row.cells) < 3 {
		return nil, errors.New("has no dependencies column in the README module table")
	}
	cell := strings.TrimSpace(row.cells[2])
	if cell == "" || cell == "—" || cell == "–" || cell == "-" {
		return nil, nil
	}
	parts := strings.Split(cell, ",")
	dependencies := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(strings.Trim(strings.TrimSpace(part), "`"))
		if name == "" {
			return nil, errors.New("has an empty dependencies entry in the README module table")
		}
		dependencies = append(dependencies, name)
	}
	return dependencies, nil
}

// moduleRequires reads the Requires method of a module from its source.
func moduleRequires(root, name string) ([]string, error) {
	relative := filepath.ToSlash(filepath.Join("internal", "modules", name, "module.go"))
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
	if err != nil {
		return nil, errors.New(relative + " cannot be read")
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relative, content, 0)
	if err != nil {
		return nil, errors.New(relative + " cannot be parsed")
	}
	for _, declaration := range file.Decls {
		method, ok := declaration.(*ast.FuncDecl)
		if !ok || method.Recv == nil || method.Name.Name != "Requires" {
			continue
		}
		required, err := requiresFromBody(method.Body)
		if err != nil {
			return nil, errors.New(relative + ": " + err.Error())
		}
		return required, nil
	}
	return nil, errors.New(relative + " has no Requires method")
}

// requiresFromBody reads the module identifiers from a Requires body.
func requiresFromBody(body *ast.BlockStmt) ([]string, error) {
	const literalShape = "Requires must return nil or a []string literal"
	if body == nil || len(body.List) != 1 {
		return nil, errors.New(literalShape)
	}
	returnStatement, ok := body.List[0].(*ast.ReturnStmt)
	if !ok || len(returnStatement.Results) != 1 {
		return nil, errors.New(literalShape)
	}
	expression := returnStatement.Results[0]
	if identifier, ok := expression.(*ast.Ident); ok && identifier.Name == "nil" {
		return nil, nil
	}
	composite, ok := expression.(*ast.CompositeLit)
	if !ok {
		return nil, errors.New(literalShape)
	}
	array, ok := composite.Type.(*ast.ArrayType)
	if !ok || array.Len != nil {
		return nil, errors.New(literalShape)
	}
	element, ok := array.Elt.(*ast.Ident)
	if !ok || element.Name != "string" {
		return nil, errors.New(literalShape)
	}
	required := make([]string, 0, len(composite.Elts))
	for _, expression := range composite.Elts {
		literal, ok := expression.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return nil, errors.New(literalShape + " of string constants")
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil {
			return nil, errors.New(literalShape)
		}
		required = append(required, value)
	}
	return required, nil
}

// sameModuleSet reports whether two module lists name the same set.
func sameModuleSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := make(map[string]int, len(left))
	for _, name := range left {
		counts[name]++
	}
	for _, name := range right {
		counts[name]--
		if counts[name] < 0 {
			return false
		}
	}
	return true
}

// quoteList renders module names deterministically for a message.
func quoteList(names []string) string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	quoted := make([]string, 0, len(sorted))
	for _, name := range sorted {
		quoted = append(quoted, strconv.Quote(name))
	}
	if len(quoted) == 0 {
		return "none"
	}
	return strings.Join(quoted, ", ")
}

// checkRulesDocument verifies docs/rules.md against the rule registry.
func checkRulesDocument(root string) ([]Violation, error) {
	content, err := os.ReadFile(filepath.Join(root, "docs", "rules.md"))
	if err != nil {
		if os.IsNotExist(err) {
			return []Violation{{
				Path:    "docs/rules.md",
				Line:    1,
				Rule:    "R-DOC-002",
				Message: "docs/rules.md is missing",
			}}, nil
		}
		return nil, err
	}
	var violations []Violation
	documented := make(map[string]bool)
	for _, row := range markdownRows(string(content)) {
		if len(row.cells) < 3 {
			continue
		}
		identifier := trimCode(row.cells[0])
		enforcement := row.cells[2]
		if !validEnforcement(enforcement) {
			violations = append(violations, Violation{
				Path: "docs/rules.md",
				Line: row.line,
				Rule: "R-DOC-002",
				Message: "enforcement " + strconv.Quote(enforcement) + " must be one of " +
					strings.Join(enforcementTokens, ", "),
			})
		}
		if enforcement != checkRulesEnforcement || identifier == "" {
			continue
		}
		documented[identifier] = true
		if !registryHas(identifier) {
			violations = append(violations, Violation{
				Path:    "docs/rules.md",
				Line:    row.line,
				Rule:    "R-DOC-002",
				Message: "rule " + identifier + " is documented as " + checkRulesEnforcement + " but not implemented",
			})
		}
	}
	for _, rule := range Registry {
		if documented[rule] {
			continue
		}
		violations = append(violations, Violation{
			Path:    "docs/rules.md",
			Line:    1,
			Rule:    "R-DOC-002",
			Message: "rule " + rule + " is implemented but has no " + checkRulesEnforcement + " row",
		})
	}
	return violations, nil
}

// validEnforcement reports whether token is a recognised enforcement kind.
func validEnforcement(token string) bool {
	for _, allowed := range enforcementTokens {
		if token == allowed {
			return true
		}
	}
	return false
}

// markdownRows returns the data rows of every Markdown table in content.
func markdownRows(content string) []markdownRow {
	lines := strings.Split(content, "\n")
	var rows []markdownRow
	for index, raw := range lines {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "|") || isSeparatorRow(line) {
			continue
		}
		if index+1 < len(lines) && isSeparatorRow(strings.TrimSpace(lines[index+1])) {
			continue
		}
		rows = append(rows, markdownRow{line: index + 1, cells: splitRow(line)})
	}
	return rows
}

// isSeparatorRow reports whether a table line is the header separator.
func isSeparatorRow(line string) bool {
	line = strings.TrimSpace(line)
	if !strings.Contains(line, "-") {
		return false
	}
	for _, character := range line {
		switch character {
		case '-', ':', '|', ' ', '\t':
		default:
			return false
		}
	}
	return true
}

// splitRow splits a Markdown table row into trimmed cells.
func splitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	cells := make([]string, 0, len(parts))
	for _, part := range parts {
		cells = append(cells, strings.TrimSpace(part))
	}
	return cells
}

// trimCode removes surrounding backticks from a code cell.
func trimCode(cell string) string {
	cell = strings.TrimSpace(cell)
	if len(cell) >= 2 && strings.HasPrefix(cell, "`") && strings.HasSuffix(cell, "`") {
		return strings.TrimSpace(cell[1 : len(cell)-1])
	}
	return cell
}

// backtickedName reads a backticked module name from a table cell.
func backtickedName(cell string) (string, bool) {
	cell = strings.TrimSpace(cell)
	if len(cell) < 3 || !strings.HasPrefix(cell, "`") || !strings.HasSuffix(cell, "`") {
		return "", false
	}
	name := cell[1 : len(cell)-1]
	if name == "" || strings.ContainsAny(name, "` \t") {
		return "", false
	}
	return name, true
}
