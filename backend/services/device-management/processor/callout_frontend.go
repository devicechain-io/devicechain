// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"encoding/json"
	"errors"
	"strings"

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

// FrontendAuthRequest is the front end's authorization request. The front end declares its own copy
// of this shape (it must not import this service).
type FrontendAuthRequest struct {
	Username string `json:"username"`
	Password []byte `json:"password,omitempty"`
	ClientID string `json:"clientId"`
	UserNkey string `json:"userNkey"`
}

// FrontendAuthReply carries exactly one of JWT (granted) and Error (the generic refusal).
type FrontendAuthReply struct {
	JWT   string `json:"jwt,omitempty"`
	Error string `json:"error,omitempty"`
}

// ServeFrontend subscribes the responder to the front end's authorization subject. It shares the
// responder's in-flight bound: a request over it is refused at once, as the broker's are.
func (c *CalloutResponder) ServeFrontend(seed, frontendPublic string) (*nats.Subscription, error) {
	if !nkeys.IsValidPublicCurveKey(frontendPublic) {
		return nil, errors.New("invalid MQTT 5 front-end curve public key")
	}
	codec, err := natsauth.NewXKeyCodec(seed)
	if err != nil {
		return nil, err
	}
	reply := func(msg *nats.Msg, r FrontendAuthReply) {
		replyFrontend(msg, r, codec, frontendPublic)
	}
	sub, err := messaging.QueueSubscribeSynced(c.conn, messaging.MQTT5AuthorizeSubject(c.instanceId), frontendAuthQueue, func(msg *nats.Msg) {
		if msg.Reply == "" || len(msg.Data) > maxFrontendAuthRequestBytes {
			return
		}
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return
		}
		select {
		case c.sem <- struct{}{}:
			c.wg.Add(1)
			c.mu.Unlock()
		default:
			c.mu.Unlock()
			c.refusedBusy.Add(1)
			reply(msg, FrontendAuthReply{Error: genericAuthFailure})
			return
		}
		go func() {
			defer func() {
				<-c.sem
				c.wg.Done()
			}()
			plain, err := codec.Open(msg.Data, frontendPublic)
			if err != nil {
				return
			}
			defer clear(plain)
			reply(msg, c.authorizeFrontend(plain))
		}()
	})
	if err == nil {
		c.frontendSub = sub
	}
	return sub, err
}

// authorizeFrontend decodes one request and runs it through authorizeObserved.
func (c *CalloutResponder) authorizeFrontend(data []byte) FrontendAuthReply {
	var in FrontendAuthRequest
	if err := json.Unmarshal(data, &in); err != nil || !nkeys.IsValidPublicUserKey(in.UserNkey) {
		return FrontendAuthReply{Error: genericAuthFailure}
	}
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
	userJWT, errMsg := c.authorizeObserved(req, true, "", obs)
	if errMsg != "" {
		return FrontendAuthReply{Error: errMsg}
	}
	return FrontendAuthReply{JWT: userJWT}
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
