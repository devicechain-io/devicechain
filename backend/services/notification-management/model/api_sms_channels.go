// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
)

const smsRecipientSuffix = "/recipient"

// saveSMSCredential runs after insert or under the channel update lock. The encrypted
// fingerprint outlives a clear so renewed consent cannot redirect an existing policy.
func (api *Api) saveSMSCredential(ctx context.Context, tx *gorm.DB, channel *NotificationChannel,
	raw *string, creating bool) error {
	tenant, ok := api.SMSAllowance(ctx)
	if !ok {
		return ErrSMSNotAllowed
	}
	actor, signed := auth.ClaimsFromContext(ctx)
	if !signed || raw == nil {
		return ErrSMSConsent
	}
	cred, err := NewSMSCredential(*raw, tenant.Origin, actor.Username, time.Now())
	if err != nil {
		return err
	}
	ref, err := ChannelSecretRef(ctx, channel.ID)
	if err != nil {
		return err
	}
	store, err := secrets.BindTx(api.Secrets, tx)
	if err != nil {
		return err
	}
	pin := ref
	pin.Name += smsRecipientSuffix
	digest := sha256.Sum256([]byte(cred.To))
	if creating {
		if err := store.Put(ctx, pin, digest[:]); err != nil {
			return err
		}
	} else {
		original, err := store.Resolve(ctx, pin)
		if err != nil {
			return err
		}
		if !bytes.Equal(original, digest[:]) {
			return errors.New("a different sms recipient requires a new channel")
		}
	}
	sealed, err := cred.Seal()
	if err != nil {
		return err
	}
	return store.Put(ctx, ref, []byte(sealed))
}
