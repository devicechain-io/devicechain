// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
)

// ErrTenantDrainPending calls for a retry on the same boot. The local admission fence is held.
var ErrTenantDrainPending = errors.New("MQTT 5 listener still draining tenant")

// DrainTenant seals this boot to a tenant token (including its earlier incarnations) and checks
// for local quiescence. Call it only after verifying the durable device-management closure.
// A nil result is local to this boot. The caller must qualify the listener roster and policy door
// separately. A restarted listener must load the durable fences before it can be admitted.
func (s *Server) DrainTenant(tenant string) error {
	if s.downlinkModes == nil || s.cfg.Instance == "" || core.ValidateToken(tenant) != nil {
		return errModeUnavailable
	}
	m := s.downlinkModes
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errModeUnavailable
	}
	m.mu.Lock()
	until, sealed := m.sealed[tenant]
	if !sealed {
		if len(m.sealed) >= maxTrackedTenants {
			m.mu.Unlock()
			s.mu.Unlock()
			return errModeUnavailable
		}
		if m.sealed == nil {
			m.sealed = make(map[string]time.Time)
		}
		until = time.Now().Add(messaging.MQTT5DownlinkPolicyLease)
		m.sealed[tenant] = until
		delete(m.known, tenant)
	}
	_, pending := m.pending[tenant]
	m.mu.Unlock()
	var closeThese []*conn
	for c, name := range s.drainWork {
		if name == tenant {
			closeThese = append(closeThese, c)
		}
	}
	s.mu.Unlock()
	for _, c := range closeThese {
		c.cancel()
		_ = c.nc.Close()
	}
	if len(closeThese) > 0 || pending || time.Now().Before(until) {
		return ErrTenantDrainPending
	}
	return nil
}

// tenantDraining is called under s.mu so checking the seal and admitting a socket are atomic.
func (s *Server) tenantDraining(tenant string) bool {
	if s.downlinkModes == nil || tenant == "" {
		return false
	}
	m := s.downlinkModes
	m.mu.Lock()
	defer m.mu.Unlock()
	_, sealed := m.sealed[tenant]
	return sealed
}

func (c *conn) beginConnect(id string) byte {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.downlinkModes != nil && s.cfg.Instance != "" {
		parts, err := messaging.ParseDeviceClientIDFor(s.cfg.Instance, id)
		if err != nil {
			return packets.ConnackNotAuthorized
		}
		if s.tenantDraining(parts.Tenant) {
			return packets.ConnackServerUnavailable
		}
		if s.drainWork == nil {
			s.drainWork = make(map[*conn]string)
		}
		s.drainWork[c] = parts.Tenant
	}
	c.candidateID = id
	return packets.ConnackSuccess
}

func (c *conn) finishDrainWork() {
	s := c.s
	// close has already made future callbacks inert and removed subscriptions. Join an in-progress
	// delivery (including PUBACK dequeues) and any remaining socket write before retiring the work.
	c.down.mu.Lock()
	c.wmu.Lock()
	c.down.waiting, c.down.inflight, c.down.bytes = nil, nil, 0
	c.wmu.Unlock()
	c.down.mu.Unlock()
	s.mu.Lock()
	delete(s.drainWork, c)
	s.mu.Unlock()
}
