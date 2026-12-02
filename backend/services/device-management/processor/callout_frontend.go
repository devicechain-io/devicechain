// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"encoding/json"
	"strings"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/rs/zerolog/log"
)

// SPIKE (spike/mqtt5-frontend, not production): the MQTT 5 front end's door into the SAME device
// authorization the broker's auth callout runs.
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
// 🔴 WHAT A PRODUCTION VERSION MUST ADD (see the design note):
//   - the request carries the device password in the clear on the service plane. The broker seals its
//     request to the responder's xkey; this door must do the same (or the front end must hold a key
//     pair the responder pins), and the subject must be publishable by the front end's login ONLY.
//   - certificate connects (username {tenant}:@x509) are refused here: the front end would have to
//     forward the verified chain, and the x509 path trusts the broker's TLS termination.
const FrontendAuthorizeSubject = "dc.spike.mqtt5.authorize"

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
func (c *CalloutResponder) ServeFrontend() (*nats.Subscription, error) {
	return c.conn.QueueSubscribe(FrontendAuthorizeSubject, frontendAuthQueue, func(msg *nats.Msg) {
		select {
		case c.sem <- struct{}{}:
		default:
			c.refusedBusy.Add(1)
			replyFrontend(msg, FrontendAuthReply{Error: genericAuthFailure})
			return
		}
		go func() {
			defer func() { <-c.sem }()
			replyFrontend(msg, c.authorizeFrontend(msg.Data))
		}()
	})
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

func replyFrontend(msg *nats.Msg, r FrontendAuthReply) {
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	if err := msg.Respond(b); err != nil {
		log.Warn().Err(err).Msg("MQTT 5 front-end authorization reply failed.")
	}
}
