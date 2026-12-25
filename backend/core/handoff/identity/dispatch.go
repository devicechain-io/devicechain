// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rsa"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

const (
	// The cache holds every tenant of a full instance. One more evicts the oldest.
	maxDispatchTenants = 512
	// An owner may have eight connections to user-management. Its identity renewal needs one.
	maxDispatchFetches = 2
	// Ten requests at once and then nine a second stay within the 100 that user-management
	// admits from one pod in ten seconds.
	dispatchBurst = 10
	dispatchPace  = time.Second / 9
	// The sweep that sends commands goes from tenant to tenant. It waits for a credential only
	// if one can be asked for at once, and not at all while user-management does not answer.
	dispatchWait = time.Second
	// A refused tenant is not asked for again at once. A tenant in deletion may still ask how a
	// send ended.
	dispatchRetry = 5 * time.Second
	// Credentials end with the owner's endorsement, so all those fetched under one endorsement
	// end together. They are renewed early enough for one sweep more and a queue, and up to
	// dispatchSpread earlier by chance, so that tenants which once asked together do not stay so.
	dispatchMargin = 45 * time.Second
	dispatchSpread = 20 * time.Second
	dispatchFetch  = 10 * time.Second
)

func OwnerProducer(b cj.OwnerBoot, public ed25519.PublicKey) h.Producer {
	return h.Producer{Workload: b.Area, Release: b.Release, PodUID: b.PodUID, BootID: b.KeyID, KeyID: BootKeyID(public)}
}

type dispatchKey struct{ tenant, audience string }

type dispatchEntry struct {
	incarnation uint
	used        time.Time     // the last time a caller asked for it
	ready       chan struct{} // open while a request waits or is out
	prompt      bool          // that request did not have to wait
	certs       map[h.Operation]dispatchCert
	refused     map[h.Operation]time.Time // by the first operation asked for
}

type dispatchCert struct {
	h.Certification
	renew time.Time
}

type dispatchJob struct {
	entry    *dispatchEntry
	tenant   cj.DispatchTenant
	ops      []h.Operation
	producer h.Producer
	issuer   string
}

// DispatchClient belongs to one owner process. Only Prepare can start a request, and it runs
// in the background. Prepare can refresh trusted instance keys. Local never calls the key follower.
type DispatchClient struct {
	boot    func(time.Time) (cj.OwnerBoot, ed25519.PublicKey, error)
	issuer  func() string // the trusted key holder's own name, "" until it is known
	key     func(string) *rsa.PublicKey
	fetch   func(context.Context, cj.DispatchTenant, []h.Operation, h.Producer) ([]h.Certification, error)
	mu      sync.Mutex
	tenants map[dispatchKey]*dispatchEntry
	queue   []dispatchJob // in the order asked
	workers int
	paced   time.Time // when the next request may start, if no burst is left
	silent  bool      // a caller waited in vain, and no request was answered since
}

func NewDispatchClient(owner *cj.OwnerProcess, issuer func() string, key func(string) *rsa.PublicKey) *DispatchClient {
	if !control.Enforced || owner == nil || issuer == nil || key == nil {
		return nil
	}
	return newDispatchClient(owner.DispatchBoot, issuer, key, owner.RequestDispatch)
}

func newDispatchClient(boot func(time.Time) (cj.OwnerBoot, ed25519.PublicKey, error), issuer func() string, key func(string) *rsa.PublicKey,
	fetch func(context.Context, cj.DispatchTenant, []h.Operation, h.Producer) ([]h.Certification, error)) *DispatchClient {
	return &DispatchClient{boot: boot, issuer: issuer, key: key, fetch: fetch, tenants: make(map[dispatchKey]*dispatchEntry)}
}

// Local refuses cold and nearly expired credentials under a gate lock.
func (d *DispatchClient) Local(s cj.DispatchScope, now time.Time) (h.Certification, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := d.tenants[dispatchKey{s.Tenant, s.Audience}]; e != nil && e.incarnation == s.Incarnation {
		if c, ok := e.certs[s.Operation]; ok && d.usable(c, now) {
			e.used = time.Now()
			return c.Certification, nil
		}
	}
	return h.Certification{}, cj.ErrOwnerProof
}

func (d *DispatchClient) usable(c dispatchCert, now time.Time) bool {
	wall := time.Now()
	b, pub, err := d.boot(wall)
	return err == nil && c.Producer == OwnerProducer(b, pub) &&
		!now.Before(c.IssuedAt) && !wall.Before(c.IssuedAt) &&
		wall.Add(cj.OwnerClockSkew).Before(c.ValidUntil) && now.Add(cj.OwnerClockSkew).Before(c.ValidUntil)
}

// Prepare succeeds if every operation of one tenant is usable. It asks for all that are due
// with one request, and waits for that only if it can start at once. Otherwise the command
// stays queued, and a later pass finds the credentials.
func (d *DispatchClient) Prepare(ctx context.Context, t cj.DispatchTenant, ops ...h.Operation) error {
	boot, pub, err := d.boot(time.Now())
	producer, issuer := OwnerProducer(boot, pub), d.issuer()
	if err != nil || issuer == "" || slices.ContainsFunc(ops, func(op h.Operation) bool { return !OwnerScope(t.Scope(op).Expected(producer)) }) {
		return cj.ErrOwnerProof
	}
	ctx, cancel := context.WithTimeout(ctx, dispatchWait)
	defer cancel()
	k := dispatchKey{t.Tenant, t.Audience}
	for {
		d.mu.Lock()
		e, now := d.tenants[k], time.Now()
		if e == nil || e.incarnation < t.Incarnation {
			e = d.admit(k, t.Incarnation)
		}
		if e == nil || e.incarnation != t.Incarnation {
			d.mu.Unlock()
			return cj.ErrOwnerProof
		}
		e.used = now
		due := slices.DeleteFunc(slices.Clone(ops), func(op h.Operation) bool { return now.Before(e.certs[op].renew) && d.usable(e.certs[op], now) })
		serves := !slices.ContainsFunc(due, func(op h.Operation) bool { return !d.usable(e.certs[op], now) })
		if e.ready == nil && len(due) != 0 && !now.Before(e.refused[due[0]].Add(dispatchRetry)) {
			e.prompt = len(d.queue) == 0 && d.workers < maxDispatchFetches && d.pace(now) == 0
			e.ready = make(chan struct{})
			d.queue = append(d.queue, dispatchJob{e, t, due, producer, issuer})
			if d.workers < maxDispatchFetches {
				d.workers++
				go d.work()
			}
		}
		ready, wait := e.ready, e.prompt && !d.silent
		d.mu.Unlock()
		if serves {
			return nil
		}
		if ready == nil || !wait {
			return cj.ErrOwnerProof
		}
		select {
		case <-ready:
		case <-ctx.Done():
			d.mu.Lock()
			d.silent = d.silent || errors.Is(ctx.Err(), context.DeadlineExceeded)
			d.mu.Unlock()
			return cj.ErrOwnerProof
		}
	}
}

// pace is how long the next request has to wait. The caller holds the lock.
func (d *DispatchClient) pace(now time.Time) time.Duration {
	return max(0, d.paced.Add(-(dispatchBurst-1)*dispatchPace).Sub(now))
}

// work sends the queued requests and ends with the last one.
func (d *DispatchClient) work() {
	for {
		d.mu.Lock()
		if len(d.queue) == 0 {
			d.workers--
			d.mu.Unlock()
			return
		}
		now := time.Now()
		if wait := d.pace(now); wait > 0 {
			d.mu.Unlock()
			time.Sleep(wait)
			continue
		}
		if d.paced.Before(now) {
			d.paced = now
		}
		d.paced = d.paced.Add(dispatchPace)
		j := d.queue[0]
		d.queue = d.queue[1:]
		d.mu.Unlock()

		issued, err := d.request(j)
		d.mu.Lock()
		if err != nil {
			j.entry.refused[j.ops[0]] = time.Now()
		} else {
			d.silent = false
		}
		for _, c := range issued {
			j.entry.certs[c.Operation] = c
		}
		close(j.entry.ready)
		j.entry.ready = nil
		d.mu.Unlock()
	}
}

// admit makes room for a tenant. The caller holds the lock.
func (d *DispatchClient) admit(k dispatchKey, incarnation uint) *dispatchEntry {
	if _, ok := d.tenants[k]; !ok && len(d.tenants) >= maxDispatchTenants {
		var oldest *dispatchKey
		for have, e := range d.tenants {
			if e.ready == nil && (oldest == nil || e.used.Before(d.tenants[*oldest].used)) {
				oldest = &have
			}
		}
		if oldest == nil {
			return nil
		}
		delete(d.tenants, *oldest)
	}
	e := &dispatchEntry{incarnation: incarnation, certs: make(map[h.Operation]dispatchCert), refused: make(map[h.Operation]time.Time)}
	d.tenants[k] = e
	return e
}

// request accepts all of an answer or none of it. What it accepts is due again together.
func (d *DispatchClient) request(j dispatchJob) ([]dispatchCert, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dispatchFetch)
	defer cancel()
	issued, err := d.fetch(ctx, j.tenant, j.ops, j.producer)
	if err != nil || len(issued) != len(j.ops) {
		return nil, cj.ErrOwnerProof
	}
	now, out := time.Now(), make([]dispatchCert, len(issued))
	// A short life is renewed after a third of it.
	early := min(cj.OwnerClockSkew+dispatchMargin+rand.N(dispatchSpread), issued[0].ValidUntil.Sub(now)*2/3)
	for i, c := range issued {
		out[i] = dispatchCert{c, c.ValidUntil.Add(-early)}
		want := j.tenant.Scope(j.ops[i]).Expected(j.producer)
		want.Issuer = j.issuer
		if VerifyDispatch(c, want, d.key(c.IssuerKeyID), now) != nil || !d.usable(out[i], now) {
			return nil, cj.ErrOwnerProof
		}
	}
	return out, nil
}
