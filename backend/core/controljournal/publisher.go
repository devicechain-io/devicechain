// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
)

// PublisherHello adds when this process started, by its own clock. The kubelet
// on the same node stamps a container's end with that clock too, so no skew
// between machines enters the comparison (see PublisherIdentity.Ended). Owner
// enrolment keeps OwnerHello as it is: an earlier release refuses new fields.
// PreviousKeyID names the process before this one in the pod, empty for none.
type PublisherHello struct {
	OwnerHello
	PreviousKeyID    string
	ProcessStartedAt time.Time
}

// PublisherChallenge is scoped to startup. UM returns this same challenge
// over the owner TLS channel only after possession and a second live review.
// It grants no authority and needs no activation key.
type PublisherChallenge struct {
	Nonce             string
	Boot              OwnerBoot
	NodeName, NodeUID string
	PreviousKeyID     string    // what the container before this one left in the pod status
	ProcessStartedAt  time.Time // the publisher's own claim, signed with the rest
	Brokers           BrokerPin `json:",omitempty"`
}

func (c PublisherChallenge) Verify(pub ed25519.PublicKey, proof []byte) bool {
	return c.Boot.KeyID == ActivationKeyID(pub) && verifyPublisher(PurposePublisherStart, c, pub, proof)
}

func verifyPublisher[T any](purpose ActivationPurpose, expected T, pub ed25519.PublicKey, proof []byte) bool {
	payload, err := VerifyActivationEvidence(purpose, proof, func(string) (ed25519.PublicKey, error) { return pub, nil })
	if err != nil {
		return false
	}
	want, err := ownerBytes(expected)
	return err == nil && bytes.Equal(want, payload)
}

// PinPublisher runs before registration. Only the chart's proof-capable
// deployment projects the owner identity. Never fall back after a refusal.
func (p *OwnerProcess) PinPublisher(ctx context.Context, ms *core.Microservice, pod, uid, node string) (PublisherIdentity, error) {
	var pin PublisherIdentity
	if p.task == nil { // enrolment is off, as in Start and Stop
		return pin, nil
	}
	cfg := ms.InstanceConfiguration.Infrastructure.Nats
	if p.hello.Area != CommandDelivery || ms.FunctionalArea != CommandDelivery || ms.BrokerBootID != p.KeyID() || pod != p.hello.PodName || uid != p.hello.PodUID || node == "" || cfg.Port != 4222 {
		return pin, ErrOwnerProof
	}
	if p.recordErr != nil {
		return pin, fmt.Errorf("record the key of this command publisher: %w", p.recordErr)
	}
	err := retryPublisher(ctx, func(ctx context.Context) error {
		return ownerChannel(ctx, func(ctx context.Context, client *http.Client, base, token string) (err error) {
			pin, err = p.publisherExchange(ctx, client, base, token, node, cfg.Hostname, ms.StartTime, control.Enforced)
			return err
		})
	})
	return pin, err
}

// BrokersPath serves device-management alone.
const BrokersPath = "/brokers"

// BrokerAnswer names the brokers' pods, containers and server IDs. It carries no credential.
type BrokerAnswer struct{ Brokers BrokerPin }

// LookBrokers has user-management read the brokers now. It keeps no earlier answer: after a failure
// the caller has no list, and must not go on with one from an enrolment or an earlier call.
func (p *OwnerProcess) LookBrokers(ctx context.Context) (BrokerPin, error) {
	if !control.Enforced || p == nil || p.task == nil || p.hello.Area != DeviceManagement {
		return "", ErrOwnerProof
	}
	var pin BrokerPin
	err := ownerChannel(ctx, func(ctx context.Context, client *http.Client, base, token string) (err error) {
		pin, err = p.lookBrokers(ctx, client, base, token)
		return err
	})
	return pin, err
}

func (p *OwnerProcess) lookBrokers(ctx context.Context, client *http.Client, base, token string) (BrokerPin, error) {
	body, err := ownerBytes(p.hello)
	if err != nil {
		return "", err
	}
	var a BrokerAnswer
	if err := postOwner(ctx, client, base+BrokersPath, token, body, &a); err != nil {
		return "", err
	}
	if !a.Brokers.Valid() {
		return "", ErrOwnerProof
	}
	return a.Brokers, nil
}

// PodsPath serves device-management alone.
const PodsPath = "/pods"

// PodsRequest names pods by UID. PodsAnswer holds those that Kubernetes no longer lists.
type (
	PodsRequest struct {
		OwnerHello
		UIDs []string
	}
	PodsAnswer struct{ Gone []string }
)

// GonePods has user-management read the pods now. A pod it does not name may still run.
func (p *OwnerProcess) GonePods(ctx context.Context, uids []string) (gone []string, err error) {
	if !control.Enforced || p == nil || p.task == nil || p.hello.Area != DeviceManagement {
		return nil, ErrOwnerProof
	}
	body, err := ownerBytes(PodsRequest{p.hello, uids})
	if err != nil {
		return nil, err
	}
	err = ownerChannel(ctx, func(ctx context.Context, client *http.Client, base, token string) error {
		var a PodsAnswer
		err := postOwner(ctx, client, base+PodsPath, token, body, &a)
		gone = a.Gone
		return err
	})
	if err != nil {
		return nil, err
	}
	return gone, nil
}

// The chart's startup probe allows 150 seconds. The database comes before this
// wait and the consumers after it. An enforcing build's answer needs
// device-management and the broker, so that broker is already up by then. A
// reviewer source may send ten requests in ten seconds, and one attempt sends two.
const (
	publisherRetry  = 3 * time.Second
	publisherBudget = 110 * time.Second
)

// retryPublisher repeats a refused exchange within one startup. The kubelet
// reports a new container a moment after it runs, and user-management may still
// be starting or be the previous release. Exiting instead would meet the same
// race after a growing restart delay. The last refusal is returned: running out
// of time never admits an unbound process.
func retryPublisher(ctx context.Context, attempt func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, publisherBudget)
	defer cancel()
	for {
		err := attempt(ctx)
		if err == nil || errors.Is(err, errProjection) {
			return err
		}
		log.Warn().Err(err).Msg("Waiting for user-management to verify this container")
		select {
		case <-ctx.Done():
			return err
		case <-time.After(publisherRetry):
		}
	}
}

func (p *OwnerProcess) publisherExchange(ctx context.Context, client *http.Client, base, token, node, host string, started time.Time, requireBrokers bool) (PublisherIdentity, error) {
	var none PublisherIdentity
	started = started.UTC().Truncate(time.Microsecond) // the precision of the database
	hello, err := ownerBytes(PublisherHello{OwnerHello: p.hello, PreviousKeyID: p.previous, ProcessStartedAt: started})
	if err != nil {
		return none, err
	}
	var c PublisherChallenge
	if err := postOwner(ctx, client, base+"/publisher/challenge", token, hello, &c); err != nil {
		return none, err
	}
	b := c.Boot
	// Check before signing, including against an older reviewer. The second
	// review must return this exact challenge before we publish a pin.
	if !requireBrokers && c.Brokers != "" {
		return none, errExchange // an unknown field to the legacy decoder
	}
	if requireBrokers && !c.Brokers.Valid() {
		return none, ErrOwnerProof
	}
	if !publisherContainer.MatchString(b.ContainerID) || c.PreviousKeyID != p.previous || b.StartedAt.Sub(started).Abs() > OwnerClockSkew || c.Nonce == "" || c.NodeUID == "" || c.NodeName != node || started.IsZero() || !c.ProcessStartedAt.Equal(started) || !b.valid() || b.Area != CommandDelivery || b.Instance != p.instance ||
		b.PodUID != p.hello.PodUID || b.PodName != p.hello.PodName || b.KeyID != p.KeyID() || !p.sameContainer(b) ||
		(host != "dc-nats" && host != "dc-nats."+b.Namespace && host != "dc-nats."+b.Namespace+".svc" && host != "dc-nats."+b.Namespace+".svc.cluster.local") {
		return none, ErrOwnerProof
	}
	raw, err := ownerBytes(c)
	if err != nil {
		return none, err
	}
	proof, err := SignActivationEvidence(PurposePublisherStart, p.key, raw)
	if err != nil {
		return none, err
	}
	answer, err := ownerBytes(OwnerAnswer{Nonce: c.Nonce, Proof: proof})
	if err != nil {
		return none, err
	}
	var result PublisherChallenge
	if err := postOwner(ctx, client, base+"/publisher/bind", token, answer, &result); err != nil {
		return none, err
	}
	if !requireBrokers && result.Brokers != "" {
		return none, errExchange
	}
	if result != c {
		return none, ErrOwnerProof
	}
	p.mu.Lock()
	p.boot = b // renewal cannot move this key to another container
	p.mu.Unlock()
	return PublisherIdentity{NodeUID: c.NodeUID, ContainerID: b.ContainerID, ContainerStartedAt: b.StartedAt, ProcessStartedAt: c.ProcessStartedAt, Brokers: c.Brokers}, nil
}
