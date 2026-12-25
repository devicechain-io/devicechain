// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/model"
	"gorm.io/gorm"
)

// ProviderSigner checks custody and the durable request before the operator
// decides whether any change is necessary. The receipt names both public
// thumbprints. Never accept a replay against a subsequently changed signer.
func (p ProviderOperator) ProviderSigner(ctx context.Context, request, old string, compromised, apply bool) (kid string, done bool, err error) {
	if request == "" || apply && (old == "" || p.BeforeCommit == nil) {
		return "", false, errRealm
	}
	op := "rotate-signing"
	if compromised {
		op = "rotate-compromised"
	}
	err = p.transaction(ctx, apply, func(tx *gorm.DB, store *iam.Store) error {
		ctx := tx.Statement.Context
		realm, e := p.realm(tx)
		if e != nil || realm.Cluster != p.Cluster || p.verifyKey(ctx, tx) != nil {
			return errRealm
		}
		var keys []model.SigningKey
		if tx.Unscoped().Limit(2).Find(&keys).Error != nil || len(keys) != 1 || !keys[0].Active {
			return errRealm
		}
		pub, e := auth.DecodePublicKeyPEM([]byte(keys[0].PublicKeyPem))
		if e != nil {
			return errRealm
		}
		kid = auth.Thumbprint(pub)
		var actions []providerAction
		if tx.Where("request = ?", request).Limit(2).Find(&actions).Error != nil {
			return errRealm
		}
		if len(actions) != 0 {
			if len(actions) != 1 || old == "" || old == kid || actions[0].Operation != op+"/"+old || actions[0].Principal != kid {
				return errRealm
			}
			done = true
			return nil
		}
		if old != "" && old != kid {
			return errRealm
		}
		if !apply {
			return nil
		}
		bound, e := secrets.BindTx(p.Store, tx)
		if e != nil {
			return errRealm
		}
		set, e := (&Manager{}).rotateSigningKeyInTx(ctx, tx, bound, 0)
		if e != nil {
			return errRealm
		}
		kid = auth.Thumbprint(&set.active.PublicKey)
		if kid == old || tx.Unscoped().Where("active = ?", false).Delete(&model.SigningKey{}).Error != nil || p.separateKeys(tx) != nil {
			return errRealm
		}
		if compromised {
			if e = endProviderSessions(ctx, tx, store); e != nil {
				return e
			}
		}
		done = true
		return tx.Create(&providerAction{Request: request, Operator: p.Operator, Operation: op + "/" + old, Principal: kid}).Error
	})
	if err != nil {
		return "", false, errRealm
	}
	return
}
