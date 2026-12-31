// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

// The doors of a bulk-change proposal: an agent may only ask, and a person decides only with both
// authorities the change itself needs.
func TestBulkProposalDoors(t *testing.T) {
	ctx, api := proposalCtx(t)
	api.DeviceSecretKey = dmtest.DeviceSecretKey()
	r := &SchemaResolver{}
	value, kind := "north", "STRING"
	input := struct{ Input AgentBulkChangeProposalInput }{AgentBulkChangeProposalInput{Name: "Move site", Kind: model.FleetKindConfigSet,
		ConfigSet: &FleetConfigSetInput{Key: "site", Value: &value, ValueType: &kind}, DeviceTokens: []string{"nope"}, RequestId: "b1"}}
	agentClaims := agentToken()
	agentClaims.Authorities = []string{string(auth.DeviceRead), string(auth.BulkChangePropose)}
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.FleetOperation{},
		&model.FleetOperationContract{}, &model.EntityAttribute{}, &model.AttributeGeneration{}, &model.FacetKey{}))
	agent := auth.WithClaims(ctx, agentClaims)

	person := personToken()
	person.Authorities = []string{string(auth.DeviceRead), string(auth.DeviceWrite), string(auth.FleetOperate)}
	_, err := r.ProposeBulkChange(auth.WithClaims(ctx, person), input)
	require.True(t, actiongate.IsCode(err, actiongate.CodeAgentOnly), "got %v", err)
	_, err = r.ProposeBulkChange(auth.WithClaims(ctx, agentToken()), input)
	require.ErrorIs(t, err, auth.ErrForbidden, "alarm:propose does not ask for a bulk change")
	_, err = r.StartBulkChange(agent, struct{ Token, ContractDigest string }{"x", "y"})
	require.Error(t, err)
	_, err = r.CreateBulkChange(agent, struct {
		Request FleetOperationCreateRequestInput
	}{})
	require.Error(t, err)

	out, err := r.ProposeBulkChange(agent, input)
	require.NoError(t, err)
	require.Equal(t, model.ProposalStatusRefused, out.Status())
	require.EqualValues(t, 1, out.Plan().RefusedCount())
	token := out.Proposal().Token()
	require.NoError(t, api.RDB.DB(ctx).Model(&model.AgentProposal{}).Where("token = ?", token).
		Updates(map[string]any{"state": "PROPOSED", "expires_at": out.Proposal().M.CreatedAt.AddDate(1, 0, 0)}).Error)

	change, err := out.Proposal().BulkChange()
	require.NoError(t, err)
	require.Equal(t, "Move site", change.Name())
	require.JSONEq(t, `{"key":"site","unset":false,"value":"north","valueType":"STRING"}`, change.Change())

	args := struct {
		Token, Digest string
		ApprovalsSeen *int32
		RequiredSeen  *int32
		ValuesSeen    *string
	}{token, *out.Digest(agent), nil, nil, nil}
	for _, one := range []auth.Authority{auth.AlarmWrite, auth.FleetOperate, auth.DeviceWrite} {
		person.Authorities = []string{string(one)}
		_, err = r.ApproveAgentProposal(auth.WithClaims(ctx, person), args)
		require.ErrorIs(t, err, auth.ErrForbidden, one)
	}
	_, err = r.ApproveAgentProposal(agent, args)
	require.True(t, actiongate.IsCode(err, actiongate.CodeApproverIsAgent), "got %v", err)

	list := struct {
		Criteria struct {
			PageNumber int32
			PageSize   int32
			State      *string
			Kind       *string
		}
	}{}
	list.Criteria.PageNumber, list.Criteria.PageSize = 1, 10
	for authority, want := range map[auth.Authority]int{auth.AlarmRead: 0, auth.DeviceRead: 1} {
		person.Authorities = []string{string(authority)}
		found, err := r.AgentProposals(auth.WithClaims(ctx, person), list)
		require.NoError(t, err)
		require.Len(t, found.Results(), want, "%s sees only its own kinds", authority)
	}
}

type refusingDecider struct{ approvingDecider }

func (refusingDecider) Actuation(context.Context, actiongate.ActuationRequest) (actiongate.ActuationDecision, error) {
	return actiongate.ActuationDecision{Verdict: actiongate.VerdictRefuse, Reasons: []string{"TOOL_NOT_ENABLED"}}, nil
}

// 🔴 A client granted act:bulk-changes alone reads nothing through its proposal: not what a device
// holds, and nothing about the devices at all when the tenant's policy refuses it.
func TestAProposalOnlyAgentReadsNothingThroughItsProposal(t *testing.T) {
	ctx, api := proposalCtx(t)
	api.DeviceSecretKey = dmtest.DeviceSecretKey()
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.FleetOperation{},
		&model.FleetOperationContract{}, &model.EntityAttribute{}, &model.AttributeGeneration{}, &model.FacetKey{}))
	device := &model.Device{}
	device.Token = "d1"
	require.NoError(t, api.RDB.DB(ctx).Create(device).Error)
	r := &SchemaResolver{}
	value, kind := "north", "STRING"
	input := struct{ Input AgentBulkChangeProposalInput }{AgentBulkChangeProposalInput{Name: "Move site", Kind: model.FleetKindConfigSet,
		ConfigSet: &FleetConfigSetInput{Key: "site", Value: &value, ValueType: &kind}, DeviceTokens: []string{"d1"}, RequestId: "b1"}}
	claims := agentToken()
	claims.Authorities = []string{string(auth.BulkChangePropose)}
	agent := auth.WithClaims(ctx, claims)

	t.Run("AssistantBulkChange", func(t *testing.T) {
		assistant := *claims
		assistant.ClientId = auth.ConsoleAssistantClientID
		for _, dryRun := range []bool{true, false} {
			args := input
			args.Input.DryRun = &dryRun
			out, err := r.ProposeBulkChange(auth.WithClaims(ctx, &assistant), args)
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.True(t, actiongate.IsCode(err, actiongate.ReasonProposerNotInStanding))
			require.Nil(t, out)
		}
	})

	out, err := r.ProposeBulkChange(agent, input)
	require.NoError(t, err)
	require.Equal(t, model.ProposalStatusPending, out.Status())
	change, err := out.Proposal().BulkChange()
	require.NoError(t, err)
	_, err = change.CurrentValues(agent)
	require.ErrorIs(t, err, auth.ErrForbidden)
	// Every digest moves when a held value does, so it would tell the agent when one changed.
	require.Nil(t, out.Digest(agent))
	require.Empty(t, out.Proposal().Digest(agent))
	payload, err := out.Proposal().Payload(agent)
	require.NoError(t, err)
	require.NotContains(t, payload, "valuesDigest")
	claims.Authorities = append(claims.Authorities, string(auth.DeviceRead))
	require.Equal(t, out.Proposal().Digest(agent), *out.Digest(agent), "control: device:read is what it takes")
	require.NotEmpty(t, *out.Digest(agent))
	payload, err = out.Proposal().Payload(agent)
	require.NoError(t, err)
	require.Contains(t, payload, "valuesDigest")
	held, err := change.CurrentValues(agent)
	require.NoError(t, err, "control: device:read is what reading them takes")
	require.Len(t, held.Values(), 1)

	api.AgentDecider = refusingDecider{}
	for _, devices := range [][]string{{"d1"}, {"nope"}} {
		input.Input.DeviceTokens, input.Input.RequestId = devices, "b2"+devices[0]
		out, err = r.ProposeBulkChange(agent, input)
		require.NoError(t, err)
		require.Equal(t, []string{"TOOL_NOT_ENABLED"}, out.Reasons(), "the refusal says nothing about %v", devices)
		require.Nil(t, out.Plan())
		require.Equal(t, string(actiongate.StateRefused), out.Proposal().State())
	}
}
