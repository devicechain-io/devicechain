// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

import (
	"go/parser"
	"go/token"
	"testing"
)

func TestBareTableAllowanceDoesNotCoverAnotherFunction(t *testing.T) {
	const path = "backend/core/controljournal/journal.go"
	src := `package controljournal
func (j *Journal) LegacyDispatchCommandLocators(db DB) { db.Table("control_admission_journal AS j") }
func (j *Journal) readWithoutTenant(db DB) { db.Table("control_admission_journal").Scan(&[]struct{ Device string }{}) }
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	res := Result{Allowed: map[string]int{}}
	findings := scanBareTable(fset, file, path, &res)
	if len(findings) != 1 || findings[0].Pos.Line != 3 {
		t.Fatalf("want only the unapproved call on line 3, got %v", findings)
	}
	if stale := siteStale(bareTableAllowList, res); len(stale) != 0 {
		t.Fatalf("want the single approved call to match, got %v", stale)
	}
}
