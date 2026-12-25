// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !claims_dormant

package admin

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

// Without owner enrolment no tenant can get the creation proof, so creation must
// stay possible without one. A configured enrolment that fails must refuse.
func TestCreateTenantFollowsTheStaticEnrolment(t *testing.T) {
	for _, tc := range []struct {
		name, census, dm, cd string
		restricted           bool
	}{
		{name: "no census"},
		{name: "census without a catalogue", census: "instance-config"},
		{name: "configured but not ready", census: "instance-config", dm: "dm", cd: "cd", restricted: true},
		{name: "half configured", census: "instance-config", dm: "dm", restricted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			t.Setenv("DC_CLAIM_READINESS_CONFIG_SECRET", tc.census)
			t.Setenv("DC_OWNER_DM_ACCOUNT", tc.dm)
			t.Setenv("DC_OWNER_CD_ACCOUNT", tc.cd)
			s, db := newPurgeTestServiceDB(t)
			require.NoError(t, schema.NewTenantCreationMigration().Migrate(db.WithContext(ctx)))
			notReady := errors.New("no trusted owner yet")
			s.SetTenantCreationInitializer(func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
				return rdb.EvidencePlacement{}, notReady
			})
			chosen := "chosen"
			for _, token := range []*string{nil, &chosen} {
				created, err := s.CreateTenant(ctx, TenantInput{Token: token, Name: "Plain", TierToken: iam.TierSilverToken})
				if tc.restricted {
					require.ErrorIs(t, err, notReady)
					continue
				}
				require.NoError(t, err)
				require.True(t, created.Enabled)
			}
			// NULL is the unknown history that activation refuses for good.
			var history []sql.NullBool
			require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).
				Raw("SELECT control_creation_pending FROM iam_tenants WHERE name = 'Plain'").Scan(&history).Error)
			require.Len(t, history, 2)
			for _, h := range history {
				require.Equal(t, sql.NullBool{Bool: tc.restricted, Valid: tc.restricted}, h)
			}
		})
	}
}
