// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package presence

import (
	"context"

	"github.com/devicechain-io/dc-microservice/transport"
)

// Gateway is the device that carries another device's commands. The zero value is none.
type Gateway struct {
	Token string
	// StoreID is the command store of the agent signed in as the gateway. Empty means that no agent
	// has said it takes commands, and the device is then commanded as if it were behind no gateway.
	StoreID string
	// DeviceID is the identity of the device behind the gateway.
	DeviceID uint64
	Enabled  bool
}

// GatewayResolver says which gateway, if any, each device is behind. With an error, only the
// devices present in the map were decided, including those behind no gateway.
type GatewayResolver interface {
	DeviceGateways(ctx context.Context, deviceTokens []string) (map[string]Gateway, error)
	// CurrentGateway asks about one device now, past any remembered answer.
	CurrentGateway(ctx context.Context, deviceToken string) (Gateway, error)
}

type gatewayReader struct {
	inner    Reader
	resolver GatewayResolver
}

// WithGateways layers gateways over a presence Reader. A device behind a gateway is reachable
// exactly when its gateway is, so it is answered with the gateway's presence and names it in
// State.Gateway, which is what routes the command. As with WithPullChannels, every caller of the
// reader gets it, so the sweep and the hold reconciler cannot disagree.
//
// Without a gateway whose agent takes commands nothing changes for a device. One that has a path of
// its own keeps it too: one that pulls, one on a transport the platform
// runs an adapter for, and one with a broker connection of its own right now.
//
// An undecided or disabled gateway defers: the command stays queued, or stays held.
func WithGateways(inner Reader, resolver GatewayResolver) Reader {
	if resolver == nil {
		return inner
	}
	if inner == nil {
		inner = Empty{}
	}
	return &gatewayReader{inner: inner, resolver: resolver}
}

func ownPath(s State) bool {
	return s.PullChannel || (s.Known && transport.IsMinted(transport.Of(s.Source))) || (s.Asserted && s.Active)
}

// StatesFor implements Reader.
func (r *gatewayReader) StatesFor(ctx context.Context, deviceTokens []string) (map[string]State, error) {
	states, err := r.inner.StatesFor(ctx, deviceTokens)
	if states == nil {
		states = map[string]State{}
	}
	gateways, gerr := r.resolver.DeviceGateways(ctx, deviceTokens)
	behind := map[string]string{}
	var ask []string
	asked := map[string]bool{}
	for _, token := range deviceTokens {
		s := states[token]
		if ownPath(s) {
			continue
		}
		g, decided := gateways[token]
		if (gerr != nil && !decided) || (g.StoreID != "" && !g.Enabled) {
			s.GatewayUnavailable = true
			states[token] = s
			continue
		}
		if g.StoreID == "" {
			continue
		}
		behind[token] = g.Token
		if !asked[g.Token] {
			asked[g.Token] = true
			ask = append(ask, g.Token)
		}
	}
	if len(ask) > 0 {
		found, ferr := r.inner.StatesFor(ctx, ask)
		for child, gateway := range behind {
			// An unread gateway is dispatched to, like an unread device: the broker itself says
			// whether the gateway is listening before the command is spent.
			g := found[gateway]
			states[child] = State{Known: g.Known, Active: g.Active, Asserted: g.Asserted, Source: g.Source,
				PullUnknown: states[child].PullUnknown, Gateway: gateway}
		}
		if err == nil {
			err = ferr
		}
	}
	if err == nil {
		err = gerr
	}
	return states, err
}
