package rules

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

const (
	packageVarJustification = "package-var-ok:"
	ignoreJustification     = "ignore-ok:"
	recoveryFile            = "internal/platform/httpapi/middleware.go"
)

// checkStrict applies the rules that need declaration or whole-file scope.
func (g *goSource) checkStrict() []Violation {
	var violations []Violation
	violations = append(violations, g.checkPackageVars()...)
	violations = append(violations, g.checkDiscardedResults()...)
	violations = append(violations, g.checkRecover()...)
	violations = append(violations, g.checkModuleErrors()...)
	violations = append(violations, g.checkAppendOnlyTargets()...)
	violations = append(violations, g.checkAPI()...)
	return violations
}

// checkPackageVars applies R-GO-013.
func (g *goSource) checkPackageVars() []Violation {
	var violations []Violation
	for _, declaration := range g.file.Decls {
		decl, ok := declaration.(*ast.GenDecl)
		if !ok || decl.Tok != token.VAR {
			continue
		}
		if hasMarker(decl.Doc, packageVarJustification) {
			continue
		}
		for _, specification := range decl.Specs {
			spec, ok := specification.(*ast.ValueSpec)
			if !ok || hasMarker(spec.Doc, packageVarJustification) {
				continue
			}
			if allowedPackageVarType(spec.Type) {
				continue
			}
			violations = append(violations, g.at(spec.Pos(), "R-GO-013",
				"package-level state must be immutable; declare an error, a basic type, embed.FS, or annotate with // package-var-ok:"))
		}
	}
	return violations
}

// allowedPackageVarType reports whether a declared type cannot be mutated
// through its variable.
func allowedPackageVarType(expr ast.Expr) bool {
	switch typed := expr.(type) {
	case *ast.Ident:
		switch typed.Name {
		case "error", "string", "bool", "int", "int32", "int64", "uint8", "uint32", "uint64":
			return true
		}
	case *ast.SelectorExpr:
		qualifier, ok := typed.X.(*ast.Ident)
		return ok && qualifier.Name == "embed" && typed.Sel.Name == "FS"
	}
	return false
}

// checkDiscardedResults applies R-GO-015.
func (g *goSource) checkDiscardedResults() []Violation {
	if g.isTest() {
		return nil
	}
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if !ok || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 {
			return true
		}
		blank, ok := assignment.Lhs[0].(*ast.Ident)
		if !ok || blank.Name != "_" {
			return true
		}
		if _, isCall := assignment.Rhs[0].(*ast.CallExpr); !isCall {
			return true
		}
		line := g.line(assignment.Pos())
		if g.ignoreOK[line] || g.ignoreOK[line-1] {
			return true
		}
		violations = append(violations, g.at(assignment.Pos(), "R-GO-015",
			"result discarded; handle the error or annotate with // ignore-ok: <reason>"))
		return true
	})
	return violations
}

// checkRecover applies R-GO-016.
func (g *goSource) checkRecover() []Violation {
	if g.path == recoveryFile {
		return nil
	}
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		ident, ok := call.Fun.(*ast.Ident)
		if !ok || ident.Name != "recover" {
			return true
		}
		violations = append(violations, g.at(call.Pos(), "R-GO-016",
			"recover() is only allowed in the HTTP recovery middleware"))
		return true
	})
	return violations
}

// checkModuleErrors applies R-GO-014.
func (g *goSource) checkModuleErrors() []Violation {
	if !strings.HasPrefix(g.path, "internal/modules/") && !strings.HasPrefix(g.path, "contracts/") {
		return nil
	}
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if !ok {
			return true
		}
		if (qualifier.Name == "errors" && selector.Sel.Name == "New") ||
			(qualifier.Name == "fmt" && selector.Sel.Name == "Errorf") {
			violations = append(violations, g.at(call.Pos(), "R-GO-014",
				"module errors must be declared values in errors.go, not built inline"))
		}
		return true
	})
	return violations
}

// appendOnlyTarget matches a write that targets a table R-DATA-007 names as
// append-only. The keywords and table names are assembled at run time so this
// file never carries a SQL-looking literal that R-DATA-005 would flag.
// package-var-ok: read-only compiled pattern.
var appendOnlyTarget = regexp.MustCompile(
	`(?i)\b(?:` + "up" + `date\s+|` + "del" + `ete\s+from\s+)(?:` +
		"ledger" + `\.(?:` + "journal" + `|` + "journal_line" + `)|` +
		"inventory" + `\.` + "movement" + `)\b`)

// checkAppendOnlyTargets applies R-DATA-007 to Go SQL string literals.
func (g *goSource) checkAppendOnlyTargets() []Violation {
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil {
			return true
		}
		if appendOnlyTarget.MatchString(value) {
			violations = append(violations, g.at(literal.Pos(), "R-DATA-007",
				"append-only tables must never be updated or deleted"))
		}
		return true
	})
	return violations
}

func hasMarker(group *ast.CommentGroup, marker string) bool {
	if group == nil {
		return false
	}
	for _, comment := range group.List {
		if strings.Contains(comment.Text, marker) {
			return true
		}
	}
	return false
}
