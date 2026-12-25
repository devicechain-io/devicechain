// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// grantedPermit is a send right that is always good for one more second.
type grantedPermit struct{}

func (grantedPermit) Consume(send func(time.Time) error) error {
	return send(time.Now().Add(time.Second))
}

// sendRight is what a command publish needs under the build in force: nothing while claims are
// not enforced, so those builds publish exactly as before, and a record hook with a granted send
// right once they are. A hook the test passed is kept.
func sendRight(hook func(CommandWire) error) (func(CommandWire) error, []CommandBegin) {
	if !control.Enforced {
		return hook, nil
	}
	if hook == nil {
		hook = func(CommandWire) error { return nil }
	}
	return hook, []CommandBegin{func(CommandWire) (CommandPermit, error) { return grantedPermit{}, nil }}
}

// grantRepairs gives a client the issuer an enforced build needs before it asks a node to be
// born again. A test about the refusal itself sets its own after this.
func grantRepairs(c *Client) {
	if control.Enforced {
		c.SetRepairBegin(func(context.Context, CommandWire) (CommandPermit, error) { return grantedPermit{}, nil })
	}
}

func publishMetric(c *Client, ctx context.Context, ref MetricRef, value any, hook func(CommandWire) error) (CommandWire, error) {
	hook, begin := sendRight(hook)
	return c.PublishMetric(ctx, ref, value, hook, begin...)
}

func publishRebirth(c *Client, ctx context.Context, target CommandTarget, hook func(CommandWire) error) (CommandWire, error) {
	hook, begin := sendRight(hook)
	return c.PublishRebirth(ctx, target, hook, begin...)
}
