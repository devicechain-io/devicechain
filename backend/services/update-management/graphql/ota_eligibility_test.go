// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/stretchr/testify/require"
)

func TestOTAEligibilityPeer(t *testing.T) {
	p, out := updatePlane(t, false)
	p.available("fw", []byte("image"))
	const query = `{ otaAssignmentEligibility(artifactToken:"fw"){ artifactId artifactToken digest component minimumTrust compatibleProfiles } }`
	ctx := p.ctx("acme", auth.OTAEligibilityRead)
	require.Equal(t, auth.ErrForbidden.Error(), code(p.exec(ctx, query, nil)))
	c := &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.OTAEligibilityRead)}}
	c.Subject = "other"
	ctx = auth.WithClaims(ctx, c)
	require.Equal(t, auth.ErrForbidden.Error(), code(p.exec(ctx, query, nil)))
	c.Subject = "device-management"
	for _, grant := range []auth.Authority{auth.ArtifactRead, auth.AuthorityAll} {
		c.Authorities = []string{string(grant)}
		require.Equal(t, auth.ErrForbidden.Error(), code(p.exec(ctx, query, nil)))
	}
	c.Authorities = []string{string(auth.OTAEligibilityRead)}
	require.Equal(t, model.CodeUnverifiedRefused, code(p.exec(ctx, query, nil)))
	p.api.AllowUnverified = true
	resp := p.exec(ctx, query, nil)
	require.Empty(t, resp.Errors)
	require.Contains(t, string(resp.Data), `"compatibleProfiles":["gateway"]`)
	require.Contains(t, string(resp.Data), `"minimumTrust":"UNVERIFIED"`)
	writer := p.ctx("acme", auth.ArtifactWrite)
	_, err := p.api.RetireArtifact(writer, "fw")
	require.NoError(t, err)
	require.Equal(t, model.CodeArtifactNotAvailable, code(p.exec(ctx, query, nil)))
	c.Tenant = "globex"
	require.Equal(t, model.CodeArtifactNotAvailable, code(p.exec(auth.WithClaims(p.ctx("globex"), c), query, nil)))
	require.Zero(t, out.n)
}
