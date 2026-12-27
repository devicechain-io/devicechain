// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-command-delivery/model"
)

// PullChannels asks device-management, the owner of the device types, which devices take their
// commands over the HTTP pull channel. It satisfies model.PullChannelResolver and
// presence.PullResolver.
//
// Answers are remembered for pullTTL, positive and negative alike, keyed by tenant and device:
// the delivery sweep asks about every device in every batch it dispatches, and a device's type
// changes channel only when an operator edits it. A stale answer is bounded by the TTL and is
// harmless in both directions: a type just moved to HTTP_PULL has at most a TTL of its commands
// published to a subject nobody reads (they time out, as they did before the move), and a type
// just moved off it has at most a TTL of its commands held, which the hold reconciler releases.
type PullChannels struct {
	client queryClient
	url    string
	deviceAnswers[bool]
}

// queryClient is the slice of svcclient.Client the resolver needs, so a test needs no HTTP.
type queryClient interface {
	Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error
}

// NewPullChannels binds a resolver to a service client and device-management's GraphQL URL.
func NewPullChannels(client queryClient, graphqlURL string) *PullChannels {
	return &PullChannels{client: client, url: graphqlURL, deviceAnswers: newDeviceAnswers[bool]()}
}

const commandPullDevices = `query($deviceTokens: [String!]!) {
  commandPullDevices(deviceTokens: $deviceTokens)
}`

// ErrPullChannelsUnsupported is the resolver's answer when device-management does not serve the
// commandPullDevices question: it is an older version, which is what a rolling upgrade looks like
// from a command-delivery replica that is already new.
//
// An older device-management cannot decide the channel. Affected commands stay queued,
// never published, until it answers; existing holds stay held. Cached and earlier chunk
// answers remain usable. The distinct error makes the upgrade overlap visible.
var ErrPullChannelsUnsupported = errors.New("verify: device-management does not serve commandPullDevices " +
	"(an older version, mid-upgrade?); commands stay queued until it does")

// classifyPullQueryError turns a refusal of the unknown field into ErrPullChannelsUnsupported and
// leaves every other failure as it was.
func classifyPullQueryError(err error) error {
	if unknownField(err, "commandPullDevices") {
		return fmt.Errorf("%w: %w", ErrPullChannelsUnsupported, err)
	}
	return err
}

// unknownField reports whether err is an older server's refusal of a field it does not serve.
func unknownField(err error, field string) bool {
	msg := err.Error()
	return strings.Contains(msg, field) &&
		(strings.Contains(msg, "Cannot query field") || strings.Contains(msg, "unknown field"))
}

var _ model.PullChannelResolver = (*PullChannels)(nil)

// PullDevices implements model.PullChannelResolver.
//
// 🔴 AN ABSENT LIST IS AN ERROR, NOT AN EMPTY ANSWER. "No device here is on the pull channel" is
// the healthy answer for almost every tenant, so a response that lost the field would decode to
// the same thing and read as unanimous permission to publish.
func (p *PullChannels) PullDevices(ctx context.Context, deviceTokens []string) (map[string]bool, error) {
	out, err := p.lookup(ctx, deviceTokens, func(ctx context.Context, tenant string, chunk []string) (map[string]bool, error) {
		var resp struct {
			CommandPullDevices *[]string `json:"commandPullDevices"`
		}
		if err := p.client.Query(ctx, p.url, tenant, commandPullDevices,
			map[string]any{"deviceTokens": chunk}, &resp); err != nil {
			return nil, classifyPullQueryError(err)
		}
		if resp.CommandPullDevices == nil {
			return nil, fmt.Errorf("verify: device-management returned no command channels")
		}
		told := make(map[string]bool, len(*resp.CommandPullDevices))
		for _, d := range *resp.CommandPullDevices {
			told[d] = true
		}
		return told, nil
	})
	if err != nil {
		return out, err
	}
	// Successful calls preserve the contract that only pull devices are named.
	for d, pull := range out {
		if !pull {
			delete(out, d)
		}
	}
	return out, nil
}
