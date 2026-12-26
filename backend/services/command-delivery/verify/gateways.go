// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-command-delivery/presence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
)

// Gateways asks device-management which devices are behind a gateway, and which gateway carries
// their commands. It satisfies presence.GatewayResolver.
//
// A remembered answer chooses the route. The gateway a command is really sent through is asked for
// again with CurrentGateway, right before it is claimed.
type Gateways struct {
	client  queryClient
	url     string
	answers deviceAnswers[presence.Gateway]
}

// NewGateways binds a resolver to a service client and device-management's GraphQL URL.
func NewGateways(client queryClient, graphqlURL string) *Gateways {
	return &Gateways{client: client, url: graphqlURL, answers: newDeviceAnswers[presence.Gateway]()}
}

const commandGateways = `query($deviceTokens: [String!]!) {
  commandGateways(deviceTokens: $deviceTokens) { deviceToken gatewayToken deviceId storeId enabled }
}`

// DeviceGateways implements presence.GatewayResolver.
func (g *Gateways) DeviceGateways(ctx context.Context, devices []string) (map[string]presence.Gateway, error) {
	return g.answers.lookup(ctx, devices, g.ask)
}

// CurrentGateway implements presence.GatewayResolver.
func (g *Gateways) CurrentGateway(ctx context.Context, device string) (presence.Gateway, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return presence.Gateway{}, core.ErrNoTenant
	}
	told, err := g.ask(ctx, tenant, []string{device})
	if err == nil {
		g.answers.remember(tenant, device, told[device])
	}
	return told[device], err
}

// ask puts one question. A device-management of the previous release cannot answer it, and has
// heard of no agent that takes commands either: every device is then commanded as before. An
// absent list from any other is an error, because it would read as "no device is behind a gateway".
func (g *Gateways) ask(ctx context.Context, tenant string, chunk []string) (map[string]presence.Gateway, error) {
	var resp struct {
		CommandGateways *[]struct {
			DeviceToken  string  `json:"deviceToken"`
			GatewayToken string  `json:"gatewayToken"`
			DeviceID     string  `json:"deviceId"`
			StoreID      *string `json:"storeId"`
			Enabled      bool    `json:"enabled"`
		} `json:"commandGateways"`
	}
	if err := g.client.Query(ctx, g.url, tenant, commandGateways, map[string]any{"deviceTokens": chunk}, &resp); err != nil {
		if unknownField(err, "commandGateways") {
			return nil, nil
		}
		return nil, err
	}
	if resp.CommandGateways == nil {
		return nil, errors.New("verify: device-management returned no command gateways")
	}
	told := make(map[string]presence.Gateway, len(*resp.CommandGateways))
	for _, row := range *resp.CommandGateways {
		if row.StoreID == nil {
			continue
		}
		id, err := deviceidentity.ParseID(row.DeviceID)
		if err != nil {
			return nil, fmt.Errorf("verify: the identity of device %q: %w", row.DeviceToken, err)
		}
		told[row.DeviceToken] = presence.Gateway{Token: row.GatewayToken, StoreID: *row.StoreID, DeviceID: id, Enabled: row.Enabled}
	}
	return told, nil
}
