// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package packageclient

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	w "github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

type oldPeer struct{}

func (oldPeer) Query(context.Context, string, string, string, map[string]any, any) error {
	return &svcclient.GraphQLError{Messages: []string{`Cannot query field "planPackageSnapshot" on type "Query".`}}
}

func TestPackageUpgrade(t *testing.T) {
	client := &Client{Peer: oldPeer{}}
	got := client.Plan(core.WithTenant(context.Background(), "acme"), w.PlanRequest{})
	require.EqualValues(t, "UPGRADE_IN_PROGRESS", got.Refusal)
}
