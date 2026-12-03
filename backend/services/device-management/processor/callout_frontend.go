// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/rs/zerolog/log"
)

// ServeFrontend's door (messaging.MQTT5AuthorizeSubject) accepts sealed MQTT 5 Preview
// authorization requests.
//
// The broker sends its authorization request on $SYS.REQ.USER.AUTH, a subject no client may publish
// to (TestNoClientInTheCalloutAccountCanPublishARequest), so a separate process cannot reuse that
// door. This is a second door onto the same decision: the front end sends the device's CONNECT
// (username, password, client id) and a user nkey it generated for the connection; the responder
// builds the jwt.AuthorizationRequest the broker would have built and runs authorizeObserved on it —
// the deleted-tenant gate, the credential lookup and password backoff, the disabled-device check, the
// client-id pin, the erasure fence, the expiry clamp and the session bounds — and answers with the
// signed device user JWT or the generic refusal. The front end enforces the grant the JWT carries.
//
// Broker permissions must restrict publishing here to the front-end login. The responder
// authenticates each sealed request against the configured front-end curve public key.

// maxFrontendAuthRequestBytes bounds one sealed request before it is opened.
const maxFrontendAuthRequestBytes = 1 << 20

// frontendAuthQueue spreads front-end authorization requests across device-management replicas,
// as authCalloutQueue does for the broker's.
const frontendAuthQueue = "dc-device-mqtt5-frontend"

// FrontendAuthReply carries exactly one of JWT (granted) and Error (the generic refusal).
type FrontendAuthReply struct {
	SuffixLimit int    `json:"suffixLimit,omitempty"`
	Probe       string `json:"probe,omitempty"`
	JWT         string `json:"jwt,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ServeFrontend gives Preview traffic an independent, smaller authorization budget.
const frontendAuthMaxInFlight = 16

// ServeFrontend subscribes the responder to the Preview authorization door.
func (c *CalloutResponder) ServeFrontend(seed, frontendPublic string) (*nats.Subscription, error) {
	if !nkeys.IsValidPublicCurveKey(frontendPublic) {
		return nil, errors.New("invalid MQTT 5 front-end curve public key")
	}
	codec, err := natsauth.NewXKeyCodec(seed)
	if err != nil {
		return nil, err
	}
	js, err := c.conn.JetStream()
	if err != nil {
		return nil, err
	}
	nonces := messaging.MQTT5ReplayStream(c.instanceId)
	budget := make(chan struct{}, frontendAuthMaxInFlight)
	healthBudget := make(chan struct{}, 1)
	reply := func(msg *nats.Msg, r FrontendAuthReply) {
		replyFrontend(msg, r, codec, frontendPublic)
	}
	handle := func(slots chan struct{}, healthOnly bool, msg *nats.Msg) {
		if msg.Reply == "" || len(msg.Data) > maxFrontendAuthRequestBytes {
			return
		}
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return
		}
		select {
		case slots <- struct{}{}:
			c.wg.Add(1)
			c.mu.Unlock()
		default:
			c.mu.Unlock()
			return
		}
		go func() {
			defer func() {
				<-slots
				c.wg.Done()
			}()
			plain, err := codec.Open(msg.Data, frontendPublic)
			if err != nil {
				return
			}
			defer clear(plain)
			var in messaging.MQTT5DoorRequest
			if json.Unmarshal(plain, &in) != nil || !in.Valid(c.instanceId, msg.Reply, time.Now()) || (healthOnly && !in.Probe) {
				clear(in.Password)
				return
			}
			defer clear(in.Password)
			ctx, cancel := context.WithDeadline(c.base, in.Deadline)
			defer cancel()
			if err := messaging.EnsureMQTT5ReplayStore(ctx, js, c.instanceId); err != nil {
				return
			}
			// A subject CAS is shared by the entire queue group. The broker's TTL
			// outlives the request, including reasonable clock skew between pods.
			if _, err := js.Publish(messaging.MQTT5NonceSubject(c.instanceId, in.UserNkey), []byte("1"),
				nats.Context(ctx), nats.ExpectStream(nonces), nats.ExpectLastSequencePerSubject(0)); err != nil {
				return
			}
			if in.Probe {
				reply(msg, FrontendAuthReply{Probe: in.UserNkey})
				return
			}
			if ctx.Err() == nil {
				reply(msg, c.authorizeFrontend(ctx, in))
			}
		}()
	}
	sub, err := messaging.QueueSubscribeSynced(c.conn, messaging.MQTT5AuthorizeSubject(c.instanceId), frontendAuthQueue, func(msg *nats.Msg) {
		handle(budget, false, msg)
	})
	if err != nil {
		return nil, err
	}
	if err := sub.SetPendingLimits(64, 2<<20); err != nil {
		_ = sub.Unsubscribe()
		return nil, err
	}
	// Advertise this protocol's health only after its CONNECT route is active.
	health, err := messaging.QueueSubscribeSynced(c.conn, messaging.MQTT5HealthSubject(c.instanceId), frontendAuthQueue, func(msg *nats.Msg) {
		handle(healthBudget, true, msg)
	})
	if err != nil {
		_ = sub.Unsubscribe()
		return nil, err
	}
	if err := health.SetPendingLimits(4, 16<<10); err != nil {
		_ = sub.Unsubscribe()
		_ = health.Unsubscribe()
		return nil, err
	}
	c.frontendSub = sub
	c.frontendHealthSub = health
	if c.sessions != nil {
		evict := func(ctx context.Context, hash string) (bool, error) {
			var ended bool
			err := messaging.VisitMQTT5Replicas(ctx, c.conn, c.instanceId,
				messaging.MQTT5ReplicaControl{Evict: hash}, func(rep messaging.MQTT5ReplicaSessions) {
					ended = ended || rep.Kicked > 0
				})
			return ended, err
		}
		c.sessions.previewEvict.Store(&evict)
	}
	return sub, nil
}

// authorizeFrontend runs a claimed request through the existing credential policy.
func (c *CalloutResponder) authorizeFrontend(ctx context.Context, in messaging.MQTT5DoorRequest) FrontendAuthReply {
	if strings.HasSuffix(in.Username, ":@x509") {
		// Not carried through this door yet; refused rather than half-checked.
		return FrontendAuthReply{Error: genericAuthFailure}
	}
	var req jwt.AuthorizationRequest
	req.UserNkey = in.UserNkey
	req.ConnectOptions.Username = in.Username
	req.ConnectOptions.Password = string(in.Password)
	req.ClientInformation.MQTT = in.ClientID
	obs := &calloutObs{}
	userJWT, errMsg := c.authorizeObservedWithin(ctx, req, true, "", obs)
	if errMsg != "" {
		return FrontendAuthReply{Error: errMsg}
	}
	limit := DefaultMaxSessionsPerDevice
	if c.sessions != nil {
		limit = c.sessions.max
	}
	return FrontendAuthReply{JWT: userJWT, SuffixLimit: limit}
}

func replyFrontend(msg *nats.Msg, r FrontendAuthReply, codec *natsauth.XKeyCodec, frontendPublic string) {
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	b, err = codec.Seal(b, frontendPublic)
	if err != nil {
		log.Error().Err(err).Msg("MQTT 5 front-end authorization reply could not be sealed.")
		return
	}
	if err := msg.Respond(b); err != nil {
		log.Warn().Err(err).Msg("MQTT 5 front-end authorization reply failed.")
	}
}
