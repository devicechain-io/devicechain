// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// A swap that could not finish on this installation is refused before it is prepared.
func TestReplacementIsRefusedWhereItCouldNotFinish(t *testing.T) {
	t.Cleanup(func() { replacementBrokers.Store(nil) })
	_, err := newReplacementBoundary(&model.Api{}, nil).Admit(nil)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.ErrorContains(t, err, "update-management is not installed")

	installed := newReplacementBoundary(&model.Api{OTAHandoff: model.NewFleetOTAPeer(mscfg.UserManagementConfiguration{}, "http://update-management/graphql")}, nil)
	replacementBrokers.Store(nil)
	_, err = installed.Admit(nil)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.ErrorContains(t, err, "no system connection to the broker")
	require.NotContains(t, err.Error(), "census")
	// The default installation: the callout runs, the writer census does not.
	replacementBrokers.Store(&issuerPinRuntime{conn: &nats.Conn{}})
	_, err = installed.Admit(nil)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.ErrorContains(t, err, "claimReadinessCensus.enabled: true in a --values file and dcctl upgrade, on Kubernetes 1.30 or newer")
	require.NotContains(t, err.Error(), "callout")
	replacementBrokers.Store(nil)
	require.ErrorIs(t, installed.ClearMQTT(t.Context(), unitswap.Binding{}, "dozer", nil), unitswap.ErrUnavailable)
}
