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
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// deadlockAfter sets when this transaction looks for a deadlock while it waits. The side whose
// timer ends first once both wait is the victim.
func deadlockAfter(tx *gorm.DB, d string) error {
	return tx.Session(&gorm.Session{NewDB: true}).Exec("SELECT set_config('deadlock_timeout', ?, true)", d).Error
}

// A write admitted before the tenant was fenced can take rows in the opposite order to the purge.
// PostgreSQL then aborts one of the two. Both schedules are forced here, each with either side
// as the victim: the purge must finish either way, by starting its transaction again, and the
// write must succeed or be refused in the API's own terms. Exactly one deadlock proves that the
// cycle really formed.
func TestPurgeDeadlockHasNoLastingVictimPostgres(t *testing.T) {
	was := unitWaitLimit
	t.Cleanup(func() { unitWaitLimit = was })
	// Longer than the deadlock timers below, so the cycle is found and not only waited out.
	unitWaitLimit = "20s"
	for _, victim := range []string{"purge", "writer"} {
		for _, kind := range []string{"reset over two profiles", "token recovery behind a gateway"} {
			t.Run(kind+", victim "+victim, func(t *testing.T) {
				f := newPgFixture(t)
				ctx, cancel := context.WithTimeout(f.ctx, 60*time.Second)
				defer cancel()
				system := core.WithSystemContext(ctx)
				sys := f.mgr.DB(system)

				// The write, and the table whose lock closes the cycle on its side.
				var write func(ctx context.Context) error
				var table string
				// The purge stops while it deletes this profile, until the write waits for it.
				var stopAt uint
				if kind == "reset over two profiles" {
					f.profile("first", ProvisionAllowNew)
					f.profile("second", ProvisionAllowNew)
					one, err := f.register("first", "one", material(41))
					require.NoError(t, err)
					two, err := f.register("second", "two", material(42))
					require.NoError(t, err)
					var moved DeviceCredential
					require.NoError(t, f.mgr.DB(ctx).Where("device_id = ?", pgDeviceID(t, f, two.DeviceToken)).Take(&moved).Error)
					_, err = f.api.UpdateDeviceCredential(ctx, moved.Token, &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(one.DeviceToken)})
					require.NoError(t, err)
					var ids []uint
					require.NoError(t, f.mgr.DB(ctx).Model(&ProvisioningProfile{}).Where("token IN ?", []string{"first", "second"}).Order("id").Pluck("id", &ids).Error)
					require.Len(t, ids, 2)
					// Rewritten, the lower ID is stored after the higher one, where the purge's scan meets it last.
					require.NoError(t, f.mgr.DB(ctx).Exec(`UPDATE "device-management".provisioning_profiles SET updated_at = now() WHERE id = ?`, ids[0]).Error)
					stopAt, table = ids[1], "provisioning_profiles"
					write = func(ctx context.Context) error {
						_, err := f.api.ResetDeviceProvisioning(ctx, one.DeviceToken)
						return err
					}
				} else {
					f.api.SessionKicker = nil
					f.api.TokenQuarantine = &quarantineTestBroker{window: time.Hour}
					operator := operatorWithDeviceAuthority(ctx, auth.DeviceWrite)
					f.device("gateway")
					f.device("meter")
					deleted, err := f.api.DeleteDevice(operator, "meter")
					require.NoError(t, err)
					require.True(t, deleted)
					f.api.tokenPruneTenant = f.tenant
					require.NoError(t, f.api.PruneDeviceTokenTombstones(operator))
					row, blocked, err := f.api.DeviceTokenQuarantine(operator, "meter")
					require.NoError(t, err)
					require.True(t, blocked)
					table = "devices"
					write = func(ctx context.Context) error {
						_, err := f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(ctx, auth.DeviceWrite),
							&DeviceCreateRequest{Token: "meter", DeviceTypeToken: "dt-a", GatewayToken: strp("gateway")}, row.Generation)
						return err
					}
				}

				purgeTimer, writeTimer := "1s", "30s"
				if victim == "writer" {
					purgeTimer, writeTimer = writeTimer, purgeTimer
				}
				type racing struct{}
				reached, resume := make(chan int, 1), make(chan struct{})
				attempts := 0
				queries := f.mgr.Database.Callback().Query()
				require.NoError(t, queries.Before("gorm:query").Register("test:victim-writer", func(tx *gorm.DB) {
					_, locking := tx.Statement.Clauses["FOR"]
					if !locking || tx.Statement.Table != table || tx.Statement.Context.Value(racing{}) == nil {
						return
					}
					if err := deadlockAfter(tx, writeTimer); err != nil {
						_ = tx.AddError(err)
						return
					}
					if attempts++; attempts == 1 {
						reached <- unitBackend(t, tx)
						<-resume
					}
				}))
				t.Cleanup(func() { _ = queries.Remove("test:victim-writer") })

				plan, err := tenantpurge.Classify(system, sys)
				require.NoError(t, err)
				attrprotocol.RegisterPurge(plan)
				before := plan.BeforeDelete
				sweeps := 0
				plan.BeforeDelete = func(tx *gorm.DB, tenant string) error {
					sweeps++
					if err := deadlockAfter(tx, purgeTimer); err != nil {
						return err
					}
					return before(tx, tenant)
				}
				const gate = 711_171
				if stopAt != 0 {
					// The row is already the purge's when a BEFORE DELETE trigger runs.
					name := fmt.Sprintf("test_victim_gate_%d", stopAt)
					require.NoError(t, sys.Exec(`CREATE OR REPLACE FUNCTION "device-management".`+name+`() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN PERFORM pg_advisory_xact_lock(`+fmt.Sprint(gate)+`); RETURN OLD; END $$`).Error)
					require.NoError(t, sys.Exec(fmt.Sprintf(`CREATE TRIGGER %s BEFORE DELETE ON "device-management".provisioning_profiles
 FOR EACH ROW WHEN (OLD.id = %d) EXECUTE FUNCTION "device-management".%s()`, name, stopAt, name)).Error)
					t.Cleanup(func() {
						_ = f.mgr.Database.Exec(`DROP TRIGGER IF EXISTS ` + name + ` ON "device-management".provisioning_profiles`).Error
						_ = f.mgr.Database.Exec(`DROP FUNCTION IF EXISTS "device-management".` + name + `()`).Error
					})
				}
				deadlocks := watchDeadlocks(t, f.api)

				stopper := sys.Begin()
				require.NoError(t, stopper.Error)
				defer stopper.Rollback()
				require.NoError(t, stopper.Exec("SELECT pg_advisory_xact_lock(?)", gate).Error)

				written, purged := make(chan error, 1), make(chan error, 1)
				var swept tenantpurge.Result
				startWrite := func() { go func() { written <- write(context.WithValue(ctx, racing{}, true)) }() }
				startPurge := func() {
					go func() {
						var err error
						swept, err = tenantpurge.Sweep(system, sys, plan, f.tenant, time.Now().UTC().Add(-time.Second), nil)
						purged <- err
					}()
				}
				if stopAt != 0 {
					// The purge holds the later profile; the reset takes the first and waits for it.
					startPurge()
					stopperPID := unitBackend(t, stopper)
					require.True(t, blockedOrDone(t, f.mgr.Database, stopperPID, purged), "the purge must reach the later profile")
					purgePID := deleteRaceWaiter(f.mgr.Database, stopperPID, "%")
					startWrite()
					deleteRacePID(t, ctx, reached)
					close(resume)
					require.True(t, blockedOrDone(t, f.mgr.Database, purgePID, written), "the reset must wait for the later profile")
					require.NoError(t, stopper.Commit().Error)
				} else {
					// The create holds the tombstone; the purge takes the devices and waits for it.
					startWrite()
					pid := deleteRacePID(t, ctx, reached)
					startPurge()
					require.True(t, blockedOrDone(t, f.mgr.Database, pid, purged), "the purge must reach the tombstone")
					close(resume)
				}

				require.NoError(t, awaitResult(t, ctx, purged, "the purge"))
				writeErr := awaitResult(t, ctx, written, "the write")
				require.EqualValues(t, 1, deadlocks.Load(), "the cycle must form once")
				require.False(t, rdb.IsLockContention(writeErr), "the write was handed the database's error: %v", writeErr)
				if victim == "purge" {
					require.Equal(t, 2, sweeps, "the purge starts again")
					require.NoError(t, writeErr)
				} else {
					require.Equal(t, 1, sweeps)
					require.Greater(t, attempts, 1, "the write starts again")
					// What it names is gone by then, or it is still held.
					var stale *rdb.StaleWriteError
					var refused *InvalidArgumentError
					require.True(t, errors.As(writeErr, &stale) || errors.As(writeErr, &refused) || errors.Is(writeErr, gorm.ErrRecordNotFound), "got %v", writeErr)
				}
				counted := map[string]bool{}
				for _, tr := range swept.Tables {
					require.False(t, counted[tr.Table.String()], "%s is counted twice: an aborted attempt was counted", tr.Table)
					counted[tr.Table.String()] = true
				}
				for _, table := range []string{"devices", "device_credentials", "provisioning_profiles", "device_token_tombstones"} {
					var left int64
					require.NoError(t, sys.Table(`"device-management".`+table).Where("tenant_id = ?", f.tenant).Count(&left).Error)
					require.Zero(t, left, table)
				}
			})
		}
	}
}

// Two re-types commit while a third is between two attempts. Its own roster fact must be newer
// than theirs, or event-processing ignores it and keeps the device under the wrong profile.
func TestRetriedRetypeRostersAfterTheOnesItWaitedForPostgres(t *testing.T) {
	f := newPgFixture(t)
	roster := &syncRoster{}
	f.api.DeviceRosterPublisher = roster
	for _, token := range []string{"b", "c"} {
		_, err := f.api.CreateDeviceProfile(f.ctx, &DeviceProfileCreateRequest{Token: "profile-" + token})
		require.NoError(t, err)
		_, err = f.api.CreateDeviceType(f.ctx, &DeviceTypeCreateRequest{Token: "type-" + token, ProfileToken: strp("profile-" + token)})
		require.NoError(t, err)
	}
	f.device("unit")
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	retype := func(to string) error {
		_, err := f.api.UpdateDevice(ctx, "unit", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf(to)})
		return err
	}
	held, _ := holdDeviceRow(t, f.api, ctx, pgDeviceID(t, f, "unit"))
	defer held.Rollback()
	refused, resume := parkUnitRefusal(t, f.api, "devices")
	defer resume()
	done := make(chan error, 1)
	go func() { done <- retype("type-b") }()
	awaitSignal(t, refused, "the re-type to yield on the device")
	require.NoError(t, held.Rollback().Error)
	require.NoError(t, retype("type-c"))
	require.NoError(t, retype("dt-a"))
	resume()
	require.NoError(t, awaitResult(t, ctx, done, "the retried re-type"))

	facts := roster.forToken("unit")
	require.GreaterOrEqual(t, len(facts), 3)
	facts = facts[len(facts)-3:]
	for i := 1; i < len(facts); i++ {
		require.True(t, facts[i].ExpectedSince.After(facts[i-1].ExpectedSince),
			"fact %d (%s) is not newer than the one before it (%s)", i, facts[i].ExpectedSince, facts[i-1].ExpectedSince)
	}
	require.Equal(t, "profile-b", facts[2].ProfileToken)
	var stored Device
	require.NoError(t, f.mgr.DB(ctx).Where("token = ?", "unit").Take(&stored).Error)
	require.True(t, stored.ExpectedSince.Time.Equal(facts[2].ExpectedSince))
}
