// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"os"
	"testing"

	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

// Every area that is asked for evidence serves each field of both queries. An area that
// lacks one refuses the whole query, and its evidence is lost.
func TestEveryProbedAreaServesTheEvidenceQueries(t *testing.T) {
	for _, area := range []string{"device-management", "command-delivery", "update-management"} {
		sdl, err := os.ReadFile("../../../" + area + "/graphql/schema.graphql")
		require.NoError(t, err)
		schema, err := graphql.ParseSchema(string(sdl), nil)
		require.NoError(t, err)
		for _, probe := range []bool{true, false} {
			asked := false
			_, _ = readEvidence(t.Context(), queryFunc(func(_ context.Context, _, _, query string, vars map[string]any, _ any) error {
				asked = true
				require.Empty(t, schema.ValidateWithVariables(query, vars), "%s, probe %v", area, probe)
				return nil
			}), "", "acme", "token", probe)
			require.True(t, asked)
		}
	}
}
