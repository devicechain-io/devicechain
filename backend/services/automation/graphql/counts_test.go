// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

const countsQuery = `{ intentConfigurationCounts(token: "t") { availability reason snapshot { memberCount } } }`

type reportedCountObserver struct {
	observation model.ConfigurationCountObservation
}

func (o reportedCountObserver) ConfigurationCounts(context.Context, string, int32, int) (*model.ConfigurationCountObservation, error) {
	return &o.observation, nil
}

func TestConfigurationCountsServesEachReportedBucket(t *testing.T) {
	s := newStore(t)
	require.NoError(t, schema.NewConfigurationCountsSchema().Migrate(s.db))
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	s.api.Now = func() time.Time { return now }
	s.published("acme", "t")
	ctx := reader("acme", auth.IntentRead, auth.DeviceRead)
	served := gqlcore.MustParseSchema(SchemaContent, s.r)
	demand := served.Exec(ctx, countsQuery, "", nil)
	require.Empty(t, demand.Errors)
	require.JSONEq(t, `{"intentConfigurationCounts":{"availability":"UNKNOWN","reason":"AWAITING_OBSERVATION","snapshot":null}}`, string(demand.Data))

	observer := reportedCountObserver{observation: model.ConfigurationCountObservation{
		ObservedAt: now,
		Group: model.ConfigurationCohort{
			MemberCount:   15,
			DesiredRecord: model.DesiredConfigurationCounts{InSync: 15},
			Reported:      model.ReportedConfigurationCounts{NeverReported: 1, Confirmed: 2, Rejected: 3, Pending: 4, Unverified: 5},
		},
		Profiles: map[string]model.ConfigurationCohort{},
	}}
	require.NoError(t, s.api.RefreshConfigurationCounts(t.Context(), observer, func(context.Context, string) bool { return true }))

	response := served.Exec(ctx, `{
		intentConfigurationCounts(token: "t") {
			availability
			snapshot { reported { neverReported confirmed rejected pending unverified } }
		}
	}`, "", nil)
	require.Empty(t, response.Errors)
	require.JSONEq(t, `{"intentConfigurationCounts":{
		"availability":"AVAILABLE",
		"snapshot":{"reported":{"neverReported":1,"confirmed":2,"rejected":3,"pending":4,"unverified":5}}
	}}`, string(response.Data))
}

func TestConfigurationCountsRequiresTenantWideDeviceAndIntentRead(t *testing.T) {
	checks := 0
	r := &SchemaResolver{Lifecycle: &Lifecycle{Strict: func(string) bool { checks++; return false }}}
	scoped := auth.WithClaims(core.WithTenant(context.Background(), "acme"), &auth.Claims{
		Tenant: "acme", TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:acme"},
		Authorities: []string{string(auth.IntentRead), string(auth.DeviceRead)},
	})
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"device read alone", reader("acme", auth.DeviceRead), auth.ErrForbidden},
		{"intent read alone", reader("acme", auth.IntentRead), auth.ErrForbidden},
		{"scoped member", scoped, auth.ErrScopeUnsupported},
		{"no tenant", reader("", auth.IntentRead, auth.DeviceRead), auth.ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := exec(t, r, tc.ctx, countsQuery)
			require.Len(t, errs, 1)
			require.ErrorIs(t, errs[0], tc.want)
		})
	}
	require.Zero(t, checks, "authorization must precede lifecycle lookup and demand")
	ctx := reader("acme", auth.IntentRead, auth.DeviceRead)
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, ctx, countsQuery)))
	require.Equal(t, 1, checks)
	r.Lifecycle = nil
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, ctx, countsQuery)))
}
