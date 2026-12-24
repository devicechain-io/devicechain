// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"crypto/ed25519"
	"errors"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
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

// drainProbeTimeout bounds the policy question a drain answer asks.
const drainProbeTimeout = 3 * time.Second

// DrainBoot is the public identity of this boot, to be qualified independently at enrolment.
// It is empty until ServeSessionControl has given the boot its member.
func (s *Server) DrainBoot() cj.MQTT5Boot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drainKey == nil || s.member == "" {
		return cj.MQTT5Boot{}
	}
	return cj.MQTT5Boot{Member: s.member, PublicKey: [ed25519.PublicKeySize]byte(s.drainKey.Public().(ed25519.PublicKey))}
}

// AnswerMQTT5Drain answers one signed challenge for this exact boot: it drains the tenant (the
// challenge is the activation coordinator's word that the durable closure was read back), asks one
// policy question through the deployed policy door once drained, and signs what it found. live must
// resolve only the instance's activation issuer, never a key sent with the request. A build that
// cannot drain, a challenge for another boot or instance, and any failure return an error and no
// report, which the collector reads as silence.
func (s *Server) AnswerMQTT5Drain(ctx context.Context, raw []byte, live cj.KeyLookup) ([]byte, error) {
	q, err := cj.OpenMQTT5Challenge(raw, live, time.Now())
	boot := s.DrainBoot()
	if err != nil || boot == (cj.MQTT5Boot{}) || q.Boot != boot || q.Closure.Instance != s.cfg.Instance {
		return nil, cj.ErrOwnerProof
	}
	var report cj.MQTT5Report
	switch err := s.DrainTenant(q.Closure.Tenant); {
	case err == nil:
		report.Drained = true
	case !errors.Is(err, ErrTenantDrainPending):
		return nil, err
	}
	if report.Drained {
		ctx, cancel := context.WithTimeout(ctx, drainProbeTimeout)
		_, err = s.downlinkModes.read(ctx, q.Closure.Tenant)
		cancel()
		report.PolicyAnswered = err == nil
	}
	report.ObservedAt = time.Now()
	if !report.ObservedAt.Before(q.Deadline) {
		return nil, cj.ErrOwnerProof
	}
	return cj.SignMQTT5Report(raw, s.drainKey, report)
}
