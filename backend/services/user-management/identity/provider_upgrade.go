// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"gorm.io/gorm"
)

// VerifyUpgrade authenticates the installed realm and its active signer
// independently of the current status of the original administrator.
func (p ProviderOperator) VerifyUpgrade(ctx context.Context) error {
	if !p.valid() {
		return errRealm
	}
	if iam.InSnapshot(ctx) {
		return iam.ErrOutsideSnapshot
	}
	return rdb.ReadSnapshotDB(ctx, p.DB, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		realm, err := p.realm(tx)
		if err != nil || realm.Cluster != p.Cluster {
			return errRealm
		}
		return p.verifyKey(tx.Statement.Context, tx)
	})
}
