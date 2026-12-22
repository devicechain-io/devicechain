// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// orphanAuditQuery is the SELECT of the sql block the activation contract publishes, read from
// the contract. The statements around it (BEGIN READ ONLY, the two timeouts, COMMIT) are not
// run here.
func orphanAuditQuery(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../../core/controljournal/ACTIVATION_CONTRACT.md")
	require.NoError(t, err)
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(doc, "SELECT 'provisioning_profiles'")
	require.GreaterOrEqual(t, start, 0, "the contract publishes the orphan query")
	end := strings.Index(doc[start:], ";")
	require.Greater(t, end, 0)
	return doc[start : start+end]
}

// The repair the release note and the contract give for each row the orphan query lists must be
// possible through the API: a provisioning profile moved to an existing type or deleted, a
// device type pointed at an existing profile or cleared, a definition deleted. The query calls a
// parent missing when it is gone, soft-deleted or another tenant's, so each is planted. In the
// last two the row is still stored, and here it also carries a protection policy that nobody in
// this tenant could meet: the review trigger looks a profile up by id alone and must not refuse
// the repair for it. The query must list each planted row, and after the repair none.
func TestClaimsV20DMOrphanRepairPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	api.EnrollmentKeys = testEnrollmentKeys
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	audit := func(t *testing.T) []string {
		rows, err := sys.Raw(orphanAuditQuery(t)).Rows()
		require.NoError(t, err)
		defer rows.Close()
		var found []string
		for rows.Next() {
			var table, owner, token string
			require.NoError(t, rows.Scan(&table, &owner, &token))
			if owner == tenant {
				found = append(found, table+"/"+token)
			}
		}
		require.NoError(t, rows.Err())
		sort.Strings(found)
		return found
	}
	require.Empty(t, audit(t), "a clean tenant has no orphans")
	_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "kept-profile"})
	require.NoError(t, err)

	for _, c := range []struct {
		kind, lose string
		stored     bool
	}{
		{"gone", `DELETE FROM "device-management".%s WHERE tenant_id = ? AND token = ?`, false},
		{"soft-deleted", `UPDATE "device-management".%s SET deleted_at = now() WHERE tenant_id = ? AND token = ?`, true},
		{"foreign", `UPDATE "device-management".%s SET tenant_id = tenant_id || '-other' WHERE tenant_id = ? AND token = ?`, true},
	} {
		t.Run(c.kind, func(t *testing.T) {
			lose := func(table, token string) {
				res := sys.Exec(fmt.Sprintf(c.lose, table), tenant, token)
				require.NoError(t, res.Error)
				require.Equal(t, int64(1), res.RowsAffected, "%s/%s", table, token)
			}
			name := func(token string) string { return token + "-" + c.kind }
			doomedType, doomed := name("doomed-type"), name("doomed-profile")

			// Two provisioning profiles whose type is lost.
			_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: doomedType})
			require.NoError(t, err)
			for _, token := range []string{name("orphan-pp-move"), name("orphan-pp-delete")} {
				_, err = api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{Token: token, ProvisionKey: token + "-key",
					Strategy: string(ProvisionAllowNew), DeviceTypeToken: doomedType, Enabled: true})
				require.NoError(t, err)
			}
			lose("device_types", doomedType)

			// Two device types, one of them with a device, and three definitions, whose profile is lost.
			dead, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: doomed})
			require.NoError(t, err)
			for _, token := range []string{name("orphan-type-clear"), name("orphan-type-repoint")} {
				_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: token, ProfileToken: &doomed})
				require.NoError(t, err)
			}
			_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: name("orphan-dev"), DeviceTypeToken: name("orphan-type-clear")})
			require.NoError(t, err)
			stays, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: name("orphan-dev-stays"), DeviceTypeToken: name("orphan-type-clear")})
			require.NoError(t, err)
			_, err = api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: name("orphan-cmd"), DeviceProfileToken: doomed, CommandKey: "drive"})
			require.NoError(t, err)
			_, err = api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: name("orphan-metric"), DeviceProfileToken: doomed, MetricKey: "tempC", DataType: string(MetricDouble)})
			require.NoError(t, err)
			_, err = api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: name("orphan-rule"), DeviceProfileToken: doomed, Definition: `{}`})
			require.NoError(t, err)
			lose("device_profiles", doomed)
			if c.stored {
				require.NoError(t, sys.Exec(`INSERT INTO "device-management".automation_review_policies (created_at, updated_at, tenant_id, device_profile_id, required, updated_by)
 SELECT now(), now(), tenant_id, id, true, 'test' FROM "device-management".device_profiles WHERE id = ?`, dead.ID).Error)
			}

			require.Equal(t, []string{
				"command_definitions/" + name("orphan-cmd"), "detection_rules/" + name("orphan-rule"), "device_types/" + name("orphan-type-clear"),
				"device_types/" + name("orphan-type-repoint"), "metric_definitions/" + name("orphan-metric"),
				"provisioning_profiles/" + name("orphan-pp-delete"), "provisioning_profiles/" + name("orphan-pp-move"),
			}, audit(t), "the query lists every planted orphan")

			// A device is not held by its type's dead profile either.
			_, err = api.UpdateDevice(ctx, name("orphan-dev"), &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("sensor")})
			require.NoError(t, err, "a device moves off a type whose profile is dead")

			// The documented repairs.
			_, err = api.UpdateProvisioningProfile(ctx, name("orphan-pp-move"), &ProvisioningProfileUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("sensor")})
			require.NoError(t, err, "a provisioning profile moves to an existing type")
			_, err = api.UpdateDeviceType(ctx, name("orphan-type-clear"), &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalString{Set: true}})
			require.NoError(t, err, "a device type's dangling profile is cleared")
			var stamped int64
			require.NoError(t, api.RDB.DB(ctx).Model(&Device{}).Where("id = ? AND expected_since IS NOT NULL", stays.ID).Count(&stamped).Error)
			require.Equal(t, int64(1), stamped, "a device still on the type gets its new membership instant")
			_, err = api.UpdateDeviceType(ctx, name("orphan-type-repoint"), &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("kept-profile")})
			require.NoError(t, err, "a device type is pointed at an existing profile")
			for _, remove := range []func() (bool, error){
				func() (bool, error) { return api.DeleteProvisioningProfile(ctx, name("orphan-pp-delete")) },
				func() (bool, error) { return api.DeleteCommandDefinition(ctx, name("orphan-cmd")) },
				func() (bool, error) { return api.DeleteMetricDefinition(ctx, name("orphan-metric")) },
				func() (bool, error) { return api.DeleteDetectionRule(ctx, name("orphan-rule")) },
			} {
				deleted, err := remove()
				require.NoError(t, err, "a row is deleted")
				require.True(t, deleted)
			}
			require.Empty(t, audit(t), "after the documented repairs the query lists nothing")

			// What passed a stored policy is journalled in this tenant, and nothing else is.
			var journalled []AutomationReviewBreakGlass
			require.NoError(t, sys.Where("tenant_id = ? AND device_profile_id = ?", tenant, dead.ID).Order("id").Find(&journalled).Error)
			var got []string
			for _, row := range journalled {
				require.Equal(t, deadProfileReason, row.Reason)
				got = append(got, row.Action+"/"+row.Target)
			}
			var want []string
			if c.stored {
				want = []string{"MOVE_DEVICE/" + name("orphan-dev"), "REPOINT_TYPE/" + name("orphan-type-clear"), "REPOINT_TYPE/" + name("orphan-type-repoint")}
			}
			require.Equal(t, want, got)
		})
	}
}

// A profile a pod of the previous release writes back between the guard's lookup and its lock is
// live again, so it is not passed over: the change is refused as stale and its protection then
// applies to the retry.
func TestClaimsV20DMRestoredProfileIsNotPassedOverPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	back := "came-back"
	stored, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: back})
	require.NoError(t, err)
	_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "restored-under", ProfileToken: &back})
	require.NoError(t, err)
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".device_profiles WHERE id = ?`, stored.ID).Error)
	type pauseKey struct{}
	var fired bool
	var hookErr error
	queries := api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:query").Register("test:dm_profile_came_back", func(tx *gorm.DB) {
		if _, guard := tx.Statement.Dest.(*DeviceProfile); !guard || fired || tx.Statement.Context.Value(pauseKey{}) == nil {
			return
		}
		fired = true
		if hookErr = sys.Create(stored).Error; hookErr == nil {
			hookErr = sys.Exec(`INSERT INTO "device-management".automation_review_policies (created_at, updated_at, tenant_id, device_profile_id, required, updated_by)
 VALUES (now(), now(), ?, ?, true, 'test')`, tenant, stored.ID).Error
		}
	}))
	t.Cleanup(func() { _ = queries.Remove("test:dm_profile_came_back") })
	clearProfile := &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalString{Set: true}}
	_, err = api.UpdateDeviceType(context.WithValue(ctx, pauseKey{}, true), "restored-under", clearProfile)
	require.True(t, fired)
	require.NoError(t, hookErr, "the profile was written back after the guard missed it")
	require.ErrorIs(t, err, ErrDeviceTypeProfileMoved)
	_, err = api.UpdateDeviceType(ctx, "restored-under", clearProfile)
	require.ErrorContains(t, err, "break-glass reason", "the retry meets the profile's own protection")
}

// Two tenants whose types name each other's profiles repair them at the same time, each moving
// its type to the profile of its own that the other names. The review trigger takes the old
// profile's row whoever owns it, so the repair must take it too, in id order with the new one:
// taken only in the trigger, each repair would hold its own profile and wait for the other's.
func TestClaimsV20DMCrossTenantOrphanRepairsDoNotDeadlockPostgres(t *testing.T) {
	api, ctxA, tenantA := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctxA))
	tenantB := tenantA + "-b"
	ctxB := attributeTestTenant(tenantB)
	own := "own-profile"
	ids := map[string]uint{}
	for tenant, ctx := range map[string]context.Context{tenantA: ctxA, tenantB: ctxB} {
		p, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: own})
		require.NoError(t, err)
		ids[tenant] = p.ID
		_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "crossed"})
		require.NoError(t, err)
	}
	for tenant, other := range map[string]string{tenantA: tenantB, tenantB: tenantA} {
		require.NoError(t, sys.Exec(`UPDATE "device-management".device_types SET profile_id = ? WHERE tenant_id = ? AND token = 'crossed'`, ids[other], tenant).Error)
	}
	type pauseKey struct{}
	// Each repair stops just before it updates its type, holding what its guard took.
	reached, release := make(chan int64, 2), make(chan struct{})
	updates := api.RDB.Database.Callback().Update()
	require.NoError(t, updates.Before("gorm:update").Register("test:dm_cross_repair", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) == nil || tx.Statement.Table != "device_types" {
			return
		}
		reached <- backendPID(t, tx)
		<-release
	}))
	t.Cleanup(func() { _ = updates.Remove("test:dm_cross_repair") })
	repair := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := api.UpdateDeviceType(context.WithValue(ctx, pauseKey{}, true), "crossed", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf(own)})
			done <- err
		}()
		return done
	}
	doneA := repair(ctxA)
	first := receiveWithin(t, reached, "the first repair's guard")
	doneB := repair(ctxB)
	// The second now either waits for the first in its guard, or has passed it.
	deadline := time.Now().Add(20 * time.Second)
	for settled := false; !settled; {
		select {
		case <-reached:
			settled = true
		case <-time.After(10 * time.Millisecond):
			var waiting int64
			require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_stat_activity a WHERE a.datname = current_database() AND ?::int = ANY(pg_blocking_pids(a.pid))`, first).Scan(&waiting).Error)
			settled = waiting > 0
			require.True(t, time.Now().Before(deadline), "the second repair neither waited nor passed")
		}
	}
	close(release)
	errA, errB := receiveWithin(t, doneA, "the first repair"), receiveWithin(t, doneB, "the second repair")
	require.NoError(t, errA, "(second: %v)", errB)
	require.NoError(t, errB, "(first: %v)", errA)
}

// The accepted limit of a rolling upgrade: a pod of the previous release writes a deleted profile
// back after a repair found it gone. The repair then holds the type and its trigger waits for the
// restored row, while a re-type of the type's device holds that row and waits for the type.
// PostgreSQL aborts one of the two. The victim starts again; it either succeeds then, or is told
// to retry, having written nothing. It is never handed a database error.
func TestClaimsV20DMLateRestoredProfileVictimIsStalePostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	back := "late-back"
	stored, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: back})
	require.NoError(t, err)
	typ, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "late-type", ProfileToken: &back})
	require.NoError(t, err)
	dev, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "late-dev", DeviceTypeToken: "late-type"})
	require.NoError(t, err)
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".device_profiles WHERE id = ?`, stored.ID).Error)

	type repairKey struct{}
	type retypeKey struct{}
	repairReady, repairGo := make(chan struct{}), make(chan struct{})
	retypeHolds := make(chan int64, 1)
	retypeGo := make(chan struct{})
	updates, queries := api.RDB.Database.Callback().Update(), api.RDB.Database.Callback().Query()
	// The repair stops after its guard, before it takes the type.
	parked := false
	require.NoError(t, updates.Before("gorm:update").Register("test:dm_late_repair", func(tx *gorm.DB) {
		if !parked && tx.Statement.Context.Value(repairKey{}) != nil && tx.Statement.Table == "device_types" {
			parked = true
			close(repairReady)
			<-repairGo
		}
	}))
	// The re-type stops once it holds the restored profile, before it pins the type.
	retyped := false
	require.NoError(t, queries.After("gorm:query").Register("test:dm_late_retype", func(tx *gorm.DB) {
		if _, guard := tx.Statement.Dest.(*DeviceProfile); guard && !retyped && tx.Error == nil && tx.Statement.Context.Value(retypeKey{}) != nil {
			retyped = true
			retypeHolds <- backendPID(t, tx)
			<-retypeGo
		}
	}))
	t.Cleanup(func() { _ = updates.Remove("test:dm_late_repair"); _ = queries.Remove("test:dm_late_retype") })

	repaired, moved := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := api.UpdateDeviceType(context.WithValue(ctx, repairKey{}, true), "late-type", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalString{Set: true}})
		repaired <- err
	}()
	receiveWithin(t, repairReady, "the repair's guard")
	require.NoError(t, sys.Create(stored).Error, "the previous release writes the profile back")
	go func() {
		_, err := api.UpdateDevice(context.WithValue(ctx, retypeKey{}, true), "late-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("sensor")})
		moved <- err
	}()
	holder := receiveWithin(t, retypeHolds, "the re-type's guard")
	close(repairGo)
	waitUntilBlocking(t, sys, holder)
	close(retypeGo)
	repairErr, moveErr := receiveWithin(t, repaired, "the repair"), receiveWithin(t, moved, "the re-type")

	var typeNow DeviceType
	require.NoError(t, api.RDB.DB(ctx).First(&typeNow, typ.ID).Error)
	var devNow Device
	require.NoError(t, api.RDB.DB(ctx).First(&devNow, dev.ID).Error)
	require.False(t, repairErr != nil && moveErr != nil, "only one is the victim: %v, %v", repairErr, moveErr)
	if repairErr != nil {
		require.ErrorIs(t, repairErr, ErrDeviceTypeProfileMoved)
		require.Equal(t, typ.ProfileId, typeNow.ProfileId, "the victim wrote nothing")
	} else {
		require.Nil(t, typeNow.ProfileId)
	}
	if moveErr != nil {
		var stale *rdb.StaleWriteError
		require.ErrorAs(t, moveErr, &stale)
		require.Equal(t, typ.ID, devNow.DeviceTypeId, "the victim wrote nothing")
	} else {
		require.NotEqual(t, typ.ID, devNow.DeviceTypeId)
	}
}

// waitUntilBlocking returns once some backend waits for a lock holder has.
func waitUntilBlocking(t *testing.T, db *gorm.DB, holder int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int64
		err := db.Raw(`SELECT count(*) FROM pg_stat_activity a WHERE a.datname = current_database() AND ?::int = ANY(pg_blocking_pids(a.pid))`, holder).Scan(&waiting).Error
		return err == nil && waiting > 0
	}, 20*time.Second, 10*time.Millisecond, "nothing waited for the holder")
}
