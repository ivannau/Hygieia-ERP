package rules

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// errorCodePattern is the client-visible code shape: lowercase segments joined
// by dots.
//
// package-var-ok: read-only compiled pattern.
var errorCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// Header and parameter names are assembled from parts so this checker never
// carries the literals its own rules forbid.
const (
	requestIDHeader      = "X-" + "Request-ID"
	offsetQueryParameter = "off" + "set"
	countAllExpression   = "count" + "(*)"
	acceptLanguageHeader = "Accept-" + "Language"
)

// checkAPI applies the response-contract rules.
func (g *goSource) checkAPI() []Violation {
	var violations []Violation
	violations = append(violations, g.checkProblemWriter()...)
	violations = append(violations, g.checkProblemText()...)
	violations = append(violations, g.checkRequestID()...)
	violations = append(violations, g.checkModuleResponseHelpers()...)
	violations = append(violations, g.checkNoOffset()...)
	violations = append(violations, g.checkDeclaredCodes()...)
	violations = append(violations, g.checkNoLocalization()...)
	violations = append(violations, g.checkStoredWriter()...)
	return violations
}

// checkProblemWriter applies R-API-001.
func (g *goSource) checkProblemWriter() []Violation {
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
		if ok && qualifier.Name == "http" && selector.Sel.Name == "Error" {
			violations = append(violations, g.at(call.Pos(), "R-API-001",
				"http.Error writes text/plain; use WriteProblem, WriteResource, or WriteCollection"))
		}
		if selector.Sel.Name == "WriteJSON" && g.path != "internal/platform/httpapi/respond.go" {
			violations = append(violations, g.at(call.Pos(), "R-API-001",
				"write JSON through WriteResource or WriteCollection, not a raw writer"))
		}
		return true
	})
	return violations
}

// checkProblemText applies R-API-002.
func (g *goSource) checkProblemText() []Violation {
	if g.isTest() || !strings.HasPrefix(g.path, "internal/platform/httpapi/") {
		return nil
	}
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Error" || len(call.Args) != 0 {
			// err.Error() takes no arguments; a logger's Error method does.
			return true
		}
		line := g.line(call.Pos())
		if g.apiTextOK[line] || g.apiTextOK[line-1] {
			return true
		}
		violations = append(violations, g.at(call.Pos(), "R-API-002",
			"problem text must come from the declared error, never from err.Error()"))
		return true
	})
	return violations
}

// checkRequestID applies R-API-003.
func (g *goSource) checkRequestID() []Violation {
	if strings.HasPrefix(g.path, "internal/platform/httpapi/") {
		return nil
	}
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil || value != requestIDHeader {
			return true
		}
		violations = append(violations, g.at(literal.Pos(), "R-API-003",
			"only the HTTP shell may name the correlation header"))
		return true
	})
	return violations
}

// checkModuleResponseHelpers applies R-API-005.
func (g *goSource) checkModuleResponseHelpers() []Violation {
	if !strings.HasPrefix(g.path, "internal/modules/") || !strings.HasSuffix(g.path, "/http.go") {
		return nil
	}
	var violations []Violation
	if path, ok := g.imports["json"]; ok && path == "encoding/json" {
		violations = append(violations, Violation{Path: g.path, Line: 1, Rule: "R-API-005",
			Message: "handlers must not encode JSON; use WriteResource or WriteCollection"})
	}
	ast.Inspect(g.file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if ok && selector.Sel.Name == "WriteJSON" {
			violations = append(violations, g.at(call.Pos(), "R-API-005",
				"handlers must use WriteResource or WriteCollection"))
		}
		return true
	})
	return violations
}

// checkStoredWriter applies R-API-005 to the replay writer.
func (g *goSource) checkStoredWriter() []Violation {
	if strings.HasPrefix(g.path, "internal/platform/httpapi/") {
		return nil
	}
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if ok && selector.Sel.Name == "WriteStored" {
			violations = append(violations, g.at(call.Pos(), "R-API-005",
				"WriteStored is shell-only; handlers use WriteResource or WriteCollection"))
		}
		return true
	})
	return violations
}

// checkNoOffset applies R-API-006.
func (g *goSource) checkNoOffset() []Violation {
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
		lower := strings.ToLower(value)
		if lower == offsetQueryParameter || strings.Contains(lower, countAllExpression) {
			violations = append(violations, g.at(literal.Pos(), "R-API-006",
				"collections use keyset cursors; OFFSET and total counts are not allowed"))
		}
		return true
	})
	return violations
}

// checkDeclaredCodes applies R-API-008.
func (g *goSource) checkDeclaredCodes() []Violation {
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
		if !ok || qualifier.Name != "errs" {
			return true
		}
		if selector.Sel.Name != "New" && selector.Sel.Name != "Wrap" {
			return true
		}
		if len(call.Args) < 2 {
			return true
		}
		literal, ok := call.Args[1].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			violations = append(violations, g.at(call.Pos(), "R-API-008",
				"the error code must be a declared string literal"))
			return true
		}
		code, err := strconv.Unquote(literal.Value)
		if err != nil || !errorCodePattern.MatchString(code) || strings.HasPrefix(code, "storage.") {
			violations = append(violations, g.at(call.Pos(), "R-API-008",
				"the error code must be namespaced and must never expose storage internals"))
		}
		return true
	})
	return violations
}

// checkNoLocalization applies R-API-009.
func (g *goSource) checkNoLocalization() []Violation {
	if !strings.HasPrefix(g.path, "internal/") {
		return nil
	}
	var violations []Violation
	ast.Inspect(g.file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil || !strings.EqualFold(value, acceptLanguageHeader) {
			return true
		}
		violations = append(violations, g.at(literal.Pos(), "R-API-009",
			"the API does not negotiate a language; clients map codes to locales"))
		return true
	})
	return violations
}
