// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// BootstrapSigner reopens the committed signer or mints under the registry lock.
// Only first creation needs Kubernetes, and inventory does not probe the owners.
func BootstrapSigner(ctx context.Context, inventory Inventory, mint func(context.Context, Census) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := mint(ctx, Census{}); !errors.Is(err, ErrOldIssuer) {
		return err
	}
	writers, err := inventory(ctx)
	if err != nil {
		return err
	}
	return mint(ctx, Census{Writers: writers})
}

// OwnerClient targets a live pod directly. Callers must hold no transaction
// while using it and must still check any tenant receipt under the journal lock.
type OwnerClient struct {
	sign      func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error)
	keys      func(context.Context) cj.CollectorKeys
	open      func() (ownerReviewer, error)
	call      func(context.Context, string, cj.OwnerBoot, cj.CollectorKeys, string, []byte) ([]byte, cj.OwnerBoot, error)
	inventory Inventory
}

func NewOwnerClient(instance string, sign func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error), keys func(context.Context) cj.CollectorKeys) *OwnerClient {
	if !control.Enforced {
		return nil
	}
	open, _ := inClusterOwnerReviewer(instance, censusMount)
	return &OwnerClient{sign, keys, open, cj.CallOwner, InClusterInventory(instance)}
}

// Identify proves ownership of a process key for a writer chosen from the census.
func (c *OwnerClient) Identify(ctx context.Context, area string, w Writer) (AbortTarget, error) {
	var out AbortTarget
	err := c.ask(ctx, area, w, ownerRequestTimeout, func(b cj.OwnerBoot, end time.Time) ([]byte, error) {
		return cj.NewOwnerChallenge(b, end, nil)
	}, func(peer cj.OwnerBoot, request, answer []byte, live cj.KeyLookup) (err error) {
		out.Boot = peer
		out.Endorsement, err = cj.VerifyOwnerChallenge(peer, false, request, answer, live, time.Now())
		return err
	})
	if err != nil {
		return AbortTarget{}, err
	}
	return out, nil
}

// review sends command-delivery one step of the review of a stopped publisher.
func (c *OwnerClient) review(ctx context.Context, w Writer, q cj.PublisherReview) (out cj.PublisherReviewed, err error) {
	err = c.ask(ctx, cj.CommandDelivery, w, cj.OwnerRPCTimeout, func(b cj.OwnerBoot, end time.Time) ([]byte, error) {
		return cj.NewPublisherReviewChallenge(b, end, q)
	}, func(peer cj.OwnerBoot, request, answer []byte, live cj.KeyLookup) (err error) {
		out, err = cj.VerifyPublisherReview(peer, request, answer, live, time.Now())
		return err
	})
	return out, err
}

// Claims reads one page of the tenant's live claims from device-management.
func (c *OwnerClient) Claims(ctx context.Context, census Census, q cj.ClaimsLook) (out cj.ClaimsSeen, err error) {
	w, ok := firstOwner(census.Writers[cj.DeviceManagement])
	if !ok {
		return out, cj.ErrOwnerProof
	}
	err = c.ask(ctx, cj.DeviceManagement, w, cj.OwnerRPCTimeout, func(b cj.OwnerBoot, end time.Time) ([]byte, error) {
		return cj.NewClaimsChallenge(b, end, q)
	}, func(peer cj.OwnerBoot, request, answer []byte, live cj.KeyLookup) (err error) {
		out, err = cj.VerifyClaimsLook(peer, request, answer, live, time.Now())
		return err
	})
	return out, err
}

// ask signs one identify challenge for the exact container behind a census writer.
func (c *OwnerClient) ask(ctx context.Context, area string, w Writer, budget time.Duration, challenge func(cj.OwnerBoot, time.Time) ([]byte, error),
	verify func(cj.OwnerBoot, []byte, []byte, cj.KeyLookup) error) error {
	if c == nil || !w.ExpectedArea || !w.Trusted {
		return cj.ErrOwnerProof
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	boot, ip, err := c.resolve(ctx, area, w.Name, w.UID)
	if err != nil || ip != w.IP || boot.ContainerID != w.ContainerID {
		return cj.ErrOwnerProof
	}
	deadline, _ := ctx.Deadline()
	payload, err := challenge(boot, deadline.UTC())
	if err != nil {
		return err
	}
	request, err := c.sign(ctx, cj.PurposeIdentify, payload)
	if err != nil {
		return err
	}
	keys := c.keys(ctx)
	answer, peer, err := c.exchange(ctx, ip, boot, keys, "identify", request)
	if err != nil {
		return err
	}
	if verify(peer, request, answer, keys.Live) != nil || ctx.Err() != nil {
		return cj.ErrOwnerProof
	}
	return nil
}

func (c *OwnerClient) publisherBrokers(ctx context.Context, inventory Inventory, b cj.OwnerBoot) (cj.BrokerPin, error) {
	r, err := c.open()
	if err != nil {
		return "", err
	}
	return r.registrationBrokers(ctx, b, ShadowSources{Brokers: c.brokerLook(inventory, false)})
}

// brokerLook asks device-management for the broker topology. With absent, the
// answer must also show that no server still holds the publisher's connection.
func (c *OwnerClient) brokerLook(inventory Inventory, absent bool) func(context.Context, cj.ShadowLook, map[string]string) (cj.ShadowBrokerObservation, error) {
	return func(ctx context.Context, look cj.ShadowLook, pods map[string]string) (got cj.ShadowBrokerObservation, err error) {
		writers, err := inventory(ctx)
		if err != nil {
			return got, err
		}
		dm := slices.DeleteFunc(slices.Clone(writers[cj.DeviceManagement]), func(w Writer) bool {
			return !w.ExpectedArea || !w.Trusted || net.ParseIP(w.IP) == nil
		})
		if len(dm) == 0 {
			return got, cj.ErrOwnerProof
		}
		// A pod without a connected observer stays unavailable, so ask every
		// pod before giving up. A single pod gets one retry.
		for i := range max(2, len(dm)) {
			err = c.ask(ctx, cj.DeviceManagement, dm[i%len(dm)], cj.OwnerRPCTimeout, func(b cj.OwnerBoot, end time.Time) ([]byte, error) {
				return cj.NewPublisherBrokerChallenge(b, end, cj.PublisherBrokerLook{Look: look, Pods: pods, Absent: absent})
			}, func(peer cj.OwnerBoot, request, answer []byte, live cj.KeyLookup) (err error) {
				got, err = cj.VerifyPublisherBrokerLook(peer, request, answer, live, time.Now())
				return err
			})
			if !retryOwner(ctx, err) {
				break
			}
		}
		return got, err
	}
}

// retryOwner reports a refusal worth another try in the caller's own time,
// including a pod that used up only its share of it.
func retryOwner(ctx context.Context, err error) bool {
	var dial *net.OpError
	return ctx.Err() == nil && (errors.Is(err, cj.ErrStoreUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &dial))
}

// Collect returns a verified receipt for the coordinator's existing locked
// append. The target selects the wire format: an ENFORCE step carries the
// frozen route proof, and a return to SHADOW carries none, because it must
// work after a route was lost. Neither format stands in for the other.
// Before COMMIT the writers must be the ones the round froze: any other set
// needs a new round. A committed epoch never gets one, so a pod replaced since
// must not strand its acknowledgements. There the census just read is the
// inventory held still across the call, and the coordinator has already
// qualified it.
func (c *OwnerClient) Collect(ctx context.Context, census Census, proof cj.ActivationProof, need Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
	writers := census.routeWriterHash()
	if c == nil || writers == nil {
		return cj.ActivationReceipt{}, cj.ErrOwnerProof
	}
	frozen, shadow := census.Routes.WriterHash, proof.Target == control.ModeShadow
	if shadow {
		frozen = proof.CensusHash // the round of a return is bound to the writers alone
	}
	committed := need.Kind == cj.ReceiptAck || need.Kind == cj.ReceiptReleased
	if shadow != (census.RoutePin == nil) || !committed && !bytes.Equal(writers, frozen) ||
		!shadow && census.Routes.Check(*census.RoutePin, proof) != nil {
		return cj.ActivationReceipt{}, cj.ErrOwnerProof
	}
	r, err := c.collect(ctx, census, proof, need, release)
	if retryOwner(ctx, err) {
		return c.collect(ctx, census, proof, need, release)
	}
	return r, err
}

func (c *OwnerClient) collect(ctx context.Context, census Census, proof cj.ActivationProof, need Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, cj.OwnerRPCTimeout)
	defer cancel()
	keys := c.keys(ctx)
	boot, ip, err := c.collectBoot(ctx, census, need)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	floors := census.Floors
	if census.RoutePin != nil {
		floors = census.RoutePin.Floors
	}
	o := cj.OwnerOperation{ActivationProof: proof, Owner: need.Owner, Action: need.Kind, Subject: need.Subject, Boot: boot}
	o.ErasureEpoch = &floors.Device
	if need.Owner == cj.CommandDelivery {
		o.ErasureEpoch = &floors.Command
		switch need.Kind {
		case cj.ReceiptAck, cj.ReceiptReleased:
			o.DeviceErasureEpoch = &floors.Device
		case cj.ReceiptGrantsClear:
			o.ClearedBoots = census.ClearedBoots()
		}
	}
	if release != nil {
		o.Release = release.Evidence
	}
	action, payload, verify, err := censusRequest(census, o, keys)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	request, err := c.sign(ctx, cj.PurposeActivationBinding, payload)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	answer, _, err := c.exchange(ctx, ip, boot, keys, action, request)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	if !c.sameWriters(ctx, census) {
		return cj.ActivationReceipt{}, cj.ErrOwnerProof
	}
	return verify(request, answer)
}

// censusRequest completes o with the census's placement statement and encodes it
// for the endpoint that serves the target. An operation never outlives that
// statement: a receipt before COMMIT is valid until the operation's deadline.
func censusRequest(census Census, o cj.OwnerOperation, keys cj.CollectorKeys) (action string, payload []byte, verify func(request, answer []byte) (cj.ActivationReceipt, error), err error) {
	if census.RoutePin == nil {
		var s cj.Continuity
		raw, err := cj.VerifyActivationEvidence(cj.PurposeContinuity, census.Continuity, keys.Live)
		if err == nil {
			err = json.Unmarshal(raw, &s)
		}
		if err != nil {
			return "", nil, nil, err
		}
		o.Deadline, o.Continuity = s.Deadline, census.Continuity
		payload, err = o.Encode()
		return "operation", payload, func(request, answer []byte) (cj.ActivationReceipt, error) {
			return o.VerifyReceipt(request, answer, keys, time.Now())
		}, err
	}
	pin := *census.RoutePin
	s, err := cj.VerifyRouteContinuity(census.RouteContinuity, keys.Live, pin, time.Now())
	if err != nil {
		return "", nil, nil, err
	}
	o.Deadline, o.Continuity = s.Placement.Deadline, census.RouteContinuity
	bind := cj.NewRouteOperation
	if census.Held {
		bind = cj.NewRecoveryOperation
	}
	q, err := bind(o, census.Routes)
	if err != nil {
		return "", nil, nil, err
	}
	payload, err = q.Encode(pin, keys.Live, time.Now())
	return "route-operation", payload, func(request, answer []byte) (cj.ActivationReceipt, error) {
		return q.VerifyReceipt(request, answer, keys, pin, time.Now())
	}, err
}

// sameWriters enumerates the pods again: an answer counts only if no writer
// joined, left or restarted while the owner was asked.
func (c *OwnerClient) sameWriters(ctx context.Context, census Census) bool {
	if c.inventory == nil {
		return false
	}
	writers, err := c.inventory(ctx)
	before := census.routeWriterHash()
	return err == nil && ctx.Err() == nil && before != nil && bytes.Equal((Census{Writers: writers}).routeWriterHash(), before)
}

func (c *OwnerClient) collectBoot(ctx context.Context, census Census, need Requirement) (cj.OwnerBoot, string, error) {
	writers := census.Writers[need.Owner]
	if need.Kind == cj.ReceiptHandoffsClear && need.Owner == cj.CommandDelivery {
		i := slices.IndexFunc(census.Boots, func(b cj.ShadowBoot) bool { return b.BootID == need.Subject })
		if i >= 0 {
			b := census.Boots[i]
			for _, w := range writers {
				if w.Name == b.PodName && w.UID == b.PodUID {
					boot, ip, err := c.resolve(ctx, need.Owner, w.Name, w.UID)
					if err == nil && ip == w.IP && boot.ContainerID == w.ContainerID {
						boot.KeyID = b.BootID
						return boot, ip, nil
					}
				}
			}
		}
	} else if need.Subject == cj.StoreSubject && (need.Owner == cj.DeviceManagement || need.Owner == cj.CommandDelivery) && len(writers) > 0 {
		target, err := c.Identify(ctx, need.Owner, writers[0])
		return target.Boot, writers[0].IP, err
	}
	return cj.OwnerBoot{}, "", cj.ErrOwnerProof
}

// Call addresses an exact, previously identified boot using the existing signed routes.
func (c *OwnerClient) Call(ctx context.Context, boot cj.OwnerBoot, action string, request []byte) ([]byte, error) {
	if c == nil || boot.KeyID == "" || (action != "floor" && action != "operation" && action != "delivery" && (action != "registered" || boot.Area != cj.CommandDelivery)) {
		return nil, cj.ErrOwnerProof
	}
	ctx, cancel := context.WithTimeout(ctx, ownerRequestTimeout)
	defer cancel()
	live, ip, err := c.resolve(ctx, boot.Area, boot.PodName, boot.PodUID)
	live.KeyID = boot.KeyID
	if err != nil || live != boot {
		return nil, cj.ErrOwnerProof
	}
	answer, _, err := c.exchange(ctx, ip, boot, c.keys(ctx), action, request)
	return answer, err
}

func (c *OwnerClient) resolve(ctx context.Context, area, name, uid string) (cj.OwnerBoot, string, error) {
	r, err := c.open()
	if err != nil {
		return cj.OwnerBoot{}, "", err
	}
	boot, p, err := r.podBoot(ctx, area, name, uid, "", true)
	return boot, p.Status.PodIP, err
}

func (c *OwnerClient) exchange(ctx context.Context, ip string, boot cj.OwnerBoot, keys cj.CollectorKeys, action string, request []byte) ([]byte, cj.OwnerBoot, error) {
	answer, peer, err := c.call(ctx, ip, boot, keys, action, request)
	if err != nil {
		return nil, cj.OwnerBoot{}, err
	}
	live, address, err := c.resolve(ctx, boot.Area, boot.PodName, boot.PodUID)
	live.KeyID = peer.KeyID
	if err != nil || address != ip || live != peer || boot.KeyID != "" && peer != boot || ctx.Err() != nil {
		return nil, cj.OwnerBoot{}, cj.ErrOwnerProof
	}
	return answer, peer, nil
}

// Routes asks one owner of the census to check, close or reopen its command routes.
func (c *OwnerClient) Routes(ctx context.Context, census Census, area string, q cj.RouteControl) ([]cj.RouteState, error) {
	ctx, cancel := context.WithTimeout(ctx, ownerRequestTimeout)
	defer cancel()
	boot, ip, err := c.collectBoot(ctx, census, Requirement{Owner: area, Subject: cj.StoreSubject})
	if err != nil {
		return nil, err
	}
	q.Boot, q.Deadline = boot, time.Now().UTC().Add(cj.OwnerRPCTimeout)
	payload, err := q.Encode()
	if err != nil {
		return nil, err
	}
	request, err := c.sign(ctx, cj.PurposeRouteControl, payload)
	if err != nil {
		return nil, err
	}
	answer, _, err := c.exchange(ctx, ip, boot, c.keys(ctx), "routes", request)
	if err != nil {
		return nil, err
	}
	return cj.OpenRouteControlAnswer(request, answer)
}
