// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// takesParentShare reports whether the query that just ran took a row of table FOR SHARE: a
// write now holds the parent its row names.
func takesParentShare(tx *gorm.DB, table string) bool {
	if tx.Statement.Table != table {
		return false
	}
	lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
	return ok && lock.Strength == "SHARE"
}

// receiveWithin is a bounded receive, so a schedule that never ran its course fails the test
// instead of hanging it.
func receiveWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(30 * time.Second):
		t.Fatalf("%s never finished", what)
		panic("unreachable")
	}
}

// A tenant purge deletes a tenant's rows in one transaction, in an order the catalog fixes: it
// locks every device first, and deletes command and rule definitions before profiles, and
// provisioning profiles and trust anchors before types. The tenant fence lets a transaction
// that was already admitted overlap the sweep. A write that holds a parent must therefore never
// wait for a row the sweep reaches before that parent. Each case stops the write at the point
// where the two could close a cycle, runs a real sweep until it waits for the write or has
// finished, and lets the write go on. The sweep must never be a deadlock victim, and the write
// ends with exactly the outcome named.
func TestClaimsV20DMParentWritersDoNotDeadlockWithPurgePostgres(t *testing.T) {
	profileOf := func(t *testing.T, api *Api, ctx context.Context, token string) {
		_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: token})
		require.NoError(t, err)
	}
	typeOf := func(t *testing.T, api *Api, ctx context.Context, token string, profile *string) {
		_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: token, ProfileToken: profile})
		require.NoError(t, err)
	}
	command := func(api *Api, ctx context.Context, token, profile, key string) error {
		_, err := api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: token, DeviceProfileToken: profile, CommandKey: key})
		return err
	}
	metric := func(api *Api, ctx context.Context, token, profile, key string) error {
		_, err := api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: token, DeviceProfileToken: profile, MetricKey: key, DataType: string(MetricDouble)})
		return err
	}
	rule := func(api *Api, ctx context.Context, token, profile string) error {
		_, err := api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: token, DeviceProfileToken: profile, Definition: `{}`})
		return err
	}
	provision := func(api *Api, ctx context.Context, token, typ string, anchor *string) error {
		_, err := api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{Token: token, ProvisionKey: "key-" + token,
			Strategy: string(ProvisionAllowNew), DeviceTypeToken: typ, Enabled: true, TrustAnchorToken: anchor})
		return err
	}
	retype := func(api *Api, ctx context.Context) error {
		_, err := api.UpdateDevice(ctx, "pg-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("sensor")})
		return err
	}
	to := dcgraphql.OptionalStringOf("pg-to")
	anchorToken := "pg-anchor"
	const typeUpdated = "device_types updated"
	for _, c := range []struct {
		name string
		// The write stops once it holds a row of parent, or, with insert set, just before it
		// inserts into that table ("device_types updated": once it has updated its type).
		parent, insert string
		seed           func(t *testing.T, api *Api, ctx context.Context)
		write          func(api *Api, ctx context.Context) error
		want           error // nil: the write commits, and the purge's next pass collects it
	}{
		{"device re-type from a type with no profile", "device_types", "", func(t *testing.T, api *Api, ctx context.Context) {
			typeOf(t, api, ctx, "pg-from", nil)
			_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "pg-dev", DeviceTypeToken: "pg-from"})
			require.NoError(t, err)
		}, retype, errDeviceBusy},
		{"device re-type from a type with a profile", "device_types", "", func(t *testing.T, api *Api, ctx context.Context) {
			from := "pg-from-profile"
			profileOf(t, api, ctx, from)
			typeOf(t, api, ctx, "pg-from", &from)
			_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "pg-dev", DeviceTypeToken: "pg-from"})
			require.NoError(t, err)
		}, retype, errDeviceBusy},
		{"command reparent", "device_profiles", "", func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, command(api, ctx, "pg-cmd", "pg-from", "drive"))
		}, func(api *Api, ctx context.Context) error {
			_, err := api.UpdateCommandDefinition(ctx, "pg-cmd", &CommandDefinitionUpdateRequest{DeviceProfileToken: to})
			return err
		}, errCommandDefinitionBusy},
		{"rule reparent", "device_profiles", "", func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, rule(api, ctx, "pg-rule", "pg-from"))
		}, func(api *Api, ctx context.Context) error {
			_, err := api.UpdateDetectionRule(ctx, "pg-rule", &DetectionRuleUpdateRequest{DeviceProfileToken: to})
			return err
		}, errDetectionRuleBusy},
		// A re-point stamps the type's devices, which the sweep holds, after the type.
		{"type re-point", "", typeUpdated, func(t *testing.T, api *Api, ctx context.Context) {
			from := "pg-from"
			typeOf(t, api, ctx, "pg-type", &from)
			_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "pg-dev", DeviceTypeToken: "pg-type"})
			require.NoError(t, err)
		}, func(api *Api, ctx context.Context) error {
			_, err := api.UpdateDeviceType(ctx, "pg-type", &DeviceTypeUpdateRequest{ProfileToken: to})
			return err
		}, errDeviceOfTypeBusy},
		// The same, clearing another tenant's protected profile: the only row the repair holds
		// that the sweep wants is the type.
		{"repair of a protected orphan that has a device", "", typeUpdated, func(t *testing.T, api *Api, ctx context.Context) {
			foreign := "pg-foreign"
			profileOf(t, api, ctx, foreign)
			typeOf(t, api, ctx, "pg-type", &foreign)
			_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "pg-dev", DeviceTypeToken: "pg-type"})
			require.NoError(t, err)
			sys := api.RDB.DB(core.WithSystemContext(ctx))
			require.NoError(t, sys.Exec(`INSERT INTO "device-management".automation_review_policies (created_at, updated_at, tenant_id, device_profile_id, required, updated_by)
 SELECT now(), now(), tenant_id || '-other', id, true, 'test' FROM "device-management".device_profiles WHERE token = ?`, foreign).Error)
			require.NoError(t, sys.Exec(`UPDATE "device-management".device_profiles SET tenant_id = tenant_id || '-other' WHERE token = ?`, foreign).Error)
		}, func(api *Api, ctx context.Context) error {
			_, err := api.UpdateDeviceType(ctx, "pg-type", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalString{Set: true}})
			return err
		}, errDeviceOfTypeBusy},
		// The sweep reaches metric definitions after the profiles, so nothing holds this one.
		{"metric reparent", "device_profiles", "", func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, metric(api, ctx, "pg-metric", "pg-from", "tempC"))
		}, func(api *Api, ctx context.Context) error {
			_, err := api.UpdateMetricDefinition(ctx, "pg-metric", &MetricDefinitionUpdateRequest{DeviceProfileToken: to})
			return err
		}, nil},
		// A create whose token is taken waits, inside its insert, for the sweep that is deleting
		// the row that has it. It must not hold the profile then.
		{"command create under a taken token", "", "command_definitions", func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, command(api, ctx, "pg-cmd", "pg-from", "drive"))
		}, func(api *Api, ctx context.Context) error { return command(api, ctx, "pg-cmd", "pg-to", "stop") }, gorm.ErrRecordNotFound},
		{"rule create under a taken token", "", "detection_rules", func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, rule(api, ctx, "pg-rule", "pg-from"))
		}, func(api *Api, ctx context.Context) error { return rule(api, ctx, "pg-rule", "pg-to") }, gorm.ErrRecordNotFound},
		{"provisioning profile create under a taken token", "", "provisioning_profiles", func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, provision(api, ctx, "pg-pp", "sensor", nil))
		}, func(api *Api, ctx context.Context) error { return provision(api, ctx, "pg-pp", "sensor", nil) }, gorm.ErrRecordNotFound},
		{"certificate provisioning profile create", "device_types", "", func(t *testing.T, api *Api, ctx context.Context) {
			_, err := api.CreateDeviceTrustAnchor(ctx, &DeviceTrustAnchorCreateRequest{Token: anchorToken, CertificatePem: newRootCA(t, "Purge Root").pem()})
			require.NoError(t, err)
		}, func(api *Api, ctx context.Context) error {
			return provision(api, ctx, "pg-ppx", "sensor", &anchorToken)
		}, nil},
		// It holds its own row before the type, as the sweep does.
		{"provisioning profile re-type", "device_types", "", func(t *testing.T, api *Api, ctx context.Context) {
			typeOf(t, api, ctx, "pg-type-to", nil)
			require.NoError(t, provision(api, ctx, "pg-pp", "sensor", nil))
		}, func(api *Api, ctx context.Context) error {
			_, err := api.UpdateProvisioningProfile(ctx, "pg-pp", &ProvisioningProfileUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("pg-type-to")})
			return err
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			api, ctx, tenant := controlPG(t)
			api.EnrollmentKeys = testEnrollmentKeys
			api.DeviceSecretKey = testSecretKey
			system := core.WithSystemContext(ctx)
			sys := api.RDB.DB(system)
			profileOf(t, api, ctx, "pg-from")
			profileOf(t, api, ctx, "pg-to")
			if c.seed != nil {
				c.seed(t, api, ctx)
			}
			plan, err := tenantpurge.Classify(system, sys)
			require.NoError(t, err)
			attrprotocol.RegisterPurge(plan)
			sweep := func() error {
				_, err := tenantpurge.Sweep(system, sys, plan, tenant, time.Now().UTC().Add(-time.Second), nil)
				return err
			}

			type pauseKey struct{}
			var fired bool
			var scheduleErr error
			purged := make(chan error, 1)
			race := func(tx *gorm.DB) {
				fired = true
				writer := backendPID(t, tx)
				finished := make(chan struct{})
				go func() {
					purged <- sweep()
					close(finished)
				}()
				deadline := time.Now().Add(20 * time.Second)
				for {
					select {
					case <-finished:
						return
					case <-time.After(10 * time.Millisecond):
					}
					var waiting int64
					if scheduleErr = sys.Raw(`SELECT count(*) FROM pg_stat_activity a WHERE a.datname = current_database()
 AND ?::int = ANY(pg_blocking_pids(a.pid)) AND a.query LIKE 'DELETE FROM%'`, writer).Scan(&waiting).Error; scheduleErr != nil || waiting > 0 {
						return
					}
					if time.Now().After(deadline) {
						scheduleErr = fmt.Errorf("the sweep neither waited for the write nor finished")
						return
					}
				}
			}
			paused := func(tx *gorm.DB) bool { return tx.Statement.Context.Value(pauseKey{}) != nil && !fired }
			queries, creates := api.RDB.Database.Callback().Query(), api.RDB.Database.Callback().Create()
			require.NoError(t, queries.After("gorm:query").Register("test:dm_purge_parent_held", func(tx *gorm.DB) {
				if c.parent != "" && paused(tx) && takesParentShare(tx, c.parent) {
					race(tx)
				}
			}))
			require.NoError(t, creates.Before("gorm:create").Register("test:dm_purge_before_insert", func(tx *gorm.DB) {
				if c.insert != "" && paused(tx) && tx.Statement.Table == c.insert {
					race(tx)
				}
			}))
			updates := api.RDB.Database.Callback().Update()
			require.NoError(t, updates.After("gorm:update").Register("test:dm_purge_type_updated", func(tx *gorm.DB) {
				if c.insert == typeUpdated && paused(tx) && tx.Statement.Table == "device_types" {
					require.NoError(t, tx.Error)
					race(tx)
				}
			}))
			t.Cleanup(func() {
				_ = updates.Remove("test:dm_purge_type_updated")
				_ = queries.Remove("test:dm_purge_parent_held")
				_ = creates.Remove("test:dm_purge_before_insert")
			})

			// A re-type can hide a deadlock in a retried attempt or in staleOnConflict.
			// Watch the statements as well as the final refusal.
			if c.want == errDeviceBusy {
				deadlocks := watchDeadlocks(t, api)
				logs := logSink.Capture(t)
				log.Warn().Msg("watching device re-type during purge")
				t.Cleanup(func() {
					require.Zero(t, deadlocks.Load(), "the re-type or the sweep was a deadlock victim")
					require.Contains(t, logs.String(), "watching device re-type during purge", "log capture is live")
					require.NotContains(t, logs.String(), "aborted for a concurrent one")
				})
			}
			written := make(chan error, 1)
			go func() { written <- c.write(api, context.WithValue(ctx, pauseKey{}, true)) }()
			writeErr := receiveWithin(t, written, "the write")
			require.True(t, fired, "the write reached the schedule (%v)", writeErr)
			purgeErr := receiveWithin(t, purged, "the sweep")
			require.NoError(t, scheduleErr)
			require.False(t, rdb.IsDeadlock(writeErr), "the write was a deadlock victim (sweep: %v)", purgeErr)
			require.False(t, rdb.IsDeadlock(purgeErr), "the sweep was a deadlock victim (write: %v)", writeErr)
			if c.want == nil {
				// The write committed under the sweep, which then may meet a row it had already
				// passed. The next pass collects it.
				require.NoError(t, writeErr)
				require.NoError(t, sweep(), "the next pass collects what the write left (first pass: %v)", purgeErr)
			} else {
				// A device writer yields and tries again. It can then meet the sweep at another of its
				// rows, or find that the sweep has finished and its row is gone.
				retried := errors.Is(c.want, errDeviceBusy) || errors.Is(c.want, errDeviceOfTypeBusy)
				if !retried || !answersStaleWrite(writeErr) && !errors.Is(writeErr, gorm.ErrRecordNotFound) {
					require.ErrorIs(t, writeErr, c.want)
				}
				require.NoError(t, purgeErr, "the sweep completes once the write yields")
			}
			for _, table := range []string{"devices", "device_types", "device_profiles", "provisioning_profiles",
				"command_definitions", "metric_definitions", "detection_rules"} {
				var left int64
				require.NoError(t, sys.Table(`"device-management".`+table).Where("tenant_id = ?", tenant).Count(&left).Error)
				require.Zero(t, left, table)
			}
		})
	}
}

// Lock the last device in id order. Release only after PostgreSQL refuses the stamp,
// so a late start cannot pass as a successful retry.
func TestClaimsV20DMTypeRepointBusyDevicePostgres(t *testing.T) {
	const size = 1000
	for _, tc := range []struct {
		name    string
		release bool
	}{
		{"brief", true},
		{"held", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx, ids := ownershipPgRig(t, size)
			db := api.RDB.DB(ctx)
			target, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "target"})
			require.NoError(t, err)
			var before DeviceType
			require.NoError(t, db.Where("token = ?", "pump").First(&before).Error)
			roster := &captureRoster{}
			api.DeviceRosterPublisher = roster

			holder, _ := holdDeviceRow(t, api, ctx, ids[size-1])
			misses := 0
			updates := db.Callback().Update()
			const hook = "test:busy_device_stamp"
			require.NoError(t, updates.After("gorm:update").Register(hook, func(tx *gorm.DB) {
				if tx.Statement.Table == "devices" && rdb.IsLockNotAvailable(tx.Error) {
					misses++
					if tc.release && misses == 1 {
						require.NoError(t, holder.Rollback().Error)
					}
				}
			}))
			defer updates.Remove(hook)

			// The deadline catches a blocking lock. Count actual refusals for the retry budget.
			bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			start := time.Now()
			got, err := api.UpdateDeviceType(bounded, before.Token, &DeviceTypeUpdateRequest{
				ProfileToken: dcgraphql.OptionalStringOf(target.Token),
			})
			t.Logf("re-point took %s with %d refused stamps", time.Since(start), misses)
			var after DeviceType
			require.NoError(t, db.First(&after, before.ID).Error)
			var stamped int64
			require.NoError(t, db.Model(&Device{}).Where("device_type_id = ? AND expected_since IS NOT NULL", before.ID).Count(&stamped).Error)
			if tc.release {
				require.NoError(t, err)
				require.Equal(t, 1, misses)
				require.Equal(t, &target.ID, got.ProfileId)
				require.Equal(t, &target.ID, after.ProfileId)
				require.Equal(t, int64(size), stamped)
				require.Len(t, roster.events, size)
				return
			}
			require.ErrorIs(t, err, errDeviceOfTypeBusy)
			require.True(t, answersStaleWrite(err))
			require.Equal(t, before.ProfileId, after.ProfileId)
			require.Equal(t, before.UpdatedAt, after.UpdatedAt)
			require.Zero(t, stamped)
			require.Empty(t, roster.events)
			require.Equal(t, 3, misses, "one attempt and two retries")
		})
	}
}
