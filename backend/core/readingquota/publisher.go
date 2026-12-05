// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"context"
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxPublisherCapabilities = 64
	publisherConcurrency     = 4
)

type sourceKey struct{ tenant, scope string }

// Publisher manages only the capabilities its workload authority mounted
// for this process. Its publish callbacks do not parse credentials or do I/O.
type Publisher struct {
	sources map[sourceKey]*publisherCredit
	active  chan struct{}
}

type publisherCredit struct {
	client *Client
	wake   chan *Reservation
	grant  atomic.Pointer[Reservation]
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
		source := client.Source()
		key := sourceKey{source.Tenant, source.Scope}
		if p.sources[key] != nil || holders[source.Holder] {
			return nil, errors.New("duplicate reading quota source or workload key")
		}
		holders[source.Holder] = true
		p.sources[key] = &publisherCredit{client: client, wake: make(chan *Reservation, 1)}
	}
	if len(p.sources) == 0 {
		return nil, errors.New("no reading quota source capabilities mounted")
	}
	return p, nil
}

// Spend returns immediately. An eligible publish that finds no locally
// available grant requests replenishment through the bounded control workers.
func (p *Publisher) Spend(tenant, scope string, readings int) bool {
	source := p.sources[sourceKey{tenant, scope}]
	if source == nil || readings < 1 || readings > MaxGrant {
		return false
	}
	grant := source.grant.Load()
	if grant.Spend(tenant, scope, readings) {
		return true
	}
	select {
	case source.wake <- grant:
	default:
	}
	return false
}

// Run owns the publisher's control activity until ctx is canceled.
// A buffered wake per capability coalesces concurrent replenishment requests.
func (p *Publisher) Run(ctx context.Context) {
	var workers sync.WaitGroup
	for _, source := range p.sources {
		workers.Go(func() { p.runSource(ctx, source) })
	}
	workers.Wait()
}

func (p *Publisher) runSource(ctx context.Context, source *publisherCredit) {
	defer source.client.CloseIdleConnections()
	timer := time.NewTimer(0)
	timer.Stop()
	defer timer.Stop()
	closeGrant := func() {
		if old := source.grant.Swap(nil); old != nil {
			// Close remains bounded and can settle after shutdown begins.
			p.active <- struct{}{}
			_ = old.Close(context.WithoutCancel(ctx))
			<-p.active
		}
	}
	defer closeGrant()
	probed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			closeGrant()
		case observed := <-source.wake:
			if source.grant.Load() != observed {
				continue
			}
			timer.Stop()
			closeGrant()
			select {
			case <-ctx.Done():
				return
			case p.active <- struct{}{}:
			}
			if !probed {
				probed = source.client.Probe(ctx) == nil
				if !probed {
					<-p.active
					continue
				}
			}
			grant, err := source.client.Reserve(ctx, MaxGrant)
			<-p.active
			if err == nil {
				source.grant.Store(grant)
				timer.Reset(time.Until(grant.deadline))
			} else {
				probed = false
			}
		}
	}
}
