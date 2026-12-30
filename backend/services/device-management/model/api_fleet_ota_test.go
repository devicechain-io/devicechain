// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func otaWriter(ctx context.Context) context.Context {
	tenant, _ := core.TenantFromContext(ctx)
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: alice.Name, Tenant: tenant,
		Authorities: []string{"device:write", "fleet:operate", "artifact:write", "artifact:read"}})
}

func otaRequest(tokens ...string) *FleetOperationCreateRequest {
	return &FleetOperationCreateRequest{Token: "ota", Name: "install", Kind: FleetKindOTAAssign, DeviceTokens: tokens,
		OTAAssign: &FleetOTAAssignIntent{ArtifactToken: "fw", MaxInFlight: 2}}
}

func otaArtifact() FleetOTAArtifact {
	return FleetOTAArtifact{"72", "fw", "sha256:" + strings.Repeat("a", 64), "firmware", ota.TrustSigned, "signer"}
}

func otaFixture(t *testing.T) (*Api, context.Context) {
	t.Helper()
	armed(t)
	api, ctx := fleetFixture(t, 3)
	db := api.RDB.DB(ctx)
	p := &DeviceProfile{}
	p.Token = "prof"
	require.NoError(t, db.Create(p).Error)
	require.NoError(t, db.Model(&DeviceType{}).Where("token = ?", "d-type").Update("profile_id", p.ID).Error)
	api.OTAEligibility = func(context.Context, string) (FleetOTAArtifact, []string, error) {
		return otaArtifact(), []string{"prof"}, nil
	}
	return api, otaWriter(ctx)
}

func TestFleetOTAPreview(t *testing.T) {
	api, ctx := otaFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&Device{}).Where("token = ?", "d2").Update("disabled_at", time.Now()).Error)
	other := &DeviceType{}
	other.Token = "different"
	require.NoError(t, db.Create(other).Error)
	require.NoError(t, db.Model(&Device{}).Where("token = ?", "d3").Update("device_type_id", other.ID).Error)
	r := otaRequest(" d1 ", "d2", "d1", "other1", "d3", "absent")
	plan, err := api.PlanFleetOperation(ctx, r)
	require.NoError(t, err)
	require.Equal(t, 1, plan.Admitted)
	require.Equal(t, map[string]int{"DEVICE_DISABLED": 1, "INCOMPATIBLE_PROFILE": 1, "TARGET_NOT_FOUND": 2}, plan.RefusalCounts)
	require.EqualValues(t, 4, plan.Refusals[2].Ordinal)
	require.Positive(t, plan.Lines[0].TargetIncarnation)
	require.Contains(t, plan.ContractBody, `"minimumTrust":"SIGNED"`)
	require.Contains(t, plan.ContractBody, `"artifactId":"72"`)
	require.Contains(t, plan.ContractBody, `"maxInFlight":2`)
	require.Contains(t, plan.ContractBody, otaArtifact().Digest)
	require.Contains(t, plan.ContractBody, `"signerToken":"signer"`)
	digest, err := ledger.Digest(json.RawMessage(plan.ContractBody))
	require.NoError(t, err)
	require.Equal(t, digest, plan.ContractDigest)
	var count int64
	require.NoError(t, db.Model(&FleetOperation{}).Count(&count).Error)
	require.Zero(t, count)

	artifact := otaArtifact()
	api.OTAEligibility = func(context.Context, string) (FleetOTAArtifact, []string, error) {
		return artifact, []string{"prof"}, nil
	}
	artifact.MinimumTrust, artifact.SignerToken = ota.TrustUnverified, ""
	next, err := api.PlanFleetOperation(ctx, r)
	require.NoError(t, err)
	require.Equal(t, plan.RequestDigest, next.RequestDigest)
	require.NotEqual(t, plan.ContractDigest, next.ContractDigest)
	artifact.ArtifactToken = "other"
	_, err = api.PlanFleetOperation(ctx, r)
	requireFleetCode(t, err, FleetCodeActivationUnverified)
	for _, code := range []string{"ARTIFACT_NOT_AVAILABLE", "UNVERIFIED_ARTIFACT_REFUSED"} {
		api.OTAEligibility = func(context.Context, string) (FleetOTAArtifact, []string, error) {
			return FleetOTAArtifact{}, nil, &svcclient.GraphQLError{Codes: []string{code}}
		}
		_, err = api.CreateFleetOperation(ctx, r, alice.Name)
		requireFleetCode(t, err, code)
	}
	api.OTAEligibility = nil
	_, err = api.CreateFleetOperation(ctx, r, alice.Name)
	requireFleetCode(t, err, FleetCodeActivationUnverified)
	require.NoError(t, db.Model(&FleetOperation{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestFleetOTARequestValidation(t *testing.T) {
	openTheEngine(t)
	for _, change := range []func(*FleetOperationCreateRequest){
		func(r *FleetOperationCreateRequest) { r.OTAAssign = nil },
		func(r *FleetOperationCreateRequest) { r.OTAAssign.ArtifactToken = "" },
		func(r *FleetOperationCreateRequest) { r.OTAAssign.MaxInFlight = 0 },
		func(r *FleetOperationCreateRequest) { r.OTAAssign.MaxInFlight = 1001 },
		func(r *FleetOperationCreateRequest) { r.ConfigSet = setReq("c").ConfigSet },
		func(r *FleetOperationCreateRequest) { r.Kind = FleetKindConfigSet; r.ConfigSet = setReq("c").ConfigSet },
	} {
		r := otaRequest("d1")
		change(r)
		_, err := normalizeFleetRequest(r)
		requireFleetCode(t, err, FleetCodeInvalidRequest)
	}
}

func TestFleetOTAAtomicSeal(t *testing.T) {
	api, ctx := otaFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec("CREATE TRIGGER refuse_seal BEFORE INSERT ON fleet_operation_contracts BEGIN SELECT RAISE(ABORT,'seal failed'); END").Error)
	_, err := api.CreateFleetOperation(ctx, otaRequest("d1"), alice.Name)
	require.ErrorContains(t, err, "seal failed")
	for _, row := range []any{&FleetOperation{}, &FleetOperationRuntime{}, &FleetOperationLine{}, &FleetOperationEvent{}} {
		var n int64
		require.NoError(t, db.Model(row).Count(&n).Error)
		require.Zero(t, n)
	}
}

func TestFleetOTALostCreateReply(t *testing.T) {
	api, ctx := otaFixture(t)
	db := api.RDB.DB(ctx)
	var dev Device
	require.NoError(t, db.Where("token = ?", "d1").First(&dev).Error)
	judgeOTAReplay(t, api, ctx, &dev, func() uint {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := redactFleetDeviceOnTx(tx, dev.ID); err != nil {
				return err
			}
			return tx.Unscoped().Delete(&dev).Error
		}))
		replacement := &Device{DeviceTypeId: dev.DeviceTypeId}
		replacement.Token = dev.Token
		require.NoError(t, db.Create(replacement).Error)
		return replacement.ID
	})
}

// Ignore the first reply. The original seal must survive device erasure,
// token reuse and replay on a peer.
func judgeOTAReplay(t *testing.T, api *Api, ctx context.Context, dev *Device, replace func() uint) {
	t.Helper()
	r := otaRequest(dev.Token, "missing")
	_, err := api.CreateFleetOperation(ctx, r, alice.Name)
	require.NoError(t, err)
	first, err := api.FleetOperationByToken(ctx, r.Token)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchReady, first.Dispatch)
	require.EqualValues(t, 4, first.DriverProtocol)
	require.False(t, fleetOperationDrivable(first))
	require.False(t, ledger.Drivable(ledger.DriverProtocol(first.DriverProtocol)))
	db := api.RDB.DB(ctx)
	var line FleetOperationLine
	require.NoError(t, db.Where("operation_id = ? AND ordinal = 1", first.ID).First(&line).Error)
	require.True(t, line.TargetIncarnation.Valid)
	require.EqualValues(t, dev.ID, line.TargetIncarnation.Int64)
	require.True(t, line.WaveNo.Valid)
	require.Greater(t, replace(), dev.ID)
	peer := NewApi(api.RDB)
	calls := 0
	peer.OTAEligibility = func(context.Context, string) (FleetOTAArtifact, []string, error) {
		calls++
		return otaArtifact(), []string{"prof"}, nil
	}
	replay, err := peer.CreateFleetOperation(ctx, r, alice.Name)
	require.NoError(t, err)
	require.Equal(t, first.ContractDigest, replay.ContractDigest, "replay changed the frozen contract")
	require.Equal(t, first.ID, replay.ID)
	var after FleetOperationLine
	require.NoError(t, db.First(&after, line.ID).Error)
	require.Equal(t, line.TargetIncarnation, after.TargetIncarnation, "replay rebound the frozen incarnation")
	require.Equal(t, line.TargetId, after.TargetId)
	require.True(t, after.RedactedAt.Valid)
	require.Empty(t, after.TargetKey)
	require.Zero(t, calls)
	r.DeviceTokens = []string{"missing", dev.Token}
	_, err = peer.CreateFleetOperation(ctx, r, alice.Name)
	requireFleetCode(t, err, FleetCodeConflict)
	r.DeviceTokens = []string{dev.Token, "missing"}
	r.OTAAssign.MaxInFlight++
	_, err = peer.CreateFleetOperation(ctx, r, alice.Name)
	requireFleetCode(t, err, FleetCodeConflict)
}

type otaStanding struct{ grants []string }

func (s *otaStanding) PrincipalStanding(_ context.Context, principals, authorities []string) (map[string]bool, error) {
	s.grants = authorities
	return map[string]bool{principals[0]: false}, nil
}

func TestFleetOTAApproval(t *testing.T) {
	api, ctx := otaFixture(t)
	api.OTAHandoff = FleetOTAPeer{}
	r := otaRequest("d1")
	weak := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: alice.Name, Authorities: []string{"device:write", "fleet:operate"}})
	_, err := api.CreateFleetOperation(weak, r, alice.Name)
	require.ErrorIs(t, err, auth.ErrForbidden)
	op, err := api.CreateFleetOperation(ctx, r, alice.Name)
	require.NoError(t, err)
	_, err = api.StartFleetOperation(weak, r.Token, op.ContractDigest, alice)
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = api.StartFleetOperation(ctx, r.Token, "wrong", alice)
	requireFleetCode(t, err, FleetCodeContractDigestMismatch)
	running, err := api.StartFleetOperation(ctx, r.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	var contract FleetOperationContract
	require.NoError(t, api.RDB.DB(ctx).Where("operation_id = ?", op.ID).First(&contract).Error)
	require.Equal(t, "device:write fleet:operate artifact:write", contract.Authorities.String)
	standing := &otaStanding{}
	api.PrincipalStanding = standing
	lease, hold, err := api.fleetLease(ctx, running)
	require.NoError(t, err)
	require.Nil(t, lease)
	require.Empty(t, hold)
	require.Equal(t, strings.Fields(contract.Authorities.String), standing.grants)
	_, err = api.PauseFleetOperation(weak, r.Token, alice.Name)
	require.NoError(t, err)
	_, err = api.ResumeFleetOperation(weak, r.Token, op.ContractDigest, nil, alice)
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = api.ResumeFleetOperation(ctx, r.Token, "wrong", nil, alice)
	requireFleetCode(t, err, FleetCodeContractDigestMismatch)
	_, err = api.ResumeFleetOperation(ctx, r.Token, op.ContractDigest, nil, alice)
	require.NoError(t, err)
	_, err = api.AbortFleetOperation(weak, r.Token, alice.Name)
	require.NoError(t, err)
	_, err = api.FleetEvidenceStatus(weak, r.Token)
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestFleetOTAAdmission(t *testing.T) {
	api, ctx := otaFixture(t)
	db := api.RDB.DB(ctx)
	req := otaRequest("d1")
	op, err := api.CreateFleetOperation(ctx, req, alice.Name)
	require.NoError(t, err)
	_, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeNotActivated)
	api.OTAHandoff = FleetOTAPeer{}
	restore := OpenFleetActivationForTest(func(*gorm.DB) error { return ErrFleetOperationNotActivated })
	defer restore()
	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	var line FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).First(&line).Error)
	lease := FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(FleetLeaseTTL)}
	for _, tc := range []struct {
		kind, target string
		protocol     int32
		want         bool
	}{
		{FleetKindOTAAssign, fleetTargetKindDeviceList, 4, true},
		{FleetKindOTAAssign, fleetTargetKindDeviceList, 3, false},
		{FleetKindOTAAssign, fleetTargetKindSnapshot, 4, false},
		{FleetKindConfigSet, fleetTargetKindDeviceList, 4, false},
	} {
		header := *op
		header.Kind, header.TargetKind, header.DriverProtocol = tc.kind, tc.target, tc.protocol
		require.NoError(t, db.Model(op).Updates(map[string]any{
			"kind": tc.kind, "target_kind": tc.target, "driver_protocol": tc.protocol,
		}).Error)
		require.Equal(t, tc.want, api.fleetCanPost(&header), tc)
		var count int64
		require.NoError(t, db.Model(op).Where("id = ?", op.ID).Scopes(api.fleetDriverScope).Count(&count).Error)
		require.Equal(t, tc.want, count == 1, tc)
	}
	require.NoError(t, db.Model(op).Updates(map[string]any{"kind": FleetKindOTAAssign, "driver_protocol": 4}).Error)
	closed := OpenFleetKindsForTest(ledger.Executable)
	defer closed()
	require.False(t, api.fleetCanPost(op), "closed admission permitted a reservation")
	result, err := api.PostFleetLine(ctx, op.ID, line.ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, result.Outcome)
	var count int64
	require.NoError(t, db.Model(op).Where("id = ?", op.ID).Scopes(api.fleetDriverScope).Count(&count).Error)
	require.Zero(t, count, "closed admission discovered a fresh reservation")
	require.NoError(t, db.Model(&line).Update("posting", fleetOTAPending).Error)
	require.NoError(t, db.Model(op).Where("id = ?", op.ID).Scopes(api.fleetDriverScope).Count(&count).Error)
	require.EqualValues(t, 1, count, "committed reservations must stay discoverable")
	_, err = api.PauseFleetOperation(ctx, req.Token, alice.Name)
	require.NoError(t, err)
	_, err = api.ResumeFleetOperation(ctx, req.Token, op.ContractDigest, nil, alice)
	requireFleetCode(t, err, FleetCodeNotActivated)
	closed()
	_, err = api.ResumeFleetOperation(ctx, req.Token, op.ContractDigest, nil, alice)
	require.NoError(t, err)
}

func TestFleetOTAReversalVisibility(t *testing.T) {
	api, ctx := otaFixture(t)
	_, err := api.CreateFleetOperation(ctx, otaRequest("d1"), alice.Name)
	require.NoError(t, err)
	weak := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: alice.Name, Authorities: []string{"device:write", "fleet:operate"}})
	for name, call := range map[string]func(context.Context, *FleetReversalRequest) error{
		"preview": func(c context.Context, r *FleetReversalRequest) error {
			_, err := api.PreviewFleetReversal(c, r)
			return err
		},
		"reverse": func(c context.Context, r *FleetReversalRequest) error {
			_, err := api.ReverseFleetOperation(c, r, alice.Name)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := &FleetReversalRequest{Original: "missing", Token: "undo", Name: "undo"}
			absent := call(weak, req)
			require.ErrorIs(t, absent, gorm.ErrRecordNotFound)
			req.Original = "ota"
			requireFleetCode(t, call(ctx, req), FleetCodeKindNotExecutable)
			require.Equal(t, absent, call(weak, req))
		})
	}
}

func TestFleetOTAQuotaVisibility(t *testing.T) {
	api, writer := otaFixture(t)
	ctx := auth.WithClaims(writer, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: alice.Name,
		Authorities: []string{"device:read", "device:write", "fleet:operate", "artifact:write", "artifact:read"}})
	op, err := api.CreateFleetOperation(ctx, otaRequest("d1", "d2"), alice.Name)
	require.NoError(t, err)
	weak := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: alice.Name, Authorities: []string{"device:read", "device:write", "fleet:operate"}})
	check := func(t *testing.T, quota string, admit func(context.Context) error) {
		t.Helper()
		full := admit(ctx)
		requireAdmissionQuota(t, full, "tenant."+quota)
		require.Regexp(t, "[0-9]", full.Error())
		for _, partial := range []context.Context{weak, writer} {
			hidden := admit(partial)
			requireAdmissionQuota(t, hidden, "tenant."+quota)
			require.NotRegexp(t, "[0-9]", hidden.Error())
		}
	}
	for _, tc := range []struct {
		quota              string
		unposted, retained int
	}{{"unpostedLines", 2, 3}, {"retainedLines", 3, 2}} {
		t.Run(tc.quota, func(t *testing.T) {
			check(t, tc.quota, func(c context.Context) error {
				return fleetCheckLineBudgets(api.RDB.DB(c), "tenant", 1, tc.unposted, tc.retained, false)
			})
		})
	}
	for _, tc := range []struct {
		quota, dispatch string
		limit           int
	}{{"unstartedOperations", FleetDispatchReady, ledger.TenantUnstartedOperations}, {"createsPerHour", FleetDispatchAborted, ledger.TenantCreatesPerHour}} {
		t.Run(tc.quota, func(t *testing.T) {
			// The hidden READY operation is the final contributor to this limit.
			rows := make([]FleetOperation, tc.limit-1)
			for i := range rows {
				rows[i] = fleetAdmissionHeaderForTest(fmt.Sprintf("fill%d", i), tc.dispatch, time.Now())
			}
			db := api.RDB.DB(ctx)
			require.NoError(t, db.Create(&rows).Error)
			t.Cleanup(func() { require.NoError(t, db.Delete(&rows).Error) })
			check(t, tc.quota, func(c context.Context) error {
				_, err := api.CreateFleetOperation(c, setReq("extra", "d3"), alice.Name)
				return err
			})
		})
	}
	t.Run("dispatchingOperations", func(t *testing.T) {
		restoreAdmissionBudgets(t)
		fleetAdmissionBudgets.tenantDispatching = 1
		require.NoError(t, api.RDB.DB(ctx).Model(op).Update("dispatch", FleetDispatchPaused).Error)
		check(t, "dispatchingOperations", func(c context.Context) error {
			return api.RDB.DB(c).Transaction(func(tx *gorm.DB) error {
				return api.fleetAdmitDispatching(c, tx, "acme", &FleetOperation{TargetKind: fleetTargetKindDeviceList}, 1)
			})
		})
	})
}

func TestFleetOTADeleteBeforeSeal(t *testing.T) {
	api, ctx := otaFixture(t)
	r := otaRequest("d1", "d2")
	n, err := normalizeFleetRequest(r)
	require.NoError(t, err)
	plan, err := api.planFleetAdmission(ctx, n)
	require.NoError(t, err)
	require.Equal(t, 2, plan.Admitted)
	db := api.RDB.DB(ctx)
	id := *plan.Lines[0].TargetId
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := redactFleetDeviceOnTx(tx, id); err != nil {
			return err
		}
		return tx.Unscoped().Delete(&Device{}, id).Error
	}))
	_, err = api.fleetCreateStepOne(ctx, "acme", r, n, plan, alice.Name)
	var count int64
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("target_key = ?", "d1").Count(&count).Error)
	require.Zero(t, count, "seal retained the erased token")
	requireFleetCode(t, err, FleetCodeConflict)
	require.NoError(t, db.Model(&FleetOperation{}).Count(&count).Error)
	require.Zero(t, count)
}

// The driver finds ordinary operations with exactly the predicate it had before firmware existed, and
// firmware ones by a query of their own, so an ordinary pass never pays for a firmware term over every
// retained header.
func TestFleetDriverOrdinaryScopeIsUnchangedByFirmware(t *testing.T) {
	api, ctx := otaFixture(t)
	sql := func(scope func(*gorm.DB) *gorm.DB) string {
		return api.RDB.DB(ctx).Session(&gorm.Session{DryRun: true}).Model(&FleetOperation{}).Scopes(scope).Find(&[]FleetOperation{}).Statement.SQL.String()
	}
	api.OTAHandoff = nil
	before := sql(api.fleetDriverScope)
	api.OTAHandoff = FleetOTAPeer{}
	require.Equal(t, before, sql(api.fleetOrdinaryDriverScope), "the ordinary candidate query must not change when firmware is wired")
	require.Contains(t, sql(api.fleetHandoffOnlyDriverScope(FleetKindOTAAssign)), fleetOTASQL)
	require.NotContains(t, sql(api.fleetOrdinaryDriverScope), FleetKindOTAAssign)
}
