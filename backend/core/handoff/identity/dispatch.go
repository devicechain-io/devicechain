// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rsa"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

const maxDispatchScopes = 256

func OwnerProducer(b cj.OwnerBoot, public ed25519.PublicKey) h.Producer {
	return h.Producer{Workload: b.Area, Release: b.Release, PodUID: b.PodUID, BootID: b.KeyID, KeyID: BootKeyID(public)}
}

type dispatchEntry struct {
	ready   chan struct{}
	cert    h.Certification
	retired bool
}

// DispatchClient belongs to one owner process. Only Prepare can use the network.
// Prepare can refresh trusted instance keys. Local never calls the key follower.
type DispatchClient struct {
	boot   func(time.Time) (cj.OwnerBoot, ed25519.PublicKey, error)
	issuer func() string // the trusted key holder's own name, "" until it is known
	key    func(string) *rsa.PublicKey
	fetch  func(context.Context, cj.DispatchScope, h.Producer) (h.Certification, error)
	mu     sync.Mutex
	scopes map[cj.DispatchScope]*dispatchEntry
}

func NewDispatchClient(owner *cj.OwnerProcess, issuer func() string, key func(string) *rsa.PublicKey) *DispatchClient {
	if !control.Enforced || owner == nil || issuer == nil || key == nil {
		return nil
	}
	return &DispatchClient{boot: owner.DispatchBoot, issuer: issuer, key: key, fetch: owner.RequestDispatch, scopes: make(map[cj.DispatchScope]*dispatchEntry)}
}

// Local refuses cold, refreshing and nearly expired credentials under a gate lock.
func (d *DispatchClient) Local(s cj.DispatchScope, now time.Time) (h.Certification, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := d.scopes[s]; e != nil && e.ready == nil && d.usable(e.cert, now) {
		return e.cert, nil
	}
	return h.Certification{}, cj.ErrOwnerProof
}

func (d *DispatchClient) usable(c h.Certification, now time.Time) bool {
	wall := time.Now()
	b, pub, err := d.boot(wall)
	return err == nil && c.Producer == OwnerProducer(b, pub) &&
		!now.Before(c.IssuedAt) && !wall.Before(c.IssuedAt) &&
		wall.Add(cj.OwnerClockSkew).Before(c.ValidUntil) && now.Add(cj.OwnerClockSkew).Before(c.ValidUntil)
}

// Prepare joins an outstanding request. A failed exchange (including an old
// replica's 404) leaves no negative cache entry. Retry on the next pass.
func (d *DispatchClient) Prepare(ctx context.Context, s cj.DispatchScope) error {
	boot, pub, err := d.boot(time.Now())
	want := s.Expected(OwnerProducer(boot, pub))
	want.Issuer = d.issuer()
	if err != nil || want.Issuer == "" || !OwnerScope(want) {
		return cj.ErrOwnerProof
	}
	d.mu.Lock()
	now := time.Now()
	for k, e := range d.scopes {
		if k.Tenant == s.Tenant && k.Incarnation != s.Incarnation {
			if k.Incarnation > s.Incarnation {
				d.mu.Unlock()
				return cj.ErrOwnerProof
			}
			e.retired = true
		}
		if e.ready == nil && (e.retired || !now.Add(cj.OwnerClockSkew).Before(e.cert.ValidUntil) || e.cert.Producer != want.Producer) {
			delete(d.scopes, k)
		}
	}
	if e := d.scopes[s]; e != nil {
		wait := e.ready
		d.mu.Unlock()
		if wait != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-wait:
			}
		}
		_, err := d.Local(s, time.Now())
		return err
	}
	if len(d.scopes) >= maxDispatchScopes {
		d.mu.Unlock()
		return cj.ErrOwnerProof
	}
	e := &dispatchEntry{ready: make(chan struct{})}
	d.scopes[s] = e
	d.mu.Unlock()

	cert, err := d.fetch(ctx, s, want.Producer)
	if err == nil {
		err = VerifyDispatch(cert, want, d.key(cert.IssuerKeyID), time.Now())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	close(e.ready)
	if err != nil || e.retired || !d.usable(cert, time.Now()) {
		delete(d.scopes, s)
		return cj.ErrOwnerProof
	}
	e.ready, e.cert = nil, cert
	return nil
}
