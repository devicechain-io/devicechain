// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package automationreview

import (
	"os"
	"testing"

	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

// Every standing document validates against the schema user-management serves. The clients'
// own tests answer from a canned body, so without this a misspelt field or argument would pass
// them and fail only against a real user-management.
func TestStandingDocumentsValidateAgainstUserManagementSchema(t *testing.T) {
	raw, err := os.ReadFile("../../user-management/graphql/schema.graphql")
	require.NoError(t, err)
	schema, err := graphql.ParseSchema(string(raw), nil)
	require.NoError(t, err)
	authorities := []any{"device:read"}
	for name, tc := range map[string]struct {
		document string
		vars     map[string]any
	}{
		"controlHoldAccess": {controlHoldAccessQuery, map[string]any{"principal": "a@x", "anchors": []any{"customer:one"}}},
		"principalStanding": {principalStandingQuery, map[string]any{"principals": []any{"a@x"}, "authorities": authorities}},
		"principalSessionStanding": {principalSessionStandingQuery, map[string]any{
			"sessions": []any{map[string]any{"principal": "a@x", "sid": "s-1"}}, "authorities": authorities}},
		"approverIncarnation": {approverIncarnationQuery, map[string]any{
			"sessions": []any{map[string]any{"principal": "a@x", "sid": "s-1"}}, "authorities": authorities}},
		"principalIncarnationStanding": {principalIncarnationStandingQuery, map[string]any{
			"incarnations": []any{map[string]any{"principal": "a@x", "incarnation": "inc1.a"}}, "authorities": authorities}},
	} {
		require.Empty(t, schema.ValidateWithVariables(tc.document, tc.vars), name)
	}
	require.NotEmpty(t, schema.Validate(`query{ principalSessionStanding(sessions:[], authorities:[]){ incarnationTypo } }`),
		"the check must be able to fail")
}
