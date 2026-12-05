// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync/atomic"
	"time"
)

type campaignPassTimerKey struct{}

// campaignPassTimer bounds business work. The pass's one worker pauses it only while
// collecting evidence, outside every business transaction. Parent cancellation stays live.
type campaignPassTimer struct {
	context.Context
	parent   context.Context
	cancel   context.CancelCauseFunc
	timer    *time.Timer
	deadline atomic.Pointer[time.Time]
}

func withCampaignPassTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	pass := &campaignPassTimer{Context: ctx, parent: parent, cancel: cancel}
	pass.resume(timeout)
	return context.WithValue(pass, campaignPassTimerKey{}, pass), func() {
		pass.timer.Stop()
		cancel(context.Canceled)
	}
}

func (p *campaignPassTimer) Deadline() (time.Time, bool) {
	deadline := p.deadline.Load()
	parent, bounded := p.parent.Deadline()
	if deadline == nil || (bounded && parent.Before(*deadline)) {
		return parent, bounded
	}
	return *deadline, true
}

func (p *campaignPassTimer) Err() error {
	if context.Cause(p.Context) == context.DeadlineExceeded {
		return context.DeadlineExceeded
	}
	return p.Context.Err()
}

func (p *campaignPassTimer) resume(left time.Duration) {
	deadline := time.Now().Add(left)
	p.deadline.Store(&deadline)
	p.timer = time.AfterFunc(left, func() { p.cancel(context.DeadlineExceeded) })
}

func (p *campaignPassTimer) pause() func() {
	left := time.Until(*p.deadline.Load())
	if !p.timer.Stop() || left <= 0 {
		p.cancel(context.DeadlineExceeded)
		return func() {}
	}
	p.deadline.Store(nil)
	return func() { p.resume(left) }
}
