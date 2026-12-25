// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"slices"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// Why a registered command publisher blocks. Only the first three leave the
// review without a way to finish, so only they allow a decision.
const (
	PublisherPodGone        = "POD_GONE"
	PublisherNodeGone       = "NODE_GONE"
	PublisherBrokersChanged = "BROKERS_CHANGED"
	PublisherUnderReview    = "UNDER_REVIEW"
	PublisherDecided        = "DECISION_PENDING"
	publisherRunning        = ""
)

func decidable(cause string) bool {
	return cause == PublisherPodGone || cause == PublisherNodeGone || cause == PublisherBrokersChanged
}

// PublisherBlock is one boot that holds up activation, and why.
type PublisherBlock struct {
	cj.BlockedPublisher
	Cause string
}

// PublisherDecisions lets a platform operator end the sends of a boot that no
// review can clear. It never acts on its own.
type PublisherDecisions struct {
	*PublisherRecovery
	instance string
	nodeGone func(context.Context, cj.BlockedPublisher) (bool, error)
	ended    func(context.Context, cj.ShadowLook, []pod) error
	absent   func(context.Context, cj.ShadowLook) error
	sign     func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error)
}

// NewPublisherDecisions is nil without an enforcing build, like its client.
func NewPublisherDecisions(instance string, c *OwnerClient) *PublisherDecisions {
	if c == nil {
		return nil
	}
	p := &PublisherDecisions{PublisherRecovery: NewPublisherRecovery(c), instance: instance, sign: c.sign}
	p.nodeGone = func(ctx context.Context, b cj.BlockedPublisher) (bool, error) {
		r, err := c.open()
		if err != nil {
			return false, err
		}
		return r.nodeGone(ctx, b.NodeName, b.Registered.NodeUID)
	}
	p.ended = func(ctx context.Context, l cj.ShadowLook, pods []pod) error {
		r, err := c.open()
		if err != nil {
			return err
		}
		_, err = r.publisherState(ctx, l, pods, ShadowSources{Live: p.live})
		return err
	}
	p.absent = func(ctx context.Context, l cj.ShadowLook) error {
		r, err := c.open()
		if err != nil {
			return err
		}
		return r.publisherAbsent(ctx, l, c.brokerLook(c.inventory, true))
	}
	return p
}

// nodeGone reports that the node object is deleted, or replaced under the same
// name. A node that only lost its connection still exists.
func (r ownerReviewer) nodeGone(ctx context.Context, name, uid string) (bool, error) {
	if !podName.MatchString(name) {
		return false, nil
	}
	var n nodeStatus
	err := r.api(ctx, "/api/v1/nodes/"+name, nil, &n)
	if errors.Is(err, errReviewNotFound) {
		return true, nil
	}
	if err != nil || n.Metadata.Name != name || n.Metadata.UID == "" {
		return false, errReview
	}
	return uid != "" && n.Metadata.UID != uid, nil
}

// publisherAbsent requires every server of a stable broker set, whatever set
// the boot registered with, to answer that it holds no connection of this boot.
func (r ownerReviewer) publisherAbsent(ctx context.Context, l cj.ShadowLook, brokers func(context.Context, cj.ShadowLook, map[string]string) (cj.ShadowBrokerObservation, error)) error {
	before, _, err := r.rawCensus(ctx)
	if err != nil {
		return err
	}
	seen, err := brokers(ctx, l, maps.Clone(before.pods))
	if err != nil {
		return err
	}
	if err := seen.Check(l, before.pods); err != nil {
		return err
	}
	after, _, err := r.rawCensus(ctx)
	if err != nil || !before.same(after) {
		return errInconclusive
	}
	return nil
}

func (p *PublisherDecisions) cause(ctx context.Context, b cj.BlockedPublisher, pods []pod) (string, error) {
	i := slices.IndexFunc(pods, func(x pod) bool { return x.Metadata.UID == b.PodUID })
	if i < 0 {
		return PublisherPodGone, nil
	}
	if s := pods[i].Status.ContainerStatuses; len(s) == 1 && s[0].State.Running != nil {
		// Its own answer outweighs whatever the cluster says about the node.
		live, err := p.live(ctx, pods[i])
		if err == nil && live.KeyID == b.BootID {
			return publisherRunning, nil
		}
	}
	gone, err := p.nodeGone(ctx, b)
	if err != nil {
		return "", err
	}
	if gone {
		return PublisherNodeGone, nil
	}
	if b.BrokersChanged && p.ended(ctx, p.look(b), pods) == nil {
		return PublisherBrokersChanged, nil
	}
	return PublisherUnderReview, nil
}

func (*PublisherDecisions) look(b cj.BlockedPublisher) cj.ShadowLook {
	return cj.ShadowLook{ShadowBoot: b.ShadowBoot, NodeName: b.NodeName, Registered: b.Registered, LookID: rand.Text()}
}

// Blocked reads one page of registrations and leaves out the boots that still
// answer. next is the cursor of the following page, and empty after the last.
func (p *PublisherDecisions) Blocked(ctx context.Context, after string) (blocks []PublisherBlock, next string, err error) {
	page, err := p.review(ctx, cj.PublisherReview{After: after})
	if err != nil || len(page.Boots) == 0 {
		return nil, "", err
	}
	pods, err := p.pods(ctx)
	if err != nil {
		return nil, "", err
	}
	for _, boot := range page.Boots {
		got, err := p.review(ctx, cj.PublisherReview{Inspect: boot.BootID})
		if err != nil {
			return nil, "", err
		}
		if got.Blocked == nil {
			continue // removed since the page was read
		}
		b := PublisherBlock{BlockedPublisher: *got.Blocked, Cause: PublisherDecided}
		if b.DecisionID == "" {
			if b.Cause, err = p.cause(ctx, b.BlockedPublisher, pods); err != nil {
				return nil, "", err
			}
		}
		if b.Cause != publisherRunning {
			blocks = append(blocks, b)
		}
	}
	return blocks, page.Boots[len(page.Boots)-1].BootID, nil
}

func refuseDecision(why string) (cj.DecidedPublisher, error) {
	return cj.DecidedPublisher{State: cj.DecisionRefused, Refusal: why}, nil
}

// stuck answers whether no review can clear this boot and nothing shows that it
// still runs. why is for the operator.
func (p *PublisherDecisions) stuck(ctx context.Context, b cj.BlockedPublisher) (cause, why string, err error) {
	pods, err := p.pods(ctx)
	if err != nil {
		return "", "", err
	}
	cause, err = p.cause(ctx, b, pods)
	switch {
	case err != nil:
		return "", "", err
	case cause == publisherRunning:
		return "", "this process is still running and answers", nil
	case !decidable(cause):
		return "", "the automatic review can still clear this process, so no decision is possible. If its node will never return, delete the node from the cluster first", nil
	}
	if err := p.absent(ctx, p.look(b)); err != nil {
		return "", "the message broker cannot confirm that this process is disconnected: check that every broker pod is ready, then try again", nil
	}
	return cause, "", nil
}

// Decide sends an operator's decision to command-delivery. standing rechecks the
// operator's sign-in. The cluster and the brokers are checked last, directly
// before the decision is signed and sent. Command-delivery compares the scope
// under its lock.
func (p *PublisherDecisions) Decide(ctx context.Context, d cj.PublisherDecision, standing func(context.Context) error) (cj.DecidedPublisher, error) {
	if !d.StoppedOrIsolated {
		return refuseDecision("confirm first that the pod or its node was stopped or isolated")
	}
	got, err := p.review(ctx, cj.PublisherReview{Inspect: d.Boot.BootID})
	if err != nil {
		return cj.DecidedPublisher{}, err
	}
	// Command-delivery alone can tell a repeated decision from another one.
	b, repeat := got.Blocked, got.Blocked == nil || got.Blocked.DecisionID != ""
	d.Instance, d.Cause = p.instance, PublisherDecided
	if b != nil {
		if b.PodUID != d.Boot.PodUID {
			return refuseDecision("this boot ran in another pod")
		}
		d.Boot = b.ShadowBoot
	}
	if err := standing(ctx); err != nil {
		return cj.DecidedPublisher{}, err
	}
	if !repeat {
		cause, why, err := p.stuck(ctx, *b)
		if err != nil || why != "" {
			return cj.DecidedPublisher{State: cj.DecisionRefused, Refusal: why}, err
		}
		d.Cause = cause
	}
	d.DecidedAt = p.now().UTC()
	raw, err := cj.EncodePublisherDecision(d)
	if err != nil {
		return refuseDecision("the decision ID, reason, incident and checked evidence are required, each at most 1024 bytes")
	}
	signed, err := p.sign(ctx, cj.PurposePublisherDecision, raw)
	if err != nil {
		return cj.DecidedPublisher{}, err
	}
	answer, err := p.review(ctx, cj.PublisherReview{Decide: signed})
	if err != nil {
		return cj.DecidedPublisher{}, err
	}
	return *answer.Decided, nil
}
