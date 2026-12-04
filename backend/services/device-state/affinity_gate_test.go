// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-device-state/affinity"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func envMap(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func instanceDoc() mscfg.DatastoreConfiguration {
	return mscfg.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
		"hostname": "dc-postgresql", "Username": "acme", "password": "the-instance-one"}}
}

// An `on` pod's gate takes the legacy role from the instance document — whatever the key's case —
// and serves as the area's own login, on a COPY: the document the rest of the process reads still
// carries the instance login.
func TestAffinityGateResolvesBothLogins(t *testing.T) {
	doc := instanceDoc()
	gate, err := newAffinityGate("acme", doc,
		envMap(map[string]string{mscfg.EnvRdbUser: "acme_device-state", mscfg.EnvRdbPassword: "its-own"}))
	require.NoError(t, err)
	require.Equal(t, "acme", gate.legacy)
	require.Equal(t, "acme_device-state", gate.runtime.Configuration["username"])
	require.Equal(t, "its-own", gate.runtime.Configuration["password"])
	require.Equal(t, "acme", doc.Configuration["Username"], "the instance document is not rewritten")
	require.Equal(t, "the-instance-one", doc.Configuration["password"])

	spec := gate.rdbSpec(&service.RdbSpec{Instance: doc})
	require.Equal(t, rdb.ModeVerifyOnly, spec.Mode)
	require.Equal(t, affinity.RuntimeGrants, spec.RuntimeGrants)
	require.Equal(t, "acme_device-state", spec.Instance.Configuration["username"])
	require.NoError(t, rdb.ValidateManifest(affinity.Schema, affinity.RuntimeGrants))
}

// No login of its own, someone else's, or no legacy role to prove excluded: refused before any
// manager is built.
func TestAffinityGateRefusesWithoutItsLogins(t *testing.T) {
	for name, tc := range map[string]struct {
		doc mscfg.DatastoreConfiguration
		env map[string]string
	}{
		"no runtime login":    {instanceDoc(), nil},
		"another area's":      {instanceDoc(), map[string]string{mscfg.EnvRdbUser: "acme_automation", mscfg.EnvRdbPassword: "x"}},
		"another instance's":  {instanceDoc(), map[string]string{mscfg.EnvRdbUser: "other_device-state", mscfg.EnvRdbPassword: "x"}},
		"no instance login":   {mscfg.DatastoreConfiguration{Configuration: map[string]interface{}{}}, map[string]string{mscfg.EnvRdbUser: "acme_device-state", mscfg.EnvRdbPassword: "x"}},
		"non-string username": {mscfg.DatastoreConfiguration{Configuration: map[string]interface{}{"username": 7}}, map[string]string{mscfg.EnvRdbUser: "acme_device-state", mscfg.EnvRdbPassword: "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newAffinityGate("acme", tc.doc, envMap(tc.env))
			require.ErrorContains(t, err, "projection.deviceAffinity=on refused")
		})
	}
}

// The gate verifies nothing it has no database for: a gate whose manager never initialized refuses.
func TestAffinityGateWithoutADatabaseRefuses(t *testing.T) {
	gate := &affinityGate{instance: "acme", legacy: "acme"}
	require.ErrorContains(t, gate.components(nil), "relational store is not initialized")
}

// An `off` pod refused by the database on an affinity instance is told why — for exactly the two
// codes the instance login meets there, through any wrapping — and nothing else is touched.
func TestExplainOffRefusal(t *testing.T) {
	for _, code := range []string{"42501", "42P06"} {
		err := explainOffRefusal(fmt.Errorf("core: postgres not reachable after 30 attempts: %w", &pgconn.PgError{Code: code}))
		require.ErrorContains(t, err, "barred from the projection", code)
		var pgErr *pgconn.PgError
		require.True(t, errors.As(err, &pgErr), "the cause stays in the chain")
	}
	for _, err := range []error{nil, errors.New("dial tcp: refused"), &pgconn.PgError{Code: "28P01"}} {
		require.Equal(t, err, explainOffRefusal(err))
	}
}
