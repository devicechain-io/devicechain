// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
)

// OwnerContext derives scope only inside an authenticated callback.
func (p *OwnerProcess) OwnerContext(ctx context.Context, boot OwnerBoot, mirror PlacementMirror, statement []byte, tenant string) (context.Context, error) {
	if current, ok := core.TenantFromContext(ctx); core.IsSystemContext(ctx) || ok && current != tenant || tenant == "" {
		return nil, ErrOwnerProof
	}
	return p.WithPlacement(core.WithTenant(ctx, tenant), boot, mirror, statement), nil
}

type registeredAnswer struct {
	Request [32]byte
	Receipt []byte
	Boots   []ShadowBoot
}

func orderedBoots(boots []ShadowBoot) bool {
	for i, b := range boots {
		if b.BootID == "" || b.PodName == "" || b.PodUID == "" || i > 0 && boots[i-1].BootID >= b.BootID {
			return false
		}
	}
	return boots != nil
}

// AnswerRegistered brackets the complete registry scan with two readbacks
// of the very operation opened by Answer. The second supplies database time.
func (p *OwnerProcess) AnswerRegistered(request []byte, read func(OwnerOperation) ([]ShadowBoot, time.Time, error)) ([]byte, error) {
	var a registeredAnswer
	receipt, err := p.Answer(request, func(o OwnerOperation) (time.Time, error) {
		if o.Owner != CommandDelivery || o.Action != ReceiptWritersIdle {
			return time.Time{}, ErrOwnerProof
		}
		boots, at, err := read(o)
		a.Boots = boots
		return at, err
	})
	if err != nil {
		return nil, err
	}
	if !orderedBoots(a.Boots) {
		return nil, ErrOwnerProof
	}
	a.Request, a.Receipt = sha256.Sum256(request), receipt
	data, err := workload.Canonical(a)
	if err != nil {
		return nil, err
	}
	// Let the envelope limit include the signature even when the payload
	// alone exceeds MaxOwnerBytes. The listener maps overflow to 413.
	return SignActivationEvidence(PurposeRegistered, p.key, data)
}

// VerifyRegistered authenticates both layers before exposing any inventory.
// The caller still has to match every row to its independent live census.
func (o OwnerOperation) VerifyRegistered(request, answer []byte, keys CollectorKeys, now time.Time) ([]ShadowBoot, error) {
	var a registeredAnswer
	var receipt OwnerReceipt
	if o.Owner != CommandDelivery || o.Action != ReceiptWritersIdle || len(answer) <= activationEvidenceHeader ||
		decodeOwner(answer[activationEvidenceHeader:], &a) != nil || a.Request != sha256.Sum256(request) || !orderedBoots(a.Boots) {
		return nil, ErrOwnerProof
	}
	if _, err := o.VerifyReceipt(request, a.Receipt, keys, now); err != nil || decodeOwner(a.Receipt[activationEvidenceHeader:], &receipt) != nil {
		return nil, ErrOwnerProof
	}
	c, err := VerifyOwnerEndorsement(o.Boot, receipt.Endorsement, keys.Live, now)
	if err != nil {
		return nil, err
	}
	if _, err = VerifyActivationEvidence(PurposeRegistered, answer, func(string) (ed25519.PublicKey, error) { return c.PublicKey, nil }); err != nil {
		return nil, err
	}
	return a.Boots, nil
}
