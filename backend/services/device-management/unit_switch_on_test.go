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
	for name, brokers := range map[string]*issuerPinRuntime{"no callout": nil, "no observer": {conn: &nats.Conn{}}} {
		replacementBrokers.Store(brokers)
		_, err = installed.Admit(nil)
		require.ErrorIs(t, err, unitswap.ErrUnavailable, name)
		require.ErrorContains(t, err, "no system connection to the broker", name)
	}
	replacementBrokers.Store(nil)
	require.ErrorIs(t, installed.ClearMQTT(t.Context(), unitswap.Binding{}, "dozer", nil), unitswap.ErrUnavailable)
}
