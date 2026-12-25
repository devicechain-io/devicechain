// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/devicechain-io/dc-command-delivery/presence"
)

// Gateways asks device-management which devices are behind a gateway, and which gateway carries
// their commands. It satisfies presence.GatewayResolver.
//
// A stale answer is bounded by the cache's lifetime. A device just moved to another gateway has
// its commands sent through the old one for at most that long, and the broker refuses the old
// gateway's answer only from the moment the platform stops accepting it for that child.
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
  commandGateways(deviceTokens: $deviceTokens) { deviceToken gatewayToken gatewayId enabled }
}`

// ErrGatewaysUnsupported is the answer of a device-management of the previous release, which a
// rolling upgrade runs beside this one. Nobody can say then whether a device is behind a gateway,
// so its commands stay queued until the new version answers.
var ErrGatewaysUnsupported = errors.New("verify: device-management does not serve commandGateways " +
	"(an older version, mid-upgrade?); commands stay queued until it does")

// DeviceGateways implements presence.GatewayResolver. An absent list is an error: "no device here
// is behind a gateway" is the ordinary answer, so a response that lost the field would read as it.
func (g *Gateways) DeviceGateways(ctx context.Context, devices []string) (map[string]presence.Gateway, error) {
	return g.answers.lookup(ctx, devices, func(ctx context.Context, tenant string, chunk []string) (map[string]presence.Gateway, error) {
		var resp struct {
			CommandGateways *[]struct {
				DeviceToken  string `json:"deviceToken"`
				GatewayToken string `json:"gatewayToken"`
				GatewayID    string `json:"gatewayId"`
				Enabled      bool   `json:"enabled"`
			} `json:"commandGateways"`
		}
		if err := g.client.Query(ctx, g.url, tenant, commandGateways,
			map[string]any{"deviceTokens": chunk}, &resp); err != nil {
			if unknownField(err, "commandGateways") {
				return nil, fmt.Errorf("%w: %w", ErrGatewaysUnsupported, err)
			}
			return nil, err
		}
		if resp.CommandGateways == nil {
			return nil, errors.New("verify: device-management returned no command gateways")
		}
		told := make(map[string]presence.Gateway, len(*resp.CommandGateways))
		for _, row := range *resp.CommandGateways {
			id, err := strconv.ParseUint(row.GatewayID, 10, 64)
			if err != nil || id == 0 {
				return nil, fmt.Errorf("verify: device-management named gateway %q without an identity", row.GatewayToken)
			}
			told[row.DeviceToken] = presence.Gateway{Token: row.GatewayToken, ID: id, Enabled: row.Enabled}
		}
		return told, nil
	})
}
