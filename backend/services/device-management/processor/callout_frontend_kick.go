// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
)

// PreviewKickTimeout bounds one request to the MQTT 5 listener replicas. A replica that went away
// leaves its membership record until the record ages out, and never answers, so without a bound
// every kick would wait for it. The serving lease holder's answer is what confirms the kick.
const PreviewKickTimeout = 3 * time.Second

// SessionEvictor removes one persistent session by the broker's digest of its client id. The
// digest is short enough for two devices' ids to share, so owner, the plain client id of the
// device the session bound is admitting, travels with it: a session is ended only when its full
// client id is one of owner's discriminated ids (messaging.DiscriminatedSessionOf).
type SessionEvictor interface {
	Evict(ctx context.Context, idHash string, owner string) (bool, error)
}

// BrokerSessionEvictor evicts from the broker's persistent session store.
type BrokerSessionEvictor struct{ Store *messaging.MqttSessionEvictor }

func (b BrokerSessionEvictor) Evict(ctx context.Context, idHash string, owner string) (bool, error) {
	return b.Store.Evict(ctx, idHash, messaging.DiscriminatedSessionOf(owner))
}

type quarantineKicker interface {
	KickQuarantinedDevice(ctx context.Context, tenant, token string, generation int64, expiresAt time.Time) error
}

// PreviewSessionKicker ends a device's sessions on the broker AND on the MQTT 5 Preview listener.
//
// A Preview grant is the device's ordinary session JWT, and the listener closes a session only at
// that JWT's expiry or when a replica is told to. So a revoked credential, a disabled or deleted
// device, or a quarantined token would otherwise keep its Preview session publishing for the
// JWT's whole life, and the quarantine would count the token's sessions as ended while one was
// still open. Both kicks run at once, and success needs both: the broker's responder confirmed,
// and every listener replica answered, or the one holding the serving lease did.
type PreviewSessionKicker struct {
	Broker   model.SessionKicker
	Conn     func() *nats.Conn
	Instance string
}

func (k PreviewSessionKicker) KickDeviceSessions(ctx context.Context, tenant, reason string, tokens []string) error {
	req := messaging.SessionKickRequest{Tenant: tenant, Reason: reason, Tokens: tokens}
	return k.both(ctx, req, func(ctx context.Context) error {
		return k.Broker.KickDeviceSessions(ctx, tenant, reason, tokens)
	})
}

func (k PreviewSessionKicker) KickQuarantinedDevice(ctx context.Context, tenant, token string, generation int64, expiresAt time.Time) error {
	broker, ok := k.Broker.(quarantineKicker)
	if !ok {
		return errors.New("the broker session kicker cannot end a quarantined token's sessions")
	}
	ctx, cancel := context.WithDeadline(ctx, expiresAt)
	defer cancel()
	req := messaging.SessionKickRequest{Tenant: tenant, Reason: messaging.SessionKickQuarantinedToken,
		Tokens: []string{token}, Generation: generation, ExpiresAt: &expiresAt}
	return k.both(ctx, req, func(ctx context.Context) error {
		return broker.KickQuarantinedDevice(ctx, tenant, token, generation, expiresAt)
	})
}

func (k PreviewSessionKicker) both(ctx context.Context, req messaging.SessionKickRequest, broker func(context.Context) error) error {
	if err := messaging.ValidateSessionKick(req); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- broker(ctx) }()
	preview := visitPreviewReplicas(ctx, k.Conn, k.Instance, messaging.MQTT5ReplicaControl{Kick: &req}, nil)
	if preview != nil {
		preview = fmt.Errorf("MQTT 5 Preview sessions could not be confirmed ended: %w", preview)
	}
	return errors.Join(<-done, preview)
}

// PreviewSessionEvictor evicts a device's least recently used session wherever it is: on the
// broker, and on the MQTT 5 Preview listener. Without it the per-device session bound is one-way
// between the doors: a Preview connect can evict a broker session, but a broker connect could not
// evict a Preview one, and the bound would admit past it.
type PreviewSessionEvictor struct {
	Broker   SessionEvictor
	Conn     func() *nats.Conn
	Instance string
}

func (e PreviewSessionEvictor) Evict(ctx context.Context, idHash string, owner string) (bool, error) {
	removed, err := e.Broker.Evict(ctx, idHash, owner)
	if err != nil {
		return false, err
	}
	kicked := 0
	if err := visitPreviewReplicas(ctx, e.Conn, e.Instance, messaging.MQTT5ReplicaControl{Evict: idHash, Owner: owner},
		func(reply messaging.MQTT5ReplicaSessions) { kicked += reply.Kicked }); err != nil {
		return removed, fmt.Errorf("MQTT 5 Preview session eviction could not be confirmed: %w", err)
	}
	return removed || kicked > 0, nil
}

func visitPreviewReplicas(ctx context.Context, conn func() *nats.Conn, instance string, request messaging.MQTT5ReplicaControl,
	visit func(messaging.MQTT5ReplicaSessions)) error {
	if !request.Valid() {
		return errors.New("invalid MQTT 5 replica request")
	}
	var nc *nats.Conn
	if conn != nil {
		nc = conn()
	}
	if nc == nil {
		return errors.New("no broker connection to reach the MQTT 5 listener")
	}
	if visit == nil {
		visit = func(messaging.MQTT5ReplicaSessions) {}
	}
	ctx, cancel := context.WithTimeout(ctx, PreviewKickTimeout)
	defer cancel()
	return messaging.VisitMQTT5Replicas(ctx, nc, instance, request, visit)
}
