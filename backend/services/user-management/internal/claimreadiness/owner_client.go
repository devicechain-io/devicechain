// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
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
	sign func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error)
	keys func(context.Context) cj.CollectorKeys
	open func() (ownerReviewer, error)
	call func(context.Context, string, cj.OwnerBoot, cj.CollectorKeys, string, []byte) ([]byte, cj.OwnerBoot, error)
}

func NewOwnerClient(instance string, sign func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error), keys func(context.Context) cj.CollectorKeys) *OwnerClient {
	if !control.Enforced {
		return nil
	}
	open, _ := inClusterOwnerReviewer(instance, censusMount)
	return &OwnerClient{sign, keys, open, cj.CallOwner}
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
		dm := writers[cj.DeviceManagement]
		i := slices.IndexFunc(dm, func(w Writer) bool { return w.ExpectedArea && w.Trusted && net.ParseIP(w.IP) != nil })
		if i < 0 {
			return cj.ShadowBrokerObservation{}, cj.ErrOwnerProof
		}
		q := cj.PublisherBrokerLook{Look: look, Pods: pods}
		_, got, err := c.identify(ctx, cj.DeviceManagement, dm[i], &q)
		var dial *net.OpError
		if ctx.Err() == nil && (errors.Is(err, cj.ErrStoreUnavailable) || errors.As(err, &dial)) {
			_, got, err = c.identify(ctx, cj.DeviceManagement, dm[i], &q)
		}
		return got, err
	}})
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
	if err != nil || address != ip || live != peer || ctx.Err() != nil {
		return nil, cj.OwnerBoot{}, cj.ErrOwnerProof
	}
	return answer, peer, nil
}
