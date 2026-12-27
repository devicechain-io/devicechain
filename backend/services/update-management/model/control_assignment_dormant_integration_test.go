// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claims_dormant

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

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
		ota.AssignmentArtifact{Version: "1.0.0", Digest: v.Artifact.Digest, Size: 12, RequiresReboot: true}, nil)
	require.NoError(t, err)
	require.Equal(t, want, e.desired.sent[0].body)

	// Baseline from 62a85f6bc before issuer wiring, plus the three nullable window
	// columns on the two inserts (without them the trace hashes to dd09f15f). Scan renders its
	// tenant literal even with ParamsFilter. Print the whole trace on drift.
	sql := strings.ReplaceAll(strings.Join(trace.MarkedSQL(), "\n"), e.tenant, "TENANT")
	all, recorded := trace.Counts()
	require.EqualValues(t, 15, all, sql)
	require.Equal(t, all, recorded)
	require.Equal(t, "sha256:55574f04df1cd3039e9433215fbeea336cd509ed421a0d8fc3f9884ba4dd0e67", digestOf([]byte(sql)), sql)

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

// A rollout step and a cancel run the same statements as before issuer wiring while
// enforcement is off. The counts come from the tree before the wiring; the digests were
// taken again when rollout schedules added columns to these same statements. The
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
