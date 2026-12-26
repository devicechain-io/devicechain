// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"regexp"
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
	api := e.bareReplica()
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
	api := e.bareReplica()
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

func (e *pgRollouts) issuerReplica() *Api {
	api := e.bareReplica()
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

func (f assignmentPublisher) PublishDesired(ctx context.Context, device string, body []byte, _ func() error) error {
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
				return e.desired.PublishDesired(ctx, device, body, nil)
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

// A savepoint name is random, so the trace keeps only its position.
var savepointName = regexp.MustCompile(`\bsp[0-9]+\b`)

const (
	wantRolloutStatements = 52
	wantRolloutDigest     = "sha256:b609a8091498088664fcbc2fe2d74039e80a4256a1cffaec9da0a32008a6f267"
	wantCancelStatements  = 15
	wantCancelDigest      = "sha256:c025b43a3491aea5ea5084d921507951a88d3769d1efb5ed8e73c7470e9cfed1"
)
