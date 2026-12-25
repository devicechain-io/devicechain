// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Keep PostgreSQL placeholders intact so generated IDs and timestamps don't
// change the trace. Include the lock clauses and statement order.
type sqlFilter = gorm.ParamsFilter

type assignmentTrace struct {
	*rdbtest.StatementCounter
	sqlFilter
}

func TestClaimsV20OTAObservingAssignmentPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	api := e.replica()
	api.issuerEnabledForTest = true
	require.NoError(t, api.StartControlIssuer(t.Context(), e.tenant))
	reads := 0
	api.SetControlPolicySource(func(_ context.Context, tenant string) (cj.Policy, error) {
		require.Equal(t, e.tenant, tenant)
		reads++
		return cj.Policy{TenantId: tenant, Requested: control.ModeInherit, Effective: control.ModeShadow}, nil
	})
	v, err := api.AssignArtifact(e.ctx(), "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, string(ota.StateQueued), v.Attempt.State)
	admitted, err := api.AssignArtifact(e.ctx(), "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, v.Attempt.Token, admitted.Attempt.Token)
	require.Len(t, e.desired.sent, 2)
	require.Equal(t, 4, reads, "read policy for each write and publish, including retries")
}

func TestClaimsV20OTAMissingAssignmentAdmissionPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	api := e.replica()
	api.issuerEnabledForTest = true
	require.NoError(t, api.StartControlIssuer(t.Context(), e.tenant))
	deferred := func(t *testing.T) {
		t.Helper()
		_, err := api.AssignArtifact(e.ctx(), "dev-0", "fw-2")
		require.ErrorIs(t, err, errUpdateDeferred)
		var reason interface{ Extensions() map[string]any }
		require.ErrorAs(t, err, &reason)
		require.Equal(t, "UPDATE_CONTROL_DEFERRED", reason.Extensions()["code"])
		require.Empty(t, e.inFlightAttempts(t, api))
		require.Empty(t, e.desired.sent)
	}
	t.Run("no reader", deferred)
	t.Run("enforcing without evidence", func(t *testing.T) {
		api.SetControlPolicySource(func(_ context.Context, tenant string) (cj.Policy, error) {
			return cj.Policy{TenantId: tenant, Requested: control.ModeEnforce, Effective: control.ModeEnforce, Revision: 3}, nil
		})
		deferred(t)
	})
	t.Run("stale SHADOW answer", func(t *testing.T) {
		api.SetControlPolicySource(func(_ context.Context, tenant string) (cj.Policy, error) {
			return cj.Policy{TenantId: tenant, Requested: control.ModeEnforce, Effective: control.ModeShadow, Revision: 3}, nil
		})
		deferred(t)
	})
	t.Run("unavailable policy", func(t *testing.T) {
		api.SetControlPolicySource(func(context.Context, string) (cj.Policy, error) {
			return cj.Policy{}, context.DeadlineExceeded
		})
		deferred(t)
	})
}

func TestClaimsV20OTAAssignmentDormantPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	s := registerIssuerPG(t, e)
	_, err := s.close(e.ctx(), issuerProof(e.tenant), []issuerBoot{firstIssuer})
	require.NoError(t, err)
	api := e.replica()
	api.issuerBoot = firstIssuer
	trace := assignmentTrace{rdbtest.NewStatementCounter(" "), e.mgr.Database.Logger.(sqlFilter)}
	trace.Record(true)
	e.mgr.Database.Logger = trace
	logs := logSink.Capture(t)
	v, err := api.AssignArtifact(e.ctx(), "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, string(ota.StateQueued), v.Attempt.State)
	require.Len(t, e.desired.sent, 1)
	require.Equal(t, "dev-0", e.desired.sent[0].device)
	require.Zero(t, api.Undelivered.Load())
	require.Empty(t, logs.String())
	want, err := ota.EncodeUpdateAssignment(v.Attempt.Token, v.Assignment.Token, "firmware", ota.TrustUnverified, nil,
		ota.AssignmentArtifact{Version: "1.0.0", Digest: v.Artifact.Digest, Size: 12, RequiresReboot: true})
	require.NoError(t, err)
	require.Equal(t, want, e.desired.sent[0].body)

	// Baseline from 62a85f6bc before issuer wiring. Scan renders its
	// tenant literal even with ParamsFilter. Print the whole trace on drift.
	sql := strings.ReplaceAll(strings.Join(trace.MarkedSQL(), "\n"), e.tenant, "TENANT")
	all, recorded := trace.Counts()
	require.EqualValues(t, 15, all, sql)
	require.Equal(t, all, recorded)
	require.Equal(t, "sha256:dd09f15f8f3cafd788e06d4650fd96bb499554dfefc390e95222a9c11e53422f", digestOf([]byte(sql)), sql)

	// An idempotent retry whose send fails still returns the same decision
	// and emits only the existing channel error.
	e.desired.err = context.DeadlineExceeded
	again, err := api.AssignArtifact(e.ctx(), "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, v.Assignment.Token, again.Assignment.Token)
	require.Equal(t, v.Attempt.Token, again.Attempt.Token)
	require.Zero(t, api.Undelivered.Load())
	require.Len(t, e.desired.sent, 1)
	require.Equal(t, 1, strings.Count(logs.String(), "\n"))
	require.Contains(t, logs.String(), "Unable to publish to a device's desired channel.")
	require.Contains(t, logs.String(), `"kind":"update.assignment"`)
}

func (e *pgRollouts) issuerReplica() *Api {
	api := e.replica()
	api.issuerEnabledForTest = true
	api.issuerBoot = firstIssuer
	api.updateControl = func(_ context.Context, tenant, _, _ string) (updateAdmission, error) {
		return updateAdmission{active: control.Activation{Verified: true, Mode: control.ModeShadow,
			PolicyStamp: control.PolicyStamp{Tenant: tenant}}}, nil
	}
	return api
}

func assignmentIssuerPG(t *testing.T) (*pgRollouts, *Api, issuerStore) {
	t.Helper()
	e := newPGRollouts(t, 1)
	return e, e.issuerReplica(), registerIssuerPG(t, e)
}

func TestClaimsV20OTAAssignmentWritePostgres(t *testing.T) {
	for _, order := range []string{"fence first", "assignment first"} {
		t.Run(order, func(t *testing.T) {
			e, api, s := assignmentIssuerPG(t)
			ctx, db := e.ctx(), e.mgr.DB(e.ctx())
			assign := func() error { _, err := api.AssignArtifact(ctx, "dev-0", "fw-2"); return err }
			fence := func() error {
				_, err := s.close(ctx, issuerProof(e.tenant), []issuerBoot{firstIssuer})
				return err
			}
			first, second, table := fence, assign, "control_issuer_fences"
			var want int64
			if order == "assignment first" {
				first, second, table = assign, fence, "update_attempts"
				want = 1
			}
			a, b, blocked := raceIssuer(t, db, table, false, first, second)
			require.NoError(t, a)
			if want == 0 {
				require.ErrorIs(t, b, errUpdateDeferred)
			} else {
				require.NoError(t, b)
			}
			for _, row := range []any{&UpdateAssignment{}, &UpdateAttempt{}} {
				var count int64
				require.NoError(t, db.Model(row).Count(&count).Error)
				require.Equal(t, want, count, "%T", row)
			}
			require.Empty(t, e.desired.sent)
			require.True(t, blocked)
		})
	}
}

func TestClaimsV20OTAAssignmentPublishPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	lookups := 0
	api.Devices = deviceLookupFunc(func(ctx context.Context, tenant, device string) (DeviceFacts, bool, error) {
		lookups++
		if lookups == 2 {
			// The fresh publication lookup runs outside the transaction.
			require.Len(t, e.inFlightAttempts(t, api), 1)
			_, err := s.close(ctx, issuerProof(tenant), []issuerBoot{firstIssuer})
			require.NoError(t, err)
		}
		return e.devices.DeviceOf(ctx, tenant, device)
	})
	v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, 2, lookups)
	require.Empty(t, e.desired.sent)
	require.EqualValues(t, 1, api.Undelivered.Load())
	require.Equal(t, v.Attempt.Token, e.inFlightAttempts(t, api)[0].Token)
	_, err = api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.ErrorIs(t, err, errUpdateDeferred, "idempotent retry cannot bypass the fence")
	_, err = api.CancelUpdate(ctx, v.Assignment.Token)
	require.ErrorIs(t, err, errUpdateDeferred)
	require.Empty(t, e.desired.sent)

	// Same registry and boot, different tenant.
	peer := newPGRollouts(t, 1)
	_, err = peer.issuerReplica().AssignArtifact(peer.ctx(), "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, []string{ota.KindUpdateAssignment}, peer.desired.kinds(t, "dev-0"))
}

func TestClaimsV20OTAAssignmentBootPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	replacement := issuerBoot{PodUID: firstIssuer.PodUID, BootID: "successor"}
	shadow := api.updateControl
	calls := 0
	api.updateControl = func(ctx context.Context, tenant, device, target string) (updateAdmission, error) {
		calls++
		if calls == 2 {
			// Replace the process at the last policy read. Only the original
			// boot may request the ticket for this call.
			require.NoError(t, s.register(t.Context(), replacement, firstIssuer.BootID))
		}
		return shadow(ctx, tenant, device, target)
	}
	v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	require.Empty(t, e.desired.sent)
	_, err = api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.ErrorIs(t, err, errUpdateDeferred)
	next := e.issuerReplica()
	next.issuerBoot = replacement
	again, err := next.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	require.Equal(t, v.Assignment.Token, again.Assignment.Token)
	require.Len(t, e.desired.sent, 1)
}

type assignmentPublisher func(context.Context, string, []byte) error

func (f assignmentPublisher) PublishDesired(ctx context.Context, device string, body []byte) error {
	return f(ctx, device, body)
}

func TestClaimsV20OTAAssignmentWorkPostgres(t *testing.T) {
	for _, outcome := range []string{"ack", "timeout", "settlement failed"} {
		t.Run(outcome, func(t *testing.T) {
			e, api, s := assignmentIssuerPG(t)
			ctx, p := e.ctx(), issuerProof(e.tenant)
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			logs := logSink.Capture(t)
			var g int64
			idle := func() error {
				_, err := s.idle(ctx, p, g, []issuerIdle{s.report(t, ctx, p, g, firstIssuer)})
				return err
			}
			api.Desired = assignmentPublisher(func(ctx context.Context, device string, body []byte) error {
				// A separate connection must see the ticket and be able to
				// close while the publisher is still on the stack.
				var pending []issuerWork
				require.NoError(t, e.mgr.DB(ctx).Find(&pending).Error)
				require.Len(t, pending, 1)
				require.Equal(t, firstIssuer.BootID, pending[0].BootID)
				var err error
				g, err = s.close(ctx, p, []issuerBoot{firstIssuer})
				require.NoError(t, err)
				require.ErrorIs(t, idle(), errUpdateDeferred)
				if outcome == "timeout" {
					return context.DeadlineExceeded
				}
				if outcome == "settlement failed" {
					defer cancel() // after the acknowledgement, before finish
				}
				return e.desired.PublishDesired(ctx, device, body)
			})
			v, err := api.AssignArtifact(request, "dev-0", "fw-2")
			require.NoError(t, err)
			require.NotNil(t, v)
			require.Positive(t, g, "publisher was called")
			switch outcome {
			case "timeout":
				require.ErrorIs(t, idle(), errUpdateDeferred, "uncertain publication still blocks idle")
			case "settlement failed":
				require.Len(t, e.desired.sent, 1)
				// Settlement runs on its own context, so the caller's cancellation after the
				// acknowledgement strands nothing.
				require.NoError(t, idle())
				require.NotContains(t, logs.String(), "Unable to settle completed OTA issuer work.")
			default:
				require.NoError(t, idle(), "acknowledgement settles through a later fence")
			}
		})
	}
}

func TestClaimsV20OTAAssignmentScopePostgres(t *testing.T) {
	for _, when := range []string{"before preflight", "before write", "before publish"} {
		t.Run(when, func(t *testing.T) {
			e, api, _ := assignmentIssuerPG(t)
			ctx := e.ctx()
			// Simulate a change of completed erasure floor without removing
			// any rows. Only the original binding can catch the change.
			change := func() {
				at := time.Now().UTC().Add(-time.Minute)
				require.NoError(t, e.mgr.DB(ctx).Create(&rdb.PurgedTenant{
					Token: e.tenant, Epoch: at, PlantedAt: at, CompletedAt: &at,
				}).Error)
			}
			if when == "before preflight" {
				change()
			}
			calls := 0
			api.Devices = deviceLookupFunc(func(ctx context.Context, tenant, device string) (DeviceFacts, bool, error) {
				calls++
				if (when == "before write" && calls == 1) || (when == "before publish" && calls == 2) {
					change()
				}
				return e.devices.DeviceOf(ctx, tenant, device)
			})
			_, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
			if when == "before write" {
				require.ErrorIs(t, err, errUpdateDeferred)
				require.Empty(t, e.inFlightAttempts(t, api))
			} else {
				require.NoError(t, err)
				require.Len(t, e.inFlightAttempts(t, api), 1)
			}
			if when == "before preflight" {
				require.Len(t, e.desired.sent, 1)
			} else {
				require.Empty(t, e.desired.sent)
			}
		})
	}
}

// A rollout step and a cancel run the same statements as before issuer wiring while
// enforcement is off. The baselines come from the tree before the wiring; the
// trace is printed whole on drift.
func TestClaimsV20OTARolloutCancelDormantPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	s := registerIssuerPG(t, e)
	_, err := s.close(e.ctx(), issuerProof(e.tenant), []issuerBoot{firstIssuer})
	require.NoError(t, err)
	api := e.replica()
	api.issuerBoot = firstIssuer
	original := e.mgr.Database.Logger
	logs := logSink.Capture(t)
	capture := func(run func()) (string, int64) {
		trace := assignmentTrace{rdbtest.NewStatementCounter(" "), original.(sqlFilter)}
		trace.Record(true)
		e.mgr.Database.Logger = trace
		run()
		e.mgr.Database.Logger = original
		all, recorded := trace.Counts()
		require.Equal(t, all, recorded)
		sql := strings.ReplaceAll(strings.Join(trace.MarkedSQL(), "\n"), e.tenant, "TENANT")
		return savepointName.ReplaceAllString(sql, "sp"), all
	}

	var id uint
	rollout, rolloutCount := capture(func() {
		id = e.start(t, api, "ro-dormant", 1)
		_, err := api.StepRollout(e.ctx(), id)
		require.NoError(t, err)
	})
	require.Len(t, e.desired.sent, 1)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
	require.Zero(t, api.Undelivered.Load())
	require.EqualValues(t, wantRolloutStatements, rolloutCount, rollout)
	// Scan interpolates the generated rollout ID. The baseline used ID 1.
	rollout = strings.ReplaceAll(rollout, fmt.Sprintf("update_rollout_targets.rollout_id IN (%d)", id),
		"update_rollout_targets.rollout_id IN (1)")
	require.Equal(t, wantRolloutDigest, digestOf([]byte(rollout)), rollout)

	var asg UpdateAssignment
	require.NoError(t, api.RDB.DB(e.ctx()).Where("device_token = ?", "dev-0").First(&asg).Error)
	cancel, cancelCount := capture(func() {
		_, err := api.CancelUpdate(e.ctx(), asg.Token)
		require.NoError(t, err)
	})
	require.Equal(t, []string{ota.KindUpdateAssignment, ota.KindUpdateCancel}, e.desired.kinds(t, "dev-0"))
	require.Zero(t, api.Undelivered.Load())
	require.EqualValues(t, wantCancelStatements, cancelCount, cancel)
	require.Equal(t, wantCancelDigest, digestOf([]byte(cancel)), cancel)
	require.Empty(t, logs.String())
}

// A savepoint name is random, so the trace keeps only its position.
var savepointName = regexp.MustCompile(`\bsp[0-9]+\b`)

const (
	wantRolloutStatements = 52
	wantRolloutDigest     = "sha256:43455f91f3aecb146d7679df78d0a9b546344106dace2ef973949fa8d120f9e0"
	wantCancelStatements  = 15
	wantCancelDigest      = "sha256:44e9ba08bb270b40a91982879a8b86328104f2c4f3fb44a6d3bcab77ba232f8d"
)
