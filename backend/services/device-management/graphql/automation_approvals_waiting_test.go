// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

const waitingWire = `{ automationApprovalsWaiting { limited
 reviews { token profileToken ruleToken kind outcome createdBy createdAt approvals requiredApprovals }
 policyChanges { token profileToken proposedBy proposedAt effectiveAt } } }`

func TestAutomationApprovalsWaitingWire(t *testing.T) {
	ctx, _, schema := policyWireRig(t)
	for _, required := range []bool{true, false} {
		res := schema.Exec(ctx, policyWireSet, "", map[string]any{"settings": map[string]any{"required": required}})
		require.Empty(t, res.Errors)
	}
	run := schema.Exec(ctx, `mutation($input: RunAutomationReviewInput!) { runAutomationReview(input:$input) { token } }`, "",
		map[string]any{"input": automationWireInput()})
	require.Empty(t, run.Errors)
	token := automationWireData(t, run.Data, "runAutomationReview")["token"]

	res := schema.Exec(auth.WithClaims(ctx, automationWireClaims("approver")), waitingWire, "", nil)
	require.Empty(t, res.Errors)
	out := automationWireData(t, res.Data, "automationApprovalsWaiting")
	require.Equal(t, false, out["limited"])
	require.Len(t, out["reviews"], 1)
	review := out["reviews"].([]any)[0].(map[string]any)
	require.Equal(t, token, review["token"])
	require.Equal(t, "profile", review["profileToken"])
	require.Equal(t, "creator", review["createdBy"])
	require.Len(t, out["policyChanges"], 1)
	change := out["policyChanges"].([]any)[0].(map[string]any)
	require.Equal(t, "creator", change["proposedBy"])
	require.Nil(t, change["effectiveAt"])

	// The requester sees neither: both need somebody else.
	res = schema.Exec(ctx, waitingWire, "", nil)
	require.Empty(t, res.Errors)
	out = automationWireData(t, res.Data, "automationApprovalsWaiting")
	require.Empty(t, out["reviews"])
	require.Empty(t, out["policyChanges"])

	scoped := automationWireClaims("scoped")
	scoped.ScopeAnchors = []string{"customer:c1"}
	res = schema.Exec(auth.WithClaims(ctx, scoped), waitingWire, "", nil)
	require.Len(t, res.Errors, 1)
	require.Equal(t, "SCOPED_GRANT_NOT_SUPPORTED", res.Errors[0].Extensions["code"])
	reader := automationWireClaims("reader")
	reader.Authorities = []string{string(auth.DeviceRead), string(auth.EventRead)}
	res = schema.Exec(auth.WithClaims(ctx, reader), waitingWire, "", nil)
	require.Len(t, res.Errors, 1)
	require.ErrorIs(t, res.Errors[0].ResolverError, auth.ErrForbidden)
}
