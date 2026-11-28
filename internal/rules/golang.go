package rules

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
)

const panicJustification = "panic-ok:"

// package-var-ok: read-only lookup table.
var bannedCommentMarkers = []string{"TODO", "FIXME", "XXX", "HACK", "nolint"}

// package-var-ok: read-only lookup table.
var bannedImports = []string{"unsafe", "math/rand", "log", "io/ioutil"}

// goSource is one parsed Go file plus the lookups the rules need.
type goSource struct {
	path        string
	packageName string
	fset        *token.FileSet
	file        *ast.File
	imports     map[string]string
	panicOK     map[int]bool
	ignoreOK    map[int]bool
	apiTextOK   map[int]bool
}

// scanGoFile parses and checks one Go file.
func scanGoFile(path, display string) ([]Violation, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, display, source, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	parsed := &goSource{
		path:        display,
		packageName: file.Name.Name,
		fset:        fset,
		file:        file,
	}
	parsed.index()
	return parsed.check(), nil
}

// index builds the import and panic-justification lookups.
func (g *goSource) index() {
	g.imports = make(map[string]string, len(g.file.Imports))
	for _, spec := range g.file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := importPath
		if slash := strings.LastIndex(name, "/"); slash >= 0 {
			name = name[slash+1:]
		}
		if spec.Name != nil {
			name = spec.Name.Name
		}
		g.imports[name] = importPath
	}
	g.panicOK = make(map[int]bool)
	g.ignoreOK = make(map[int]bool)
	g.apiTextOK = make(map[int]bool)
	for _, group := range g.file.Comments {
		for _, comment := range group.List {
			if strings.Contains(comment.Text, panicJustification) {
				for line := g.line(comment.Pos()); line <= g.line(comment.End()); line++ {
					g.panicOK[line] = true
				}
			}
			if strings.Contains(comment.Text, ignoreJustification) {
				for line := g.line(comment.Pos()); line <= g.line(comment.End()); line++ {
					g.ignoreOK[line] = true
				}
			}
			if strings.Contains(comment.Text, "api-text-ok:") {
				for line := g.line(comment.Pos()); line <= g.line(comment.End()); line++ {
					g.apiTextOK[line] = true
				}
			}
		}
	}
}

// check applies every Go rule to the file.
func (g *goSource) check() []Violation {
	var violations []Violation
	violations = append(violations, g.checkComments()...)
	ast.Inspect(g.file, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.ImportSpec:
			violations = append(violations, g.checkImport(typed)...)
		case *ast.FuncDecl:
			violations = append(violations, g.checkFunc(typed)...)
		case *ast.GenDecl:
			violations = append(violations, g.checkTypeDecl(typed)...)
		case *ast.StructType:
			violations = append(violations, g.checkStruct(typed)...)
		case *ast.InterfaceType:
			violations = append(violations, g.checkInterface(typed)...)
		case *ast.CallExpr:
			violations = append(violations, g.checkCall(typed)...)
		case *ast.BasicLit:
			violations = append(violations, g.checkLiteral(typed)...)
		case *ast.Ident:
			violations = append(violations, g.checkIdent(typed)...)
		}
		return true
	})
	violations = append(violations, g.checkStrict()...)
	return violations
}

// line returns the one-based source line of pos.
func (g *goSource) line(pos token.Pos) int {
	return g.fset.Position(pos).Line
}

// at builds a violation for pos.
func (g *goSource) at(pos token.Pos, rule, message string) Violation {
	return Violation{Path: g.path, Line: g.line(pos), Rule: rule, Message: message}
}

// isTest reports whether the file is a test file.
func (g *goSource) isTest() bool {
	return strings.HasSuffix(g.path, "_test.go")
}

// checkImport applies R-GO-011.
func (g *goSource) checkImport(spec *ast.ImportSpec) []Violation {
	importPath, err := strconv.Unquote(spec.Path.Value)
	if err != nil {
		return nil
	}
	for _, banned := range bannedImports {
		if importPath == banned {
			return []Violation{g.at(spec.Pos(), "R-GO-011", "import "+strconv.Quote(importPath)+" is not allowed")}
		}
	}
	return nil
}

// checkFunc applies R-GO-001 and R-GO-008 to a function or method.
func (g *goSource) checkFunc(decl *ast.FuncDecl) []Violation {
	var violations []Violation
	if decl.Recv == nil && decl.Name.Name == "init" {
		violations = append(violations, g.at(decl.Pos(), "R-GO-001", "init functions are not allowed; wire explicitly from the composition root"))
	}
	if g.isTest() || !ast.IsExported(decl.Name.Name) || decl.Doc != nil {
		return violations
	}
	kind := "function"
	if decl.Recv != nil {
		kind = "method"
	}
	return append(violations, g.at(decl.Pos(), "R-GO-008", "exported "+kind+" "+decl.Name.Name+" has no doc comment"))
}

// checkTypeDecl applies R-GO-008 to type declarations.
func (g *goSource) checkTypeDecl(decl *ast.GenDecl) []Violation {
	if decl.Tok != token.TYPE || g.isTest() {
		return nil
	}
	var violations []Violation
	for _, spec := range decl.Specs {
		typeSpec, ok := spec.(*ast.TypeSpec)
		if !ok || !ast.IsExported(typeSpec.Name.Name) {
			continue
		}
		if typeSpec.Doc != nil || (len(decl.Specs) == 1 && decl.Doc != nil) {
			continue
		}
		violations = append(violations, g.at(typeSpec.Pos(), "R-GO-008", "exported type "+typeSpec.Name.Name+" has no doc comment"))
	}
	return violations
}

// checkStruct applies R-GO-012.
func (g *goSource) checkStruct(structType *ast.StructType) []Violation {
	if structType.Fields == nil {
		return nil
	}
	var violations []Violation
	for _, field := range structType.Fields.List {
		selector, ok := field.Type.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		pkg, ok := selector.X.(*ast.Ident)
		if !ok || selector.Sel.Name != "Context" || g.imports[pkg.Name] != "context" {
			continue
		}
		violations = append(violations, g.at(field.Pos(), "R-GO-012", "context.Context must be passed as an argument, never stored in a struct field"))
	}
	return violations
}

// checkInterface applies R-GO-007 to interface types in contracts.
func (g *goSource) checkInterface(iface *ast.InterfaceType) []Violation {
	if g.packageName != "contracts" || iface.Methods == nil || len(iface.Methods.List) > 0 {
		return nil
	}
	return []Violation{g.at(iface.Pos(), "R-GO-007", "contracts must not use interface{}; declare a named interface or a concrete type")}
}

// checkCall applies the call-shaped rules.
func (g *goSource) checkCall(call *ast.CallExpr) []Violation {
	if identifier, ok := call.Fun.(*ast.Ident); ok {
		if identifier.Name != "panic" {
			return nil
		}
		line := g.line(call.Pos())
		if g.panicOK[line] || g.panicOK[line-1] {
			return nil
		}
		return []Violation{g.at(call.Pos(), "R-GO-002", "call to panic needs a "+panicJustification+" comment on the same line or the line above")}
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	pkg, ok := selector.X.(*ast.Ident)
	if !ok {
		return nil
	}
	switch g.imports[pkg.Name] {
	case "fmt":
		if selector.Sel.Name == "Print" || selector.Sel.Name == "Printf" || selector.Sel.Name == "Println" {
			if underPath(g.path, "internal") {
				return []Violation{g.at(call.Pos(), "R-GO-003", "fmt.Print* is not allowed under internal/; use the injected logger")}
			}
		}
	case "os":
		if selector.Sel.Name == "Getenv" || selector.Sel.Name == "LookupEnv" {
			if !underPath(g.path, "internal/kernel/config") {
				return []Violation{g.at(call.Pos(), "R-GO-004", "os.Getenv and os.LookupEnv are only allowed in internal/kernel/config")}
			}
		}
	case "time":
		if g.isTest() && selector.Sel.Name == "Sleep" {
			return []Violation{g.at(call.Pos(), "R-TEST-001", "tests must not sleep or make real network calls")}
		}
		if (selector.Sel.Name == "Now" || selector.Sel.Name == "Since") && wallClockForbidden(g.path) {
			return []Violation{g.at(call.Pos(), "R-GO-005", "domain code must not read the wall clock; inject internal/kernel/clock")}
		}
	case "net/http":
		if g.isTest() && (selector.Sel.Name == "Get" || selector.Sel.Name == "Post") {
			return []Violation{g.at(call.Pos(), "R-TEST-001", "tests must not sleep or make real network calls")}
		}
	case "net":
		if g.isTest() && (selector.Sel.Name == "Dial" || selector.Sel.Name == "DialTimeout") {
			return []Violation{g.at(call.Pos(), "R-TEST-001", "tests must not sleep or make real network calls")}
		}
	}
	return nil
}

// checkLiteral applies the SQL string rules.
func (g *goSource) checkLiteral(literal *ast.BasicLit) []Violation {
	if literal.Kind != token.STRING {
		return nil
	}
	content, err := strconv.Unquote(literal.Value)
	if err != nil {
		return nil
	}
	return checkSQLString(g.path, g.line(literal.Pos()), content)
}

// checkIdent applies the type-identifier rules.
func (g *goSource) checkIdent(identifier *ast.Ident) []Violation {
	switch identifier.Name {
	case "float32", "float64":
		if underPath(g.path, "internal/kit/money") || underPath(g.path, "internal/modules") {
			return []Violation{g.at(identifier.Pos(), "R-GO-006", "floating-point money is not allowed; use integer minor units")}
		}
	case "any":
		if g.packageName == "contracts" {
			return []Violation{g.at(identifier.Pos(), "R-GO-007", "contracts must not use any; declare a named interface or a concrete type")}
		}
	}
	return nil
}

// checkComments applies R-GO-009.
func (g *goSource) checkComments() []Violation {
	var violations []Violation
	for _, group := range g.file.Comments {
		for _, comment := range group.List {
			marker, index, found := bannedMarker(comment.Text)
			if !found {
				continue
			}
			line := g.line(comment.Pos()) + strings.Count(comment.Text[:index], "\n")
			violations = append(violations, Violation{
				Path:    g.path,
				Line:    line,
				Rule:    "R-GO-009",
				Message: "comment contains the banned marker " + strconv.Quote(marker),
			})
		}
	}
	return violations
}

// bannedMarker returns the earliest banned marker in text.
func bannedMarker(text string) (string, int, bool) {
	bestIndex := -1
	bestMarker := ""
	for _, marker := range bannedCommentMarkers {
		index := strings.Index(text, marker)
		if index < 0 {
			continue
		}
		if bestIndex < 0 || index < bestIndex {
			bestIndex, bestMarker = index, marker
		}
	}
	return bestMarker, bestIndex, bestIndex >= 0
}

// wallClockForbidden reports whether path may not call time.Now or time.Since.
// The kernel clock and identifier packages legitimately read the wall clock,
// and the HTTP shell records request timing rather than a domain decision.
func wallClockForbidden(path string) bool {
	switch {
	case underPath(path, "internal/modules"), underPath(path, "internal/kit"):
		return true
	case underPath(path, "internal/kernel"):
		return !underPath(path, "internal/kernel/clock") && !underPath(path, "internal/kernel/ids")
	default:
		return false
	}
}
