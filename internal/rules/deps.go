package rules

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// dependency is one module path together with the line that names it.
type dependency struct {
	module string
	line   int
}

// checkDependencies verifies go.mod requires against tools/deps.allow.
func checkDependencies(root string) ([]Violation, error) {
	required, err := readRequiredModules(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, err
	}
	allowed, err := readAllowedModules(filepath.Join(root, "tools", "deps.allow"))
	if err != nil {
		return nil, err
	}

	allowedSet := make(map[string]bool, len(allowed))
	for _, entry := range allowed {
		allowedSet[entry.module] = true
	}
	requiredSet := make(map[string]bool, len(required))
	var violations []Violation
	for _, entry := range required {
		requiredSet[entry.module] = true
		if allowedSet[entry.module] {
			continue
		}
		violations = append(violations, Violation{
			Path:    "go.mod",
			Line:    entry.line,
			Rule:    "R-GO-010",
			Message: "module " + strconv.Quote(entry.module) + " is required but not listed in tools/deps.allow",
		})
	}
	for _, entry := range allowed {
		if requiredSet[entry.module] {
			continue
		}
		violations = append(violations, Violation{
			Path:    "tools/deps.allow",
			Line:    entry.line,
			Rule:    "R-GO-010",
			Message: "module " + strconv.Quote(entry.module) + " is allowlisted but not required by go.mod",
		})
	}
	return violations, nil
}

// readRequiredModules reads the require directives of a go.mod file.
func readRequiredModules(path string) ([]dependency, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var required []dependency
	inBlock := false
	for index, raw := range strings.Split(string(content), "\n") {
		line := raw
		if comment := strings.Index(line, "//"); comment >= 0 {
			line = line[:comment]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if inBlock {
			if fields[0] == ")" {
				inBlock = false
				continue
			}
			required = append(required, dependency{module: fields[0], line: index + 1})
			continue
		}
		if fields[0] != "require" || len(fields) < 2 {
			continue
		}
		if fields[1] == "(" {
			inBlock = true
			continue
		}
		required = append(required, dependency{module: fields[1], line: index + 1})
	}
	return required, nil
}

// readAllowedModules reads the allowlisted module paths of tools/deps.allow.
func readAllowedModules(path string) ([]dependency, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var allowed []dependency
	for index, raw := range strings.Split(string(content), "\n") {
		line := raw
		if comment := strings.Index(line, "#"); comment >= 0 {
			line = line[:comment]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		allowed = append(allowed, dependency{module: fields[0], line: index + 1})
	}
	return allowed, nil
}
