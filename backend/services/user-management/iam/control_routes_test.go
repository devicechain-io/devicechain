// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// dropPart removes one part of the manifest from an otherwise qualified census.
func dropPart(v cr.Census, need cj.RouteRequirement) cr.Census {
	if need.Owner == "event-sources" {
		v.CollectMQTT5Drain(context.Background(), cj.MQTT5Closure{}, cr.MQTT5Collector{})
		return v
	}
	e := v.Evidence[need.Owner]
	e.RouteComponents = slices.DeleteFunc(slices.Clone(e.RouteComponents), func(c cj.RouteComponentEvidence) bool {
		return c.Route == need.Route && c.Part == need.Part
	})
	v.Evidence[need.Owner] = e
	return v
}

// The round's proof, its stored CENSUS and what a takeover reads back all bind the manifest. The
// registry read-back and Collect each get the only statement they accept.
func TestEnforceRoundIsBoundToItsRouteManifest(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	var pin cj.RoutePin
	collect, registered := c.owners, c.registered
	live := c.keys.CollectorKeys(nil).Live
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		require.NotNil(t, v.RoutePin)
		pin = *v.RoutePin
		return collect(ctx, v, p, w, d)
	}
	reads := 0
	c.registered = func(ctx context.Context, v cr.Census, p cj.ActivationProof) ([]cj.ShadowBoot, error) {
		reads++
		_, err := cj.VerifyActivationEvidence(cj.PurposeContinuity, v.Continuity, live)
		require.NoError(t, err)
		_, err = cj.VerifyRouteContinuity(v.Continuity, live, *v.RoutePin, time.Now())
		require.Error(t, err, "the read-back keeps the plain statement")
		return registered(ctx, v, p)
	}
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	require.NotZero(t, reads)
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, status.Active)

	census := StoredReceiptForTest(t, c.store, cj.UserManagement, cj.ReceiptCensus)
	got, routes, err := cr.PinnedRoutes(c.store.sys(ctx), c.keys, census, "instance")
	require.NoError(t, err)
	require.Equal(t, pin, got)
	hash, err := routes.CensusHash()
	require.NoError(t, err)
	require.Equal(t, hash, census.CensusHash)
	require.NotEqual(t, c.scan(ctx, in.Tenant, "").Hash(), census.CensusHash)
	_, err = c.ReleasedContinuity(ctx, in.Tenant)
	require.NoError(t, err, "a released tenant's renewal reads the pinned floors")
}

// One missing part, whichever it is, keeps its tenant in SHADOW and says so, while a tenant with
// all of them goes through beside it.
func TestEachMissingRoutePartKeepsItsTenantInShadow(t *testing.T) {
	needs := append(cj.RouteRequirements(), cj.RouteRequirement{Route: "OTA", Part: "issuer floor", Owner: "none"})
	for _, need := range needs {
		t.Run(need.Route+" "+need.Part, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			ctx := t.Context()
			db := c.store.sys(ctx)
			peer := Tenant{Token: "peer", Enabled: true}
			require.NoError(t, db.Create(&peer).Error)
			require.NoError(t, db.Model(&Tenant{}).Where("id = ?", peer.ID).UpdateColumn("control_creation_pending", false).Error)
			_, err := appendControlAdmissionPolicy(db, ControlAdmissionPolicyRevision{TenantId: "peer"}, control.ModeShadow, 0, "operator", "default")
			require.NoError(t, err)
			whole := c.scan
			short := func(ctx context.Context, tenant, revision string) cr.Census {
				v := whole(ctx, tenant, revision)
				if tenant != in.Tenant {
					return v
				}
				if need.Owner == "none" {
					v.IssuerFloor = nil
					return v
				}
				return dropPart(v, need)
			}
			c.scan = short
			status, err := c.Request(ctx, in)
			require.NoError(t, err)
			require.Equal(t, "BLOCKED", status.Phase)
			require.Equal(t, control.ModeShadow, status.Effective)
			require.Len(t, status.Blockers, 1, "%+v", status.Blockers)
			require.Equal(t, need.Route+"_EXCLUSION_UNPROVEN", status.Blockers[0].Code)
			require.NotEmpty(t, status.Blockers[0].Subject)

			_, err = c.Request(ctx, requested("peer"))
			require.NoError(t, err)
			for range 6 {
				require.NoError(t, c.Resume(ctx))
			}
			status, err = c.Status(ctx, "peer")
			require.NoError(t, err)
			require.True(t, status.Active, "the qualified tenant beside it proceeds")

			// Lost in the middle of a round: it stops, asks nobody, and names the part. The
			// same evidence back again continues that round.
			c.scan = whole
			_, err = c.Request(ctx, in)
			require.NoError(t, err)
			require.NoError(t, c.Resume(ctx))
			c.scan = short
			owners := c.owners
			c.owners = func(context.Context, cr.Census, cj.ActivationProof, cr.Requirement, *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				t.Fatal("asked an owner without a complete manifest")
				return cj.ActivationReceipt{}, errActivationFenced
			}
			require.ErrorContains(t, c.Resume(ctx), need.Route+"_EXCLUSION_UNPROVEN")
			ExpireLeaseForTest(t, c.store)
			c.scan, c.owners = whole, owners
			for range 5 {
				require.NoError(t, c.Resume(ctx))
			}
			status, err = c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.True(t, status.Active)
			var row journalRequest
			require.NoError(t, db.Where("tenant_id = ?", in.Tenant).Take(&row).Error)
			require.EqualValues(t, 1, row.ProofRound)
		})
	}
}

// Evidence that changed under an open round cannot finish it, and evidence that contradicts
// itself cannot open one.
func TestChangedRouteEvidenceNeedsANewRound(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	db := c.store.sys(ctx)
	whole := c.scan
	edit := func(route string, change func(*cj.RouteComponentEvidence)) cr.Scanner {
		return func(ctx context.Context, tenant, revision string) cr.Census {
			v := whole(ctx, tenant, revision)
			for _, e := range v.Evidence {
				for i := range e.RouteComponents {
					if e.RouteComponents[i].Route == route {
						change(&e.RouteComponents[i])
					}
				}
			}
			return v
		}
	}
	c.scan = edit("DESIRED_CONFIGURATION", func(p *cj.RouteComponentEvidence) {
		if p.Part == "PUBLISHERS_CLEAR" {
			p.Generation++
		}
	})
	status, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "BLOCKED", status.Phase, "clearance of another closure")
	require.Equal(t, "READINESS_EVIDENCE_UNAVAILABLE", status.Blockers[0].Code)

	c.scan = whole
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	c.scan = edit("DESIRED_CONFIGURATION", func(p *cj.RouteComponentEvidence) { p.Generation++ })
	require.NoError(t, c.Resume(ctx))
	var row journalRequest
	require.NoError(t, db.Take(&row).Error)
	require.EqualValues(t, 2, row.ProofRound, "the route was closed again since")
	require.Equal(t, prepareActivation, row.Phase)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	status, err = c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, status.Active)
}

// The issuer's floor is pinned like the owners': a purge there during the activation ends it.
func TestIssuerFloorCannotMoveWithinAnActivation(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	whole := c.scan
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		v := whole(ctx, tenant, revision)
		purged := int64(9)
		v.IssuerFloor = &purged
		return v
	}
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	ExpireLeaseForTest(t, c.store)
	// A new round does not adopt the new floor either.
	require.NoError(t, c.store.sys(ctx).Model(&journalRequest{}).Where("tenant_id = ?", in.Tenant).
		UpdateColumns(map[string]any{"proof_round": 2, "phase": prepareActivation}).Error)
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.False(t, status.Active)
}
