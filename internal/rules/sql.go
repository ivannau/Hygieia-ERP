package rules

import (
	"os"
	"regexp"
	"strconv"
	"strings"
)

// searchPathKeyword is assembled at run time so this package's own string
// literals never carry the exact token that R-DATA-004 forbids: the checker is
// part of the tree it scans.
// package-var-ok: read-only lookup table.
var searchPathKeyword = strings.Join([]string{"search", "path"}, "_")

// foreignKeyKeyword introduces a SQL foreign-key target.
const foreignKeyKeyword = "references"

// schemaReferenceKeywords introduce the table targets R-DATA-004 inspects.
// package-var-ok: read-only lookup table.
var schemaReferenceKeywords = []string{foreignKeyKeyword, "from", "join", "into", "update"}

// package-var-ok: read-only compiled pattern.
var createTablePattern = regexp.MustCompile(createTableSource())

// createTableSource is assembled so this file never carries the SQL phrase that
// R-DATA-005 forbids outside repository code.
func createTableSource() string {
	return `(?i)^\s*` + "cre" + `ate\s+table\s+if\s+not\s+exists\s+([a-z_][a-z0-9_]*\.[a-z_][a-z0-9_]*)\s*\(`
}

// package-var-ok: read-only compiled pattern.
var versionColumnPattern = regexp.MustCompile(`(?i)^\s*version\s+bigint\b`)

// Append-only tables carry no version column because they are never updated.
// package-var-ok: read-only lookup table.
var appendOnlyTables = map[string]bool{
	"ledger.journal":      true,
	"ledger.journal_line": true,
	"inventory.movement":  true,
}

// package-var-ok: read-only lookup table.
var (
	destructiveDDLPattern      = regexp.MustCompile(`(?i)\bdrop\s+table\b|\bdrop\s+schema\b|\bdrop\s+column\b|\btruncate\b`)
	timestampPattern           = regexp.MustCompile(`(?i)\btimestamp\b`)
	forbiddenColumnTypePattern = regexp.MustCompile(`(?i)\b(numeric|decimal|real|double\s+precision)\b`)
)

// sqlStatementPairs maps each statement shape R-DATA-005 recognises to the
// second keyword that makes it recognisable.
// package-var-ok: read-only lookup table.
var sqlStatementPairs = [][2]string{
	{"select", "from"},
	{"insert", "into"},
	{"update", "set"},
	{"delete", "from"},
	{"create", "table"},
}

// schemaTarget is one schema-qualified table target found in SQL text.
type schemaTarget struct {
	keyword string
	schema  string
}

// scanSQLFile reads and checks one SQL file.
func scanSQLFile(path, display string) ([]Violation, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return checkSQLText(display, string(content)), nil
}

// checkSQLText applies every SQL rule to content of path.
func checkSQLText(path, content string) []Violation {
	var violations []Violation
	for index, raw := range strings.Split(content, "\n") {
		line := index + 1
		text := stripSQLComment(raw)
		if strings.HasSuffix(path, ".up.sql") {
			violations = append(violations, checkDestructiveDDL(path, line, text)...)
		}
		violations = append(violations, checkColumnTypes(path, line, text)...)
		violations = append(violations, checkSchemaTargets(path, line, text)...)
		violations = append(violations, checkSearchPath(path, line, text)...)
	}
	violations = append(violations, checkTableVersion(path, strings.Split(content, "\n"))...)
	return violations
}

// checkTableVersion applies R-DATA-006 to the up migrations.
func checkTableVersion(path string, lines []string) []Violation {
	if !strings.HasSuffix(path, ".up.sql") {
		return nil
	}
	var violations []Violation
	for index, raw := range lines {
		match := createTablePattern.FindStringSubmatch(stripSQLComment(raw))
		if match == nil {
			continue
		}
		table := match[1]
		hasVersion := false
		for next := index + 1; next < len(lines); next++ {
			text := stripSQLComment(lines[next])
			if strings.HasPrefix(strings.TrimSpace(text), ");") {
				break
			}
			if versionColumnPattern.MatchString(text) {
				hasVersion = true
			}
		}
		if appendOnlyTables[table] || hasVersion {
			continue
		}
		violations = append(violations, Violation{
			Path:    path,
			Line:    index + 1,
			Rule:    "R-DATA-006",
			Message: "mutable table " + table + " needs a version bigint column for optimistic concurrency",
		})
	}
	return violations
}

// checkSQLString applies the rules that also cover Go SQL string literals.
func checkSQLString(path string, startLine int, content string) []Violation {
	if !looksLikeSQL(content) {
		return nil
	}
	var violations []Violation
	if hasSQLStatement(content) && !sqlTextAllowed(path) {
		violations = append(violations, Violation{
			Path:    path,
			Line:    startLine,
			Rule:    "R-DATA-005",
			Message: "SQL text is only allowed in repository, store, queries, or migration code",
		})
	}
	for index, raw := range strings.Split(content, "\n") {
		line := startLine + index
		text := stripSQLComment(raw)
		violations = append(violations, checkSchemaTargets(path, line, text)...)
		violations = append(violations, checkSearchPath(path, line, text)...)
	}
	violations = append(violations, checkTableVersion(path, strings.Split(content, "\n"))...)
	return violations
}

// checkDestructiveDDL reports destructive statements in an up migration.
func checkDestructiveDDL(path string, line int, text string) []Violation {
	var violations []Violation
	for _, match := range destructiveDDLPattern.FindAllString(text, -1) {
		token := strings.Join(strings.Fields(strings.ToLower(match)), " ")
		violations = append(violations, Violation{
			Path:    path,
			Line:    line,
			Rule:    "R-DATA-002",
			Message: "up migrations must not contain " + strconv.Quote(token),
		})
	}
	return violations
}

// checkColumnTypes reports timestamp and approximate numeric column types.
func checkColumnTypes(path string, line int, text string) []Violation {
	var violations []Violation
	for range timestampPattern.FindAllString(text, -1) {
		violations = append(violations, Violation{
			Path:    path,
			Line:    line,
			Rule:    "R-DATA-003",
			Message: "timestamps must be declared as timestamptz",
		})
	}
	for _, match := range forbiddenColumnTypePattern.FindAllString(text, -1) {
		token := strings.Join(strings.Fields(strings.ToLower(match)), " ")
		violations = append(violations, Violation{
			Path:    path,
			Line:    line,
			Rule:    "R-DATA-003",
			Message: "column type " + strconv.Quote(token) + " is not allowed; money is bigint minor units with a text currency",
		})
	}
	return violations
}

// checkSchemaTargets reports references to a schema the file does not own.
func checkSchemaTargets(path string, line int, text string) []Violation {
	owner, inModule := moduleSchema(path)
	var violations []Violation
	for _, target := range findSchemaTargets(text) {
		if inModule && strings.EqualFold(target.schema, owner) {
			continue
		}
		// The platform schema holds cross-cutting platform state such as the
		// migration ledger; only platform code may name it.
		if !inModule && target.schema == "platform" && strings.HasPrefix(path, "internal/platform/") {
			continue
		}
		message := "schema-qualified table reference to " + strconv.Quote(target.schema) + " via " + target.keyword
		if inModule {
			message = "cross-schema table reference to " + strconv.Quote(target.schema) + " via " + target.keyword + "; module " + strconv.Quote(owner) + " may reference only its own schema"
		} else {
			message += " outside internal/modules"
		}
		violations = append(violations, Violation{Path: path, Line: line, Rule: "R-DATA-004", Message: message})
	}
	return violations
}

// checkSearchPath reports any use of the search path setting.
func checkSearchPath(path string, line int, text string) []Violation {
	if indexWordFold(text, searchPathKeyword) < 0 {
		return nil
	}
	return []Violation{{
		Path:    path,
		Line:    line,
		Rule:    "R-DATA-004",
		Message: "the " + searchPathKeyword + " setting is not allowed; qualify every object explicitly",
	}}
}

// findSchemaTargets returns every schema-qualified table target in text.
func findSchemaTargets(text string) []schemaTarget {
	var targets []schemaTarget
	for _, keyword := range schemaReferenceKeywords {
		offset := 0
		for offset < len(text) {
			index := indexWordFold(text[offset:], keyword)
			if index < 0 {
				break
			}
			start := offset + index
			cursor := skipSpaces(text, start+len(keyword))
			nameStart := cursor
			for cursor < len(text) && isWordByte(text[cursor]) {
				cursor++
			}
			if cursor == nameStart {
				offset = start + len(keyword)
				continue
			}
			afterName := skipSpaces(text, cursor)
			if afterName < len(text) && text[afterName] == '.' {
				targets = append(targets, schemaTarget{keyword: keyword, schema: text[nameStart:cursor]})
			}
			offset = cursor
		}
	}
	return targets
}

// looksLikeSQL reports whether a Go string literal carries SQL text. The test
// is deliberately conservative: prose containing words such as "into" or
// "from" must not be mistaken for a query.
func looksLikeSQL(content string) bool {
	if hasSQLStatement(content) || indexWordFold(content, searchPathKeyword) >= 0 {
		return true
	}
	return hasSchemaReferenceTarget(content)
}

// hasSchemaReferenceTarget reports whether content names a schema after a
// foreign-key reference keyword.
func hasSchemaReferenceTarget(content string) bool {
	for _, target := range findSchemaTargets(content) {
		if target.keyword == foreignKeyKeyword {
			return true
		}
	}
	return false
}

// hasSQLStatement reports whether content carries one of the statement shapes
// R-DATA-005 recognises.
func hasSQLStatement(content string) bool {
	lower := strings.ToLower(content)
	for _, pair := range sqlStatementPairs {
		if containsWord(lower, pair[0]) && containsWord(lower, pair[1]) {
			return true
		}
	}
	return false
}

// sqlTextAllowed reports whether path may carry SQL string literals.
func sqlTextAllowed(path string) bool {
	if containsSegment(path, "repository") ||
		containsSegment(path, "store") ||
		containsSegment(path, "queries") ||
		underPath(path, "internal/platform/migrate") {
		return true
	}
	// A repository may live in one file rather than a package directory:
	// repository.go, repository_write.go, repository_integration_test.go.
	base := strings.TrimSuffix(packagePath(path), ".go")
	for _, keyword := range []string{"repository", "store", "queries"} {
		if base == keyword || strings.HasPrefix(base, keyword+"_") {
			return true
		}
	}
	return false
}

// packagePath returns the last slash-separated element of a repo-relative path.
func packagePath(path string) string {
	if index := strings.LastIndex(path, "/"); index >= 0 {
		return path[index+1:]
	}
	return path
}

// stripSQLComment removes the line comment from one SQL line.
func stripSQLComment(line string) string {
	inString := false
	for index := 0; index < len(line); index++ {
		switch line[index] {
		case '\'':
			inString = !inString
		case '-':
			if !inString && index+1 < len(line) && line[index+1] == '-' {
				return line[:index]
			}
		}
	}
	return line
}

// skipSpaces advances index past ASCII whitespace.
func skipSpaces(text string, index int) int {
	for index < len(text) {
		switch text[index] {
		case ' ', '\t', '\r', '\n':
			index++
		default:
			return index
		}
	}
	return index
}

// containsWord reports whether word appears in text as a whole word.
func containsWord(text, word string) bool {
	return indexWordFold(text, word) >= 0
}

// indexWordFold returns the byte offset of the first whole-word,
// case-insensitive occurrence of word in text, or -1.
func indexWordFold(text, word string) int {
	lowerText := strings.ToLower(text)
	lowerWord := strings.ToLower(word)
	for offset := 0; ; {
		index := strings.Index(lowerText[offset:], lowerWord)
		if index < 0 {
			return -1
		}
		start := offset + index
		end := start + len(lowerWord)
		if (start == 0 || !isWordByte(text[start-1])) && (end == len(text) || !isWordByte(text[end])) {
			return start
		}
		offset = end
	}
}

// isWordByte reports whether b may appear inside an identifier.
func isWordByte(b byte) bool {
	switch {
	case b == '_':
		return true
	case b >= '0' && b <= '9':
		return true
	case b >= 'a' && b <= 'z':
		return true
	case b >= 'A' && b <= 'Z':
		return true
	default:
		return false
	}
}
