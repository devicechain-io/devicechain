// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

const (
	frontendAuthQueue       = "dc-device-mqtt5-frontend"
	frontendAuthMaxInFlight = 16
	// The policy questions' own slots (messaging.MQTT5PolicySubject), per replica and shared by
	// both door generations. A listener shares one answer per tenant for
	// messaging.MQTT5DownlinkPolicyLease, so while answers succeed it asks about once per lease
	// for each tenant it serves; a failed answer is not kept, and the next downlink asks again.
	// A CONNECT burst never spends these. Sizing them under load is owed before enforcement.
	frontendPolicyMaxInFlight   = 8
	maxFrontendAuthRequestBytes = 1 << 20
	maxFrontendAuthReplyBytes   = 64 << 10
)

type frontendAuthReply struct {
	SuffixLimit int    `json:"suffixLimit,omitempty"`
	Probe       string `json:"probe,omitempty"`
	JWT         string `json:"jwt,omitempty"`
	Error       string `json:"error,omitempty"`
	// Mode answers a policy question. Probe echoes the question's key beside it.
	Mode control.Mode `json:"mode,omitempty"`
}

type frontendTokenStatus interface {
	DeviceTokenQuarantineStatus(context.Context, string) (*model.DeviceTokenTombstone, *model.TokenQuarantinedError, error)
}

// frontendPolicy is what the door reads about a tenant's control policy.
type frontendPolicy interface {
	CheckMQTT5Session(context.Context) error
	DownlinkMode(context.Context) (control.Mode, error)
}

type frontendIncarnationLookup func(context.Context, string) (time.Time, error)

// ServeFrontend starts the staged MQTT 5 authorization and health subscriptions.
// The APP broker administrator must already have provisioned the replay stream and
// scoped NATS grant. The responder never creates the stream or handles plaintext.
func (c *CalloutResponder) ServeFrontend(seed, frontendPublic string) error {
	return c.serveFrontendRoutes(seed, frontendPublic, nil)
}

// ServeStampedFrontend serves both generations of the authorization door.
func (c *CalloutResponder) ServeStampedFrontend(seed, frontendPublic string, lookup func(context.Context, string) (time.Time, error)) error {
	if lookup == nil {
		return errors.New("stamped MQTT 5 authorization requires a tenant incarnation lookup")
	}
	return c.serveFrontendRoutes(seed, frontendPublic, lookup)
}

// policyRouteRequired is whether the policy route is a condition of serving the Preview at all.
// Only a listener that can enforce asks on it, so in a build that cannot, a broker that will not
// confirm it costs no CONNECT: it is logged and the doors stay up. Tests set it.
var policyRouteRequired = control.Enforced

// sessionExclusionRequired is whether a CONNECT must pass the tenant's control policy and MQTT5
// route (CheckMQTT5Session) before it is granted. Tests set it.
var sessionExclusionRequired = control.Enforced

// policyRouteFault stands in for a broker that will not confirm the policy route. Tests only.
var policyRouteFault func() error

// serveFrontendRoutes opens the CONNECT doors, then the policy route. The policy route is
// subscribed after the doors are live and outside the lock their callbacks wait on, so its broker
// round trip never delays a CONNECT.
func (c *CalloutResponder) serveFrontendRoutes(seed, frontendPublic string, lookup frontendIncarnationLookup) error {
	policy, err := c.serveFrontend(seed, frontendPublic, lookup)
	if err != nil {
		return err
	}
	if err := policy(); err != nil {
		if policyRouteRequired {
			return fmt.Errorf("serve the MQTT 5 policy route: %w", err)
		}
		log.Warn().Err(err).Msg("MQTT 5 Preview could not serve the control-mode route; CONNECTs are unaffected, and no listener in this release asks on it.")
	}
	return nil
}

func (c *CalloutResponder) serveFrontend(seed, frontendPublic string, lookup frontendIncarnationLookup) (func() error, error) {
	if !nkeys.IsValidPublicCurveKey(frontendPublic) {
		return nil, errors.New("invalid MQTT 5 listener curve public key")
	}
	codec, err := natsauth.NewXKeyCodec(seed)
	if err != nil {
		return nil, err
	}
	tokenStatus, ok := c.api.(frontendTokenStatus)
	if !ok {
		return nil, errors.New("MQTT 5 authorization requires device token quarantine status")
	}
	if _, ok := c.api.(frontendPolicy); !ok {
		return nil, errors.New("MQTT 5 authorization requires the tenant control policy")
	}
	// A bound that evicts only broker sessions would admit past a device's Preview sessions.
	if c.sessions != nil {
		if _, ok := c.sessions.evictor.(PreviewSessionEvictor); !ok {
			return nil, errors.New("MQTT 5 authorization requires the session bound to evict Preview sessions")
		}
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
		return nil, errors.New("MQTT 5 authorization responder cannot start in its current state")
	}

	js, err := c.conn.JetStream()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(c.base, messaging.MQTT5DoorWindow)
	defer cancel()
	nonces := messaging.MQTT5ReplayStream(c.instanceId)
	info, err := js.StreamInfo(nonces, nats.Context(ctx))
	if err != nil {
		return nil, fmt.Errorf("read MQTT 5 authorization replay stream: %w", err)
	}
	if err := checkFrontendReplayStore(info.Config, c.instanceId); err != nil {
		return nil, err
	}

	subscribe := func(subject string, kind frontendDoor, stamp frontendIncarnationLookup, slots, pending, pendingBytes int) (*nats.Subscription, error) {
		budget := make(chan struct{}, slots)
		sub, err := messaging.QueueSubscribeSynced(c.conn, subject, frontendAuthQueue, func(msg *nats.Msg) {
			c.dispatchFrontend(msg, kind, budget, codec, frontendPublic, js, nonces, tokenStatus, stamp)
		})
		if err != nil {
			return nil, err
		}
		if err := sub.SetPendingLimits(pending, pendingBytes); err != nil {
			return nil, errors.Join(err, sub.Unsubscribe())
		}
		return sub, nil
	}
	type routes struct {
		auth, health string
		stamp        frontendIncarnationLookup
	}
	doors := []routes{{messaging.MQTT5AuthorizeSubject(c.instanceId), messaging.MQTT5HealthSubject(c.instanceId), nil}}
	if lookup != nil {
		doors = append(doors, routes{natsauth.MQTT5StampedAuthorizeSubject(c.instanceId), natsauth.MQTT5StampedHealthSubject(c.instanceId), lookup})
	}
	var subs []*nats.Subscription
	unwind := func(err error) error {
		for _, sub := range subs {
			err = errors.Join(err, sub.Unsubscribe())
		}
		return err
	}
	for _, door := range doors {
		auth, err := subscribe(door.auth, frontendConnectDoor, door.stamp, frontendAuthMaxInFlight, 64, 2<<20)
		if err == nil {
			subs = append(subs, auth)
			// Health has reserved capacity and waits for CONNECT interest.
			var health *nats.Subscription
			health, err = subscribe(door.health, frontendHealthDoor, door.stamp, 1, 4, 16<<10)
			if err == nil {
				subs = append(subs, health)
			}
		}
		if err != nil {
			return nil, unwind(err)
		}
	}
	c.frontendSubs = subs
	// One policy route for both CONNECT doors: a question names a tenant, not a grant generation.
	// A question carries no credential, so its pending bytes stay small. The caller opens it after
	// frontendMu is released. A Stop that has begun meanwhile leaves it closed: Stop marks itself
	// stopped before it reads frontendSubs, under the same lock this appends under.
	return func() error {
		if policyRouteFault != nil {
			if err := policyRouteFault(); err != nil {
				return err
			}
		}
		sub, err := subscribe(messaging.MQTT5PolicySubject(c.instanceId), frontendPolicyDoor, nil,
			frontendPolicyMaxInFlight, 256, 256<<10)
		if err != nil {
			return err
		}
		c.frontendMu.Lock()
		defer c.frontendMu.Unlock()
		c.mu.Lock()
		stopped := c.stopped
		c.mu.Unlock()
		if stopped || len(c.frontendSubs) == 0 {
			return sub.Unsubscribe()
		}
		c.frontendSubs = append(c.frontendSubs, sub)
		return nil
	}, nil
}

func checkFrontendReplayStore(cfg nats.StreamConfig, instance string) error {
	want := FrontendReplayStoreConfig(instance)
	if !slices.Equal(cfg.Subjects, want.Subjects) ||
		cfg.Storage != want.Storage || cfg.Retention != want.Retention || cfg.Discard != want.Discard ||
		cfg.MaxAge != want.MaxAge || cfg.MaxBytes != want.MaxBytes || cfg.MaxMsgsPerSubject != want.MaxMsgsPerSubject ||
		!cfg.DenyDelete || !cfg.DenyPurge || !cfg.DiscardNewPerSubject ||
		cfg.AllowRollup || cfg.AllowMsgTTL || cfg.SubjectDeleteMarkerTTL != 0 || cfg.Sealed || cfg.NoAck ||
		cfg.SubjectTransform != nil || cfg.RePublish != nil || cfg.Mirror != nil || len(cfg.Sources) != 0 {
		return errors.New("MQTT 5 authorization needs a bounded discard-new replay stream")
	}
	return nil
}

// frontendDoor is which of the Preview's routes a request arrived on. Each accepts one kind of
// request and drops every other as malformed.
type frontendDoor int

const (
	frontendConnectDoor frontendDoor = iota
	frontendHealthDoor
	frontendPolicyDoor
)

func (c *CalloutResponder) dispatchFrontend(msg *nats.Msg, door frontendDoor, budget chan struct{}, codec *natsauth.XKeyCodec,
	frontendPublic string, js nats.JetStreamContext, nonces string, tokenStatus frontendTokenStatus, lookup frontendIncarnationLookup) {
	if msg.Reply == "" || len(msg.Data) > maxFrontendAuthRequestBytes {
		c.dropFrontend(frontendDropMalformed)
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
		if door == frontendPolicyDoor {
			c.dropFrontend(frontendDropPolicyBusy)
		} else {
			c.dropFrontend(frontendDropBusy)
		}
		return
	}
	go func() {
		defer func() {
			<-budget
			c.wg.Done()
		}()
		plain, err := codec.Open(msg.Data, frontendPublic)
		if err != nil {
			c.dropFrontend(frontendDropMalformed)
			return
		}
		defer clear(plain)
		var req messaging.MQTT5DoorRequest
		defer func() { clear(req.Password) }()
		decoder := json.NewDecoder(bytes.NewReader(plain))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			c.dropFrontend(frontendDropMalformed)
			return
		}
		now := c.frontendClock()
		probe, policy := door == frontendHealthDoor, door == frontendPolicyDoor
		// A policy question is answered only on its own route, and that route answers nothing
		// else: a CONNECT door that took one would spend a CONNECT slot on it.
		if !req.Valid(c.instanceId, msg.Reply, now) || req.Probe != probe || (req.PolicyTenant != "") != policy {
			c.dropFrontend(frontendDropMalformed)
			return
		}
		if (probe || policy) && (req.Username != "" || req.ClientID != "" || len(req.Password) != 0) {
			c.dropFrontend(frontendDropMalformed)
			return
		}

		// The work ends MQTT5DoorClockSkew before the request's own deadline, read on this clock:
		// a listener whose clock runs behind this one by up to the allowance gives up later than
		// the deadline says, so a reply sent by then still reaches it, and a grant it will never
		// receive is not issued.
		remaining := req.Deadline.Sub(now) - messaging.MQTT5DoorClockSkew
		if remaining <= 0 {
			c.dropFrontend(ifPolicy(policy, frontendDropPolicyLate, frontendDropExpired))
			return
		}
		ctx, cancel := context.WithTimeout(c.base, remaining)
		defer cancel()
		respond := func(reply frontendAuthReply) bool {
			body, err := json.Marshal(reply)
			if err != nil {
				c.dropFrontend(frontendDropReply)
				return false
			}
			defer clear(body)
			sealed, err := codec.Seal(body, frontendPublic)
			switch {
			case ctx.Err() != nil:
				c.dropFrontend(ifPolicy(policy, frontendDropPolicyLate, frontendDropDeadline))
				return false
			case err != nil || len(sealed) > maxFrontendAuthReplyBytes:
				c.dropFrontend(frontendDropReply)
				return false
			}
			return msg.Respond(sealed) == nil
		}
		// A policy question carries no credential and its answer grants nothing. The reply is
		// sealed to the listener and tied to the question's key, so a replayed question only
		// tells the listener again what is true now. It spends no entry of the replay store.
		if policy {
			respond(c.frontendMode(ctx, req))
			return
		}
		// The checks that need no credential store run before the request claims a replay
		// entry, so a malformed username or a deleted tenant's reconnect storm spends none of
		// the shared store. Their answer is the generic refusal and carries no grant, so a
		// replayed copy of one learns nothing the first did not.
		if !probe && !c.frontendPrecheck(req) {
			respond(frontendAuthReply{Error: genericAuthFailure})
			return
		}
		// The nonce CAS is shared across all responder replicas. A duplicate gets no answer.
		// Missing replay infrastructure, a full store and an ambiguous write withhold a grant
		// but are answered with the generic refusal, so the listener fails the CONNECT at once
		// instead of waiting out its deadline.
		//
		// The claim gets half of what is left. A claim the store never acknowledges would
		// otherwise spend all of it, and the refusal that follows would find no time to be sent.
		claimCtx, claimed := context.WithTimeout(ctx, remaining/2)
		ack, err := js.Publish(messaging.MQTT5NonceSubject(c.instanceId, req.UserNkey), []byte("1"),
			nats.Context(claimCtx), nats.ExpectStream(nonces), nats.ExpectLastSequencePerSubject(0))
		claimed()
		switch {
		case isReplayClaimConflict(err) || (err == nil && ack.Duplicate):
			c.dropFrontend(frontendDropReplayed)
			return
		case err != nil || ack.Stream != nonces || ack.Sequence == 0:
			if ctx.Err() == nil {
				c.dropFrontend(frontendDropReplayStore)
			}
			respond(frontendAuthReply{Error: genericAuthFailure})
			return
		}
		if probe {
			respond(frontendAuthReply{Probe: req.UserNkey})
			return
		}
		grantCtx, slot := withSlotRecorder(ctx)
		if !respond(c.authorizeFrontendGrant(grantCtx, req, tokenStatus, lookup)) && slot.id != "" && c.sessions != nil {
			// A grant the listener never receives opens no session, so the client-id slot it
			// recorded is released. A broker session evicted to make room for it stays evicted.
			releaseCtx, stop := context.WithTimeout(c.base, messaging.MQTT5DoorWindow)
			defer stop()
			if err := c.sessions.release(releaseCtx, slot.key, slot.id, slot.grant); err != nil {
				log.Warn().Err(err).Msg("MQTT 5 Preview could not release the session slot of a grant it never delivered.")
			}
		}
	}()
}

// frontendMode answers the listener's question about one tenant. It reads the stored policy even
// in a build that cannot enforce: during an upgrade the listener may already be the newer one, and
// it closes a session it gets no SHADOW answer for.
func (c *CalloutResponder) frontendMode(ctx context.Context, req messaging.MQTT5DoorRequest) frontendAuthReply {
	policy, ok := c.api.(frontendPolicy)
	if !ok {
		return frontendAuthReply{Error: genericAuthFailure}
	}
	mode, err := policy.DownlinkMode(core.WithTenant(ctx, req.PolicyTenant))
	if err != nil {
		log.Warn().Err(err).Str("tenant", req.PolicyTenant).Msg("MQTT 5 Preview could not confirm a tenant's control mode; its downlinks are withheld.")
		return frontendAuthReply{Error: genericAuthFailure}
	}
	return frontendAuthReply{Probe: req.UserNkey, Mode: mode}
}

func (c *CalloutResponder) authorizeFrontend(ctx context.Context, in messaging.MQTT5DoorRequest,
	tokenStatus frontendTokenStatus) frontendAuthReply {
	return c.authorizeFrontendGrant(ctx, in, tokenStatus, nil)
}

func (c *CalloutResponder) authorizeFrontendGrant(ctx context.Context, in messaging.MQTT5DoorRequest,
	tokenStatus frontendTokenStatus, lookup frontendIncarnationLookup) frontendAuthReply {
	if strings.HasSuffix(in.Username, ":"+X509Username) {
		return frontendAuthReply{Error: genericAuthFailure}
	}
	var req jwt.AuthorizationRequest
	req.UserNkey = in.UserNkey
	req.ConnectOptions.Username = in.Username
	req.ConnectOptions.Password = string(in.Password)
	req.ClientInformation.MQTT = in.ClientID
	tenant, _, _ := strings.Cut(in.Username, ":")
	var stamp time.Time
	var options []natsauth.GrantOption
	if lookup != nil {
		var err error
		stamp, err = lookup(ctx, tenant)
		switch {
		case errors.Is(err, governance.ErrNoTenantIncarnation):
			return frontendAuthReply{Error: genericAuthFailure}
		case err != nil || stamp.IsZero():
			// The answer is unknown, e.g. a user-management pod that predates the incarnation
			// field during a rolling upgrade, or one that is down. The grant goes out
			// unstamped, exactly as the legacy door issues it: the listener opens a QoS 0
			// session and never offers it QoS 1.
			stamp, lookup = time.Time{}, nil
		default:
			options = append(options, natsauth.WithMQTT5TenantIncarnationFrom(&stamp))
		}
	}
	checkToken := func(ctx context.Context, token string) error {
		if sessionExclusionRequired {
			gate, ok := tokenStatus.(frontendPolicy)
			if !ok || gate.CheckMQTT5Session(ctx) != nil {
				return errors.New("MQTT 5 session exclusion unavailable")
			}
		}
		_, refusal, err := tokenStatus.DeviceTokenQuarantineStatus(ctx, token)
		if err != nil {
			return err
		}
		// An approved recovery can have a new live device and a settled tombstone.
		// A token still draining cannot open a Preview session.
		if refusal != nil && refusal.Draining {
			return refusal
		}
		if lookup != nil {
			current, err := lookup(ctx, tenant)
			switch {
			case err != nil && !errors.Is(err, governance.ErrNoTenantIncarnation):
				// Unknown again (the re-check reached a user-management pod that predates the
				// field, or one that failed): withdraw the stamp rather than the CONNECT, as
				// the first lookup does. The grant is signed after this check.
				stamp = time.Time{}
			case err != nil || !current.Equal(stamp):
				return errors.New("MQTT 5 tenant incarnation changed while authorizing device")
			}
		}
		return nil
	}
	token, denial := c.authorizeWithin(ctx, req, true, "", &calloutObs{}, checkToken, options...)
	if denial != "" {
		return frontendAuthReply{Error: denial}
	}
	limit := DefaultMaxSessionsPerDevice
	if c.sessions != nil {
		limit = c.sessions.max
	}
	return frontendAuthReply{JWT: token, SuffixLimit: limit}
}

// The reasons a Preview door request is answered without a credential decision. Each is
// counted (WithFrontendDropCounter) so a full replay store, a responder out of time and a
// listener sending garbage can be told apart from a responder that is simply not there.
const (
	frontendDropMalformed   = "malformed"    // oversized, unopenable, undecodable or not current
	frontendDropBusy        = "busy"         // every in-flight slot was taken
	frontendDropExpired     = "expired"      // no working time left before the deadline
	frontendDropReplayed    = "replayed"     // the nonce was already claimed
	frontendDropReplayStore = "replay-store" // the replay store refused the claim; answered with a refusal
	frontendDropDeadline    = "deadline"     // the decision was ready after the deadline; withheld
	frontendDropReply       = "reply"        // the reply could not be built or sealed
	// A control-mode question, told apart from a CONNECT: the listener withholds that tenant's
	// downlinks and closes the session at its next downlink that needs a fresh answer.
	frontendDropPolicyBusy = "policy-busy" // every policy slot was taken
	frontendDropPolicyLate = "policy-late" // no time was left, or the answer was ready too late
)

func ifPolicy(policy bool, onPolicy, otherwise string) string {
	if policy {
		return onPolicy
	}
	return otherwise
}

var frontendDropReasons = []string{frontendDropMalformed, frontendDropBusy, frontendDropExpired,
	frontendDropReplayed, frontendDropReplayStore, frontendDropDeadline, frontendDropReply,
	frontendDropPolicyBusy, frontendDropPolicyLate}

// frontendDropLogEvery throttles the log of the drops an operator has to act on.
const frontendDropLogEvery = 10 * time.Second

// frontendDropLog logs each operator-relevant drop reason at most once per frontendDropLogEvery,
// with the number seen since the previous line.
type frontendDropLog struct {
	mu     sync.Mutex
	last   map[string]time.Time
	unseen map[string]int
}

func (l *frontendDropLog) note(reason string, now time.Time) (int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last, l.unseen = map[string]time.Time{}, map[string]int{}
	}
	l.unseen[reason]++
	if now.Sub(l.last[reason]) < frontendDropLogEvery {
		return 0, false
	}
	n := l.unseen[reason]
	l.last[reason], l.unseen[reason] = now, 0
	return n, true
}

// WithFrontendDropCounter counts the Preview door's unanswered and refused-undecided requests by
// reason; every reason exists at zero from the call. Call it before ServeFrontend.
func (c *CalloutResponder) WithFrontendDropCounter(drops *prometheus.CounterVec) *CalloutResponder {
	for _, reason := range frontendDropReasons {
		drops.WithLabelValues(reason)
	}
	c.frontendDrops = drops
	return c
}

func (c *CalloutResponder) dropFrontend(reason string) {
	if c.frontendDrops != nil {
		c.frontendDrops.WithLabelValues(reason).Inc()
	}
	var msg string
	switch reason {
	case frontendDropReplayStore:
		msg = "MQTT 5 Preview refused device connects because the authorization replay store did not accept their claims; it may be full."
	case frontendDropDeadline, frontendDropExpired:
		msg = "MQTT 5 Preview dropped device connects that ran out of time before a decision was sent."
	case frontendDropBusy:
		msg = "MQTT 5 Preview dropped device connects because every authorization slot was in use."
	case frontendDropPolicyBusy:
		msg = "MQTT 5 Preview dropped control-mode questions because every policy slot was in use; the listeners withhold those tenants' downlinks."
	case frontendDropPolicyLate:
		msg = "MQTT 5 Preview could not answer control-mode questions in time; the listeners withhold those tenants' downlinks."
	default:
		return
	}
	if n, ok := c.frontendDropLog.note(reason, time.Now()); ok {
		log.Warn().Str("reason", reason).Int("count", n).Msg(msg)
	}
}

func (c *CalloutResponder) frontendClock() time.Time {
	if c.frontendNow != nil {
		return c.frontendNow()
	}
	return time.Now()
}

// frontendPrecheck runs the refusals that need no credential store: the username grammar, the
// certificate path (never reachable through the Preview), and the deleted-tenant gate.
// authorizeWithin runs each of them again; this only decides whether the request may spend a
// replay entry.
func (c *CalloutResponder) frontendPrecheck(in messaging.MQTT5DoorRequest) bool {
	if strings.HasSuffix(in.Username, ":"+X509Username) {
		return false
	}
	// The password does not decide whether the username parses, and is not copied here.
	tenant, _, ok := parseDeviceCredential(in.Username, "")
	return ok && !c.tenantDeleted(tenant)
}

func isReplayClaimConflict(err error) bool {
	var apiErr *nats.APIError
	return errors.As(err, &apiErr) && (apiErr.ErrorCode == nats.JSErrCodeStreamWrongLastSequence ||
		apiErr.ErrorCode == nats.JSErrCodeStreamWrongLastSequenceConstant)
}

// FrontendReplayStoreMaxBytes sizes the replay store for 5,000 Preview CONNECT decisions a second,
// instance-wide, sustained across its whole retention. An entry costs about 128 bytes (the
// subject $DC.<instance>.mqtt5-nonce.<56-character nkey> plus the store's framing), and each is
// kept for 3 x MQTT5DoorWindow = 12 s, so 8 MiB holds about 65k entries: about 5.4k a second.
// A reconnect storm above that is answered with the generic refusal, counted as replay-store,
// and retried by the devices on their own backoff; it does not stall every CONNECT for 4 s.
const FrontendReplayStoreMaxBytes = 8 << 20

// FrontendReplayStoreConfig is the replay stream the responder requires, for whoever provisions
// it. ServeFrontend refuses any other.
func FrontendReplayStoreConfig(instance string) nats.StreamConfig {
	return nats.StreamConfig{
		Name:                 messaging.MQTT5ReplayStream(instance),
		Subjects:             []string{messaging.MQTT5NonceSubject(instance, "*")},
		Storage:              nats.FileStorage,
		Retention:            nats.LimitsPolicy,
		Discard:              nats.DiscardNew,
		MaxAge:               3 * messaging.MQTT5DoorWindow,
		MaxBytes:             FrontendReplayStoreMaxBytes,
		MaxMsgsPerSubject:    1,
		DenyDelete:           true,
		DenyPurge:            true,
		DiscardNewPerSubject: true,
	}
}

// recordedSlot is the client-id slot a Preview grant recorded, so a grant that is never
// delivered can give it back. The broker callout records none: it never sets the recorder.
type recordedSlot struct{ key, id, grant string }

type recordedSlotKey struct{}

func withSlotRecorder(ctx context.Context) (context.Context, *recordedSlot) {
	slot := &recordedSlot{grant: rand.Text()}
	return context.WithValue(ctx, recordedSlotKey{}, slot), slot
}

// recordingGrant is the token of the Preview grant ctx belongs to, which marks the new slot it
// records pending until a CONNECT claims it, or "" for the broker callout, which records none.
func recordingGrant(ctx context.Context) string {
	if slot, ok := ctx.Value(recordedSlotKey{}).(*recordedSlot); ok {
		return slot.grant
	}
	return ""
}

// noteRecordedSlot is called by sessionBound.admit when it records a NEW slot. A slot that was
// already known belongs to a session that may still be live, and is never noted.
func noteRecordedSlot(ctx context.Context, key, id string) {
	if slot, ok := ctx.Value(recordedSlotKey{}).(*recordedSlot); ok {
		slot.key, slot.id = key, id
	}
}

// release removes one slot from a device's entry, if it is still there and still pending for this
// grant: a slot a CONNECT has claimed counts that CONNECT's session, and one a later grant
// recorded is that grant's. The compare-and-set write makes a claim that lands between the read
// and the write a conflict, and the retry then sees it.
func (b *sessionBound) release(ctx context.Context, key, id, grant string) error {
	for attempt := 0; attempt < sessionDiscriminatorWriteAttempts; attempt++ {
		entry, err := b.store.Get(ctx, key)
		if errors.Is(err, jetstream.ErrKeyNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var set sessionDiscriminators
		if err := json.Unmarshal(entry.Value(), &set); err != nil || set.Slots == nil {
			return errors.New("unreadable MQTT session record")
		}
		if slot, ok := set.Slots[id]; !ok || grant == "" || slot.Pending != grant {
			return nil
		}
		delete(set.Slots, id)
		if err := b.write(ctx, key, set, entry.Revision()); err == nil || !isRevisionConflict(err) {
			return err
		}
	}
	return errors.New("lost every race to release an MQTT session slot")
}
