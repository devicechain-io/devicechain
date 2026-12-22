// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

import (
	"go/ast"
	"go/token"
	"path"
	"regexp"
)

// Last appended migration IDs in v1.18.0, by service. Migrations sort by
// ID, not by Go filename. Check new services and ID-less helper files too.
var lastReleasedMigration = map[string]string{
	"ai-inference":            "20261210120000",
	"automation":              "20261205210000",
	"command-delivery":        "20270312120000",
	"dashboard-management":    "20261206000100",
	"device-management":       "20270315120000",
	"device-state":            "20270320120000",
	"event-management":        "20270310120000",
	"event-processing":        "20261201000000",
	"notification-management": "20270313120000",
	"outbound-connectors":     "20270311000000",
	"update-management":       "20261128000100",
	"user-management":         "20270314120000",
}

var migrationID = regexp.MustCompile(`^20[0-9]{12}$`)

// manualLock finds a table lock with or without the optional word TABLE, and a
// lock_timeout set by hand. Without TABLE it needs the lock mode or the start of a statement,
// because "lock" is also an ordinary word and a column name.
var manualLock = regexp.MustCompile(`(?i)\block\s+table\b` +
	`|\block\s+` + lockedNames + `\s+in\s+(?:access|row|share|exclusive)\b[a-z\s]*\bmode\b` +
	`|(?:^|;)\s*lock\s+` + lockedNames + `\s*(?:\bnowait\s*)?(?:;|$)` +
	`|set\s+(?:(?:local|session)\s+)?"?lock_timeout\b|set_config\s*\(\s*'lock_timeout'`)

const (
	lockedName  = `(?:only\s+)?(?:"[^"]+"|[\w.%])+(?:\s*\*)?`
	lockedNames = lockedName + `(?:\s*,\s*` + lockedName + `)*`
)

// sqlMessage is text that a PL/pgSQL RAISE shows to an operator.
var sqlMessage = regexp.MustCompile(`(?i)(?:\braise\s+(?:exception|warning|notice|info|log|debug)\s+|\b(?:message|detail|hint)\s*=\s*)'(?:[^']|'')*'`)

// messageCall reports whether a call only words an error or a log line. Its strings
// are never run as SQL.
func messageCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if x, ok := sel.X.(*ast.Ident); ok && (x.Name == "errors" && sel.Sel.Name == "New" || x.Name == "fmt" && sel.Sel.Name == "Errorf") {
		return true
	}
	return sel.Sel.Name == "Msg" || sel.Sel.Name == "Msgf"
}

// Read string expressions wherever declared, including DDL slices and
// constants passed through helpers. Runtime-generated SQL still needs review.
func (s *siteScanner) migrationLocks(fset *token.FileSet, file *ast.File, rel string, res *Result) []Finding {
	var id string
	ast.Inspect(file, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if v, ok := unquote(lit.Value); ok && migrationID.MatchString(v) {
				id = max(id, v)
			}
		}
		return true
	})
	if id != "" && id <= lastReleasedMigration[path.Base(path.Dir(path.Dir(rel)))] {
		return nil
	}
	var out []Finding
	for _, decl := range file.Decls {
		fn := declName(decl)
		var visit func(ast.Node) bool
		visit = func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if messageCall(x) {
					// Only its own words. A call among the arguments can still run SQL.
					for _, arg := range x.Args {
						if inner, ok := arg.(*ast.CallExpr); ok {
							ast.Inspect(inner, visit)
						}
					}
					return false
				}
				return true
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
			case *ast.BinaryExpr:
				if x.Op != token.ADD {
					return true
				}
			default:
				return true
			}
			var sql sqlText
			// Count a constant at its definition, not again at each use.
			s.resolve(n.(ast.Expr), &pkgFacts{}, 0, &sql)
			for _, match := range manualLock.FindAllString(sqlMessage.ReplaceAllString(sql.String(), "''"), -1) {
				if !absorbSite(s.allow, rel, fn, res) {
					out = append(out, Finding{fset.Position(n.Pos()), "use rdb.AlterBusyTable or rdb.AlterBusyTables for migration locks in " + fn, match})
				}
			}
			return false
		}
		ast.Inspect(decl, visit)
	}
	return out
}
