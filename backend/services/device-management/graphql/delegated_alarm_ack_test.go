// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// Only user-management is substituted. Both staged grants are supplied explicitly in test claims.
type delegatedWireAuthority struct {
	beforeGrant func() error
}

func (a *delegatedWireAuthority) AuthorizeDelegatedAlarm(context.Context, string) (model.DelegatedAlarmGrant, error) {
	if a.beforeGrant != nil {
		if err := a.beforeGrant(); err != nil {
			return model.DelegatedAlarmGrant{}, err
		}
	}
	return model.DelegatedAlarmGrant{
		Membership: "member", TTLSeconds: 900, ProposalsPerHour: 10,
		ProposerProof: "private-signed-proof", ProofExpiresAt: time.Now().Add(time.Hour),
		Review: approval.Approvers{
			Required: 1, Authorities: []string{string(auth.AlarmDelegatedAckReview)}, StepUpMaxAgeSeconds: 300,
			SelfRule: approval.SelfNever, Policy: approval.Policy{Source: "test", Version: "1"},
		},
	}, nil
}

func (*delegatedWireAuthority) AuthorizeDelegatedAlarmReview(context.Context, *model.DelegatedAlarmProposal) error {
	return nil
}

func delegatedWireFixture(t *testing.T) (scopeFixture, context.Context, context.Context) {
	t.Helper()
	f := newScopeFixture(t)
	// Exercise ordinary scoped alarm reads and updates too. Otherwise SQLite rejects
	// the PostgreSQL overlap operator before an accidental direct ACK can take effect.
	suppressionSQLiteOverlap(t, f.db)
	require.NoError(t, schema.NewDelegatedAlarmProposalsSchema().Migrate(f.db))
	require.NoError(t, schema.NewDelegatedAlarmDecisionsSchema().Migrate(f.db))
	require.NoError(t, schema.NewAgentProposalsSchema().Migrate(f.db))
	require.NoError(t, model.RegisterPositionWithholding(f.db))
	authority := &delegatedWireAuthority{}
	f.api.DelegatedAlarmAuthority = authority
	f.api.DelegatedAlarmReviewAuthority = authority
	f.addDevice(t, "other-pump", "acme")
	for token, device := range map[string]string{"hot": "acme-pump", "low": "other-pump"} {
		devices, err := f.api.DevicesByToken(f.operator(), []string{device})
		require.NoError(t, err)
		require.Len(t, devices, 1)
		alarm := model.Alarm{
			OriginatorType: "device", OriginatorId: devices[0].ID, RaisedTime: time.Now().UTC().Truncate(time.Microsecond),
			ScopeAnchors: rdb.Anchors{"customer:acme"}, PositionDerived: new(bool),
		}
		alarm.Token = token
		require.NoError(t, f.api.RDB.DB(f.operator()).Create(&alarm).Error)
	}
	proposer := f.withClaims(&auth.Claims{
		Tenant: scopeTenant, TokenType: auth.TokenTypeAccess, Username: "pat", SessionID: "pat-login",
		ScopeAnchors: []string{"customer:acme"}, Authorities: []string{string(auth.AlarmRead), string(auth.AlarmDelegatedAckPropose)},
	})
	reviewer := f.withClaims(&auth.Claims{
		Tenant: scopeTenant, TokenType: auth.TokenTypeAccess, Username: "ren", SessionID: "ren-login",
		ScopeAnchors: []string{"customer:acme"}, Authorities: []string{string(auth.AlarmRead), string(auth.AlarmDelegatedAckReview)},
	})
	return f, proposer, reviewer
}

const (
	ackInput   = `{customer:"acme", alarmTokens:["low","hot","hot"], rationale:"check acme-pump"}`
	ackTargets = `targets { alarmToken deviceToken raisedAt }`
	ackFields  = `token status customer proposer createdAt expiresAt requestId rationale digest targetsWithheld ` + ackTargets
	ackPreview = `{ previewDelegatedAlarmAck(input:` + ackInput + `) { customer rationale digest ` + ackTargets + ` } }`
	ackSubmit  = `mutation($id:String!, $digest:String!) {
		submitDelegatedAlarmAck(input:` + ackInput + `, requestId:$id, digest:$digest) { ` + ackFields + ` }
	}`
	ackOwn = `query($token:String!) {
		delegatedAlarmAckReceipt(customer:"acme", token:$token) { ` + ackFields + ` }
		delegatedAlarmAckReceipts(customer:"acme", pagination:{pageNumber:1,pageSize:1}) {
			results { ` + ackFields + ` } pagination { totalRecords }
		}
	}`
	ackReview = `query($token:String!) {
		delegatedAlarmAckForReview(customer:"acme", token:$token) { ` + ackFields + ` }
	}`
	ackApprove = `mutation($token:String!, $digest:String!) {
		approveDelegatedAlarmAck(customer:"acme", token:$token, digest:$digest) { ` + ackFields + ` }
	}`
	ackReject = `mutation($token:String!, $digest:String!) {
		rejectDelegatedAlarmAck(customer:"acme", token:$token, digest:$digest) { ` + ackFields + ` }
	}`
)

func ackResult(t *testing.T, ctx context.Context, doc string, vars map[string]any, field string) map[string]any {
	t.Helper()
	out := serve(t, ctx, doc, vars)
	requireServed(t, out, field)
	require.NotContains(t, fmt.Sprint(out.data), "private-signed-proof")
	return out.data[field].(map[string]any)
}

func TestDelegatedAlarmAckWorkflow(t *testing.T) {
	f, proposer, reviewer := delegatedWireFixture(t)
	visible, err := f.api.AlarmsByToken(proposer, []string{"hot", "low"})
	require.NoError(t, err)
	require.Len(t, visible, 2)
	preview := ackResult(t, proposer, ackPreview, nil, "previewDelegatedAlarmAck")
	require.Equal(t, "acme", preview["customer"])
	require.Equal(t, "check acme-pump", preview["rationale"])
	targets := preview["targets"].([]any)
	require.Len(t, targets, 2)
	require.Equal(t, "hot", targets[0].(map[string]any)["alarmToken"])
	require.Equal(t, "acme-pump", targets[0].(map[string]any)["deviceToken"])
	require.NotEmpty(t, targets[0].(map[string]any)["raisedAt"])
	digest := preview["digest"].(string)
	require.NotEmpty(t, digest)
	vars := map[string]any{"id": "first", "digest": digest}
	// Keep even the principal and session identical so only the missing proposer grant can refuse it.
	claims, _ := auth.ClaimsFromContext(proposer)
	reviewOnly := *claims
	reviewOnly.Authorities = []string{string(auth.AlarmRead), string(auth.AlarmDelegatedAckReview)}
	denied := serve(t, f.withClaims(&reviewOnly), ackSubmit, vars)
	require.NotEmpty(t, denied.errs)
	require.Equal(t, "FORBIDDEN", denied.errs[0].Extensions["code"])
	require.NotEmpty(t, serve(t, proposer, ackSubmit, map[string]any{"id": "bad", "digest": digest + "x"}).errs)
	require.NotEmpty(t, serve(t, proposer, ackSubmit, map[string]any{"id": "", "digest": digest}).errs)
	var count int64
	db := f.api.RDB.DB(f.operator())
	require.NoError(t, db.Model(&model.DelegatedAlarmProposal{}).Count(&count).Error)
	require.Zero(t, count)

	first := ackResult(t, proposer, ackSubmit, vars, "submitDelegatedAlarmAck")
	require.Equal(t, "PENDING", first["status"])
	require.Equal(t, "pat", first["proposer"])
	require.Equal(t, "first", first["requestId"])
	require.Equal(t, digest, first["digest"])
	require.Equal(t, targets, first["targets"])
	require.Equal(t, false, first["targetsWithheld"])
	require.Equal(t, first, ackResult(t, proposer, ackSubmit, vars, "submitDelegatedAlarmAck"))
	require.NoError(t, db.Model(&model.DelegatedAlarmProposal{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.EqualValues(t, 2, unackedCount(t, f.operator(), f.api))
	vars["token"] = first["token"]
	require.Equal(t, first, ackResult(t, reviewer, ackReview, vars, "delegatedAlarmAckForReview"))
	// The reviewer can read this receipt, but cannot select the evidence or raw stored terms.
	for _, field := range []string{"proposerProof", "terms"} {
		query := strings.Replace(ackReview, ackFields, field, 1)
		require.NotEmpty(t, serve(t, reviewer, query, vars).errs, field)
	}
	require.NotEmpty(t, serve(t, reviewer, ackOwn, vars).errs)
	require.NotEmpty(t, serve(t, proposer, ackReview, vars).errs)
	vars["digest"] = digest + "x"
	require.NotEmpty(t, serve(t, proposer, ackSubmit, vars).errs)
	require.NotEmpty(t, serve(t, reviewer, ackReject, vars).errs)
	require.NotEmpty(t, serve(t, reviewer, ackApprove, vars).errs)
	vars["digest"] = digest
	rejected := ackResult(t, reviewer, ackReject, vars, "rejectDelegatedAlarmAck")
	require.Equal(t, "REJECTED", rejected["status"])
	require.EqualValues(t, 2, unackedCount(t, f.operator(), f.api))
	require.Equal(t, rejected, ackResult(t, proposer, ackSubmit, vars, "submitDelegatedAlarmAck"))

	vars["id"] = "second"
	second := ackResult(t, proposer, ackSubmit, vars, "submitDelegatedAlarmAck")
	require.NotEqual(t, first["token"], second["token"])
	vars["token"] = second["token"]
	approved := ackResult(t, reviewer, ackApprove, vars, "approveDelegatedAlarmAck")
	require.Equal(t, "APPROVED", approved["status"])
	require.Equal(t, approved, ackResult(t, proposer, ackOwn, vars, "delegatedAlarmAckReceipt"))
	require.EqualValues(t, 0, unackedCount(t, f.operator(), f.api))
}

func TestDelegatedAlarmAckTransfer(t *testing.T) {
	f, proposer, reviewer := delegatedWireFixture(t)
	preview := ackResult(t, proposer, ackPreview, nil, "previewDelegatedAlarmAck")
	vars := map[string]any{"id": "acme-pump", "digest": preview["digest"]}
	// Transfer after the insert commits but before submit reads back the receipt.
	// Query fields resolve concurrently, so the grant counter is atomic.
	var grants atomic.Int32
	f.api.DelegatedAlarmAuthority.(*delegatedWireAuthority).beforeGrant = func() error {
		if grants.Add(1) != 2 {
			return nil
		}
		_, err := f.api.RemoveEntityRelationship(f.operator(), "acme-pump-to-acme")
		if err != nil {
			return err
		}
		_, err = f.api.CreateEntityRelationship(f.operator(), &model.EntityRelationshipCreateRequest{
			Token: "transfer", SourceType: "device", Source: "acme-pump", TargetType: "customer",
			Target: "globex", RelationshipType: model.AssignmentRelationshipType,
		})
		return err
	}
	receipt := ackResult(t, proposer, ackSubmit, vars, "submitDelegatedAlarmAck")
	require.Equal(t, true, receipt["targetsWithheld"])
	require.Equal(t, preview["targets"].([]any)[1:], receipt["targets"])
	// A lost response must be recoverable after the transfer, with the same redactions.
	require.Equal(t, receipt, ackResult(t, proposer, ackSubmit, vars, "submitDelegatedAlarmAck"))
	for _, changed := range []string{
		strings.Replace(ackSubmit, "check acme-pump", "different rationale", 1),
		strings.Replace(ackSubmit, `"low"`, `"other"`, 1),
		strings.Replace(ackSubmit, `"low","hot","hot"`, `"low"`, 1),
	} {
		require.NotEmpty(t, serve(t, proposer, changed, vars).errs, "the original digest cannot stand in for the original input")
	}
	for _, key := range []string{"digest", "requestId", "rationale"} {
		require.Contains(t, receipt, key)
		require.Nil(t, receipt[key])
	}
	vars["token"] = receipt["token"]
	own := serve(t, proposer, ackOwn, vars)
	requireServed(t, own, "own receipts after transfer")
	require.Equal(t, receipt, own.data["delegatedAlarmAckReceipt"])
	page := own.data["delegatedAlarmAckReceipts"].(map[string]any)
	require.Equal(t, []any{receipt}, page["results"])
	require.EqualValues(t, 1, page["pagination"].(map[string]any)["totalRecords"])
	require.NotEmpty(t, serve(t, reviewer, ackReview, vars).errs)
	require.NotEmpty(t, serve(t, reviewer, ackApprove, vars).errs)
	require.EqualValues(t, 2, unackedCount(t, f.operator(), f.api))
}
