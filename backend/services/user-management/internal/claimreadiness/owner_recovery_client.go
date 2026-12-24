// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// Renew proves the current process key before sending the release to that
// exact boot. Both exchanges use the same owner client and the same budget.
func (c *OwnerClient) Renew(ctx context.Context, area string, writer Writer, statement []byte) error {
	ctx, cancel := context.WithTimeout(ctx, ownerRequestTimeout)
	defer cancel()
	target, err := c.Identify(ctx, area, writer)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	payload, err := cj.NewOwnerChallenge(target.Boot, deadline.UTC(), statement)
	if err != nil {
		return err
	}
	request, err := c.sign(ctx, cj.PurposeRenew, payload)
	if err != nil {
		return err
	}
	_, _, err = c.exchange(ctx, writer.IP, target.Boot, c.keys(ctx), "renew", request)
	return err
}
