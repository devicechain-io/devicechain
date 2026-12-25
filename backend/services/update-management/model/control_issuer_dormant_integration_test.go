// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claims_dormant

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

func TestClaimsV20OTADormantPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	api := e.replica()
	db := api.RDB.DB(e.ctx())
	counter := rdbtest.NewStatementCounter("control_issuer")
	api.RDB.Database.Logger = counter
	s := api.issuers()
	require.NoError(t, s.register(t.Context(), issuerBoot{"off", "off"}, ""))
	_, err := s.close(e.ctx(), issuerProof(e.tenant), []issuerBoot{firstIssuer})
	require.Error(t, err)
	all, _ := counter.Counts()
	require.Zero(t, all)
	_, err = api.AssignArtifact(e.ctx(), "dev-0", "fw-2")
	require.NoError(t, err)
	all, marked := counter.Counts()
	require.Positive(t, all)
	require.Zero(t, marked)
	var n int64
	require.NoError(t, db.Model(&issuerRegistration{}).Where("boot_id=?", "off").Count(&n).Error)
	require.Zero(t, n)
}
