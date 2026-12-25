// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"golang.org/x/sync/singleflight"
)

// DownlinkAuthorizer also answers which control mode a tenant is in now. A CONNECT grant cannot:
// it outlives the moment it was issued, and the tenant can be staged or activated meanwhile.
type DownlinkAuthorizer interface {
	Authorizer
	// DownlinkMode reads the mode from the owner's durable policy. A tenant that is staged, or
	// whose policy cannot be read, is an error and never SHADOW.
	DownlinkMode(ctx context.Context, tenant string) (control.Mode, error)
}

var _ DownlinkAuthorizer = (*CalloutAuthorizer)(nil)

var errModeUnavailable = errors.New("the tenant's control mode could not be read")

// DownlinkMode implements DownlinkAuthorizer over the authorization door.
func (a *CalloutAuthorizer) DownlinkMode(ctx context.Context, tenant string) (control.Mode, error) {
	if tenant == "" {
		return "", errModeUnavailable
	}
	data, key, err := a.ask(ctx, messaging.MQTT5DoorRequest{PolicyTenant: tenant})
	if err != nil {
		return "", err
	}
	defer clear(data)
	var rep authReply
	// The echoed key ties the answer to this question, as it does for a probe.
	if err := json.Unmarshal(data, &rep); err != nil || rep.Probe != key || rep.Error != "" || rep.Mode == "" {
		return "", errModeUnavailable
	}
	return rep.Mode, nil
}

// RecheckDownlinks makes every downlink, and every CONNECT once it is authorized, wait for a current
// SHADOW answer for its tenant. New calls it in a build that can enforce. It only ever makes the
// listener stricter. Call it before Serve.
func (s *Server) RecheckDownlinks() error {
	auth, ok := s.auth.(DownlinkAuthorizer)
	if !ok {
		return errors.New("frontend: this build can enforce control claims and needs an authorizer that reads a tenant's control mode")
	}
	s.downlinkModes = &downlinkModes{read: auth.DownlinkMode, base: s.ctx}
	return nil
}

// downlinkModes shares one answer per tenant between its connections, for at most
// messaging.MQTT5DownlinkPolicyLease from the moment the question was asked. Only answers are
// kept: a failure reaches the callers that waited for it and the next downlink asks again.
type downlinkModes struct {
	read  func(context.Context, string) (control.Mode, error)
	base  context.Context
	reads singleflight.Group

	mu      sync.Mutex
	known   map[string]downlinkMode
	sealed  map[string]time.Time // completion horizon for the local monotonic wait
	pending map[string]struct{}  // an ask can outlive the socket that needed it
}

type downlinkMode struct {
	mode  control.Mode
	until time.Time
}

// shadow reports whether a downlink may be written, or a session opened, for the tenant, and
// until when.
func (m *downlinkModes) shadow(ctx context.Context, tenant string) (time.Time, bool) {
	if tenant == "" {
		return time.Time{}, false
	}
	m.mu.Lock()
	answer, ok := m.known[tenant]
	_, sealed := m.sealed[tenant]
	m.mu.Unlock()
	if sealed {
		return time.Time{}, false
	}
	if ok && time.Now().Before(answer.until) {
		return answer.until, answer.mode == control.ModeShadow
	}
	select {
	case <-ctx.Done():
		return time.Time{}, false
	case result := <-m.reads.DoChan(tenant, func() (any, error) { return m.ask(tenant) }):
		if result.Err != nil {
			return time.Time{}, false
		}
		answer = result.Val.(downlinkMode)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, sealed = m.sealed[tenant]
	return answer.until, !sealed && answer.mode == control.ModeShadow && time.Now().Before(answer.until)
}

func (m *downlinkModes) ask(tenant string) (downlinkMode, error) {
	m.mu.Lock()
	if _, sealed := m.sealed[tenant]; sealed {
		m.mu.Unlock()
		return downlinkMode{}, errModeUnavailable
	}
	if m.pending == nil {
		m.pending = make(map[string]struct{})
	}
	m.pending[tenant] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.pending, tenant)
		m.mu.Unlock()
	}()
	until := time.Now().Add(messaging.MQTT5DownlinkPolicyLease)
	ctx, cancel := context.WithDeadline(m.base, until)
	defer cancel()
	mode, err := m.read(ctx, tenant)
	if err != nil {
		return downlinkMode{}, err
	}
	answer := downlinkMode{mode: mode, until: until}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, sealed := m.sealed[tenant]; sealed {
		return downlinkMode{}, errModeUnavailable
	}
	if m.known == nil {
		m.known = make(map[string]downlinkMode)
	}
	// A replica holds at most maxConnections tenants. Forget the expired answers beyond that.
	if len(m.known) >= maxConnections {
		for name, old := range m.known {
			if !time.Now().Before(old.until) {
				delete(m.known, name)
			}
		}
	}
	m.known[tenant] = answer
	return answer, nil
}
