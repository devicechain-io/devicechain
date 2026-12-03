// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestAttributeJournalCapturesCoverageBeforeLaterHold(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })

	setSharedClimate(t, api, ctx, "d-humid", "arid")
	_, err = api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	require.NoError(t, api.FlushControlObservations(ctx))
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, api.ControlJournal.Close(closeCtx))

	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, control.OutcomeAdmitted, rows[0].Decision.Result)
	require.NotNil(t, rows[0].Decision.Generation)
	require.Zero(t, *rows[0].Decision.Generation)
	require.Empty(t, rows[0].Decision.ClaimToken)
	require.Contains(t, rows[0].EffectID, "attribute/")
}

func TestAttributeObserverReportsUpstreamDropWithUnavailableJournal(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	registry := prometheus.NewRegistry()
	ms := &core.Microservice{FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(registry)
	// The fixture has no journal table, and the upstream worker is parked.
	api.ControlJournal = controljournal.New(ms, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	api.controlObserver().queue = make(chan controlObservedEffect, 1)
	stamp := control.Stamp{Class: control.ClassManual, Writer: "principal:tester"}
	api.observeControlEffect(ctx, ControlPathSet, 1, []string{"setpoint"}, stamp)
	api.observeControlEffect(ctx, ControlPathSet, 1, []string{"setpoint"}, stamp)

	families, err := registry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if !strings.HasSuffix(family.GetName(), "control_admission_audit_dropped_total") {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "reason" && label.GetValue() == "queue_full" {
					require.Equal(t, float64(1), metric.GetCounter().GetValue())
					return
				}
			}
		}
	}
	t.Fatal("missing upstream audit drop counter")
}
