// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

const (
	renewTimeout = 2 * time.Second
	// A busy owner is asked again a little later. After this many refusals in a
	// row the rest of the pass is not spent on it. The same number of timeouts in
	// the whole pass ends it too, which bounds what they cost the next pass.
	renewBusyLimit = 3
	renewBusyPause = 200 * time.Millisecond
)

// ReleasePass renews many tenants' releases on one inventory of writers. Each
// writer proves its boot once and has its own queue, with one request open at a
// time, so a writer that does not answer costs the others nothing.
type ReleasePass struct {
	// identify proves a writer's boot. send reports replaced when another process
	// answers at the address, and current then finds the same pod again.
	identify func(context.Context, string, Writer) (AbortTarget, error)
	send     func(ctx context.Context, ip string, boot cj.OwnerBoot, statement []byte) (replaced bool, err error)
	current  func(context.Context, string, Writer) (Writer, error)
	queues   []chan []byte
	wg       sync.WaitGroup

	mu       sync.Mutex
	silent   []string
	missed   int
	answered map[string][]Writer
}

// OpenPass starts identifying the writers. Send never waits for one of them.
func (c *OwnerClient) OpenPass(ctx context.Context, writers map[string][]Writer, tenants int) *ReleasePass {
	if c == nil {
		return &ReleasePass{}
	}
	keys := passKeys(c.keys(ctx))
	return startPass(ctx, writers, tenants, &ReleasePass{identify: c.Identify, current: c.current,
		send: func(ctx context.Context, ip string, boot cj.OwnerBoot, statement []byte) (bool, error) {
			return c.renewOn(ctx, ip, boot, keys, statement)
		}})
}

func startPass(ctx context.Context, writers map[string][]Writer, tenants int, p *ReleasePass) *ReleasePass {
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		for _, w := range writers[area] {
			queue := make(chan []byte, tenants)
			p.queues = append(p.queues, queue)
			p.wg.Go(func() { p.renew(ctx, area, w, queue) })
		}
	}
	return p
}

// Send queues one tenant's signed release for every writer, at most once per tenant.
func (p *ReleasePass) Send(statement []byte) {
	for _, q := range p.queues {
		q <- statement
	}
}

// Answered lists the writers that renewed at least one release. Call it after Close.
func (p *ReleasePass) Answered() map[string][]Writer { return p.answered }

// Close waits for the queues and names the writers that missed a renewal. That is
// not evidence of a loss: only a full read of the owners can record one.
func (p *ReleasePass) Close() error {
	for _, q := range p.queues {
		close(q)
	}
	p.wg.Wait()
	if p.send == nil {
		return cj.ErrOwnerProof
	}
	if len(p.silent) == 0 {
		return nil
	}
	slices.Sort(p.silent)
	return &SilentWriters{Writers: p.silent, Missed: p.missed}
}

// SilentWriters reports the writers that missed renewals in a pass, and how many.
type SilentWriters struct {
	Writers []string
	Missed  int
}

func (e *SilentWriters) Error() string {
	return "claims: no renewal answer from " + strings.Join(e.Writers, ", ")
}

func (p *ReleasePass) renew(ctx context.Context, area string, w Writer, queue <-chan []byte) {
	boot, err := p.identify(ctx, area, w)
	again, busy, slow, missed, answered := true, 0, 0, 0, false
	for statement := range queue {
		if err == nil {
			var replaced bool
			replaced, err = p.send(ctx, w.IP, boot.Boot, statement)
			if replaced && again {
				again = false
				if w, err = p.current(ctx, area, w); err == nil {
					if boot, err = p.identify(ctx, area, w); err == nil {
						_, err = p.send(ctx, w.IP, boot.Boot, statement)
					}
				}
				replaced = err != nil
			}
			switch {
			case err == nil:
				busy, answered = 0, true
				continue
			case errors.Is(err, cj.ErrOwnerProof) && !replaced:
				// The owner answered and refused this tenant. It logs why.
				busy, err = 0, nil
				continue
			case errors.Is(err, cj.ErrStoreUnavailable):
				if busy++; busy < renewBusyLimit {
					err = nil
					select {
					case <-ctx.Done():
					case <-time.After(renewBusyPause):
					}
				}
			case errors.Is(err, context.DeadlineExceeded) && !replaced && ctx.Err() == nil:
				// This tenant may be the slow one, for example behind a lock on its rows.
				if slow++; slow < renewBusyLimit {
					err = nil
				}
			}
		}
		missed++
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.missed += missed; missed != 0 || err != nil {
		p.silent = append(p.silent, area+"/"+w.Name)
	}
	if answered {
		if p.answered == nil {
			p.answered = map[string][]Writer{}
		}
		p.answered[area] = append(p.answered[area], w)
	}
}

// renewOn sends one release to a boot proved earlier in this pass. The connection
// proves the same key again before anything is sent. replaced reports that this
// proof failed: another process answers at the address.
func (c *OwnerClient) renewOn(ctx context.Context, ip string, boot cj.OwnerBoot, keys cj.CollectorKeys, statement []byte) (replaced bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, renewTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	payload, err := cj.NewOwnerChallenge(boot, deadline.UTC(), statement)
	if err != nil {
		return false, err
	}
	request, err := c.sign(ctx, cj.PurposeRenew, payload)
	if err != nil {
		return false, err
	}
	_, peer, err := c.call(ctx, ip, boot, keys, "renew", request)
	if err != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	return errors.Is(err, cj.ErrOwnerProof) && peer == cj.OwnerBoot{}, err
}

// current finds the same pod in a new inventory, where its container may have restarted.
func (c *OwnerClient) current(ctx context.Context, area string, w Writer) (Writer, error) {
	writers, err := c.inventory(ctx)
	if err != nil {
		return w, err
	}
	i := slices.IndexFunc(writers[area], func(v Writer) bool { return v.Name == w.Name && v.UID == w.UID })
	if i < 0 {
		return w, cj.ErrOwnerProof
	}
	return writers[area][i], nil
}

// passKeys reads each public key once per pass. A pass is far shorter than the
// endorsement that the same key signed.
func passKeys(keys cj.CollectorKeys) cj.CollectorKeys {
	var mu sync.Mutex
	seen := map[string]ed25519.PublicKey{}
	return cj.CollectorKeys{Stored: keys.Stored, Live: func(kid string) (ed25519.PublicKey, error) {
		mu.Lock()
		defer mu.Unlock()
		if key, ok := seen[kid]; ok {
			return key, nil
		}
		key, err := keys.Live(kid)
		if err == nil {
			seen[kid] = key
		}
		return key, err
	}}
}
