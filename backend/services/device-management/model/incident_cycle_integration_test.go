// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the real overlap predicates, raise stamps and milestone triggers
// across a transfer of the same device and a re-raise of the same alarm.
func TestIncidentCycleCustomerScopePG(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.IncidentReplay = true
	require.NoError(t, RegisterPositionWithholding(r.api.RDB.Database))
	r.api.suppressAlarmEventKickForTest = true
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raise(t, "acme-pump", "hot", at)
	a := r.alarm(t, "hot")
	old := takeRequest(t, r.api, r.operator, a).CycleID
	r.resolve(t, "acme-pump", "hot", at.Add(time.Second))
	_, err := r.api.RemoveEntityRelationship(r.operator, "acme-pump-to-acme")
	require.NoError(t, err)
	r.assign(t, "acme-pump", "globex")
	r.raise(t, "acme-pump", "hot", at.Add(2*time.Second))
	fresh := takeRequest(t, r.api, r.operator, a).CycleID
	require.NotEqual(t, old, fresh)

	buyer := r.member("customer:globex")
	got, err := r.api.ReadIncidentCycle(buyer, a.Token, fresh)
	require.NoError(t, err)
	require.Equal(t, fresh, got.CycleID)
	require.Nil(t, got.ClearedAt)
	got, err = r.api.ReadIncidentCycle(buyer, a.Token, old)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)
	got, err = r.api.ReadIncidentCycle(r.member("customer:acme"), a.Token, old)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)
	got, err = r.api.ReadIncidentCycle(r.operator, a.Token, old)
	require.NoError(t, err)
	require.Equal(t, at.Add(time.Second), *got.ClearedAt)
}
