// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

const (
	frontendAuthQueue           = "dc-device-mqtt5-frontend"
	frontendAuthMaxInFlight     = 16
	maxFrontendAuthRequestBytes = 1 << 20
	maxFrontendAuthReplyBytes   = 64 << 10
)

type frontendAuthReply struct {
	SuffixLimit int    `json:"suffixLimit,omitempty"`
	Probe       string `json:"probe,omitempty"`
	JWT         string `json:"jwt,omitempty"`
	Error       string `json:"error,omitempty"`
}

type frontendTokenStatus interface {
	DeviceTokenQuarantineStatus(context.Context, string) (*model.DeviceTokenTombstone, *model.TokenQuarantinedError, error)
}

// ServeFrontend starts the staged MQTT 5 authorization and health subscriptions.
// The APP broker administrator must already have provisioned the replay stream and
// scoped NATS grant. The responder never creates the stream or handles plaintext.
func (c *CalloutResponder) ServeFrontend(seed, frontendPublic string) error {
	if !nkeys.IsValidPublicCurveKey(frontendPublic) {
		return errors.New("invalid MQTT 5 listener curve public key")
	}
	codec, err := natsauth.NewXKeyCodec(seed)
	if err != nil {
		return err
	}
	tokenStatus, ok := c.api.(frontendTokenStatus)
	if !ok {
		return errors.New("MQTT 5 authorization requires device token quarantine status")
	}
	// frontendMu, not mu, is held across the broker round trips below: mu is the lock the
	// broker callout's dispatch takes for every device connect, which a slow replay-stream read
	// must not stall. A Stop meanwhile waits on frontendMu and then ends what this started.
	c.frontendMu.Lock()
	defer c.frontendMu.Unlock()
	c.mu.Lock()
	stopped := c.stopped
	c.mu.Unlock()
	if stopped || len(c.frontendSubs) != 0 {
		return errors.New("MQTT 5 authorization responder cannot start in its current state")
	}

	js, err := c.conn.JetStream()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.base, messaging.MQTT5DoorWindow)
	defer cancel()
	nonces := messaging.MQTT5ReplayStream(c.instanceId)
	info, err := js.StreamInfo(nonces, nats.Context(ctx))
	if err != nil {
		return fmt.Errorf("read MQTT 5 authorization replay stream: %w", err)
	}
	if err := checkFrontendReplayStore(info.Config, c.instanceId); err != nil {
		return err
	}

	subscribe := func(subject string, probe bool, slots, pending, pendingBytes int) (*nats.Subscription, error) {
		budget := make(chan struct{}, slots)
		sub, err := messaging.QueueSubscribeSynced(c.conn, subject, frontendAuthQueue, func(msg *nats.Msg) {
			c.dispatchFrontend(msg, probe, budget, codec, frontendPublic, js, nonces, tokenStatus)
		})
		if err != nil {
			return nil, err
		}
		if err := sub.SetPendingLimits(pending, pendingBytes); err != nil {
			return nil, errors.Join(err, sub.Unsubscribe())
		}
		return sub, nil
	}
	auth, err := subscribe(messaging.MQTT5AuthorizeSubject(c.instanceId), false, frontendAuthMaxInFlight, 64, 2<<20)
	if err != nil {
		return err
	}
	// Health has independent capacity and can answer only after CONNECT interest exists.
	health, err := subscribe(messaging.MQTT5HealthSubject(c.instanceId), true, 1, 4, 16<<10)
	if err != nil {
		return errors.Join(err, auth.Unsubscribe())
	}
	c.frontendSubs = []*nats.Subscription{auth, health}
	return nil
}

func checkFrontendReplayStore(cfg nats.StreamConfig, instance string) error {
	if !slices.Equal(cfg.Subjects, []string{messaging.MQTT5NonceSubject(instance, "*")}) ||
		cfg.Storage != nats.FileStorage || cfg.Retention != nats.LimitsPolicy || cfg.Discard != nats.DiscardNew ||
		cfg.MaxAge != 3*messaging.MQTT5DoorWindow || cfg.MaxBytes != 2<<20 || cfg.MaxMsgsPerSubject != 1 ||
		!cfg.DenyDelete || !cfg.DenyPurge || !cfg.DiscardNewPerSubject ||
		cfg.AllowRollup || cfg.AllowMsgTTL || cfg.SubjectDeleteMarkerTTL != 0 || cfg.Sealed || cfg.NoAck ||
		cfg.SubjectTransform != nil || cfg.RePublish != nil || cfg.Mirror != nil || len(cfg.Sources) != 0 {
		return errors.New("MQTT 5 authorization needs a bounded discard-new replay stream")
	}
	return nil
}

func (c *CalloutResponder) dispatchFrontend(msg *nats.Msg, probe bool, budget chan struct{}, codec *natsauth.XKeyCodec,
	frontendPublic string, js nats.JetStreamContext, nonces string, tokenStatus frontendTokenStatus) {
	if msg.Reply == "" || len(msg.Data) > maxFrontendAuthRequestBytes {
		return
	}
	// A callback can arrive while the subscriptions are being confirmed; it waits for
	// ServeFrontend to finish, and is dropped if the start did not complete.
	c.frontendMu.Lock()
	ready := len(c.frontendSubs) != 0
	c.frontendMu.Unlock()
	if !ready {
		return
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	select {
	case budget <- struct{}{}:
		c.wg.Add(1)
		c.mu.Unlock()
	default:
		c.mu.Unlock()
		return
	}
	go func() {
		defer func() {
			<-budget
			c.wg.Done()
		}()
		plain, err := codec.Open(msg.Data, frontendPublic)
		if err != nil {
			return
		}
		defer clear(plain)
		var req messaging.MQTT5DoorRequest
		defer func() { clear(req.Password) }()
		decoder := json.NewDecoder(bytes.NewReader(plain))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			return
		}
		if !req.Valid(c.instanceId, msg.Reply, time.Now()) || req.Probe != probe {
			return
		}
		if probe && (req.Username != "" || req.ClientID != "" || len(req.Password) != 0) {
			return
		}

		ctx, cancel := context.WithDeadline(c.base, req.Deadline)
		defer cancel()
		// The nonce CAS is shared across all responder replicas. Missing replay
		// infrastructure, a duplicate, and an ambiguous write all withhold a grant.
		ack, err := js.Publish(messaging.MQTT5NonceSubject(c.instanceId, req.UserNkey), []byte("1"),
			nats.Context(ctx), nats.ExpectStream(nonces), nats.ExpectLastSequencePerSubject(0))
		if err != nil || ack.Stream != nonces || ack.Sequence == 0 || ack.Duplicate {
			return
		}
		reply := frontendAuthReply{Probe: req.UserNkey}
		if !probe {
			reply = c.authorizeFrontend(ctx, req, tokenStatus)
		}
		body, err := json.Marshal(reply)
		if err != nil {
			return
		}
		defer clear(body)
		sealed, err := codec.Seal(body, frontendPublic)
		if err == nil && ctx.Err() == nil && len(sealed) <= maxFrontendAuthReplyBytes {
			_ = msg.Respond(sealed)
		}
	}()
}

func (c *CalloutResponder) authorizeFrontend(ctx context.Context, in messaging.MQTT5DoorRequest,
	tokenStatus frontendTokenStatus) frontendAuthReply {
	if strings.HasSuffix(in.Username, ":"+X509Username) {
		return frontendAuthReply{Error: genericAuthFailure}
	}
	var req jwt.AuthorizationRequest
	req.UserNkey = in.UserNkey
	req.ConnectOptions.Username = in.Username
	req.ConnectOptions.Password = string(in.Password)
	req.ClientInformation.MQTT = in.ClientID
	checkToken := func(ctx context.Context, token string) error {
		_, refusal, err := tokenStatus.DeviceTokenQuarantineStatus(ctx, token)
		if err != nil {
			return err
		}
		// An approved recovery can have a new live device and a settled tombstone.
		// A token still draining cannot open a Preview session.
		if refusal != nil && refusal.Draining {
			return refusal
		}
		return nil
	}
	token, denial := c.authorizeWithin(ctx, req, true, "", &calloutObs{}, checkToken)
	if denial != "" {
		return frontendAuthReply{Error: denial}
	}
	limit := DefaultMaxSessionsPerDevice
	if c.sessions != nil {
		limit = c.sessions.max
	}
	return frontendAuthReply{JWT: token, SuffixLimit: limit}
}
