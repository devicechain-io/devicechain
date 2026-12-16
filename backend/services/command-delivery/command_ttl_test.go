// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The default suite has no PostgreSQL manager to run AfterRdb. Check the
// assignment in that callback as well as exercising it on the integration lane.
func TestCommandTTLStartupWiring(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	require.NoError(t, err)
	var assignments []string
	ast.Inspect(file, func(n ast.Node) bool {
		field, ok := n.(*ast.KeyValueExpr)
		if !ok || types.ExprString(field.Key) != "AfterRdb" {
			return true
		}
		ast.Inspect(field.Value, func(n ast.Node) bool {
			a, ok := n.(*ast.AssignStmt)
			if ok && len(a.Lhs) == 1 && types.ExprString(a.Lhs[0]) == "Api.DefaultCommandTTL" {
				assignments = append(assignments, types.ExprString(a.Rhs[0]))
			}
			return true
		})
		return false
	})
	require.Equal(t, []string{"time.Duration(Configuration.DefaultCommandTTLSeconds) * time.Second"}, assignments)
}

func TestOverflowingTTLStopsStartupBeforeDatabase(t *testing.T) {
	prev, cfg, peers, svc, api := Microservice, Configuration, servicePeers, Svc, Api
	t.Cleanup(func() { Microservice, Configuration, servicePeers, Svc, Api = prev, cfg, peers, svc, api })
	Microservice = &core.Microservice{FunctionalArea: "command-delivery"}
	Microservice.MicroserviceConfigurationRaw = []byte(`{"defaultCommandTtlSeconds":9223372037}`)
	Configuration, Svc, Api = nil, nil, nil
	require.ErrorContains(t, afterMicroserviceInitialized(t.Context()), "defaultCommandTtlSeconds")
	require.Nil(t, Configuration)
	require.Nil(t, Svc)
	require.Nil(t, Api)
}
