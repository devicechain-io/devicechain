// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Each look reads a newer lease renewal. The same look always reads the same one.
var (
	testRenewals     sync.Map
	testRenewalCount atomic.Int64
)

func testRenewal(look cj.ShadowLook) time.Time {
	at, _ := testRenewals.LoadOrStore(look.LookID, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Add(time.Duration(testRenewalCount.Add(1))*time.Second))
	return at.(time.Time)
}

func cleanShadowLook(look cj.ShadowLook) cj.ShadowCensusObservation {
	e := cj.ShadowCensusObservation{
		ShadowLook: look, NodeUID: "node-uid", NodeReady: true, NodeRenewedAt: testRenewal(look), PodState: "POD_TERMINATED", ContainerID: look.Registered.ContainerID, ContainerStartedAt: look.Registered.ContainerStartedAt, EndedKeyID: look.BootID,
		ContainerFinishedAt: look.Registered.ProcessStartedAt.Add(time.Second), StatefulSetUID: "set",
		Replicas: 3, BrokerPods: map[string]string{},
		Broker: cj.ShadowBrokerObservation{Direct: true, BootID: look.BootID, LookID: look.LookID, Servers: map[string]cj.ShadowServerObservation{}},
	}
	for i := range 3 {
		name := fmt.Sprintf("dc-nats-%d", i)
		e.BrokerPods[name] = "pod-" + name
		e.Broker.Servers[name] = cj.ShadowServerObservation{PodUID: "pod-" + name, ID: "server-" + name, Connections: 2, Absent: true}
	}
	return e
}

func registerReviewBoot(t *testing.T, db *gorm.DB, pod string, serverIDs ...string) shadowBoot {
	t.Helper()
	id := rand.Text()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: id, PodName: pod, PodUID: pod + "-uid"},
		NodeName: "node", Release: "v2", ProcessKeyID: id, StartedAt: at}
	pin := cj.PublisherIdentity{NodeUID: "node-uid", ContainerID: "old", ContainerStartedAt: at, ProcessStartedAt: at}
	look := cj.ShadowLook{ShadowBoot: b.ShadowBoot, Registered: pin, LookID: rand.Text()}
	e := cleanShadowLook(look)
	for i, id := range serverIDs {
		name := fmt.Sprintf("dc-nats-%d", i)
		server := e.Broker.Servers[name]
		server.ID = id
		e.Broker.Servers[name] = server
	}
	generation := cj.BrokerGeneration{StatefulSetUID: e.StatefulSetUID, Generation: 1, Revision: "rev"}
	for i := range e.Replicas {
		name := fmt.Sprintf("dc-nats-%d", i)
		generation.Ordinals = append(generation.Ordinals, cj.BrokerOrdinal{PodUID: e.BrokerPods[name], ContainerID: name, ContainerStartedAt: at})
	}
	var err error
	pin.Brokers, err = e.Broker.Pin(look, generation)
	require.NoError(t, err)
	require.NoError(t, insertShadowBoot(db, b, pin))
	return b
}

func reviewFixture(t *testing.T) (shadowReview, string, *time.Time) {
	t.Helper()
	api := newCampaignTestApi(t)
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&shadowBoot{}, &shadowObservation{}, &shadowPublisher{}, &shadowBrokers{}))
	b := registerReviewBoot(t, db, "old")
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
		"unknown key":                    func(e *evidence) { e.PodState, e.Restarts, e.ContainerID = "RESTARTED", 1, "container" },
		"unknown container":              func(e *evidence) { e.PodState, e.Restarts, e.LiveKeyID = "RESTARTED", 1, "next" },
		"no restart":                     func(e *evidence) { e.PodState, e.ContainerID, e.LiveKeyID = "RESTARTED", "container", "next" },
		"force deleted":                  func(e *evidence) { e.PodState = "UID_ABSENT"; e.ContainerID = ""; e.ContainerStartedAt = time.Time{} },
		"other termination":              func(e *evidence) { e.ContainerID = "peer" },
		"no process key in the end":      func(e *evidence) { e.EndedKeyID = "" },
		"end of another process":         func(e *evidence) { e.EndedKeyID = "peer" },
		"no lease":                       func(e *evidence) { e.NodeRenewedAt = time.Time{} },
		"no end":                         func(e *evidence) { e.ContainerFinishedAt = time.Time{} },
		"end of the container before":    func(e *evidence) { e.ContainerFinishedAt = e.Registered.ProcessStartedAt.Add(-time.Second) },
		"end in the second of the start": func(e *evidence) { e.ContainerFinishedAt = e.Registered.ProcessStartedAt },
		"other start":                    func(e *evidence) { e.ContainerStartedAt = e.ContainerStartedAt.Add(time.Second) },
		"unmarked":                       func(e *evidence) { e.Broker.Direct = false },
		"missing set":                    func(e *evidence) { e.StatefulSetUID = "" },
		"other ordinal uid": func(e *evidence) {
			a := e.Broker.Servers["dc-nats-1"]
			a.PodUID = "other"
			e.Broker.Servers["dc-nats-1"] = a
		},
		"missing termination": func(e *evidence) { e.ContainerID = "" },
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
		"set replaced":        func(e *evidence) { e.StatefulSetUID = "replacement" },
		"broker replaced with matching response": func(e *evidence) {
			e.BrokerPods["dc-nats-1"] = "new"
			a := e.Broker.Servers["dc-nats-1"]
			a.PodUID = "new"
			e.Broker.Servers["dc-nats-1"] = a
		},
		"node replaced": func(e *evidence) { e.NodeUID = "new" },
	} {
		t.Run(name, func(t *testing.T) {
			s, id, now := reviewFixture(t)
			firstReview(t, s, id)
			*now = now.Add(time.Minute)
			second, err := s.begin(t.Context(), id)
			require.NoError(t, err)
			e := cleanShadowLook(second)
			plant(&e)
			if e.PodState == "RESTARTED" {
				e.ContainerStartedAt = e.ContainerStartedAt.Add(time.Minute)
				if name == "unknown container" {
					e.ContainerID = ""
				}
			}
			lookErr := checkShadowLook(second, e)
			require.Error(t, lookErr, "must also refuse as a first observation")
			require.Error(t, s.finish(t.Context(), second, e))
			r := reviewRecord(t, s.db, id, 1)
			require.Empty(t, r.FirstLook)
			require.Nil(t, r.FirstAt)
			require.Nil(t, r.ObservedAt)
			if lookErr == errReviewBrokers {
				require.Equal(t, shadowBrokerChanged, r.State)
				_, err := s.begin(t.Context(), id)
				require.ErrorIs(t, err, errReviewBrokers)
				return
			}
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
	mismatch.ContainerStartedAt = mismatch.ContainerStartedAt.Add(time.Minute)
	mismatch.PodState, mismatch.Restarts, mismatch.ContainerID, mismatch.LiveKeyID = "RESTARTED", 1, "current", "peer"
	require.ErrorContains(t, s.finish(ctx, wrong, mismatch), "no matching registration")
	require.Nil(t, reviewRecord(t, s.db, id, 1).FirstAt)
	b.BootID, b.ProcessKeyID = "next", "next"
	require.NoError(t, s.db.Create(&b).Error)
	require.NoError(t, s.db.Create(&shadowPublisher{"next", b.PodUID, cj.PublisherIdentity{NodeUID: "node-uid", ContainerID: "current", ContainerStartedAt: mismatch.ContainerStartedAt, ProcessStartedAt: mismatch.ContainerStartedAt}}).Error)
	for i := range 2 {
		look, err := s.begin(ctx, id)
		require.NoError(t, err)
		e := cleanShadowLook(look)
		e.ContainerStartedAt = mismatch.ContainerStartedAt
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
	leftBoot := registerReviewBoot(t, s.db, "left").BootID
	waiting := registerReviewBoot(t, s.db, "waiting").BootID
	next := registerReviewBoot(t, s.db, "next").BootID
	for range 2 { // clear one, so that its audit must survive
		look, err := s.begin(ctx, id)
		require.NoError(t, err)
		_ = s.finish(ctx, look, cleanShadowLook(look))
		*now = now.Add(time.Minute)
	}
	firstReview(t, s, leftBoot)
	firstReview(t, s, waiting)
	require.NoError(t, deleteShadowBoot(s.db, leftBoot))
	_, err := s.begin(ctx, next)
	require.NoError(t, err)
	var left []shadowObservation
	require.NoError(t, s.db.Order("boot_id").Find(&left).Error)
	states := map[string]string{}
	for _, r := range left {
		states[r.BootID] = r.State
	}
	require.Equal(t, map[string]string{id: "OBSERVED", waiting: "WAITING", next: "CHECKING"}, states)
}

func TestShadowPinRequired(t *testing.T) {
	s, id, _ := reviewFixture(t)
	for _, column := range []string{"node_uid", "pod_uid", "container_id", "container_started_at", "process_started_at", "legacy"} {
		t.Run(column, func(t *testing.T) {
			tx := s.db
			var pin shadowPublisher
			require.NoError(t, tx.Take(&pin).Error)
			original := pin
			if column == "legacy" {
				require.NoError(t, tx.Delete(&pin).Error)
			} else {
				var v any = ""
				if strings.HasSuffix(column, "_at") {
					v = time.Time{}
				}
				require.NoError(t, tx.Model(&pin).UpdateColumn(column, v).Error)
			}
			_, err := s.begin(t.Context(), id)
			require.ErrorContains(t, err, "binding")
			if column != "legacy" {
				require.NoError(t, tx.Save(&original).Error)
			}
		})
	}
}

func TestShadowReviewRequiresRegisteredBrokers(t *testing.T) {
	for _, fault := range []string{"missing", "invalid"} {
		t.Run(fault, func(t *testing.T) {
			s, id, _ := reviewFixture(t)
			pin := shadowBrokers{BootID: id}
			want := "lacks a broker pin"
			if fault == "missing" {
				require.NoError(t, s.db.Delete(&pin).Error)
				registerReviewBoot(t, s.db, "peer")
			} else {
				require.NoError(t, s.db.Model(&pin).UpdateColumn("generation", `{}`).Error)
				want = "invalid broker pin"
			}
			look, err := s.begin(t.Context(), id)
			require.ErrorContains(t, err, want)
			require.Empty(t, look)
		})
	}
}

func TestPublisherRegistrationAtomic(t *testing.T) {
	api := newCampaignTestApi(t)
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&shadowBoot{}))
	b := shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: "boot", PodUID: "pod", PodName: "cd"}, NodeName: "node", ProcessKeyID: "boot"}
	pin := cj.PublisherIdentity{NodeUID: "uid", ContainerID: "old", ContainerStartedAt: time.Now().UTC(), ProcessStartedAt: time.Now().UTC()}
	require.Error(t, insertShadowBoot(db, b, pin))
	var count int64
	require.NoError(t, db.Model(&shadowBoot{}).Count(&count).Error)
	require.Zero(t, count, "pin write failure must roll back boot")
	require.NoError(t, db.AutoMigrate(&shadowPublisher{}))
	for _, fault := range []string{"pod", "node", "key", "partial"} {
		row, p := b, pin
		switch fault {
		case "pod":
			row.PodUID = ""
		case "node":
			row.NodeName = ""
		case "key":
			row.ProcessKeyID = "other"
		case "partial":
			p.NodeUID = ""
		}
		require.Error(t, insertShadowBoot(db, row, p), fault)
	}
	require.NoError(t, insertShadowBoot(db, b, pin))
	var got shadowPublisher
	require.NoError(t, db.Take(&got).Error)
	require.Equal(t, shadowPublisher{b.BootID, b.PodUID, pin}, got)
}

func TestSuccessorMustMatchRegistration(t *testing.T) {
	for _, fault := range []string{"node", "container", "started", "unbound", "same container", "older", "pod", "same key"} {
		t.Run(fault, func(t *testing.T) {
			s, id, _ := reviewFixture(t)
			var b shadowBoot
			require.NoError(t, s.db.Take(&b).Error)
			l, err := s.begin(t.Context(), id)
			require.NoError(t, err)
			e := cleanShadowLook(l)
			e.PodState, e.LiveKeyID, e.Restarts, e.ContainerID = "RESTARTED", "next", 1, "current"
			e.ContainerStartedAt = e.ContainerStartedAt.Add(time.Minute)
			if fault == "same container" {
				e.ContainerID = l.Registered.ContainerID
			}
			if fault == "older" {
				e.ContainerStartedAt = l.Registered.ContainerStartedAt
			}
			if fault == "same key" {
				e.LiveKeyID = l.BootID
			}
			b.BootID, b.ProcessKeyID = "next", "next"
			require.NoError(t, s.db.Create(&b).Error)
			pin := shadowPublisher{"next", l.PodUID, cj.PublisherIdentity{NodeUID: e.NodeUID, ContainerID: e.ContainerID, ContainerStartedAt: e.ContainerStartedAt, ProcessStartedAt: e.ContainerStartedAt}}
			switch fault {
			case "node":
				pin.NodeUID = "other"
			case "container":
				pin.ContainerID = "other"
			case "started":
				pin.ContainerStartedAt = pin.ContainerStartedAt.Add(time.Minute)
			case "pod":
				pin.PodUID = "different"
			}
			if fault != "unbound" {
				require.NoError(t, s.db.Create(&pin).Error)
			}
			err = s.finish(t.Context(), l, e)
			if fault == "older" || fault == "same container" || fault == "same key" {
				require.ErrorContains(t, err, "different process")
			} else {
				require.ErrorContains(t, err, "no matching registration")
			}
			require.Equal(t, "RETRY", reviewRecord(t, s.db, id, 1).State)
		})
	}
}

// Readiness from one old report can pass both looks. The lease cannot.
func TestShadowObservationNeedsANewLeaseRenewal(t *testing.T) {
	ctx := t.Context()
	for name, change := range map[string]time.Duration{"same": 0, "older": -time.Second, "newer": time.Microsecond} {
		t.Run(name, func(t *testing.T) {
			s, id, now := reviewFixture(t)
			first := firstReview(t, s, id)
			early, err := s.begin(ctx, id)
			require.NoError(t, err)
			e := cleanShadowLook(early)
			e.NodeRenewedAt = testRenewal(first)
			require.ErrorContains(t, s.finish(ctx, early, e), "at or after", "too early is not a lost node")
			*now = now.Add(time.Minute)
			look, err := s.begin(ctx, id)
			require.NoError(t, err)
			e = cleanShadowLook(look)
			e.NodeRenewedAt = testRenewal(first).Add(change)
			err = s.finish(ctx, look, e)
			if name == "newer" {
				require.NoError(t, err)
				require.Equal(t, "OBSERVED", reviewRecord(t, s.db, id, 0).State)
				return
			}
			require.ErrorContains(t, err, "has not renewed its lease")
			require.Nil(t, reviewRecord(t, s.db, id, 1).FirstAt)
			firstReview(t, s, id)
		})
	}
}

// A process can be bound to the container before it. Then its own container also has another
// ID and a later start, so a restart must have begun after the process itself.
func TestShadowRestartBeginsAfterTheRegisteredProcess(t *testing.T) {
	s, id, _ := reviewFixture(t)
	look, err := s.begin(t.Context(), id)
	require.NoError(t, err)
	look.Registered.ProcessStartedAt = look.Registered.ContainerStartedAt.Add(time.Minute)
	e := cleanShadowLook(look)
	e.PodState, e.Restarts, e.ContainerID, e.LiveKeyID = "RESTARTED", 1, "current", "next"
	e.ContainerStartedAt = look.Registered.ProcessStartedAt
	require.ErrorContains(t, checkShadowLook(look, e), "different process key")
	e.ContainerStartedAt = e.ContainerStartedAt.Add(time.Second)
	require.NoError(t, checkShadowLook(look, e))
}
