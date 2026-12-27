// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestManagementNeedsBothDecisions(t *testing.T) {
	at := time.Now()
	for _, tc := range []struct {
		row  managementRow
		want string
	}{
		{managementRow{}, ManagementNotAdopted},
		{managementRow{PlanDigest: "plan"}, ManagementNotApproved},
		{managementRow{PlanDigest: "plan", ApprovalID: "a", ApprovedAt: &at}, ManagementApproved},
		{managementRow{PlanDigest: "plan", ApprovalID: "a", ApprovedAt: &at, ConsumedAt: &at, Authorized: "a"}, ManagementActive},
		// Spent without its authorization, or authorized under an earlier approval.
		{managementRow{PlanDigest: "plan", ApprovalID: "a", ApprovedAt: &at, ConsumedAt: &at}, ManagementRemoved},
		{managementRow{PlanDigest: "plan", ApprovalID: "b", ApprovedAt: &at, ConsumedAt: &at, Authorized: "a"}, ManagementRemoved},
	} {
		got := tc.row.view()
		require.Equal(t, tc.want, got.State)
		require.Equal(t, tc.row.PlanDigest, got.PlanDigest)
		require.Equal(t, tc.row.ApprovalID != "", got.ApprovedAt != nil)
	}
}
