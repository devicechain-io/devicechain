// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestTheRdbSpecCarriesItsModeAndManifestToTheManager: a verify-only area that lost its mode
// on the way to the manager would migrate itself as its runtime role, and one that lost its
// manifest would refuse to start for a reason that names the wrong cause. The manager the
// walk keeps is read for both, and the start is refused before any connection (an unsupported
// datastore type), so nothing here needs a database.
func TestTheRdbSpecCarriesItsModeAndManifestToTheManager(t *testing.T) {
	manifest := []rdb.Grant{{Table: "t", Privs: []rdb.Priv{rdb.PrivSelect}}}
	svc := New(testMicroservice(t), Spec{Rdb: &RdbSpec{
		Instance:      mscfg.DatastoreConfiguration{Type: "unsupported"},
		Mode:          rdb.ModeVerifyOnly,
		RuntimeGrants: manifest,
	}})
	require.Error(t, svc.Initialize(context.Background()))
	require.NotNil(t, svc.Rdb)
	require.Equal(t, rdb.ModeVerifyOnly, svc.Rdb.Mode)
	require.Equal(t, manifest, svc.Rdb.RuntimeGrants)

	// The default stays owner: every existing area's spec says nothing and must not change.
	svc = New(testMicroservice(t), Spec{Rdb: &RdbSpec{Instance: mscfg.DatastoreConfiguration{Type: "unsupported"}}})
	require.Error(t, svc.Initialize(context.Background()))
	require.Equal(t, rdb.ModeOwner, svc.Rdb.Mode)
}

func TestRunMigrateRefusesAServiceWithNoDatabaseAndAnEmptyManifest(t *testing.T) {
	ms := testMicroservice(t)
	require.ErrorContains(t, RunMigrate(context.Background(), ms, nil), "declares no relational database")
	err := RunMigrate(context.Background(), ms, &RdbSpec{Mode: rdb.ModeVerifyOnly,
		Instance: mscfg.DatastoreConfiguration{Type: "postgres"}})
	require.ErrorContains(t, err, "must declare its runtime grants")
}
