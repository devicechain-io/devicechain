// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/stretchr/testify/require"
)

func TestAlarmLedgerRefusesCommandKindFilter(t *testing.T) {
	kind := "COMMAND_SEND"
	_, err := newProposalRig(t).api.AgentProposals(tenantCtx(rigTenant), AgentProposalSearchCriteria{Search: actiongate.Search{Kind: &kind}}, nil)
	require.ErrorContains(t, err, "unknown proposal kind")
}
