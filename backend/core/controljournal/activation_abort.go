// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"crypto/ed25519"
	"reflect"
	"strings"
	"time"
)

// AbortAuthorization is the signed payload of the single ABORT receipt.
// The audit and the two purge floors live inside the immutable evidence.
type AbortAuthorization struct {
	ActivationReceipt
	Actor, Reason             string
	DeviceFloor, CommandFloor int64
}

func (a AbortAuthorization) Encode() ([]byte, error) {
	if !a.validSlot() || a.Kind != ReceiptAbort || a.Evidence != nil || a.ValidUntil != nil ||
		a.ObservedAt.IsZero() || a.ObservedAt.Location() != time.UTC || a.ObservedAt.Nanosecond()%1000 != 0 ||
		strings.TrimSpace(a.Actor) == "" || len(a.Actor) > 256 || strings.TrimSpace(a.Reason) == "" || len(a.Reason) > 1024 ||
		a.DeviceFloor < 0 || a.CommandFloor < 0 {
		return nil, ErrOwnerProof
	}
	return ownerBytes(a)
}

// DecodeAbort decodes an already authenticated payload, rejecting noncanonical bytes.
func DecodeAbort(payload []byte) (AbortAuthorization, error) {
	var a AbortAuthorization
	if decodeOwner(payload, &a) != nil {
		return AbortAuthorization{}, ErrOwnerProof
	}
	if _, err := a.Encode(); err != nil {
		return AbortAuthorization{}, err
	}
	return a, nil
}

// BindAbort checks the original evidence through the registry before putting
// its bytes and public key under the new boot-bound signature.
func (o *OwnerOperation) BindAbort(evidence []byte, stored KeyLookup) error {
	if stored == nil || o.Action != ReceiptAborted {
		return ErrOwnerProof
	}
	var key ed25519.PublicKey
	_, err := VerifyActivationEvidence(PurposeAbortAuthorization, evidence, func(id string) (ed25519.PublicKey, error) {
		var err error
		key, err = stored(id)
		return key, err
	})
	if err != nil {
		return err
	}
	o.Abort, o.AbortKey = bytes.Clone(evidence), key
	if !o.Valid() {
		return ErrOwnerProof
	}
	return nil
}

func (o OwnerOperation) aborts() bool {
	payload, err := VerifyActivationEvidence(PurposeAbortAuthorization, o.Abort, func(string) (ed25519.PublicKey, error) { return o.AbortKey, nil })
	if err != nil || o.ErasureEpoch == nil {
		return false
	}
	a, err := DecodeAbort(payload)
	if err != nil {
		return false
	}
	floor := a.DeviceFloor
	if o.Owner == CommandDelivery {
		floor = a.CommandFloor
	}
	a.ErasureEpoch = &floor
	return reflect.DeepEqual(o.ActivationProof, a.ActivationProof) && a.ObservedAt.Before(o.Deadline)
}
