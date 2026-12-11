// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestEffectPermitReplayDecision(t *testing.T) {
	req := permitRequest{EffectID: "effect", Device: permitDevice{ID: 1, Token: "device"},
		Writer: "command", Point: "handoff", RequestHash: sha256.Sum256([]byte("start"))}
	receipt := effectPermit{EffectID: req.EffectID, DeviceID: req.Device.ID, DeviceToken: req.Device.Token,
		RequestHash: req.RequestHash[:], Writer: req.Writer, Point: req.Point, Owner: "first", Generation: 1}
	for _, state := range []permitDecision{permitReserved, permitExposed, permitReleased, permitContended} {
		t.Run(string(state), func(t *testing.T) {
			receipt.State = state
			result, err := replayPermit(req, receipt)
			require.NoError(t, err)
			require.Equal(t, req.EffectID, result.EffectID)
			require.True(t, result.Replay)
			require.Nil(t, result.Lease, "recorded decisions confer no new right to act")
			if state == permitContended {
				require.ErrorAs(t, result.refusal(), new(*permitContention), "a contention receipt stays contended on replay")
			} else {
				require.Equal(t, permitGranted, result.Decision)
			}
		})
	}
	receipt.State = permitReserved
	modified := req
	modified.RequestHash = sha256.Sum256([]byte("stop"))
	_, err := replayPermit(modified, receipt)
	require.ErrorIs(t, err, errPermitRequestChanged, "a changed hash cannot reuse an effect ID")
	modified = req
	modified.Device.Generation++
	_, err = replayPermit(modified, receipt)
	require.ErrorIs(t, err, errPermitRequestChanged, "an effect is bound to a device incarnation")
	modified = req
	modified.Writer, modified.Point = "attribute", "commit"
	result, err := replayPermit(modified, receipt)
	require.NoError(t, err, "writer and point are metadata")
	require.True(t, result.Replay)
	require.Nil(t, result.Lease)
}

func TestEffectPermitOwnershipRequiresBothCredentials(t *testing.T) {
	row := effectPermit{DeviceID: 1, DeviceToken: "device", DeviceGeneration: 2, Owner: "current", Generation: 3}
	lease := permitLease{Device: permitDevice{ID: 1, Token: "device", Generation: 2}, Owner: "current", Generation: 3}
	require.True(t, row.ownedBy(lease))
	stale := lease
	stale.Generation--
	require.False(t, row.ownedBy(stale), "the current owner cannot use a stale generation")
	stale = lease
	stale.Owner = "previous"
	require.False(t, row.ownedBy(stale), "the current generation cannot be used by another owner")
}

func TestEffectPermitReleaseEvidence(t *testing.T) {
	require.True(t, permitCanRelease(permitReserved, permitUnexposed))
	require.False(t, permitCanRelease(permitExposed, permitUnexposed), "a possible exposure cannot be abandoned")
	for _, insufficient := range []permitEvidenceKind{"handoff", "timeout", "", "unknown"} {
		require.False(t, permitCanRelease(permitExposed, insufficient), "uncertain delivery remains blocking")
	}
	require.True(t, permitCanRelease(permitExposed, permitDeviceResult))
	require.True(t, permitCanRelease(permitExposed, permitFencedDelivery))
	require.False(t, permitCanRelease(permitReleased, permitDeviceResult))
}

func TestEffectPermitRequiresStorageAndIdentity(t *testing.T) {
	s := permitStore{}
	ctx := core.WithTenant(context.Background(), "tenant")
	req := permitRequest{Scope: permitScope{Tenant: "tenant", Incarnation: rdb.TenantIncarnation{Known: true}},
		EffectID: "effect", Device: permitDevice{ID: 1, Token: "device"}, Writer: "attribute", Point: "commit",
		RequestHash: sha256.Sum256([]byte("set"))}
	_, err := s.acquire(ctx, req, "worker")
	require.ErrorIs(t, err, errPermitStorage)
	req.Scope.Incarnation.Known = false
	_, err = s.acquire(ctx, req, "worker")
	require.ErrorIs(t, err, errPermitIdentity)
}
