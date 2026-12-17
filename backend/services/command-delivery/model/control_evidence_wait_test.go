// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The enqueue's evidence read asks device-management to let it queue briefly for a reader slot; the
// request that ends in the dispatch refresh path never carries that mark.
func TestEnqueueEvidenceReadAsksToWaitForASlot(t *testing.T) {
	api := newTestApi(t)
	var asked, waits int
	api.ControlEvidence = readerFunc(func(ctx context.Context, _ []string) (ControlEvidenceAnswer, error) {
		asked++
		if core.EvidenceWaitFromContext(ctx) {
			waits++
		}
		return ControlEvidenceAnswer{}, nil
	})
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-wait", DeviceToken: "dev-1", Name: "reboot"})
	require.NoError(t, err)
	require.Positive(t, asked, "the enqueue never read evidence")
	require.Equal(t, asked, waits, "an enqueue-time read did not ask to wait")
}
