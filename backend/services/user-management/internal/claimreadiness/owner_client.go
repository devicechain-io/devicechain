// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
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
	target, _, err := c.identify(ctx, area, w, nil)
	return target, err
}

func (c *OwnerClient) identify(ctx context.Context, area string, w Writer, look *cj.PublisherBrokerLook) (AbortTarget, cj.ShadowBrokerObservation, error) {
	var none cj.ShadowBrokerObservation
	if c == nil || !w.ExpectedArea || !w.Trusted {
		return AbortTarget{}, none, cj.ErrOwnerProof
	}
	budget := ownerRequestTimeout
	if look != nil {
		budget = cj.OwnerRPCTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	boot, ip, err := c.resolve(ctx, area, w.Name, w.UID)
	if err != nil || ip != w.IP || boot.ContainerID != w.ContainerID {
		return AbortTarget{}, none, cj.ErrOwnerProof
	}
	deadline, _ := ctx.Deadline()
	var payload []byte
	if look == nil {
		payload, err = cj.NewOwnerChallenge(boot, deadline.UTC(), nil)
	} else {
		payload, err = cj.NewPublisherBrokerChallenge(boot, deadline.UTC(), *look)
	}
	if err != nil {
		return AbortTarget{}, none, err
	}
	request, err := c.sign(ctx, cj.PurposeIdentify, payload)
	if err != nil {
		return AbortTarget{}, none, err
	}
	keys := c.keys(ctx)
	answer, peer, err := c.exchange(ctx, ip, boot, keys, "identify", request)
	if err != nil {
		return AbortTarget{}, none, err
	}
	if look != nil {
		got, err := cj.VerifyPublisherBrokerLook(peer, request, answer, keys.Live, time.Now())
		if ctx.Err() != nil {
			return AbortTarget{}, none, cj.ErrOwnerProof
		}
		return AbortTarget{}, got, err
	}
	endorsement, err := cj.VerifyOwnerChallenge(peer, false, request, answer, keys.Live, time.Now())
	if err != nil || ctx.Err() != nil {
		return AbortTarget{}, none, cj.ErrOwnerProof
	}
	return AbortTarget{Boot: peer, Endorsement: endorsement}, none, nil
}

func (c *OwnerClient) publisherBrokers(ctx context.Context, inventory Inventory, b cj.OwnerBoot) (cj.BrokerPin, error) {
	r, err := c.open()
	if err != nil {
		return "", err
	}
	return r.registrationBrokers(ctx, b, ShadowSources{Brokers: func(ctx context.Context, look cj.ShadowLook, pods map[string]string) (cj.ShadowBrokerObservation, error) {
		writers, err := inventory(ctx)
		if err != nil {
			return cj.ShadowBrokerObservation{}, err
		}
		dm := slices.DeleteFunc(slices.Clone(writers[cj.DeviceManagement]), func(w Writer) bool {
			return !w.ExpectedArea || !w.Trusted || net.ParseIP(w.IP) == nil
		})
		if len(dm) == 0 {
			return cj.ShadowBrokerObservation{}, cj.ErrOwnerProof
		}
		q := cj.PublisherBrokerLook{Look: look, Pods: pods}
		// A pod without a connected observer stays unavailable, so ask every
		// pod before giving up. A single pod gets one retry.
		var got cj.ShadowBrokerObservation
		for i := range max(2, len(dm)) {
			if _, got, err = c.identify(ctx, cj.DeviceManagement, dm[i%len(dm)], &q); !retryOwner(ctx, err) {
				break
			}
		}
		return got, err
	}})
}

// retryOwner reports a refusal worth another try in the caller's own time,
// including a pod that used up only its share of it.
func retryOwner(ctx context.Context, err error) bool {
	var dial *net.OpError
	return ctx.Err() == nil && (errors.Is(err, cj.ErrStoreUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &dial))
}

// Collect returns a verified receipt for the coordinator's existing locked
// append. The census and continuity must carry the same frozen route proof.
func (c *OwnerClient) Collect(ctx context.Context, census Census, proof cj.ActivationProof, need Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
	if c == nil || c.inventory == nil || census.RoutePin == nil ||
		!bytes.Equal(census.routeWriterHash(), census.Routes.WriterHash) || census.Routes.Check(*census.RoutePin, proof) != nil {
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
	pin := *census.RoutePin
	keys := c.keys(ctx)
	s, err := cj.VerifyRouteContinuity(census.Continuity, keys.Live, pin, time.Now())
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	boot, ip, err := c.collectBoot(ctx, census, need)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	floor := pin.Floors.Device
	if need.Owner == cj.CommandDelivery {
		floor = pin.Floors.Command
	}
	proof.ErasureEpoch = &floor
	o := cj.OwnerOperation{ActivationProof: proof, Owner: need.Owner, Action: need.Kind, Subject: need.Subject,
		Boot: boot, Deadline: s.Placement.Deadline, Continuity: census.Continuity}
	if release != nil {
		o.Release = release.Evidence
	}
	if need.Owner == cj.CommandDelivery {
		switch need.Kind {
		case cj.ReceiptAck, cj.ReceiptReleased:
			o.DeviceErasureEpoch = &pin.Floors.Device
		case cj.ReceiptGrantsClear:
			o.ClearedBoots = census.ClearedBoots()
		}
	}
	q, err := cj.NewRouteOperation(o, census.Routes)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	payload, err := q.Encode(pin, keys.Live, time.Now())
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	request, err := c.sign(ctx, cj.PurposeActivationBinding, payload)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	answer, _, err := c.exchange(ctx, ip, boot, keys, "route-operation", request)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	writers, err := c.inventory(ctx)
	if err != nil || ctx.Err() != nil || !bytes.Equal((Census{Writers: writers}).routeWriterHash(), census.Routes.WriterHash) {
		return cj.ActivationReceipt{}, cj.ErrOwnerProof
	}
	return q.VerifyReceipt(request, answer, keys, pin, time.Now())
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
