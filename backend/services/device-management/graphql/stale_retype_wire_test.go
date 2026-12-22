// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-device-management/model"
)

// A device re-type that lost its source to another request is refused as a stale write, which
// tells the client to reload and retry, and never as NOT_FOUND: the device and the type it was
// sent to both exist. SQLite runs one connection, so the other request's writes are planted as
// statements at the point where they would have committed; the Postgres test in the model
// package forces the same two schedules between real transactions.
func TestStaleRetypeWithADeletedSourceIsAStaleWrite(t *testing.T) {
	const mutation = `mutation { updateDevice(token: "acme-pump", request: {deviceTypeToken: "retype-to"}) { token } }`
	for _, c := range []struct {
		name  string
		reads func(tx *gorm.DB) bool
		other []string
	}{
		{"the device was moved and its type deleted", func(tx *gorm.DB) bool {
			_, devices := tx.Statement.Dest.(*[]*model.Device)
			return devices
		}, []string{
			`UPDATE devices SET device_type_id = (SELECT id FROM device_types WHERE token = 'retype-other') WHERE token = 'acme-pump'`,
			`DELETE FROM device_types WHERE token = 'retype-from'`,
		}},
		{"the type was re-pointed and its profile deleted", func(tx *gorm.DB) bool {
			_, one := tx.Statement.Dest.(*model.DeviceType)
			return one
		}, []string{
			`UPDATE device_types SET profile_id = (SELECT id FROM device_profiles WHERE token = 'retype-q') WHERE token = 'retype-from'`,
			`DELETE FROM device_profiles WHERE token = 'retype-p'`,
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newIntegrationWireFixture(t)
			ctx := f.operator()
			for _, p := range []string{"retype-p", "retype-q"} {
				_, err := f.api.CreateDeviceProfile(ctx, &model.DeviceProfileCreateRequest{Token: p})
				require.NoError(t, err)
			}
			from := "retype-p"
			_, err := f.api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "retype-from", ProfileToken: &from})
			require.NoError(t, err)
			for _, token := range []string{"retype-to", "retype-other"} {
				_, err = f.api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: token})
				require.NoError(t, err)
			}
			require.NoError(t, f.db.Exec(`UPDATE devices SET device_type_id = (SELECT id FROM device_types WHERE token = 'retype-from') WHERE token = 'acme-pump'`).Error)

			fired := false
			require.NoError(t, f.db.Callback().Query().After("gorm:after_query").Register("test:stale-retype", func(tx *gorm.DB) {
				if fired || !c.reads(tx) {
					return
				}
				fired = true
				for _, statement := range c.other {
					res := tx.Session(&gorm.Session{NewDB: true}).Exec(statement)
					require.NoError(t, res.Error)
					require.Equal(t, int64(1), res.RowsAffected, statement)
				}
			}))
			got := serve(t, ctx, mutation, nil)
			require.True(t, fired)
			require.Len(t, got.errs, 1)
			require.Equal(t, "STALE_WRITE", got.errs[0].Extensions["code"], got.errs[0].Message)
			require.Contains(t, got.errs[0].Message, "device was modified by another writer; reload and try again")
		})
	}
}
