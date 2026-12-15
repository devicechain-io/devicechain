// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"time"
)

// WriteFence requires a live answer even when the last renewal is fresh.
type WriteFence interface {
	Confirm(ctx context.Context, step string) error
	ConfirmFor(ctx context.Context, step string, window time.Duration) error
}

type claimFence struct{ claim *Claim }

func (f claimFence) Confirm(ctx context.Context, step string) error {
	if err := f.claim.ConfirmHeld(ctx); err != nil {
		return fmt.Errorf("stopping before %s: %w", step, err)
	}
	return nil
}

func (f claimFence) ConfirmFor(ctx context.Context, step string, window time.Duration) error {
	if err := f.claim.ConfirmHeldFor(ctx, window); err != nil {
		return fmt.Errorf("stopping before %s: %w", step, err)
	}
	return nil
}

// Writers binds individual write attempts to the run that acquired the claim.
type Writers struct{ fence WriteFence }

func newWriters(ctx context.Context, claim *Claim) (*Writers, error) {
	if claim == nil || claim.client == nil || claim.holder == "" {
		return nil, fmt.Errorf("writing requires the cluster claim")
	}
	fence := claimFence{claim}
	if err := fence.Confirm(ctx, "preparing writes"); err != nil {
		return nil, err
	}
	return &Writers{fence: fence}, nil
}

// Attempt belongs inside the retry loop, after preparing the request. Zero
// checks ownership at dispatch only. A positive window is for a single bounded
// operation that honors ctx. It cannot bound a Helm or OpenTofu run.
func (w *Writers) Attempt(ctx context.Context, step string, window time.Duration, write func(context.Context) error) error {
	if w == nil || w.fence == nil {
		return fmt.Errorf("stopping before %s: missing write fence", step)
	}
	if window < 0 {
		return fmt.Errorf("stopping before %s: invalid write window", step)
	}
	if window == 0 {
		if err := w.fence.Confirm(ctx, step); err != nil {
			return err
		}
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, window)
		defer cancel()
		if err := w.fence.ConfirmFor(ctx, step, window); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopping before %s: %w", step, err)
	}
	return write(ctx)
}
