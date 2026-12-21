// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func cleanShadowLook(look cj.ShadowLook) cj.ShadowCensusObservation {
	e := cj.ShadowCensusObservation{
		ShadowLook: look, NodeUID: "node-uid", NodeReady: true, PodState: "UID_ABSENT",
		Replicas: 3, BrokerPods: map[string]string{},
		Broker: cj.ShadowBrokerObservation{BootID: look.BootID, LookID: look.LookID, Servers: map[string]cj.ShadowServerObservation{}},
	}
	for i := range 3 {
		name := fmt.Sprintf("dc-nats-%d", i)
		e.BrokerPods[name] = "pod-" + name
		e.Broker.Servers[name] = cj.ShadowServerObservation{ID: "server-" + name, Connections: 2, Absent: true}
	}
	return e
}

func reviewFixture(t *testing.T) (shadowReview, string, *time.Time) {
	t.Helper()
	api := newCampaignTestApi(t)
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&shadowBoot{}, &shadowObservation{}))
	b := registerTestBoot(t, api, "old", "v2")
	now := time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC)
	return shadowReview{db, func() time.Time { return now }}, b.BootID, &now
}

func reviewRecord(t *testing.T, db *gorm.DB, id string, remaining int64) shadowObservation {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&shadowBoot{}).Where("boot_id = ?", id).Count(&n).Error)
	require.Equal(t, remaining, n)
	var r shadowObservation
	require.NoError(t, db.Where("boot_id = ?", id).Take(&r).Error)
	return r
}

func firstReview(t *testing.T, s shadowReview, id string) cj.ShadowLook {
	t.Helper()
	look, err := s.begin(t.Context(), id)
	require.NoError(t, err)
	require.ErrorContains(t, s.finish(t.Context(), look, cleanShadowLook(look)), "first observation")
	require.Equal(t, "WAITING", reviewRecord(t, s.db, id, 1).State)
	return look
}

func TestShadowObservationBlockers(t *testing.T) {
	type evidence = cj.ShadowCensusObservation
	for name, plant := range map[string]func(*evidence){
		"permission denied": func(e *evidence) { *e = evidence{} },
		"wrong UID":         func(e *evidence) { e.PodUID = "peer" },
		"wrong node":        func(e *evidence) { e.NodeName = "peer" },
		"unreachable":       func(e *evidence) { e.NodeUID = "" },
		"not ready":         func(e *evidence) { e.NodeReady = false },
		"unknown pod":       func(e *evidence) { e.PodState = "" },
		"live":              func(e *evidence) { e.PodState = "RUNNING" },
		"still live key": func(e *evidence) {
			e.PodState, e.Restarts, e.ContainerID, e.LiveKeyID = "RESTARTED", 1, "container", e.BootID
		},
		"unknown key":         func(e *evidence) { e.PodState, e.Restarts, e.ContainerID = "RESTARTED", 1, "container" },
		"unknown container":   func(e *evidence) { e.PodState, e.Restarts, e.LiveKeyID = "RESTARTED", 1, "next" },
		"no restart":          func(e *evidence) { e.PodState, e.ContainerID, e.LiveKeyID = "RESTARTED", "container", "next" },
		"missing termination": func(e *evidence) { e.PodState = "POD_TERMINATED" },
		"no expected count":   func(e *evidence) { e.Replicas = 0; e.BrokerPods = nil; e.Broker.Servers = nil },
		"missing broker pod":  func(e *evidence) { delete(e.BrokerPods, "dc-nats-2") },
		"partition":           func(e *evidence) { delete(e.Broker.Servers, "dc-nats-2") },
		"extra":               func(e *evidence) { e.Broker.Servers["extra"] = e.Broker.Servers["dc-nats-0"] },
		"duplicate ID":        func(e *evidence) { e.Broker.Servers["dc-nats-1"] = e.Broker.Servers["dc-nats-0"] },
		"duplicate pod":       func(e *evidence) { e.BrokerPods["dc-nats-1"] = e.BrokerPods["dc-nats-0"] },
		"wrong boot":          func(e *evidence) { e.Broker.BootID += "extra" },
		"old listing":         func(e *evidence) { e.Broker.LookID = "old" },
		"reconnected": func(e *evidence) {
			a := e.Broker.Servers["dc-nats-2"]
			a.Absent = false
			e.Broker.Servers["dc-nats-2"] = a
		},
		"server replaced": func(e *evidence) {
			a := e.Broker.Servers["dc-nats-2"]
			a.ID = "replacement"
			e.Broker.Servers["dc-nats-2"] = a
		},
		"broker pod replaced": func(e *evidence) { e.BrokerPods["dc-nats-1"] = "new" },
		"node replaced":       func(e *evidence) { e.NodeUID = "new" },
	} {
		t.Run(name, func(t *testing.T) {
			s, id, now := reviewFixture(t)
			firstReview(t, s, id)
			*now = now.Add(time.Minute)
			second, err := s.begin(t.Context(), id)
			require.NoError(t, err)
			e := cleanShadowLook(second)
			plant(&e)
			if name != "node replaced" && name != "broker pod replaced" && name != "server replaced" {
				require.Error(t, checkShadowLook(second, e), "must also refuse as a first observation")
			}
			require.Error(t, s.finish(t.Context(), second, e))
			r := reviewRecord(t, s.db, id, 1)
			require.Empty(t, r.FirstLook)
			require.Nil(t, r.FirstAt)
			require.Nil(t, r.ObservedAt)
			require.Equal(t, "RETRY", r.State)
			firstReview(t, s, id) // a later clean answer cannot bridge the gap
		})
	}
}

func TestShadowObservationAfterCrash(t *testing.T) {
	ctx := t.Context()
	s, id, now := reviewFixture(t)
	first := firstReview(t, s, id)
	firstAt := *now
	// The new replica knows only the database and the requested boot.
	s = shadowReview{s.db.Session(&gorm.Session{NewDB: true}), s.fixtureClock}
	*now = now.Add(time.Minute - time.Microsecond)
	early, err := s.begin(ctx, id)
	require.NoError(t, err)
	*now = now.Add(time.Second)
	require.ErrorContains(t, s.finish(ctx, early, cleanShadowLook(early)), "at or after")
	require.Equal(t, firstAt, *reviewRecord(t, s.db, id, 1).FirstAt)
	second, err := s.begin(ctx, id)
	require.NoError(t, err)
	require.Error(t, s.finish(ctx, first, cleanShadowLook(first)))
	e := cleanShadowLook(second)
	a := e.Broker.Servers["dc-nats-1"]
	a.Connections++
	e.Broker.Servers["dc-nats-1"] = a
	require.NoError(t, s.finish(ctx, second, e))
	r := reviewRecord(t, s.db, id, 0)
	require.Equal(t, "OBSERVED", r.State)
	require.Equal(t, firstAt, *r.FirstAt)
	require.Equal(t, *now, *r.ObservedAt)
	for raw, want := range map[string]cj.ShadowCensusObservation{r.FirstLook: cleanShadowLook(first), r.SecondLook: e} {
		var got cj.ShadowCensusObservation
		require.NoError(t, json.Unmarshal([]byte(raw), &got))
		require.Equal(t, want, got)
	}
	require.NoError(t, s.finish(ctx, second, e))
	require.Equal(t, r, reviewRecord(t, s.db, id, 0))
}

func TestShadowObservationLostLook(t *testing.T) {
	ctx := t.Context()
	s, id, now := reviewFixture(t)
	firstReview(t, s, id)
	*now = now.Add(time.Minute)
	lost, err := s.begin(ctx, id)
	require.NoError(t, err)
	_, err = s.begin(ctx, id)
	require.ErrorContains(t, err, "in progress")
	*now = now.Add(30 * time.Second)
	retry, err := s.begin(ctx, id)
	require.NoError(t, err)
	require.ErrorIs(t, s.finish(ctx, lost, cleanShadowLook(lost)), errReviewChanged)
	require.ErrorContains(t, s.finish(ctx, retry, cleanShadowLook(retry)), "first observation")
	*now = now.Add(time.Minute)
	late, err := s.begin(ctx, id)
	require.NoError(t, err)
	*now = now.Add(30 * time.Second)
	require.ErrorContains(t, s.finish(ctx, late, cleanShadowLook(late)), "expired")
	require.Nil(t, reviewRecord(t, s.db, id, 1).FirstAt)
}

func TestShadowObservationExactBoot(t *testing.T) {
	ctx := t.Context()
	s, id, now := reviewFixture(t)
	firstReview(t, s, id)
	*now = now.Add(time.Minute)
	look, err := s.begin(ctx, id)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&shadowBoot{}).Where("boot_id = ?", id).UpdateColumn("release", "changed").Error)
	require.ErrorIs(t, s.finish(ctx, look, cleanShadowLook(look)), errReviewChanged)
	require.Nil(t, reviewRecord(t, s.db, id, 1).ObservedAt)
	// The refusal is not final, but the first look no longer counts.
	again, err := s.begin(ctx, id)
	require.NoError(t, err)
	require.ErrorContains(t, s.finish(ctx, again, cleanShadowLook(again)), "first observation")
	require.NoError(t, deleteShadowBoot(s.db, id))
	_, err = s.begin(ctx, id)
	require.ErrorIs(t, err, errReviewGone)
	require.ErrorIs(t, s.finish(ctx, again, cleanShadowLook(again)), errReviewGone)
}

func TestShadowObservationStoredEvidence(t *testing.T) {
	ctx := t.Context()
	s, id, now := reviewFixture(t)
	first := firstReview(t, s, id)
	*now = now.Add(time.Minute)
	second, err := s.begin(ctx, id)
	require.NoError(t, err)
	corrupt := cleanShadowLook(first)
	corrupt.NodeReady = false
	raw, err := json.Marshal(corrupt)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&shadowObservation{}).Where("boot_id = ?", id).UpdateColumn("first_look", string(raw)).Error)
	require.ErrorContains(t, s.finish(ctx, second, cleanShadowLook(second)), "stored observation")
	require.Nil(t, reviewRecord(t, s.db, id, 1).FirstAt)
}

func TestShadowObservationRestart(t *testing.T) {
	ctx := t.Context()
	s, id, now := reviewFixture(t)
	var b shadowBoot
	require.NoError(t, s.db.Take(&b).Error)
	other := b
	other.BootID, other.ProcessKeyID, other.PodUID = "peer", "peer", "different"
	require.NoError(t, s.db.Create(&other).Error)
	wrong, err := s.begin(ctx, id)
	require.NoError(t, err)
	mismatch := cleanShadowLook(wrong)
	mismatch.PodState, mismatch.Restarts, mismatch.ContainerID, mismatch.LiveKeyID = "RESTARTED", 1, "current", "peer"
	require.ErrorContains(t, s.finish(ctx, wrong, mismatch), "no matching registration")
	require.Nil(t, reviewRecord(t, s.db, id, 1).FirstAt)
	b.BootID, b.ProcessKeyID = "next", "next"
	require.NoError(t, s.db.Create(&b).Error)
	for i := range 2 {
		look, err := s.begin(ctx, id)
		require.NoError(t, err)
		e := cleanShadowLook(look)
		e.PodState, e.Restarts, e.ContainerID, e.LiveKeyID = "RESTARTED", 1, "current", "next"
		err = s.finish(ctx, look, e)
		if i == 0 {
			require.ErrorContains(t, err, "first observation")
		} else {
			require.NoError(t, err)
		}
		*now = now.Add(time.Minute)
	}
	require.Equal(t, "OBSERVED", reviewRecord(t, s.db, id, 0).State)
	require.NoError(t, s.db.Where("boot_id = ?", "next").Take(&shadowBoot{}).Error)
}

// The evidence must still be fresh when the row goes, not only when it was checked.
func TestShadowObservationStallBeforeDeletion(t *testing.T) {
	ctx := t.Context()
	s, id, now := reviewFixture(t)
	firstReview(t, s, id)
	*now = now.Add(time.Minute)
	look, err := s.begin(ctx, id)
	require.NoError(t, err)
	*now = now.Add(29 * time.Second)
	stallBefore := func(read int) shadowReview { // 1 lock, 2 after the checks, 3 the delete
		reads := 0
		return shadowReview{s.db, func() time.Time {
			if reads++; reads >= read {
				return now.Add(20 * time.Second)
			}
			return *now
		}}
	}
	require.ErrorIs(t, stallBefore(3).finish(ctx, look, cleanShadowLook(look)), errReviewChanged)
	require.Equal(t, "CHECKING", reviewRecord(t, s.db, id, 1).State)
	require.ErrorContains(t, stallBefore(2).finish(ctx, look, cleanShadowLook(look)), "expired")
	require.Nil(t, reviewRecord(t, s.db, id, 1).FirstAt)
	firstReview(t, s, id)
	// The wait starts when the first look is complete, so a stall moves it.
	again, err := s.begin(ctx, id)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&shadowObservation{}).Where("boot_id = ?", id).Updates(map[string]any{"first_at": nil, "first_look": ""}).Error)
	require.ErrorContains(t, stallBefore(2).finish(ctx, again, cleanShadowLook(again)), "first observation")
	require.Equal(t, now.Add(20*time.Second), *reviewRecord(t, s.db, id, 1).FirstAt)
}

func TestShadowObservationDropsAbandonedReviews(t *testing.T) {
	ctx := t.Context()
	s, id, now := reviewFixture(t)
	var b shadowBoot
	require.NoError(t, s.db.Take(&b).Error)
	for _, name := range []string{"left", "waiting", "next"} {
		b.BootID, b.ProcessKeyID = name, name
		require.NoError(t, s.db.Create(&b).Error)
	}
	for range 2 { // clear one, so that its audit must survive
		look, err := s.begin(ctx, id)
		require.NoError(t, err)
		_ = s.finish(ctx, look, cleanShadowLook(look))
		*now = now.Add(time.Minute)
	}
	firstReview(t, s, "left")
	firstReview(t, s, "waiting")
	require.NoError(t, deleteShadowBoot(s.db, "left"))
	_, err := s.begin(ctx, "next")
	require.NoError(t, err)
	var left []shadowObservation
	require.NoError(t, s.db.Order("boot_id").Find(&left).Error)
	states := map[string]string{}
	for _, r := range left {
		states[r.BootID] = r.State
	}
	require.Equal(t, map[string]string{id: "OBSERVED", "waiting": "WAITING", "next": "CHECKING"}, states)
}
