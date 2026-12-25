// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// Only an answer can show that an owner stopped taking part. A pod that hears
// from neither owner must not hold every enforced tenant.
func TestBackgroundLossNeedsAnAnswer(t *testing.T) {
	const cd = cj.CommandDelivery
	trusted := cleanCensus().Writers
	old := []cj.ReadinessBlocker{{Area: cd, Code: "LIVE_OLD_WRITER", Subject: "one"}}
	for name, tc := range map[string]struct {
		scan, probe cr.Census
		lost        bool
	}{
		"cut off from everything":      {},
		"both owners silent":           {scan: cr.Census{Writers: trusted}},
		"only update-management heard": {scan: cr.Census{Evidence: map[string]cj.ReadinessEvidence{cj.UpdateManagement: {Tenant: "acme"}}}},
		"an old release answers":       {probe: cr.Census{Blockers: old}, lost: true},
		"an unqualified replica":       {scan: cr.Census{Writers: map[string][]cr.Writer{cd: {{Name: "rogue", UID: "rogue"}}}}, lost: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := &Coordinator{losses: &lossWatch{clock: time.Now}, capable: func(context.Context, string, ...string) cr.Census { return tc.probe }}
			reason, err := c.backgroundDeliveryLoss(t.Context(), tc.scan, journalRequest{TenantId: "acme"})
			if tc.lost {
				require.NoError(t, err)
				require.Equal(t, "PARTICIPATION_LOST", reason)
				return
			}
			require.ErrorIs(t, err, errActivationFenced, "retry")
			require.Empty(t, reason)
		})
	}
}

// pinnedScan is a clean census that carries the manifest of its own activation.
func pinnedScan(t *testing.T, c *Coordinator) cr.Census {
	t.Helper()
	v := c.census(t.Context(), "acme", 1)
	pin := cj.RoutePin{Instance: "instance", TenantId: "acme", Incarnation: 1}
	routes, err := v.RouteProof(pin)
	require.NoError(t, err)
	v.PinRoutes(pin, routes)
	return v
}

// Another replica supplied the evidence, so only the busy one is unverified.
func TestBackgroundLossAsksAgainForABusyReplica(t *testing.T) {
	c, _ := coordinatorFixture(t)
	good := pinnedScan(t, c)
	require.Contains(t, good.Evidence, cj.UpdateManagement, "it has no guard, and is no owner")
	scan, probe := good, good
	c.capable = func(context.Context, string, ...string) cr.Census { return probe }
	check := func(reason string, want error) {
		t.Helper()
		got, err := c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
		require.Equal(t, reason, got)
		require.ErrorIs(t, err, want)
	}
	check("", nil)
	busy := []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "WRITER_UNVERIFIED", Subject: "one"}}
	scan.Blockers = busy
	check("", errActivationFenced)
	probe = good
	scan.Evidence = maps.Clone(good.Evidence)
	e := scan.Evidence[cj.CommandDelivery]
	e.Guard = cj.GuardDormant
	scan.Evidence[cj.CommandDelivery] = e
	check("PARTICIPATION_LOST", nil) // the probe does not read the store
}

// A route this build does not judge stops an activation. It is not a loss to record.
func TestBackgroundLossIgnoresAnUnknownRoute(t *testing.T) {
	c, _ := coordinatorFixture(t)
	scan := pinnedScan(t, c)
	scan.Evidence = maps.Clone(scan.Evidence)
	e := scan.Evidence[cj.CommandDelivery]
	known := e.Routes
	e.Routes = append(slices.Clone(known), cj.RouteEvidence{Route: "NEW_ROUTE", Subject: "CLOSED"})
	scan.Evidence[cj.CommandDelivery] = e
	reason, err := c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
	require.ErrorIs(t, err, errActivationFenced)
	require.Empty(t, reason)
	require.Equal(t, "command-delivery/NEW_ROUTE", c.losses.unknownRoutes, "the warning names the owner and the route")
	// A route that really opened is a loss, whatever else is reported.
	e.Routes = e.Routes[1:]
	scan.Evidence[cj.CommandDelivery] = e
	reason, err = c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
	require.NoError(t, err)
	require.Equal(t, "EXCLUSION_LOST", reason)
}

// Each route its owner reports as open again is a loss, on either owner. Command-delivery's words
// about its HTTP pull fence are a known diagnostic: device-management judges that route.
func TestBackgroundLossRecordsAReopenedRouteOfEitherOwner(t *testing.T) {
	c, _ := coordinatorFixture(t)
	scan := pinnedScan(t, c)
	good := scan.Evidence
	check := func(owner string, routes []cj.RouteEvidence, want string) {
		t.Helper()
		scan.Evidence = maps.Clone(good)
		e := good[owner]
		e.Routes = routes
		scan.Evidence[owner] = e
		reason, err := c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
		require.NoError(t, err)
		require.Equal(t, want, reason, "%s %v", owner, routes)
	}
	for _, owner := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		require.NotEmpty(t, good[owner].Routes)
		for i := range good[owner].Routes {
			routes := slices.Clone(good[owner].Routes)
			routes[i].Excluded = false
			check(owner, routes, "EXCLUSION_LOST")
		}
	}
	check(cj.CommandDelivery, append(slices.Clone(good[cj.CommandDelivery].Routes),
		cj.RouteEvidence{Route: "HTTP_PULL", Subject: "CLOSED"}), "")
}

// One silent writer may be a pod that is starting. Only the same pod, silent in two reviews
// of the tenant that are minutes apart, is a loss.
func TestBackgroundLossWaitsForLastingSilence(t *testing.T) {
	const cd = cj.CommandDelivery
	for name, tc := range map[string]struct {
		between func(good, silent cr.Census) cr.Census // a review between the two silent ones
		apart   time.Duration
		change  func(*cr.Census) // what the last review sees
		lost    bool
	}{
		"twice inside five minutes": {apart: silenceLasts - time.Second},
		"twice after five minutes":  {apart: silenceLasts, lost: true},
		"silent in between":         {apart: silenceLasts, lost: true, between: func(_, silent cr.Census) cr.Census { return silent }},
		"an answer in between":      {apart: silenceLasts, between: func(good, _ cr.Census) cr.Census { return good }},
		"another pod by then": {apart: silenceLasts, change: func(v *cr.Census) {
			v.Writers = maps.Clone(v.Writers)
			v.Writers[cd] = slices.Clone(v.Writers[cd])
			v.Writers[cd][0].UID = "replacement"
		}},
		"an old release answers by then": {lost: true, change: func(v *cr.Census) {
			v.Blockers = []cj.ReadinessBlocker{{Area: cd, Code: "LIVE_OLD_WRITER", Subject: "one"}}
		}},
		"an untrusted pod by then": {lost: true, change: func(v *cr.Census) {
			v.Writers = maps.Clone(v.Writers)
			v.Writers[cd] = append(slices.Clone(v.Writers[cd]), cr.Writer{Name: "rogue", UID: "rogue", IP: "127.0.0.9"})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := coordinatorFixture(t)
			now := time.Unix(1_800_000_000, 0)
			c.losses.clock = func() time.Time { return now }
			good := pinnedScan(t, c)
			silent := good
			silent.Blockers = []cj.ReadinessBlocker{{Area: cd, Code: "WRITER_UNVERIFIED", Subject: "one"}}
			review := func(v cr.Census) (string, error) {
				c.capable = func(context.Context, string, ...string) cr.Census { return v }
				return c.backgroundDeliveryLoss(t.Context(), v, journalRequest{TenantId: "acme"})
			}
			reason, err := review(silent)
			require.ErrorIs(t, err, errActivationFenced, "one silent review is a retry")
			require.Empty(t, reason)
			_, err = c.backgroundDeliveryLoss(t.Context(), silent, journalRequest{TenantId: "peer"})
			require.ErrorIs(t, err, errActivationFenced, "another tenant counts on its own")
			if tc.between != nil {
				now = now.Add(tc.apart / 2)
				_, _ = review(tc.between(good, silent))
				now = now.Add(tc.apart - tc.apart/2)
			} else {
				now = now.Add(tc.apart)
			}
			if tc.change != nil {
				tc.change(&silent)
			}
			reason, err = review(silent)
			if tc.lost {
				require.NoError(t, err)
				require.Equal(t, "PARTICIPATION_LOST", reason)
				return
			}
			require.ErrorIs(t, err, errActivationFenced)
			require.Empty(t, reason)
		})
	}
}

// A silent replica does not delay what the others show about a route.
func TestBackgroundLossRecordsAnOpenRouteBesideASilentReplica(t *testing.T) {
	c, _ := coordinatorFixture(t)
	scan := pinnedScan(t, c)
	scan.Blockers = []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "WRITER_UNVERIFIED", Subject: "one"}}
	scan.Evidence = maps.Clone(scan.Evidence)
	e := scan.Evidence[cj.CommandDelivery]
	e.Routes = e.Routes[1:]
	scan.Evidence[cj.CommandDelivery] = e
	c.capable = func(context.Context, string, ...string) cr.Census { return scan }
	reason, err := c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
	require.NoError(t, err)
	require.Equal(t, "EXCLUSION_LOST", reason)
}

// Neither a silent replica nor a route this build does not judge hides a replaced part.
func TestBackgroundLossRecordsAReplacedPartBesideOtherNews(t *testing.T) {
	for name, change := range map[string]func(*cr.Census, *cj.ReadinessEvidence){
		"a silent replica": func(v *cr.Census, _ *cj.ReadinessEvidence) {
			v.Blockers = []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "WRITER_UNVERIFIED", Subject: "one"}}
		},
		"an unknown route": func(_ *cr.Census, e *cj.ReadinessEvidence) {
			e.Routes = append(slices.Clone(e.Routes), cj.RouteEvidence{Route: "NEW_ROUTE", Subject: "CLOSED"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := coordinatorFixture(t)
			scan := pinnedScan(t, c)
			scan.Evidence = maps.Clone(scan.Evidence)
			e := scan.Evidence[cj.CommandDelivery]
			change(&scan, &e)
			scan.Evidence[cj.CommandDelivery] = e
			c.capable = func(context.Context, string, ...string) cr.Census { return scan }
			reason, err := c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
			require.ErrorIs(t, err, errActivationFenced)
			require.Empty(t, reason)
			e.RouteComponents = slices.Clone(e.RouteComponents)
			e.RouteComponents[0].Generation++
			scan.Evidence[cj.CommandDelivery] = e
			reason, err = c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
			require.NoError(t, err)
			require.Equal(t, "EXCLUSION_LOST", reason)
		})
	}
}

// An owner that lists no pod has no UID to compare. The area counts, and any pod ends it.
func TestBackgroundLossWaitsForAnOwnerWithNoPod(t *testing.T) {
	for name, appears := range map[string]bool{"none for five minutes": false, "a pod in between": true} {
		t.Run(name, func(t *testing.T) {
			c, _ := coordinatorFixture(t)
			now := time.Unix(1_800_000_000, 0)
			c.losses.clock = func() time.Time { return now }
			none := pinnedScan(t, c)
			none.Writers, none.Evidence = maps.Clone(none.Writers), maps.Clone(none.Evidence)
			starting := none.Writers[cj.CommandDelivery]
			delete(none.Writers, cj.CommandDelivery)
			delete(none.Evidence, cj.CommandDelivery)
			none.Blockers = []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "WRITER_INVENTORY_UNAVAILABLE"}, {Area: cj.CommandDelivery, Code: "STORE_EVIDENCE_UNAVAILABLE"}}
			review := func(v cr.Census) (string, error) {
				c.capable = func(context.Context, string, ...string) cr.Census { return v }
				return c.backgroundDeliveryLoss(t.Context(), v, journalRequest{TenantId: "acme"})
			}
			_, err := review(none)
			require.ErrorIs(t, err, errActivationFenced)
			now = now.Add(silenceLasts - time.Second)
			between := none
			if appears {
				between.Writers = maps.Clone(none.Writers)
				between.Writers[cj.CommandDelivery] = starting[:1]
				between.Blockers = []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "WRITER_UNVERIFIED", Subject: "one"}}
			}
			_, err = review(between)
			require.ErrorIs(t, err, errActivationFenced)
			now = now.Add(time.Second)
			reason, err := review(none)
			if appears {
				require.ErrorIs(t, err, errActivationFenced)
				require.Empty(t, reason)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "PARTICIPATION_LOST", reason)
		})
	}
}

// An owner with no pod at all is silent too: a restart leaves it so for a moment.
func TestSilenceNamesTheWritersThatDidNotAnswer(t *testing.T) {
	v := cleanCensus()
	silent, other := v.Silence()
	require.Empty(t, silent)
	require.False(t, other)
	delete(v.Writers, cj.DeviceManagement)
	delete(v.Evidence, cj.DeviceManagement)
	v.Writers[cj.CommandDelivery][1].IP = ""
	v.Blockers = []cj.ReadinessBlocker{{Area: cj.DeviceManagement, Code: "WRITER_INVENTORY_UNAVAILABLE"},
		{Area: cj.DeviceManagement, Code: "STORE_EVIDENCE_UNAVAILABLE"}, {Area: cj.CommandDelivery, Code: "WRITER_UNVERIFIED", Subject: "two"}}
	silent, other = v.Silence()
	require.Equal(t, []cr.SilentWriter{{Area: cj.DeviceManagement}, {Area: cj.CommandDelivery, Name: "two", UID: "cd2"}}, silent)
	require.False(t, other)
}

// A restart of an owner's pod is a wait of five minutes, then a loss. The census lists such a
// pod untrusted. The store's own answer still shows every route closed. A pod nobody qualified
// does not wait.
func TestBackgroundLossWaitsForARestartingPod(t *testing.T) {
	for _, area := range []string{cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery} {
		t.Run(area, func(t *testing.T) {
			c, _ := coordinatorFixture(t)
			now := time.Unix(1_800_000_000, 0)
			c.losses.clock = func() time.Time { return now }
			review := func(settling bool) (string, error) {
				scan := pinnedScan(t, c)
				scan.Writers, scan.Blockers = maps.Clone(scan.Writers), slices.Clone(scan.Blockers)
				w := cr.Writer{Name: "restarting", UID: "restarting", ExpectedArea: true, Settling: settling}
				scan.Writers[area] = append(slices.Clone(scan.Writers[area]), w)
				if area != cj.UserManagement {
					scan.Blockers = append(scan.Blockers, cj.ReadinessBlocker{Area: area, Code: "WRITER_UNVERIFIED", Subject: w.Name})
				}
				c.capable = func(context.Context, string, ...string) cr.Census { return scan }
				return c.backgroundDeliveryLoss(t.Context(), scan, journalRequest{TenantId: "acme"})
			}
			reason, err := review(false)
			require.NoError(t, err)
			require.Equal(t, "PARTICIPATION_LOST", reason)
			for _, wait := range []time.Duration{silenceLasts - time.Second, time.Second} {
				reason, err = review(true)
				require.ErrorIs(t, err, errActivationFenced)
				require.Empty(t, reason)
				now = now.Add(wait)
			}
			reason, err = review(true)
			require.NoError(t, err)
			require.Equal(t, "PARTICIPATION_LOST", reason)
		})
	}
}

// A status read reports a loss only where the review would record one now. An owner that is busy
// with another read, or a pod that is restarting, leaves the stored state standing.
func TestStatusReportsOnlyALossTheReviewWouldRecord(t *testing.T) {
	const cd = cj.CommandDelivery
	busy := []cj.ReadinessBlocker{{Area: cd, Code: "WRITER_UNVERIFIED", Subject: "one"}, {Area: cd, Code: "STORE_EVIDENCE_UNAVAILABLE"}}
	for name, tc := range map[string]struct {
		scan, probe func(*cr.Census)
		lost        string
	}{
		"a busy owner": {scan: func(v *cr.Census) {
			delete(v.Evidence, cd)
			v.Blockers = busy
		}},
		"a restarting pod": {
			scan: func(v *cr.Census) {
				delete(v.Evidence, cd)
				v.Blockers = busy
				v.Writers[cd][0].Trusted, v.Writers[cd][0].Settling = false, true
			},
			probe: func(v *cr.Census) {
				v.Blockers = busy[:1]
				v.Writers[cd][0].Trusted, v.Writers[cd][0].Settling = false, true
			}},
		"a pod nobody qualified": {
			scan:  func(v *cr.Census) { v.Writers[cd][0].Trusted = false },
			probe: func(v *cr.Census) { v.Writers[cd][0].Trusted = false },
			lost:  "PARTICIPATION_LOST"},
		"a guard that is off": {scan: func(v *cr.Census) {
			e := v.Evidence[cd]
			e.Guard = cj.GuardDormant
			v.Evidence[cd] = e
		}, lost: "PARTICIPATION_LOST"},
		"an open route": {scan: func(v *cr.Census) {
			v.Evidence[cd].Routes[0].Excluded = false
		}, lost: "EXCLUSION_LOST"},
	} {
		t.Run(name, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			_, err := c.Request(t.Context(), in)
			require.NoError(t, err)
			for range 8 {
				require.NoError(t, c.Resume(t.Context()))
			}
			released, err := c.Status(t.Context(), in.Tenant)
			require.NoError(t, err)
			require.True(t, released.Active)
			c.scan = func(context.Context, string, string) cr.Census {
				v := cleanCensus()
				tc.scan(&v)
				return v
			}
			c.capable = func(context.Context, string, ...string) cr.Census {
				v := cleanCensus()
				if tc.probe != nil {
					tc.probe(&v)
				}
				return v
			}
			for range 2 {
				got, err := c.Status(t.Context(), in.Tenant)
				require.NoError(t, err)
				if tc.lost == "" {
					require.Equal(t, released, got)
				} else {
					require.False(t, got.Active)
					require.True(t, got.Fenced)
					require.Equal(t, control.ModeShadow, got.Effective)
					require.Contains(t, got.Blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: tc.lost})
				}
			}
			require.Empty(t, c.losses.silence, "a read must not start a writer's five minutes")
			var n int64
			require.NoError(t, c.store.sys(t.Context()).Model(&deliveryRecovery{}).Count(&n).Error)
			require.Zero(t, n, "a read records nothing")
		})
	}
}
