// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestControlClaimsMigrationOwnsItsShapes reads the migration's source. A migration that hands
// AutoMigrate a live model is rewritten whenever that model changes, and no schema comparison
// can see it on the day it is written: the two shapes are still identical. So the rule is
// checked where it is broken, in the text: every shape the migration builds is a struct this
// file declares, each field of which is a builtin or one of the few value types named below,
// and the file imports nothing of this service or of the shared library.
func TestControlClaimsMigrationOwnsItsShapes(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "migration_control_claims.go", nil, 0)
	require.NoError(t, err)

	allowedImports := map[string]bool{
		`"database/sql"`: true, `"errors"`: true, `"time"`: true,
		`"github.com/go-gormigrate/gormigrate/v2"`: true, `"gorm.io/datatypes"`: true, `"gorm.io/gorm"`: true,
	}
	for _, imp := range file.Imports {
		require.True(t, allowedImports[imp.Path.Value], "the migration imports %s: its shapes must be its own", imp.Path.Value)
		require.NotContains(t, imp.Path.Value, "devicechain-io")
	}

	allowedFieldTypes := map[string]bool{
		"uint": true, "string": true, "int32": true, "int64": true,
		"time.Time": true, "sql.NullTime": true, "sql.NullString": true, "sql.NullInt64": true, "datatypes.JSON": true,
	}
	local := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts := spec.(*ast.TypeSpec)
			st, ok := ts.Type.(*ast.StructType)
			require.True(t, ok, "%s is not a struct declared here (an alias or a named live type is not a snapshot)", ts.Name.Name)
			require.False(t, ts.Assign.IsValid(), "%s is an alias", ts.Name.Name)
			for _, field := range st.Fields.List {
				require.NotEmpty(t, field.Names, "%s embeds a type: mixins are inlined in a snapshot", ts.Name.Name)
				var name string
				switch ft := field.Type.(type) {
				case *ast.Ident:
					name = ft.Name
				case *ast.SelectorExpr:
					name = ft.X.(*ast.Ident).Name + "." + ft.Sel.Name
				}
				require.True(t, allowedFieldTypes[name], "%s.%s has a type the snapshot does not own", ts.Name.Name, field.Names[0].Name)
			}
			local[ts.Name.Name] = true
		}
	}
	require.Equal(t, map[string]bool{"controlClaimSnapshot": true, "controlClaimHeadSnapshot": true, "controlClaimEventSnapshot": true}, local)

	// Every model handed to the migrator is one of those structs, by composite literal.
	migrated := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "AutoMigrate", "CreateTable", "AddColumn", "HasTable", "HasColumn", "CreateIndex", "Model", "Table", "Exec", "Raw":
		default:
			return true
		}
		require.Equal(t, "AutoMigrate", sel.Sel.Name, "the migration builds its tables from its snapshots and nothing else")
		for _, arg := range call.Args {
			unary, ok := arg.(*ast.UnaryExpr)
			require.True(t, ok, "AutoMigrate is handed something other than &snapshot{}")
			lit, ok := unary.X.(*ast.CompositeLit)
			require.True(t, ok, "AutoMigrate is handed something other than &snapshot{}")
			id, ok := lit.Type.(*ast.Ident)
			require.True(t, ok, "AutoMigrate is handed a type of another package")
			require.True(t, local[id.Name], "%s is not a snapshot declared in the migration", id.Name)
			migrated[id.Name] = true
		}
		return true
	})
	require.Equal(t, local, migrated, "every snapshot is migrated, and nothing else is")

	// Control claims runs after the deleted-entity index.
	claimsID, deletedIndexID := NewControlClaimsSchema().ID, NewAttributeDeletedEntityIndexSchema().ID
	claims, deletedIndex := -1, -1
	for i, m := range Migrations {
		switch m.ID {
		case claimsID:
			claims = i
		case deletedIndexID:
			deletedIndex = i
		}
	}
	require.GreaterOrEqual(t, deletedIndex, 0, "the deleted-entity index migration is registered")
	require.Greater(t, claims, deletedIndex, "the control-claims migration runs after the deleted-entity index")
	require.Less(t, deletedIndexID, claimsID)
	require.True(t, strings.HasPrefix(claimsID, "20270107"))
}
