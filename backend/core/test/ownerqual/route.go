// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package ownerqual

import (
	"bytes"
	"context"
	"strconv"
	"testing"
	"time"

	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Round is one signed round of a route-bound activation, as user-management
// holds it.
type Round struct {
	Pin    j.RoutePin
	Routes j.RouteProof
	Proof  j.ActivationProof
	// Recovery asks for the step as user-management does once both owners hold deliveries.
	Recovery bool
}

// NewRound builds a complete manifest from the area's own parts. Parts another
// owner proves get a digest of peer, so two peers give two manifests.
func (o *Owner) NewRound(t testing.TB, area string, p j.ActivationProof, own []j.RouteComponentEvidence, peer byte) Round {
	t.Helper()
	floors := j.ErasureFloors{Device: *p.ErasureEpoch, Command: *p.ErasureEpoch}
	m := j.RouteManifest{Version: 1, RoutePin: j.RoutePin{Instance: o.Boot.Instance, TenantId: p.TenantId, Incarnation: p.Incarnation,
		PlacementGroup: p.PlacementGroup, PlacementEpoch: p.PlacementEpoch, VPartition: o.Table.VPartition(o.Boot.Instance, p.TenantId), Floors: floors}}
	for i, need := range j.RouteRequirements() {
		c := j.RouteComponent{RouteRequirement: need, Generation: 1, Digest: bytes.Repeat([]byte{peer}, 32),
			AdmissionGeneration: 1, QualifiedRosterDigest: bytes.Repeat([]byte{peer}, 32)}
		switch need.Part {
		case "PUBLISHERS_CLEAR", "RESPONSES_CLEAR", "LISTENERS_CLEAR", "POLICY_PROBED":
			c.Generation = m.Components[i-1].Generation
		}
		if need.Owner == area {
			found := false
			for _, e := range own {
				if e.Route == need.Route && e.Part == need.Part {
					found, c.Generation, c.Digest, c.AdmissionGeneration = true, e.Generation, e.Digest, e.AdmissionGeneration
				}
			}
			require.True(t, found, "%s %s", need.Route, need.Part)
		}
		m.Components = append(m.Components, c)
	}
	routes, err := m.Bind(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	p.CensusHash, err = routes.CensusHash()
	require.NoError(t, err)
	return Round{Pin: m.RoutePin, Routes: routes, Proof: p}
}

// RouteAPI is the route-bound half of an owner.
type RouteAPI interface {
	AnswerRouteOperation(context.Context, *j.OwnerProcess, []byte) ([]byte, error)
}

// Route signs one step of a round with a fresh statement and serves it. op
// supplies the owner's fields and any decision bytes over r.Proof.
func (o *Owner) Route(t testing.TB, api RouteAPI, ctx context.Context, r Round, op j.OwnerOperation) error {
	t.Helper()
	op.Boot, op.ActivationProof = o.Boot, r.Proof
	deadline := time.Now().UTC().Truncate(time.Microsecond).Add(20 * time.Second)
	p := r.Proof
	p.ErasureEpoch = nil
	s := j.RouteContinuity{Placement: j.Continuity{ActivationProof: p, Instance: o.Boot.Instance, FirstEpoch: 1, Generation: o.Table.Generation,
		VPartition: r.Pin.VPartition, Floors: &r.Pin.Floors, IssuedAt: deadline.Add(-j.ContinuityLifetime), Deadline: deadline}, Routes: r.Routes}
	raw, err := s.Encode(r.Pin)
	require.NoError(t, err)
	op.Continuity, op.Deadline = o.Sign(t, j.PurposeContinuity, raw), deadline
	bind := j.NewRouteOperation
	if r.Recovery {
		bind = j.NewRecoveryOperation
	}
	q, err := bind(op, r.Routes)
	require.NoError(t, err)
	raw, err = q.Encode(r.Pin, o.Live, time.Now())
	if r.Recovery && err != nil {
		return err
	}
	require.NoError(t, err)
	_, err = api.AnswerRouteOperation(ctx, o.OwnerProcess, o.Sign(t, j.PurposeActivationBinding, raw))
	return err
}

// Plain signs op with the plain placement statement, as user-management sends a
// SHADOW step or an ABORT, and serves it.
func (o *Owner) Plain(t testing.TB, api API, ctx context.Context, op j.OwnerOperation) error {
	t.Helper()
	op.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(20 * time.Second)
	o.Bind(t, ctx, &op)
	raw, err := op.Encode()
	require.NoError(t, err)
	_, err = api.AnswerControlOperation(ctx, o.OwnerProcess, o.Sign(t, j.PurposeActivationBinding, raw))
	return err
}

// RaiseWriterFloor raises the area's writer floor to this protocol, as an
// operator does, after registering every login of this test server. It is undone
// at the end, which production refuses.
func RaiseWriterFloor(t testing.TB, db *gorm.DB, area string) {
	t.Helper()
	db = db.WithContext(context.WithoutCancel(db.Statement.Context)) // the cleanup outlives t.Context
	schema := `"` + area + `".`
	floor, writers := schema+"control_writer_admission", schema+"control_writer_generations"
	all := func(statements ...string) func(*gorm.DB) error {
		return func(tx *gorm.DB) error {
			for _, q := range statements {
				if err := tx.Exec(q).Error; err != nil {
					return err
				}
			}
			return nil
		}
	}
	protocol := strconv.Itoa(int(j.WriterProtocol))
	writeradmission.Raise(t, db, all(`INSERT INTO `+writers+` (role_name, principal, protocol) SELECT rolname, oid, `+protocol+` FROM pg_catalog.pg_roles WHERE rolcanlogin`,
		`LOCK TABLE `+floor+` IN ACCESS EXCLUSIVE MODE`,
		`UPDATE `+floor+` SET minimum_protocol = `+protocol+` WHERE singleton`))
	t.Cleanup(func() {
		require.NoError(t, db.Transaction(all(`ALTER TABLE `+floor+` DISABLE TRIGGER dc_preserve_writer_floor`,
			`DELETE FROM `+writers,
			`UPDATE `+floor+` SET minimum_protocol = 0, raised_at = NULL WHERE singleton`,
			`DROP SEQUENCE `+schema+`control_writer_floor_raised`,
			`ALTER TABLE `+floor+` ENABLE ALWAYS TRIGGER dc_preserve_writer_floor`)))
	})
}
