// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

const boss = "boss@example.invalid"

type bulkRig struct {
	*proposalRig
	ctx context.Context
}

func newBulkRig(t *testing.T) *bulkRig {
	t.Helper()
	armed(t)
	api, ctx := fleetFixture(t, 3)
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&AgentActuationFence{}, &rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	api.DeviceSecretKey = testSecretKey
	d := &fakeDecider{act: approveOne(), exec: execApprove(1, boss)}
	api.AgentDecider, api.KillFeed = d, NewKillFeed(0, nil)
	api.KillFeed.Beat(api.KillFeed.Now())
	return &bulkRig{proposalRig: &proposalRig{api: api, db: db, decider: d}, ctx: ctx}
}

func bulkReq(id string, devices ...string) BulkChangeProposalRequest {
	return BulkChangeProposalRequest{RequestId: id, Change: *setReq("ignored", devices...)}
}

func (r *bulkRig) ask(t *testing.T, req BulkChangeProposalRequest) *BulkChangeProposalOutcome {
	t.Helper()
	out, err := r.api.ProposeBulkChange(r.ctx, rigAgent, req)
	require.NoError(t, err)
	return out
}

// A dry run and the proposal it precedes carry the same digest, at any later time, and the digest
// follows what the devices hold.
func TestBulkProposalDigestIsTheDryRunDigest(t *testing.T) {
	r := newBulkRig(t)
	hold := func(value string) {
		t.Helper()
		var d Device
		require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", "d1").First(&d).Error)
		require.NoError(t, r.api.RDB.DB(r.ctx).Where("entity_id = ?", d.ID).Delete(&EntityAttribute{}).Error)
		require.NoError(t, r.api.RDB.DB(r.ctx).Create(&EntityAttribute{EntityType: "device", EntityId: d.ID, Scope: string(AttributeScopeShared),
			AttrKey: "site", ValueType: "STRING", Value: sql.NullString{String: value, Valid: true}, LastUpdated: time.Now()}).Error)
	}
	dry := func() string {
		q := bulkReq("r1", "d2", "d1")
		q.DryRun = true
		return r.ask(t, q).Digest
	}
	hold("east")
	first := dry()
	require.NotEmpty(t, first)
	require.Equal(t, first, dry())
	hold("west")
	require.NotEqual(t, first, dry())
	hold("east")
	// Naming the dry run's digest stores exactly what it showed, or nothing.
	hold("west")
	named := bulkReq("r1", "d1", "d2")
	named.ExpectedDigest = &first
	_, err := r.api.ProposeBulkChange(r.ctx, rigAgent, named)
	require.True(t, actiongate.IsCode(err, actiongate.ReasonDependencyChanged), "got %v", err)
	var rows int64
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&AgentProposal{}).Count(&rows).Error)
	require.Zero(t, rows)
	hold("east")
	p := r.ask(t, named).Proposal
	require.Equal(t, first, p.Digest)
	hold("west")
	require.Equal(t, ProposalStatusExisting, r.ask(t, named).Status, "a retry returns what was stored")
	// The agent sees the payload. Without the instance's key it cannot test a guess at a value.
	r.api.DeviceSecretKey = nil
	_, err = r.api.ProposeBulkChange(r.ctx, rigAgent, bulkReq("r2", "d1"))
	require.ErrorIs(t, err, errNoDeviceSecretKey)
}

// A device the plan refuses refuses the whole proposal, with the plan's own code.
func TestBulkProposalWithAnUnknownDeviceIsRefused(t *testing.T) {
	r := newBulkRig(t)
	out := r.ask(t, bulkReq("r1", "d1", "nope"))
	require.Equal(t, ProposalStatusRefused, out.Status)
	require.Equal(t, []string{FleetLineTargetNotFound}, out.Reasons)
}

// The same request returns the original even after its plan would differ; another request under
// the key is a conflict.
func TestBulkProposalReplay(t *testing.T) {
	r := newBulkRig(t)
	first := r.ask(t, bulkReq("r1", "d1", "d2"))
	require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", "d2").Delete(&Device{}).Error)
	again := r.ask(t, bulkReq("r1", "d2", "d1"))
	require.Equal(t, ProposalStatusExisting, again.Status)
	require.Equal(t, first.Proposal.Token, again.Proposal.Token)
	_, err := r.api.ProposeBulkChange(r.ctx, rigAgent, bulkReq("r1", "d1"))
	require.True(t, conflict.Is(err), "got %v", err)
	require.Equal(t, ProposalStatusDryRun, func() string { q := bulkReq("r9", "d1"); q.DryRun = true; return r.ask(t, q).Status }())
}

// The kinds an agent may not ask for are refused at the door, and disabling devices is disruptive.
func TestBulkProposalKindsAndImpact(t *testing.T) {
	r := newBulkRig(t)
	req := bulkReq("r1", "d1")
	req.Change.Kind, req.Change.ConfigSet, req.Change.DevicesSetEnabled = FleetKindDevicesSetEnabled, nil, &FleetDevicesSetEnabledIntent{}
	require.Equal(t, ProposalImpactDisruptive, r.ask(t, req).Proposal.Impact)
	req = bulkReq("ota", "d1")
	req.Change.Kind = FleetKindOTAAssign
	_, err := r.api.ProposeBulkChange(r.ctx, rigAgent, req)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
}
