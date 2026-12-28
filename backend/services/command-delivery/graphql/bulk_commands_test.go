// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

// The handoff sends commands in a person's name, so nobody but the bound peer may reach it.
func TestOnlyTheBoundPeerReachesBulkCommands(t *testing.T) {
	peer := func() *auth.Claims {
		c := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.CommandFleetHandoff)}}
		c.Subject = auth.FleetCommandsCaller
		return c
	}
	for name, change := range map[string]func(*auth.Claims){
		"another service":     func(c *auth.Claims) { c.Subject = "device-management" },
		"the OTA peer":        func(c *auth.Claims) { c.Subject = auth.FleetOTACaller },
		"a person":            func(c *auth.Claims) { c.TokenType = auth.TokenTypeAccess },
		"a wildcard":          func(c *auth.Claims) { c.Authorities = []string{"*"} },
		"command:write":       func(c *auth.Claims) { c.Authorities = []string{string(auth.CommandWrite)} },
		"a tenant-bound mint": func(c *auth.Claims) { c.Tenant = "acme" },
	} {
		c := peer()
		change(c)
		ctx := auth.WithClaims(core.WithTenant(context.Background(), "acme"), c)
		r := &SchemaResolver{}
		_, err := r.DecideBulkCommand(ctx, struct {
			Request bulkCommandRequest
			Action  string
		}{})
		require.ErrorIs(t, err, auth.ErrForbidden, name)
		_, err = r.BulkCommandOutcomes(ctx, struct {
			Operation bulkCommandOperation
			LineIDs   []string
		}{})
		require.ErrorIs(t, err, auth.ErrForbidden, name)
	}
	_, err := (&SchemaResolver{}).bulkCommandAPI(auth.WithClaims(context.Background(), peer()))
	require.ErrorIs(t, err, auth.ErrForbidden, "no tenant")
}
