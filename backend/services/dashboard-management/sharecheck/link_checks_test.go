// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharecheck

import (
	"os"
	"testing"

	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestShareLinkQueriesMatchDeviceManagementSchema(t *testing.T) {
	sdl, err := os.ReadFile("../../device-management/graphql/schema.graphql")
	require.NoError(t, err)
	schema, err := gql.ParseSchema(string(sdl), nil)
	require.NoError(t, err)
	require.Empty(t, schema.ValidateWithVariables(customerIdentity, map[string]any{"tokens": []any{"customer"}}))
	require.Empty(t, schema.ValidateWithVariables(eligibleDevice, map[string]any{"customer": "customer", "device": "pump"}))
}
