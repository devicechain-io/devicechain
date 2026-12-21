// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// ErrNotAuthorized is every refusal of a CONNECT, whatever the reason: the device learns nothing
// more than the broker's callout tells it.
var ErrNotAuthorized = errors.New("not authorized")

// Grant is what an authenticated connection may do: the subject patterns of its signed user JWT.
type Grant struct {
	Tenant            string
	TenantIncarnation time.Time // supplied by the stamped door for QoS 1
	Pub               []string
	Sub               []string
	Expires           time.Time
	SuffixLimit       int
}

// Authorizer decides a CONNECT.
type Authorizer interface {
	Authorize(ctx context.Context, username string, password []byte, clientID string) (*Grant, error)
}

const maxAuthReplyBytes = 64 << 10

type authReply struct {
	SuffixLimit int    `json:"suffixLimit,omitempty"`
	Probe       string `json:"probe,omitempty"`
	JWT         string `json:"jwt,omitempty"`
	Error       string `json:"error,omitempty"`
	// Mode answers a policy question. Probe echoes the question's key beside it.
	Mode control.Mode `json:"mode,omitempty"`
}

// CalloutAuthorizer asks device-management's callout responder (the same decision the broker's auth
// callout gets) and verifies the user JWT it returns before trusting a single permission in it.
type CalloutAuthorizer struct {
	NC              *nats.Conn
	Instance        string // the instance whose door (messaging.MQTT5AuthorizeSubject) is asked
	IssuerPublic    string // the callout issuer account public key (auth_callout.issuer)
	Account         string // the audience the grant must name ("APP")
	Seal            *natsauth.XKeyCodec
	ResponderPublic string // the preview responder's curve public key
	Stamped         bool   // use the door that signs the tenant incarnation
	Now             func() time.Time
}

// Authorize implements Authorizer.
func (a *CalloutAuthorizer) Authorize(ctx context.Context, username string, password []byte, clientID string) (*Grant, error) {
	data, key, err := a.ask(ctx, messaging.MQTT5DoorRequest{Username: username, Password: password, ClientID: clientID})
	if err != nil {
		return nil, err
	}
	defer clear(data)
	return a.parseReply(data, key)
}

// Probe confirms the responder can open, claim and answer a current door request.
func (a *CalloutAuthorizer) Probe(ctx context.Context) error {
	data, key, err := a.ask(ctx, messaging.MQTT5DoorRequest{Probe: true})
	if err != nil {
		return err
	}
	defer clear(data)
	var rep authReply
	if err := json.Unmarshal(data, &rep); err != nil || rep.Probe != key {
		return errors.New("incompatible MQTT 5 authorization responder")
	}
	return nil
}

func (a *CalloutAuthorizer) ask(ctx context.Context, req messaging.MQTT5DoorRequest) ([]byte, string, error) {
	if a.Seal == nil || !nkeys.IsValidPublicCurveKey(a.ResponderPublic) {
		return nil, "", errors.New("authorization encryption is not configured")
	}
	kp, err := nkeys.CreateUser()
	if err != nil {
		return nil, "", err
	}
	defer kp.Wipe()
	pub, err := kp.PublicKey()
	if err != nil {
		return nil, "", err
	}
	req.Instance = a.Instance
	req.Reply = a.NC.NewInbox()
	req.UserNkey = pub
	deadline := time.Now().Add(messaging.MQTT5DoorWindow)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	req.Deadline = deadline
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	body, err := json.Marshal(req)
	if err != nil {
		return nil, "", err
	}
	sealed, err := a.Seal.Seal(body, a.ResponderPublic)
	clear(body)
	if err != nil {
		return nil, "", fmt.Errorf("seal authorization request: %w", err)
	}
	//subconfirm:ok the sealed request below goes out on this same connection, so the server
	// reads SUB before PUB and the responder's reply cannot arrive before the subscription exists
	sub, err := a.NC.SubscribeSync(req.Reply)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = sub.Unsubscribe() }()
	if err := sub.AutoUnsubscribe(1); err != nil {
		return nil, "", err
	}
	subject := messaging.MQTT5AuthorizeSubject(a.Instance)
	switch {
	// A policy question has a route of its own, whichever CONNECT door this listener uses: no
	// responder that predates the question subscribes to it, and CONNECTs cannot crowd it out.
	case req.PolicyTenant != "":
		subject = messaging.MQTT5PolicySubject(a.Instance)
	case a.Stamped && req.Probe:
		subject = natsauth.MQTT5StampedHealthSubject(a.Instance)
	case a.Stamped:
		subject = natsauth.MQTT5StampedAuthorizeSubject(a.Instance)
	case req.Probe:
		subject = messaging.MQTT5HealthSubject(a.Instance)
	}
	if err := a.NC.PublishRequest(subject, req.Reply, sealed); err != nil {
		return nil, "", err
	}
	msg, err := sub.NextMsgWithContext(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("authorization request: %w", err)
	}
	data, err := a.openSealedReply(msg.Data)
	return data, pub, err
}

func (a *CalloutAuthorizer) openReply(sealed []byte, userNkey string) (*Grant, error) {
	body, err := a.openSealedReply(sealed)
	if err != nil {
		return nil, err
	}
	defer clear(body)
	return a.parseReply(body, userNkey)
}

func (a *CalloutAuthorizer) openSealedReply(sealed []byte) ([]byte, error) {
	if len(sealed) > maxAuthReplyBytes {
		return nil, errors.New("authorization reply exceeds size limit")
	}
	body, err := a.Seal.Open(sealed, a.ResponderPublic)
	if err != nil {
		return nil, fmt.Errorf("open authorization reply: %w", err)
	}
	return body, nil
}

func (a *CalloutAuthorizer) parseReply(body []byte, userNkey string) (*Grant, error) {
	if len(body) > maxAuthReplyBytes {
		return nil, errors.New("authorization reply exceeds size limit")
	}
	var rep authReply
	if err := json.Unmarshal(body, &rep); err != nil {
		return nil, errors.New("invalid authorization reply")
	}
	if rep.Error != "" || rep.JWT == "" {
		return nil, ErrNotAuthorized
	}
	if rep.SuffixLimit <= 0 {
		return nil, errors.New("authorization reply omitted the session limit")
	}
	grant, err := a.verify(rep.JWT, userNkey)
	if err == nil {
		grant.SuffixLimit = rep.SuffixLimit
	}
	return grant, err
}

// verify accepts a user JWT only when it is signed by the configured issuer, names this
// connection's nkey and the expected account, and is in date. DecodeUserClaims checks the
// signature against the claims' own issuer, so the issuer comparison is what binds it to OUR issuer.
func (a *CalloutAuthorizer) verify(token, userNkey string) (*Grant, error) {
	uc, err := jwt.DecodeUserClaims(token)
	if err != nil {
		return nil, fmt.Errorf("grant does not decode: %w", err)
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	switch {
	case uc.Issuer != a.IssuerPublic:
		return nil, errors.New("grant not signed by the callout issuer")
	case uc.Subject != userNkey:
		return nil, errors.New("grant is for another connection")
	case uc.Audience != a.Account:
		return nil, errors.New("grant names another account")
	case uc.NotBefore != 0 && now().Unix() < uc.NotBefore:
		return nil, errors.New("grant is not yet valid")
	case uc.Expires <= now().Unix():
		return nil, errors.New("grant missing a current expiry")
	}
	// The stamped door leaves the incarnation out when user-management could not answer for
	// it (one that predates the field, mid-upgrade). The grant still opens a QoS 0 session;
	// the listener offers QoS 1 only to a stamped grant.
	incarnation := natsauth.MQTT5TenantIncarnation(uc.Tags)
	return &Grant{Tenant: uc.Name, TenantIncarnation: incarnation, Pub: dropMqttInternal(uc.Permissions.Pub.Allow),
		Sub: dropMqttInternal(uc.Permissions.Sub.Allow), Expires: time.Unix(uc.Expires, 0)}, nil
}

// dropMqttInternal removes the NATS MQTT gateway's own delivery subjects ($MQTT.…), which mean
// nothing to this front end and must never be reachable through it.
func dropMqttInternal(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !strings.HasPrefix(s, "$") {
			out = append(out, s)
		}
	}
	return out
}
