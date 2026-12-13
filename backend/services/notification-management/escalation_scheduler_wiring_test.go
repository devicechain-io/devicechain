// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/stretchr/testify/require"
)

// The escalation scheduler is also what releases notifications held for quiet hours or a
// suppression window and what sends pending clear notifications, so main.go must build it
// whatever escalationSweepSeconds says: a negative value turns timed escalation off inside the
// scheduler (processor.NewEscalationScheduler), never the scheduler itself.
//
// 🔴 The processor tests build their own scheduler and call its pass directly, so a main.go
// that went back to building it only for a non-negative interval would leave all of them green
// while held pages waited forever. The construction runs inside the service's initialize
// callback, which only a whole service runs; this reads what main.go does there: the
// assignment must exist and must not sit under any condition.
func TestMainBuildsTheEscalationSchedulerUnconditionally(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)

	var found int
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		lhs, ok := as.Lhs[0].(*ast.Ident)
		call, ok2 := as.Rhs[0].(*ast.CallExpr)
		if !ok || !ok2 || lhs.Name != "EscalationScheduler" {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "NewEscalationScheduler" {
			return true
		}
		found++
		// Walk out to the function the assignment is in; no branch may stand between them.
		for i := len(stack) - 2; i >= 0; i-- {
			switch stack[i].(type) {
			case *ast.FuncLit, *ast.FuncDecl:
				return true
			case *ast.IfStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.ForStmt, *ast.RangeStmt:
				t.Errorf("%s: main.go builds the escalation scheduler under a condition; held notifications and pending clears need it whatever escalationSweepSeconds says",
					fset.Position(as.Pos()))
				return true
			}
		}
		return true
	})
	require.Equal(t, 1, found, "main.go no longer builds the escalation scheduler with processor.NewEscalationScheduler")
}
