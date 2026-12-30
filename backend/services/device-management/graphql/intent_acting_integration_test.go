// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

// oneReviewer is user-management answering that the review's one voter and the starter still qualify.
type oneReviewer struct{ model.PrincipalStandingChecker }

func (oneReviewer) PrincipalStanding(_ context.Context, principals, _ []string) (map[string]bool, error) {
	return map[string]bool{principals[0]: true}, nil
}

func (oneReviewer) ApproverIncarnation(context.Context, model.PrincipalSession, []string) (string, error) {
	return "", nil
}

func (oneReviewer) PrincipalIncarnationStanding(_ context.Context, pairs []model.PrincipalIncarnation, _ []string) (map[model.PrincipalIncarnation]bool, error) {
	out := map[model.PrincipalIncarnation]bool{}
	for _, p := range pairs {
		out[p] = true
	}
	return out, nil
}

// One wave over the real store: planned by the real statement, and each line classified again in its
// own transaction. A device that left the group after the wave was planned is not changed.
func TestAnActingIntentChangesOnlyCurrentMembersOnPostgres(t *testing.T) {
	s := newSeamExec(t)
	s.api.IntentActing, s.api.PrincipalStanding = true, oneReviewer{}
	version, _ := s.fleet()
	rows, _ := s.walk(target("quay", version), 10)
	value := "41"
	spec := intent.Spec{Target: intent.Target{GroupToken: "quay", GroupVersion: int64(version)}, Class: intent.ClassOptimization,
		Point: intent.Point{ConfigKey: "dim"}, Value: intent.Value{ValueType: "LONG", Value: &value}, Ceiling: intent.Ceiling{MaxDevices: 100},
		Reconcile: intent.Reconcile{MinIntervalSeconds: 60, MaxLinesPerReconcile: 2, MaxActuationsPerDevicePerDay: 4}}
	doc, err := intent.Canonical(spec)
	require.NoError(t, err)
	digest, err := intent.SpecDigest(spec)
	require.NoError(t, err)
	offer := model.IntentExecutionOffer{IntentID: 12, Epoch: 2, IntentToken: "dim-quay", Version: 1, ApprovalRound: 1, CompilerBuild: intent.CompilerBuild,
		Spec: string(doc), SpecDigest: digest, ApprovalDigest: "sha256:" + strings.Repeat("a", 64), ExpiresAt: time.Now().Add(time.Hour),
		Reviewers: []model.PrincipalIncarnation{{Principal: "rae", Incarnation: "i1"}}}
	for _, row := range rows {
		id, err := strconv.ParseInt(row.DeviceId, 10, 64)
		require.NoError(t, err)
		offer.Members = append(offer.Members, id)
	}
	_, err = s.api.SetIntentExecutionPolicy(s.ctx, true, "tester")
	require.NoError(t, err)
	terms, err := s.api.OfferIntentExecution(s.ctx, offer)
	require.NoError(t, err)
	person := auth.WithClaims(s.ctx, &auth.Claims{Username: "tester", Tenant: s.tenant, TokenType: auth.TokenTypeAccess, SessionID: "s1",
		Amr: auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(time.Now())})
	started, err := s.api.StartIntentExecution(person, "dim-quay", terms.TermsDigest, model.FleetApprover{Name: "tester", Session: "s1"})
	require.NoError(t, err)
	code, err := s.api.RunIntentWave(s.ctx, started.Permit.ID, "")
	require.NoError(t, err)
	require.Empty(t, code)

	east := "east"
	_, err = s.api.SetEntityAttribute(s.ctx, &model.EntityAttributeSetRequest{EntityType: "device", Entity: "lamp-3", Scope: "SHARED",
		AttrKey: "zone", ValueType: "STRING", Value: &east})
	require.NoError(t, err)

	row, err := s.api.IntentExecution(s.ctx, "dim-quay")
	require.NoError(t, err)
	db := s.api.RDB.DB(s.ctx)
	var op model.FleetOperation
	require.NoError(t, db.Where("token = ?", row.Permit.LastWaveToken).Take(&op).Error)
	var lines []model.FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	got := map[string]model.FleetPostResult{}
	for _, line := range lines {
		res, err := s.api.PostFleetLine(s.ctx, op.ID, line.ID, model.FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(20 * time.Second)})
		require.NoError(t, err)
		got[line.TargetKey] = res
	}
	require.Equal(t, model.FleetPosted, got["lamp-2"].Outcome)
	require.Equal(t, model.FleetPostResult{Outcome: model.FleetPostSkipped, Code: "NOT_A_MEMBER"}, got["lamp-3"])
}
