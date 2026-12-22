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
var manualLock = regexp.MustCompile(`(?i)\b(?:lock\s+table\b|set\s+(?:(?:local|session)\s+)?"?lock_timeout\b|set_config\s*\(\s*'lock_timeout')`)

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
		ast.Inspect(decl, func(n ast.Node) bool {
			switch x := n.(type) {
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
			for _, match := range manualLock.FindAllString(sql.String(), -1) {
				if !absorbSite(s.allow, rel, fn, res) {
					out = append(out, Finding{fset.Position(n.Pos()), "use rdb.AlterBusyTable or rdb.AlterBusyTables for migration locks in " + fn, match})
				}
			}
			return false
		})
	}
	return out
}
