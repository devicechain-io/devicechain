// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	nats "github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/core"
)

// Ending a device's live broker sessions when its authority is withdrawn.
//
// A device authenticates ONCE, at CONNECT, and the broker then holds its session for as long
// as the JWT the auth callout minted lives. On the platform MQTT broker the identity of every
// later publish is the session's, not anything in the message body, so withdrawing a device's
// authority (a credential disabled, rotated or deleted; the device disabled or deleted) means
// nothing to a session that is already open until something ENDS that session. The broker can
// end one: a system-account request names the server and the connection. But the system
// account is a separate login this file's callers do not all hold, so ending a session is a
// REQUEST to the service that does hold it (event-sources), and this file is the wire between
// the two. It sits here, as the purge request does, because the subject and the payload have
// to agree on both sides, and the way that goes wrong is a request nobody answers.
//
// # Why a request and not an event
//
// "Fire and forget" is the wrong shape for revocation. The caller must learn that the sessions
// are gone, or that they could not be ended, so that it never reports a revocation it did not
// carry out: the reply is the answer, and no reply is an error.

const (
	// sessionKickSubjectLeaf names the operation. The instance id sits before it, so one
	// broker serving several instances (ADR-048) keeps their requests apart.
	sessionKickSubjectLeaf = ".session-kick"

	// SessionKickQueue is the queue group the responders share, so one replica of the
	// responding service answers each request.
	SessionKickQueue = "session-kick"

	// MaxSessionKickTokens bounds one request. A credential or device change names one or two
	// devices; the bound only stops a malformed request from asking the broker to be scanned
	// for an unbounded set.
	MaxSessionKickTokens = 64

	// sessionKickAttemptTimeout bounds ONE attempt. The responder pings the cluster and pages
	// every server's connection list, which on a large fleet is not instant.
	sessionKickAttemptTimeout = 20 * time.Second
	// sessionKickAttempts is how many times the requester asks before it gives up and returns
	// the error to its caller, who reports it.
	sessionKickAttempts = 3
	// sessionKickBackoff separates attempts.
	sessionKickBackoff = time.Second
)

// SessionKickSubject is the subject a session-kick request is sent on, for one instance:
// "$DC.{instance}.session-kick". Both sides derive it here. It sits under controlSubjectRoot
// for the reason tenant_purge_detect.go gives: outside every stream's capture space, so no
// stream can store a request and replay it later.
func SessionKickSubject(instanceId string) string {
	return controlSubjectRoot + instanceId + sessionKickSubjectLeaf
}

// SessionKickRequest asks for every live session of the named devices of one tenant to be
// ended. Tokens are device tokens, not client ids: the responder knows how a device's
// session is named on the broker.
type SessionKickRequest struct {
	Tenant string `json:"tenant"`
	// Reason is why the sessions are being ended, one of the SessionKick* reasons. The
	// responder logs it with every session it ends, so a kick is attributable after the fact:
	// the system-account login can end ANY connection on the broker, and a log that says only
	// "ended 3 sessions" would not let anyone tell a revocation from a misuse.
	Reason string   `json:"reason"`
	Tokens []string `json:"tokens"`
}

// The reasons a session kick may carry. A closed set, refused otherwise, so the log the
// responder writes is a vocabulary and not free text from the wire.
const (
	SessionKickCredentialChanged = "credential-changed"
	SessionKickCredentialDeleted = "credential-deleted"
	SessionKickDeviceDisabled    = "device-disabled"
	SessionKickDeviceDeleted     = "device-deleted"
	SessionKickDeviceReplaced    = "device-replaced"
	// SessionKickCertificateRevoked: an X.509 certificate the device's session was admitted on has
	// been revoked (a CA's list or the platform's own entry).
	SessionKickCertificateRevoked = "certificate-revoked"
	SessionKickCertificateRetired = "certificate-retired"
)

var sessionKickReasons = []string{
	SessionKickCredentialChanged, SessionKickCredentialDeleted,
	SessionKickDeviceDisabled, SessionKickDeviceDeleted, SessionKickDeviceReplaced,
	SessionKickCertificateRevoked, SessionKickCertificateRetired,
}

// SessionKickReply is the responder's answer. OK is true only when every server of the
// broker cluster was consulted and every session found was ended: a reply that cannot say
// that carries the reason in Error, and the requester treats it as a failure.
// MQTT5Confirmed is set after the Preview listener replicas confirm the kick.
type SessionKickReply struct {
	OK             bool   `json:"ok"`
	Kicked         int    `json:"kicked,omitempty"`
	Error          string `json:"error,omitempty"`
	MQTT5Confirmed bool   `json:"mqtt5Confirmed,omitempty"`
}

// ErrSessionKickUnavailable marks a revocation whose sessions could not be confirmed ended:
// no responder answered, the responder could not reach the broker's system account, or the
// broker cluster could not be consulted in full. The authority has been withdrawn (the
// database says so, and the next CONNECT is refused); what is NOT known is whether a session
// that was open at the time is still publishing, and the caller must say so.
var ErrSessionKickUnavailable = errors.New("the device's live broker sessions could not be confirmed ended")

// errKickBrokerDown is an attempt that was not made, or was abandoned, because this
// service's own connection to the broker is not up. Asking again cannot help until it is,
// so the requester stops at once instead of waiting out its remaining attempts.
var errKickBrokerDown = errors.New("this service's connection to the broker is down, so no request could reach " +
	"the service that ends sessions")

// ValidateSessionKick checks a request on both sides of the wire.
func ValidateSessionKick(req SessionKickRequest) error {
	if err := core.ValidateToken(req.Tenant); err != nil {
		return fmt.Errorf("session kick names an invalid tenant: %w", err)
	}
	if !slices.Contains(sessionKickReasons, req.Reason) {
		return fmt.Errorf("session kick gives no known reason (%q)", req.Reason)
	}
	if len(req.Tokens) == 0 || len(req.Tokens) > MaxSessionKickTokens {
		return fmt.Errorf("session kick names %d devices, want 1 to %d", len(req.Tokens), MaxSessionKickTokens)
	}
	for _, t := range req.Tokens {
		if err := core.ValidateToken(t); err != nil {
			return fmt.Errorf("session kick names an invalid device token: %w", err)
		}
	}
	return nil
}

// SessionKickRequester sends session-kick requests over a connection to the data-plane
// account.
type SessionKickRequester struct {
	nc              *nats.Conn
	subject         string
	previewInstance string
	// Attempts and Backoff are exported for tests, which shorten them; the defaults are the
	// constants above.
	Attempts       int
	Backoff        time.Duration
	AttemptTimeout time.Duration
}

// NewSessionKickRequester builds a requester for one instance.
func NewSessionKickRequester(nc *nats.Conn, instanceId string) *SessionKickRequester {
	return &SessionKickRequester{
		nc: nc, subject: SessionKickSubject(instanceId),
		Attempts: sessionKickAttempts, Backoff: sessionKickBackoff, AttemptTimeout: sessionKickAttemptTimeout,
	}
}

// NewPreviewSessionKickRequester uses a subject that only a Preview-aware
// responder serves, so a broker-only reply cannot confirm a Preview revocation.
func NewPreviewSessionKickRequester(nc *nats.Conn, instance string) *SessionKickRequester {
	r := NewSessionKickRequester(nc, instance)
	r.subject = MQTT5SessionKickSubject(instance)
	r.previewInstance = instance
	return r
}

// KickDeviceSessions ends every live session of the given devices of tenant, retrying a
// failed attempt, and returns nil ONLY on a confirmed reply. Any other outcome is an error
// wrapping ErrSessionKickUnavailable: nothing here ever reports success it did not observe.
func (r *SessionKickRequester) KickDeviceSessions(ctx context.Context, tenant, reason string, tokens []string) error {
	req := SessionKickRequest{Tenant: tenant, Reason: reason, Tokens: tokens}
	if err := ValidateSessionKick(req); err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	attempts := max(r.Attempts, 1)
	var last error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("%w: %v", ErrSessionKickUnavailable, errors.Join(last, ctx.Err()))
			case <-time.After(r.Backoff):
			}
			// 🔴 A CALLER IS WAITING ON THIS. A write that withdrew a device's authority has
			// already committed, and its caller is held until this returns. With the connection
			// still down after the backoff every further attempt would wait out its whole timeout
			// for a reply that cannot come (three attempts held a device delete for a minute, past
			// the ingress's own timeout, so the caller saw a gateway error instead of being told
			// the change was saved). The debt is recorded with the write, and the background
			// drain asks again once the broker is back. A connection that came back during the
			// backoff (a blip) is asked again as usual.
			if errors.Is(last, errKickBrokerDown) && !r.nc.IsConnected() {
				break
			}
		}
		last = r.once(ctx, body)
		if last == nil {
			return nil
		}
	}
	return fmt.Errorf("%w: %v", ErrSessionKickUnavailable, last)
}

func (r *SessionKickRequester) once(ctx context.Context, body []byte) error {
	if r.nc == nil {
		return errors.New("no broker connection")
	}
	ctx, cancel := context.WithTimeout(ctx, r.AttemptTimeout)
	defer cancel()
	// A request made while the connection is reconnecting is buffered and waits out its whole
	// timeout, and one in flight when the connection drops does the same. So the attempt is
	// not made while the connection is down, and is abandoned the moment it goes down. The
	// listener is registered BEFORE the status is read, so a drop between the two is seen.
	down := r.nc.StatusChanged(nats.DISCONNECTED, nats.RECONNECTING, nats.CLOSED)
	defer r.nc.RemoveStatusListener(down)
	if !r.nc.IsConnected() {
		return errKickBrokerDown
	}
	var dropped atomic.Bool
	go func() {
		for {
			select {
			case _, ok := <-down:
				if !ok {
					return
				}
				// An event is acted on only while the connection is still down when it is read:
				// one queued by a drop the connection has already recovered from would otherwise
				// abandon a request made on the recovered connection.
				if !r.nc.IsConnected() {
					dropped.Store(true)
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	var msg *nats.Msg
	var err error
	if r.previewInstance == "" {
		msg, err = r.nc.RequestWithContext(ctx, r.subject, body)
	} else {
		msg, err = previewRequest(ctx, r.nc, r.subject, MQTT5SessionKickInbox(r.previewInstance, rand.Text()), body)
	}
	if err != nil && dropped.Load() {
		return fmt.Errorf("%w (%v)", errKickBrokerDown, err)
	}
	if err != nil {
		if errors.Is(err, nats.ErrNoResponders) {
			return errors.New("no service is answering session-kick requests; event-sources needs the NATS " +
				"system-account login to end live device sessions")
		}
		return err
	}
	var reply SessionKickReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return fmt.Errorf("unreadable session-kick reply: %w", err)
	}
	if !reply.OK {
		if reply.Error == "" {
			return errors.New("the responder declined without a reason")
		}
		return errors.New(reply.Error)
	}
	if r.previewInstance != "" && !reply.MQTT5Confirmed {
		return errors.New("the responder did not confirm MQTT 5 session revocation")
	}
	return nil
}
