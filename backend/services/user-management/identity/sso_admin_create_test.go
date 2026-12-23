// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCreateIdpConnectionRollsBack(t *testing.T) {
	connectionTable := (iam.IdpConnection{}).TableName()
	secretTable := (secrets.Secret{}).TableName()
	for _, tc := range []struct {
		name      string
		table     string
		update    bool
		interrupt bool
	}{
		{name: "connection insert fails", table: connectionTable},
		{name: "secret insert fails", table: secretTable},
		{name: "reference update fails", table: connectionTable, update: true},
		{name: "interrupted before secret insert", table: secretTable, interrupt: true},
		{name: "interrupted before reference update", table: connectionTable, update: true, interrupt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := t.Context()
			db := e.db()
			secretRows := db.WithContext(core.WithSystemContext(ctx)).Unscoped().Model(&secrets.Secret{})
			var before, after int64
			require.NoError(t, secretRows.Count(&before).Error)

			in := IdpConnectionInput{
				Token: "new-idp", Name: "New IdP", Kind: iam.IdpKindTenant,
				Issuer: e.op.url(), ClientID: ssoTestClientID, ClientSecret: ssoTestSecret,
			}
			injected := errors.New("SSO create write interrupted")
			hit := false
			fault := func(tx *gorm.DB) {
				if tx.Statement.Table != tc.table || hit {
					return
				}
				hit = true
				if tc.interrupt {
					// Unwind past the manager's error cleanup and let the
					// database transaction handle the interruption.
					panic(injected)
				}
				tx.AddError(injected)
			}
			// Inject before GORM opens an implicit per-statement transaction.
			const callback = "test:fail-sso-create-write"
			if tc.update {
				require.NoError(t, db.Callback().Update().Before("gorm:begin_transaction").Register(callback, fault))
			} else {
				require.NoError(t, db.Callback().Create().Before("gorm:begin_transaction").Register(callback, fault))
			}
			if tc.interrupt {
				require.PanicsWithValue(t, injected, func() {
					_, _ = e.m.CreateIdpConnection(ctx, in)
				})
			} else {
				result, err := e.m.CreateIdpConnection(ctx, in)
				require.ErrorIs(t, err, injected)
				require.Nil(t, result)
			}
			require.True(t, hit)

			_, err := e.store.IdpConnectionByToken(ctx, in.Token)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "failed create left a connection row")
			require.NoError(t, secretRows.Count(&after).Error)
			assert.Equal(t, before, after, "failed create left a secret row")
			if t.Failed() {
				return
			}

			detail, err := e.m.CreateIdpConnection(ctx, in)
			require.NoError(t, err, "retry with the same token")
			require.True(t, detail.HasSecret)
			ref := iam.IdpConnectionSecretRef(detail.Connection.ID)
			require.Equal(t, ref.Name, detail.Connection.ClientSecretRef)
			value, err := e.m.secrets.Resolve(ctx, ref)
			require.NoError(t, err)
			require.Equal(t, []byte(in.ClientSecret), value)
		})
	}
}
