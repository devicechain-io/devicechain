// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/rs/zerolog/log"
)

const (
	// The wait between two looks at one boot. Command-delivery requires a
	// minute from the end of the first to the start of the second.
	publisherLookWait = 65 * time.Second
	// How often a boot that no look can clear is reported.
	publisherStuckReport = 10 * time.Minute
)

// PublisherRecovery clears the registrations of command publishers that
// stopped without removing them, and with them the sends they left open. It only
// gathers evidence: command-delivery judges two looks and keeps their state, so
// any replica may take the second one. A look never sends a command, and a boot
// without complete evidence keeps blocking.
type PublisherRecovery struct {
	pods    func(context.Context) ([]pod, error)
	live    func(context.Context, pod) (cj.OwnerBoot, error)
	review  func(context.Context, cj.PublisherReview) (cj.PublisherReviewed, error)
	observe func(context.Context, cj.ShadowLook) (cj.ShadowCensusObservation, error)
	now     func() time.Time

	after string
	next  map[string]time.Time
}

// NewPublisherRecovery needs an enforcing build, like the client it uses.
func NewPublisherRecovery(c *OwnerClient) *PublisherRecovery {
	live := func(ctx context.Context, p pod) (cj.OwnerBoot, error) {
		if len(p.Status.ContainerStatuses) != 1 {
			return cj.OwnerBoot{}, cj.ErrOwnerProof
		}
		// Identify checks the account, image and labels of this pod itself.
		t, err := c.Identify(ctx, cj.CommandDelivery, Writer{Name: p.Metadata.Name, UID: p.Metadata.UID, IP: p.Status.PodIP,
			ContainerID: p.Status.ContainerStatuses[0].ContainerID, ExpectedArea: true, Trusted: true})
		return t.Boot, err
	}
	return &PublisherRecovery{
		pods: func(ctx context.Context) ([]pod, error) {
			r, err := c.open()
			if err != nil {
				return nil, err
			}
			return listPods(ctx, r.client, r.base+"/api/v1/namespaces/"+url.PathEscape(r.namespace)+"/pods", r.bearer)
		},
		live: live,
		review: func(ctx context.Context, q cj.PublisherReview) (out cj.PublisherReviewed, err error) {
			writers, err := c.inventory(ctx)
			if err != nil {
				return out, err
			}
			cd := slices.DeleteFunc(slices.Clone(writers[cj.CommandDelivery]), func(w Writer) bool {
				return !w.ExpectedArea || !w.Trusted || net.ParseIP(w.IP) == nil
			})
			err = cj.ErrOwnerProof
			// Ending many sends can outlast one call. The next continues it.
			for i := range max(3, len(cd)) {
				if len(cd) == 0 {
					break
				}
				if out, err = c.review(ctx, cd[i%len(cd)], q); !retryOwner(ctx, err) {
					break
				}
			}
			return out, err
		},
		observe: func(ctx context.Context, l cj.ShadowLook) (cj.ShadowCensusObservation, error) {
			r, err := c.open()
			if err != nil {
				return cj.ShadowCensusObservation{}, err
			}
			return r.observe(ctx, l, ShadowSources{Brokers: c.brokerLook(c.inventory, true), Live: live})
		},
		now: time.Now, next: map[string]time.Time{},
	}
}

// Run looks once at each stopped boot of the next page of registrations.
func (p *PublisherRecovery) Run(ctx context.Context) error {
	page, err := p.review(ctx, cj.PublisherReview{After: p.after})
	if err != nil {
		return fmt.Errorf("list command publishers: %w", err)
	}
	if len(page.Boots) == 0 {
		p.after = ""
		maps.DeleteFunc(p.next, func(_ string, at time.Time) bool { return !p.now().Before(at) })
		return nil
	}
	p.after = page.Boots[len(page.Boots)-1].BootID
	pods, err := p.pods(ctx)
	if err != nil {
		return err
	}
	for _, b := range page.Boots {
		if ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		if p.now().Before(p.next[b.BootID]) {
			continue
		}
		if e := p.recover(ctx, b, pods); e != nil {
			// One boot must not stop the others.
			err = errors.Join(err, fmt.Errorf("command publisher %s in pod %s: %w", b.BootID, b.PodName, e))
		}
	}
	return err
}

func (p *PublisherRecovery) recover(ctx context.Context, b cj.ShadowBoot, pods []pod) error {
	i := slices.IndexFunc(pods, func(x pod) bool { return x.Metadata.UID == b.PodUID })
	if i < 0 {
		// Absence is no proof that the process stopped, so nothing is sent.
		p.next[b.BootID] = p.now().Add(publisherStuckReport)
		log.Warn().Str("boot", b.BootID).Str("pod", b.PodName).
			Msg("The pod of this command publisher is gone, so its end cannot be confirmed. It keeps blocking claims activation.")
		return nil
	}
	if s := pods[i].Status.ContainerStatuses; len(s) != 1 || s[0].State.Terminated == nil && s[0].ended().Message != b.BootID {
		if len(s) != 1 || s[0].State.Running == nil || s[0].RestartCount < 1 {
			return nil // still its first container, or between two
		}
		// Only its own process key tells a running boot from the one before it.
		live, err := p.live(ctx, pods[i])
		if err != nil || live.KeyID == b.BootID {
			return err
		}
	}
	begun, err := p.review(ctx, cj.PublisherReview{Begin: b.BootID})
	if err != nil || begun.Look == nil {
		return err
	}
	// Measure from the end, as command-delivery does.
	defer func() { p.next[b.BootID] = p.now().Add(publisherLookWait) }()
	e, seen := p.observe(ctx, *begun.Look)
	if seen != nil {
		// Report the failure too, so that it resets an earlier clean look.
		e = cj.ShadowCensusObservation{ShadowLook: *begun.Look}
	}
	_, err = p.review(ctx, cj.PublisherReview{Finish: &e})
	if seen == nil && errors.Is(err, cj.ErrOwnerProof) {
		log.Info().Str("boot", b.BootID).Str("pod", b.PodName).
			Msg("Command-delivery has not cleared this stopped publisher yet. Its log names the reason.")
		return nil
	}
	return errors.Join(seen, err)
}
