// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	zlog "github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/handoff"
)

// OwnerIssuer is the activation key registry (identity.ActivationSigner). It has no
// way to create a key here: until an activation has made one, enrolment answers 503.
type OwnerIssuer interface {
	// Active is ErrNoKey before the first activation.
	Active(ctx context.Context) error
	Sign(ctx context.Context, purpose cj.ActivationPurpose, payload []byte) ([]byte, error)
	// ActiveKey finds the public half of the key in use, and no other.
	ActiveKey(ctx context.Context, keyID string) (ed25519.PublicKey, error)
}

// checkOwner refuses what the mounts alone can refuse. It calls neither the registry nor Kubernetes.
type checkOwner func(string, cj.OwnerHello) error

type reviewOwner func(context.Context, string, cj.OwnerHello) (cj.OwnerBoot, time.Time, error)

type reviewPublisher func(context.Context, string, cj.OwnerHello) (cj.PublisherChallenge, time.Time, error)

type pendingChallenge struct {
	start      *cj.PublisherChallenge
	hello      cj.OwnerHello
	challenge  cj.OwnerChallenge
	projection [sha256.Size]byte
	until      time.Time
}

// Challenges stay on the issuing replica. The owner reuses one TLS connection.
// A disconnect, replica change or restart requires a fresh challenge.
type enrolment struct {
	dispatch  DispatchIssuer
	issuer    OwnerIssuer
	publisher reviewPublisher
	brokers   func(context.Context, cj.OwnerBoot) (cj.BrokerPin, error)
	pods      func(context.Context) ([]pod, error)
	check     checkOwner
	review    reviewOwner
	requests  *cj.OwnerLimit
	slots     chan struct{}
	working   *cj.OwnerLimit
	tenants   ownerShare
	looks     ownerShare
	mu        sync.Mutex
	pending   map[string]pendingChallenge
}

// ownerShare bounds one kind of request: in a window, in work per source, and in work at once.
type ownerShare struct {
	requests, working *cj.OwnerLimit
	slots             chan struct{}
}

// share keeps the credentials of tenants and the broker looks apart from everything a pod needs
// for its own identity. However many tenants a pod serves, its renewal waits for none of them. A
// slow or repeated look never delays or refuses a renewal either: a replacement looks twice, 35
// seconds apart, and each look costs the API server and every broker several reads.
func (e *enrolment) share(path string) ownerShare {
	switch path {
	case cj.DispatchPath:
		return e.tenants
	case cj.BrokersPath, cj.PodsPath:
		return e.looks
	}
	return ownerShare{e.requests, e.working, e.slots}
}

const brokerLooksPerSource, brokerLooksConcurrent = 4, 2

func newEnrolment(issuer OwnerIssuer, check checkOwner, review reviewOwner) *enrolment {
	return &enrolment{issuer: issuer, check: check, review: review, pending: make(map[string]pendingChallenge), slots: make(chan struct{}, ownerConcurrent),
		tenants: ownerShare{cj.NewOwnerLimit(tenantRequests, tenantRequestsPerSource, ownerRequestWindow),
			cj.NewOwnerLimit(ownerConns, ownerConcurrentPerSource, 0), make(chan struct{}, ownerConcurrent)},
		looks: ownerShare{cj.NewOwnerLimit(ownerRequests, brokerLooksPerSource, ownerRequestWindow),
			cj.NewOwnerLimit(ownerConns, ownerConcurrentPerSource, 0), make(chan struct{}, brokerLooksConcurrent)},
		working:  cj.NewOwnerLimit(ownerConns, ownerConcurrentPerSource, 0),
		requests: cj.NewOwnerLimit(ownerRequests, ownerRequestsPerSource, ownerRequestWindow)}
}

func (e *enrolment) issue(q cj.OwnerHello, token string, boot cj.OwnerBoot) (cj.OwnerChallenge, error) {
	return e.remember(q, token, boot, nil)
}

func (e *enrolment) remember(q cj.OwnerHello, token string, boot cj.OwnerBoot, start *cj.PublisherChallenge) (cj.OwnerChallenge, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	for id, p := range e.pending {
		// A pod has one challenge at a time: the newest. It cannot fill the map for others.
		if !now.Before(p.until) || p.hello.PodUID == q.PodUID {
			delete(e.pending, id)
		}
	}
	if len(e.pending) >= 1024 {
		return cj.OwnerChallenge{}, errReview
	}
	c := cj.OwnerChallenge{Nonce: rand.Text(), Boot: boot}
	if start != nil {
		start.Nonce = c.Nonce
	}
	e.pending[c.Nonce] = pendingChallenge{start, q, c, sha256.Sum256([]byte(token)), now.Add(15 * time.Second)}
	return c, nil
}

// challenge reads the token first, so a caller without one never reaches the database. Then it
// asks the registry: without a key no token is reviewed and no pod is read.
func (e *enrolment) challenge(ctx context.Context, q cj.OwnerHello, token string) (cj.OwnerChallenge, error) {
	if err := e.check(token, q); err != nil {
		return cj.OwnerChallenge{}, err
	}
	if err := e.issuer.Active(ctx); err != nil {
		return cj.OwnerChallenge{}, err
	}
	boot, _, err := e.review(ctx, token, q)
	if err != nil {
		return cj.OwnerChallenge{}, err
	}
	return e.issue(q, token, boot)
}

func (e *enrolment) finish(ctx context.Context, token string, a cj.OwnerAnswer) (cj.OwnerResult, error) {
	e.mu.Lock()
	p, ok := e.pending[a.Nonce]
	delete(e.pending, a.Nonce)
	e.mu.Unlock()
	if !ok || p.start != nil || !time.Now().Before(p.until) || sha256.Sum256([]byte(token)) != p.projection ||
		!p.challenge.Verify(p.hello.PublicKey, a.Proof) {
		return cj.OwnerResult{}, errReview
	}
	boot, expires, err := e.review(ctx, token, p.hello)
	now := time.Now()
	if err != nil || boot != p.challenge.Boot || !now.Before(p.until) || !expires.After(now) {
		return cj.OwnerResult{}, errReview
	}
	statement, err := cj.EndorseOwner(boot, p.hello.PublicKey, now, expires)
	if err != nil {
		return cj.OwnerResult{}, errReview
	}
	var result cj.OwnerResult
	result.Endorsement, err = e.issuer.Sign(ctx, cj.PurposeKeyEndorsement, statement)
	if err != nil {
		return cj.OwnerResult{}, fmt.Errorf("sign owner endorsement: %w", err)
	}
	// A rotation between the two calls retires the key that signed. An owner that got it
	// would apply requests which no collector accepts, so enrolment fails and is tried again.
	_, err = cj.VerifyActivationEvidence(cj.PurposeKeyEndorsement, result.Endorsement, func(kid string) (ed25519.PublicKey, error) {
		result.Issuer, err = e.issuer.ActiveKey(ctx, kid)
		return result.Issuer, err
	})
	if err != nil {
		return cj.OwnerResult{}, fmt.Errorf("check owner endorsement: %w", err)
	}
	return result, nil
}

// Both reviews independently obtain the same generation before issuing the bind.
func (e *enrolment) reviewStart(ctx context.Context, token string, q cj.OwnerHello) (cj.PublisherChallenge, time.Time, error) {
	c, expiry, err := e.publisher(ctx, token, q)
	if err != nil {
		return c, expiry, err
	}
	if e.brokers != nil {
		c.Brokers, err = e.brokers(ctx, c.Boot)
		if err != nil || !c.Brokers.Valid() {
			return cj.PublisherChallenge{}, time.Time{}, errReview
		}
	} else if control.Enforced {
		return cj.PublisherChallenge{}, time.Time{}, errReview
	}
	return c, expiry, nil
}

// This exchange authenticates only the registration. It cannot sign an
// endorsement, use the activation registry, or relax the normal ready check.
func (e *enrolment) startPublisher(ctx context.Context, token string, h cj.PublisherHello) (cj.PublisherChallenge, error) {
	q := h.OwnerHello
	if e.publisher == nil || q.Area != cj.CommandDelivery || h.ProcessStartedAt.IsZero() || e.check(token, q) != nil {
		return cj.PublisherChallenge{}, errReview
	}
	c, _, err := e.reviewStart(ctx, token, q)
	if err != nil {
		return cj.PublisherChallenge{}, err
	}
	// The executing process names the one before it. If the container that ended
	// last in the status is another one, the status lags and the container ID in
	// it is not this process's. An identical stale review at bind time cannot
	// repair a mismatch here.
	if c.PreviousKeyID != h.PreviousKeyID {
		zlog.Info().Str("pod", q.PodName).Str("container", c.Boot.ContainerID).
			Msg("The pod status does not show the previous command publisher as the last to end. Its container ID is not accepted for the new one. If this lasts, the container before it stopped before it recorded its key, and one more restart clears it.")
		return cj.PublisherChallenge{}, errReview
	}
	c.ProcessStartedAt = h.ProcessStartedAt
	_, err = e.remember(q, token, c.Boot, &c)
	return c, err
}

func (e *enrolment) bindPublisher(ctx context.Context, token string, a cj.OwnerAnswer) (cj.PublisherChallenge, error) {
	e.mu.Lock()
	p := e.pending[a.Nonce]
	delete(e.pending, a.Nonce)
	e.mu.Unlock()
	if p.start == nil || !time.Now().Before(p.until) || sha256.Sum256([]byte(token)) != p.projection || !p.start.Verify(p.hello.PublicKey, a.Proof) {
		return cj.PublisherChallenge{}, errReview
	}
	c, expiry, err := e.reviewStart(ctx, token, p.hello)
	c.Nonce, c.ProcessStartedAt = a.Nonce, p.start.ProcessStartedAt
	now := time.Now()
	if err != nil || !now.Before(p.until) || !now.Before(expiry) || c != *p.start {
		return cj.PublisherChallenge{}, errReview
	}
	return c, nil
}

// lookBrokers reads the brokers for a device-management pod that Kubernetes confirms now. Nothing
// is kept: a failed look has no answer.
func (e *enrolment) lookBrokers(ctx context.Context, token string, q cj.OwnerHello) (cj.BrokerAnswer, error) {
	boot, err := e.reviewDevices(ctx, token, q)
	if err != nil {
		return cj.BrokerAnswer{}, err
	}
	pin, err := e.brokers(ctx, boot)
	if err != nil || !pin.Valid() {
		return cj.BrokerAnswer{}, errReview
	}
	return cj.BrokerAnswer{Brokers: pin}, nil
}

// reviewDevices accepts only a device-management pod that Kubernetes confirms now.
func (e *enrolment) reviewDevices(ctx context.Context, token string, q cj.OwnerHello) (cj.OwnerBoot, error) {
	if q.Area != cj.DeviceManagement || len(q.PublicKey) != ed25519.PublicKeySize || e.check(token, q) != nil {
		return cj.OwnerBoot{}, errReview
	}
	boot, _, err := e.review(ctx, token, q)
	if err != nil {
		return cj.OwnerBoot{}, errReview
	}
	return boot, nil
}

// gonePods is the rule for a command
// publisher (PublisherPodGone): a pod is gone once the namespace no longer lists its UID.
func (e *enrolment) gonePods(ctx context.Context, token string, q cj.PodsRequest) (cj.PodsAnswer, error) {
	if _, err := e.reviewDevices(ctx, token, q.OwnerHello); err != nil {
		return cj.PodsAnswer{}, err
	}
	pods, err := e.pods(ctx)
	if err != nil {
		return cj.PodsAnswer{}, errReview
	}
	return cj.PodsAnswer{Gone: slices.DeleteFunc(q.UIDs, func(uid string) bool {
		return uid == "" || slices.ContainsFunc(pods, func(p pod) bool { return p.Metadata.UID == uid })
	})}, nil
}

type DispatchIssuer interface {
	IssueReviewedDispatch(context.Context, cj.DispatchRequest, cj.OwnerBoot, time.Time) ([]handoff.Certification, error)
}

func (e *enrolment) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	source := cj.OwnerSource(r.RemoteAddr)
	share := e.share(r.URL.Path)
	if !share.requests.Take(source, time.Now()) {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if r.TLS == nil || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	dispatch := r.URL.Path == cj.DispatchPath && e.dispatch != nil
	look := r.URL.Path == cj.BrokersPath && e.brokers != nil
	gone := r.URL.Path == cj.PodsPath && e.pods != nil
	if !dispatch && !look && !gone && r.URL.Path != "/challenge" && r.URL.Path != "/endorse" && r.URL.Path != "/publisher/challenge" && r.URL.Path != "/publisher/bind" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	token, ok := auth.BearerToken(r.Header)
	if !ok || len(r.Header.Values("Authorization")) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Read and decode all of it before the registry or Kubernetes hears of the request.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cj.MaxOwnerBytes))
	var work func(context.Context) (any, error)
	if err == nil && dispatch {
		var q cj.DispatchRequest
		err = cj.DecodeEnrolment(body, &q)
		work = func(ctx context.Context) (any, error) {
			if len(q.PublicKey) != ed25519.PublicKeySize || (q.Area != cj.DeviceManagement && q.Area != cj.CommandDelivery) {
				return nil, errReview
			}
			boot, until, err := e.review(ctx, token, q.OwnerHello)
			if err != nil {
				return nil, errReview
			}
			issued, err := e.dispatch.IssueReviewedDispatch(ctx, q, boot, until)
			if err != nil {
				return nil, errReview
			}
			return cj.DispatchAnswer{Credentials: issued}, nil
		}
	} else if err == nil && look {
		var q cj.OwnerHello
		err = cj.DecodeEnrolment(body, &q)
		work = func(ctx context.Context) (any, error) { return e.lookBrokers(ctx, token, q) }
	} else if err == nil && gone {
		var q cj.PodsRequest
		err = cj.DecodeEnrolment(body, &q)
		work = func(ctx context.Context) (any, error) { return e.gonePods(ctx, token, q) }
	} else if err == nil && (r.URL.Path == "/challenge" || r.URL.Path == "/publisher/challenge") {
		var h cj.PublisherHello
		if r.URL.Path == "/challenge" {
			err = cj.DecodeEnrolment(body, &h.OwnerHello)
		} else {
			err = cj.DecodeEnrolment(body, &h)
		}
		q := h.OwnerHello
		if err == nil && len(q.PublicKey) != ed25519.PublicKeySize {
			err = cj.ErrOwnerProof
		}
		work = func(ctx context.Context) (any, error) {
			if r.URL.Path == "/publisher/challenge" {
				return e.startPublisher(ctx, token, h)
			}
			return e.challenge(ctx, q, token)
		}
	} else if err == nil {
		var a cj.OwnerAnswer
		err = cj.DecodeEnrolment(body, &a)
		work = func(ctx context.Context) (any, error) {
			if r.URL.Path == "/publisher/bind" {
				return e.bindPublisher(ctx, token, a)
			}
			return e.finish(ctx, token, a)
		}
	}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// The place is held while the request waits for a slot too, so one source can neither
	// hold the slots nor fill the queue for them.
	if !share.working.Take(source, time.Now()) {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	defer share.working.Give(source)
	ctx, cancel := context.WithTimeout(r.Context(), ownerRequestTimeout)
	defer cancel()
	select {
	case share.slots <- struct{}{}:
		defer func() { <-share.slots }()
	case <-ctx.Done():
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	out, err := work(ctx)
	if err != nil {
		refuse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	data, err := json.Marshal(out)
	if err != nil || len(data) > cj.MaxOwnerBytes {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(data)
}

// refuse separates a refused workload, the state before the first key, and a fault
// in the registry. Only the fault is logged: the other two repeat by design.
func refuse(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errReview):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, ErrNoKey):
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		zlog.Warn().Err(err).Msg("Claims owner enrolment cannot use the activation key registry")
		w.WriteHeader(http.StatusInternalServerError)
	}
}
