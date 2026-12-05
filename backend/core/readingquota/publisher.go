// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"context"
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	maxPublisherCapabilities = 64
	publisherConcurrency     = 4
	spendWait                = 250 * time.Millisecond
	prefetchBefore           = time.Second
	normalGrant              = 64
	minControlBackoff        = 150 * time.Millisecond
	maxControlBackoff        = 3 * time.Second
)

type sourceKey struct{ tenant, scope string }

// Publisher manages only the capabilities its workload authority mounted
// for this process. Separate, bounded control workers perform its I/O.
type Publisher struct {
	sources map[sourceKey]*publisherCredit
	active  chan struct{}
}

type publisherCredit struct {
	client *Client
	wake   chan struct{}

	mu      sync.Mutex
	changed chan struct{}
	grants  []*Reservation
	policy  Policy
	pending map[int]int
	stopped bool
}

func newPublisherCredit(client *Client) *publisherCredit {
	return &publisherCredit{client: client, wake: make(chan struct{}, 1), changed: make(chan struct{}), pending: make(map[int]int)}
}

func (s *publisherCredit) wakeWorker() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *publisherCredit) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *publisherCredit) availableLocked(now time.Time) int {
	total := 0
	for _, grant := range s.grants {
		total += grant.available(now)
	}
	return total
}

// LoadActivatedPublisher ignores quota mounts until the replay rollout has activated.
func LoadActivatedPublisher(instance string) (*Publisher, error) {
	if err := RequireReplayActivation(); err != nil {
		if os.Getenv("DC_READING_QUOTA_ENDPOINT") != "" || os.Getenv("DC_READING_QUOTA_CAPABILITIES_DIR") != "" {
			log.Info().Msg("Ignoring reading quota publisher settings until failed-event replay is activated")
		}
		return nil, nil
	}
	return LoadPublisher(instance)
}

// LoadPublisher reads a dedicated server trust bundle and the workload's
// authority-issued certificate/key pairs. Both settings absent leaves quota
// accounting disabled. A partially configured control path fails closed.
func LoadPublisher(instance string) (*Publisher, error) {
	endpoint, dir := os.Getenv("DC_READING_QUOTA_ENDPOINT"), os.Getenv("DC_READING_QUOTA_CAPABILITIES_DIR")
	if endpoint == "" && dir == "" {
		return nil, nil
	}
	if endpoint == "" || dir == "" {
		return nil, errors.New("reading quota requires an endpoint and mounted source capabilities")
	}
	roots, err := LoadTrustPool(filepath.Join(dir, "server-ca.crt"))
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	p := &Publisher{sources: make(map[sourceKey]*publisherCredit), active: make(chan struct{}, publisherConcurrency)}
	holders := make(map[string]bool)
	incarnation := newIncarnation()
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".crt") || name == "server-ca.crt" {
			continue
		}
		if len(p.sources) >= maxPublisherCapabilities {
			return nil, errors.New("too many reading quota capabilities for one process")
		}
		identity, err := tls.LoadX509KeyPair(filepath.Join(dir, name), filepath.Join(dir, strings.TrimSuffix(name, ".crt")+".key"))
		if err != nil {
			return nil, err
		}
		client, err := NewClient(endpoint, instance, identity, roots, 1, 0)
		if err != nil {
			return nil, err
		}
		client.incarnation = incarnation
		source := client.Source()
		key := sourceKey{source.Tenant, source.Scope}
		if p.sources[key] != nil || holders[source.Holder] {
			return nil, errors.New("duplicate reading quota source or workload key")
		}
		holders[source.Holder] = true
		p.sources[key] = newPublisherCredit(client)
	}
	if len(p.sources) == 0 {
		return nil, errors.New("no reading quota source capabilities mounted")
	}
	return p, nil
}

// Available reports the usable local grant balance for packing a publish batch.
func (p *Publisher) Available(tenant, scope string) int {
	source := p.sources[sourceKey{tenant, scope}]
	if source == nil {
		return 0
	}
	source.mu.Lock()
	defer source.mu.Unlock()
	available := source.availableLocked(time.Now())
	if source.policy.Generation != 0 {
		available = min(available, source.policy.Burst)
	}
	return available
}

func (p *Publisher) Spend(tenant, scope string, readings int) bool {
	return p.Debit(tenant, scope, readings) == nil
}

// Debit uses local credit or gives the control worker a short window to fund
// the request. A call that times out has spent no credit.
func (p *Publisher) Debit(tenant, scope string, readings int) error {
	source := p.sources[sourceKey{tenant, scope}]
	if source == nil || readings < 1 {
		return ErrPermission
	}
	if readings > MaxGrant {
		return ErrOversize
	}
	deadline := time.Now().Add(spendWait)
	waiting := false
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		if waiting {
			source.mu.Lock()
			source.pending[readings]--
			if source.pending[readings] == 0 {
				delete(source.pending, readings)
			}
			source.mu.Unlock()
			source.wakeWorker()
		}
	}()
	for {
		source.mu.Lock()
		now := time.Now()
		if source.policy.Generation != 0 && readings > source.policy.Burst {
			source.mu.Unlock()
			return ErrOversize
		}
		if source.stopped || !now.Before(deadline) {
			source.mu.Unlock()
			return ErrExhausted
		}
		if source.availableLocked(now) >= readings {
			left := readings
			for _, grant := range source.grants {
				n := min(left, grant.available(now))
				if n > 0 {
					grant.spendAt(now, tenant, scope, n)
					left -= n
				}
			}
			source.mu.Unlock()
			source.wakeWorker()
			return nil
		}
		if !waiting {
			source.pending[readings]++
			waiting = true
		}
		ready := source.changed
		source.mu.Unlock()
		source.wakeWorker()
		if timer == nil {
			timer = time.NewTimer(time.Until(deadline))
		}
		select {
		case <-timer.C:
			return ErrExhausted
		case <-ready:
		}
	}
}

// Run owns the publisher's control activity until ctx is canceled.
func (p *Publisher) Run(ctx context.Context) {
	var workers sync.WaitGroup
	for _, source := range p.sources {
		workers.Go(func() { p.runSource(ctx, source) })
	}
	workers.Wait()
}

func (p *Publisher) runSource(ctx context.Context, source *publisherCredit) {
	defer source.client.CloseIdleConnections()
	defer func() {
		source.mu.Lock()
		grants := source.grants
		source.grants = nil
		source.stopped = true
		source.notifyLocked()
		source.mu.Unlock()
		for _, grant := range grants {
			p.closeGrant(context.WithoutCancel(ctx), grant)
		}
	}()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	var retryAt time.Time
	backoff := minControlBackoff
	probed := false
	for ctx.Err() == nil {
		now := time.Now()
		source.mu.Lock()
		var retired []*Reservation
		grants := source.grants[:0]
		next := now.Add(time.Hour)
		for _, grant := range source.grants {
			if grant.available(now) == 0 {
				retired = append(retired, grant)
			} else {
				grants = append(grants, grant)
				if grant.deadline.Before(next) {
					next = grant.deadline
				}
			}
		}
		source.grants = grants
		available := source.availableLocked(now)
		needed := 0
		for readings := range source.pending {
			needed = max(needed, readings)
		}
		prefetch := false
		if len(grants) == 1 && grants[0].used(now) {
			grant := grants[0]
			lowAt := grant.deadline.Add(-prefetchBefore)
			prefetch = available*4 <= int(grant.grant.Tokens) || !now.Before(lowAt)
			if !prefetch && lowAt.Before(next) {
				next = lowAt
			}
		}
		fill := len(grants) < 2 && (needed > available || prefetch)
		policy := source.policy
		source.mu.Unlock()
		for _, grant := range retired {
			p.closeGrant(context.WithoutCancel(ctx), grant)
		}
		if (fill || !probed) && !now.Before(retryAt) {
			err := p.withControlSlot(ctx, func() error {
				if !probed {
					var err error
					policy, err = source.client.probe(ctx)
					if err != nil {
						return err
					}
					probed = true
					source.mu.Lock()
					source.policy = policy
					source.notifyLocked()
					source.mu.Unlock()
				}
				if !fill || needed > policy.Burst {
					return nil
				}
				minimum := max(1, needed-available)
				tokens := max(minimum, min(normalGrant, max(1, policy.Burst/2)))
				grant, err := source.client.reserve(ctx, int64(tokens), int64(minimum))
				if err != nil {
					return err
				}
				source.mu.Lock()
				source.grants = append(source.grants, grant)
				source.policy = Policy{Generation: grant.grant.Generation, Burst: grant.grant.Burst}
				source.notifyLocked()
				source.mu.Unlock()
				return nil
			})
			if err != nil {
				probed = false
				retryAt = time.Now().Add(backoff + rand.N(backoff/2))
				backoff = min(2*backoff, maxControlBackoff)
			} else {
				backoff = minControlBackoff
				retryAt = time.Time{}
				// Recompute the deadlines with the newly delivered policy or grant.
				if !fill || needed <= policy.Burst {
					continue
				}
			}
		}
		if (fill || !probed) && retryAt.After(now) && retryAt.Before(next) {
			next = retryAt
		}
		timer.Reset(time.Until(next))
		select {
		case <-ctx.Done():
		case <-source.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (p *Publisher) closeGrant(ctx context.Context, grant *Reservation) {
	_ = p.withControlSlot(ctx, func() error { return grant.Close(ctx) })
}

func (p *Publisher) withControlSlot(ctx context.Context, call func() error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.active <- struct{}{}:
		defer func() { <-p.active }()
		return call()
	}
}
