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

	// Both raise stamps still name acme until the next raise.
	seller := r.member("customer:acme")
	got, err := r.api.ReadIncidentCycle(seller, a.Token, old)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)
	evidence, err := r.api.ReadIncidentCycleEvidence(seller, a.Token, old)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, evidence)

	r.raise(t, "acme-pump", "hot", at.Add(2*time.Second))
	fresh := takeRequest(t, r.api, r.operator, a).CycleID
	require.NotEqual(t, old, fresh)

	buyer := r.member("customer:globex")
	got, err = r.api.ReadIncidentCycle(buyer, a.Token, fresh)
	require.NoError(t, err)
	require.Equal(t, fresh, got.CycleID)
	require.Nil(t, got.ClearedAt)
	got, err = r.api.ReadIncidentCycle(buyer, a.Token, old)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)
	got, err = r.api.ReadIncidentCycle(seller, a.Token, old)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)
	got, err = r.api.ReadIncidentCycle(r.operator, a.Token, old)
	require.NoError(t, err)
	require.Equal(t, at.Add(time.Second), *got.ClearedAt)
}

func TestIncidentCycleGroupScopePG(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.IncidentReplay = true
	require.NoError(t, RegisterPositionWithholding(r.api.RDB.Database))
	r.api.suppressAlarmEventKickForTest = true
	r.region(t, "acme-pump", "north")
	seedPublishedDeviceGroup(t, r.api, r.operator, "north", `attr["region"] == "north"`)
	_, err := r.api.SetEntityGroupAccessScope(r.operator, "north", true)
	require.NoError(t, err)
	r.raise(t, "acme-pump", "hot", time.Now().UTC().Truncate(time.Microsecond))
	a := r.alarm(t, "hot")
	id := takeRequest(t, r.api, r.operator, a).CycleID
	member := r.member("group:north")
	got, err := r.api.ReadIncidentCycle(member, a.Token, id)
	require.NoError(t, err)
	require.Equal(t, id, got.CycleID)

	r.region(t, "acme-pump", "south")
	got, err = r.api.ReadIncidentCycle(member, a.Token, id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)

	r.region(t, "acme-pump", "north")
	_, err = r.api.ReadIncidentCycleEvidence(member, a.Token, id)
	require.NoError(t, err)
	_, err = r.api.SetEntityGroupAccessScope(r.operator, "north", false)
	require.NoError(t, err)
	got, err = r.api.ReadIncidentCycle(member, a.Token, id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)
}
