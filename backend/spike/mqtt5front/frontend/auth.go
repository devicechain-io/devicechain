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
	Tenant  string
	Pub     []string
	Sub     []string
	Expires time.Time // zero = no expiry
}

// Authorizer decides a CONNECT.
type Authorizer interface {
	Authorize(ctx context.Context, username string, password []byte, clientID string) (*Grant, error)
}

// AuthorizeSubject is device-management's front-end authorization door
// (processor.FrontendAuthorizeSubject). Declared here too: the front end does not import the service.
const AuthorizeSubject = "dc.spike.mqtt5.authorize"

const maxAuthReplyBytes = 64 << 10

type authRequest struct {
	Username string `json:"username"`
	Password []byte `json:"password,omitempty"`
	ClientID string `json:"clientId"`
	UserNkey string `json:"userNkey"`
}

type authReply struct {
	JWT   string `json:"jwt,omitempty"`
	Error string `json:"error,omitempty"`
}

// CalloutAuthorizer asks device-management's callout responder (the same decision the broker's auth
// callout gets) and verifies the user JWT it returns before trusting a single permission in it.
type CalloutAuthorizer struct {
	NC              *nats.Conn
	IssuerPublic    string // the callout issuer account public key (auth_callout.issuer)
	Account         string // the audience the grant must name ("APP")
	Seal            *natsauth.XKeyCodec
	ResponderPublic string // the preview responder's curve public key
	Now             func() time.Time
}

// Authorize implements Authorizer.
func (a *CalloutAuthorizer) Authorize(ctx context.Context, username string, password []byte, clientID string) (*Grant, error) {
	if a.Seal == nil || !nkeys.IsValidPublicCurveKey(a.ResponderPublic) {
		return nil, errors.New("authorization encryption is not configured")
	}
	kp, err := nkeys.CreateUser()
	if err != nil {
		return nil, err
	}
	defer kp.Wipe()
	pub, err := kp.PublicKey()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(authRequest{Username: username, Password: password, ClientID: clientID, UserNkey: pub})
	if err != nil {
		return nil, err
	}
	sealed, err := a.Seal.Seal(body, a.ResponderPublic)
	clear(body)
	if err != nil {
		return nil, fmt.Errorf("seal authorization request: %w", err)
	}
	msg, err := a.NC.RequestWithContext(ctx, AuthorizeSubject, sealed)
	if err != nil {
		return nil, fmt.Errorf("authorization request: %w", err)
	}
	return a.openReply(msg.Data, pub)
}

func (a *CalloutAuthorizer) openReply(sealed []byte, userNkey string) (*Grant, error) {
	if len(sealed) > maxAuthReplyBytes {
		return nil, errors.New("authorization reply exceeds size limit")
	}
	body, err := a.Seal.Open(sealed, a.ResponderPublic)
	if err != nil {
		return nil, fmt.Errorf("open authorization reply: %w", err)
	}
	defer clear(body)
	return a.parseReply(body, userNkey)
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
	return a.verify(rep.JWT, userNkey)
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
	case uc.Expires != 0 && now().Unix() >= uc.Expires:
		return nil, errors.New("grant already expired")
	}
	g := &Grant{Tenant: uc.Name, Pub: dropMqttInternal(uc.Permissions.Pub.Allow), Sub: dropMqttInternal(uc.Permissions.Sub.Allow)}
	if uc.Expires != 0 {
		g.Expires = time.Unix(uc.Expires, 0)
	}
	return g, nil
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
