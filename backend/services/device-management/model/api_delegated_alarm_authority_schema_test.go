// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"net/http/httptest"
	"os"
	"regexp"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/relay"
	"github.com/stretchr/testify/require"
)

type delegatedAlarmAuthorityPeer struct {
	grant delegatedAlarmPeerGrant
}

func (p *delegatedAlarmAuthorityPeer) DelegatedAlarmAckProposalAuthority(args struct{ Customer string }) *delegatedAlarmPeerGrant {
	if args.Customer != p.grant.Customer {
		return nil
	}
	return &p.grant
}

type delegatedAlarmPeerGrant struct {
	Protocol, Customer, Principal, Session, Membership, ProposerProof string
	TTLSeconds, ProposalsPerHour                                      int32
	Review                                                            *delegatedAlarmPeerReview
}

type delegatedAlarmPeerReview struct {
	Required, StepUpMaxAgeSeconds         int32
	Authorities                           []string
	SelfRule, PolicySource, PolicyVersion string
}

func TestDelegatedAlarmAuthorityExecutesAgainstUserManagementSchema(t *testing.T) {
	raw, err := os.ReadFile("../../user-management/graphql/schema.graphql")
	require.NoError(t, err)
	sdl := string(raw)
	// Mount the peer's authority field and its return types with a fixture resolver.
	field := regexp.MustCompile(`(?ms)^[ \t]*delegatedAlarmAckProposalAuthority\(.*?^[ \t]*\):[ \t]*\w+!?`).FindString(sdl)
	require.NotEmpty(t, field, "user-management authority query field")
	authoritySDL := "type Query {\n" + field + "\n}\n"
	for _, name := range []string{"DelegatedAlarmAckProposalAuthority", "DelegatedAlarmAckReviewTerms"} {
		definition := regexp.MustCompile(`(?ms)^type ` + name + ` \{.*?^\}`).FindString(sdl)
		require.NotEmpty(t, definition, name)
		authoritySDL += definition + "\n"
	}
	peer := &delegatedAlarmAuthorityPeer{grant: delegatedAlarmPeerGrant{
		Protocol: "delegated-alarm-ack/v1", Customer: "acme", Principal: "proposer@example.com",
		Session: "login", Membership: "42", ProposerProof: submissionProof,
		TTLSeconds: 3600, ProposalsPerHour: 10,
		Review: &delegatedAlarmPeerReview{
			Required: 1, Authorities: []string{"alarm:review-delegated-ack"}, StepUpMaxAgeSeconds: 900,
			SelfRule: "NEVER", PolicySource: "customer-delegated-alarm-ack", PolicyVersion: "1",
		},
	}}
	schema, err := graphql.ParseSchema(authoritySDL, peer, graphql.UseFieldResolvers())
	require.NoError(t, err)
	server := httptest.NewServer(&relay.Handler{Schema: schema})
	defer server.Close()

	r := newDelegatedAlarmRig(t)
	r.api.DelegatedAlarmAuthority = NewCallerDelegatedAlarmAuthority(server.URL + "/graphql")
	r.ctx = auth.WithBearer(r.ctx, "proposer's-console-bearer")
	preview, err := r.api.PreviewDelegatedAlarmACK(r.ctx, r.req)
	require.NoError(t, err, "the peer must return the session selected by the client")
	require.Equal(t, "42", preview.Terms.Membership)
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "schema-authority", preview.Digest)
	require.NoError(t, err)
	require.Equal(t, preview.Digest, row.Digest)
}
