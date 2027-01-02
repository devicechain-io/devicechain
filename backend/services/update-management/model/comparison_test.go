// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/comparison"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
)

func comparisonFixture(t *testing.T, ctx context.Context, api *Api, devices *syncDevices) (uint, *comparisonBaseline) {
	t.Helper()
	tenant, _ := core.TenantFromContext(ctx)
	devices.incarnations = map[string]uint64{}
	window := comparison.Window{Start: time.Unix(300, 0).UTC()}
	b := &comparisonBaseline{Metric: comparison.Metric{Name: "energy", Unit: "Wh", LoadMetric: "output", LoadUnit: "items"}}
	for i := range 40 {
		token, id := fmt.Sprintf("dev-%d", i), uint64(i+1)
		devices.incarnations[tenant+"/"+token] = id
		require.NoError(t, api.recordInstalled(ctx, token, id, "firmware", "old", "", window.Start, InstalledSourceInventory))
		pin := comparison.Pin{Tenant: comparison.Tenant{ID: tenant, Known: true}, Token: token, DeviceID: id, Incarnation: id, TrackingDisabled: true}
		before := comparison.Reading{Pin: pin, Window: window, SealedAt: window.SealAfter(), Product: "fixture", Shift: "day",
			Unit: "Wh", LoadUnit: "items", Verified: true}
		b.Devices = append(b.Devices, comparison.Device{Token: token, Site: "mill", Model: "fan", Profile: "gateway", ConfirmedStart: "old", Before: before})
	}
	view, err := api.CreateRollout(ctx, RolloutCreateRequest{Token: "trial", GroupToken: "fleet", ArtifactToken: "fw-2",
		MaxInFlight: 1, Cohorts: []RolloutCohort{{Name: "first", Percentage: 50, ManualPromotion: true}, {Name: "rest", Percentage: 100}}})
	require.NoError(t, err)
	return view.Rollout.ID, b
}

func TestComparisonRefusesRedrawOnRetry(t *testing.T) {
	e, ctx := newRolloutEnv(t, 40), tenantCtx("acme")
	id, b := comparisonFixture(t, ctx, e.api, e.devices)
	saved, err := e.api.planComparison(ctx, id, b)
	require.NoError(t, err)
	_, err = e.api.planComparison(ctx, id, b)
	require.ErrorIs(t, err, errComparison)
	reloaded, err := e.api.planComparison(ctx, id, nil)
	require.NoError(t, err)
	require.Equal(t, saved.Frozen, reloaded.Frozen)
	var plan comparison.Plan
	require.NoError(t, plan.UnmarshalJSON([]byte(saved.Frozen)))
	var members []ComparisonMember
	require.NoError(t, e.api.RDB.DB(ctx).Order("pair_index, cohort").Find(&members).Error)
	require.Len(t, members, 40)
	stages, err := freezeCohorts(e.rollout(t, "trial").Rollout, e.groups.members["acme/fleet"])
	require.NoError(t, err)
	for i, pair := range plan.Pairs() {
		for arm, d := range []comparison.Device{pair.Treated, pair.Control} {
			member := members[2*i+arm]
			require.Equal(t, d.Token, member.DeviceToken)
			require.Equal(t, arm, member.Cohort)
			require.Equal(t, arm, stages[d.Token])
		}
	}
}

func TestComparisonRefusesRosterDriftAtStart(t *testing.T) {
	e, ctx := newRolloutEnv(t, 41), tenantCtx("acme")
	all := e.groups.members["acme/fleet"]
	e.groups.set("acme", "fleet", all[:40]...)
	id, b := comparisonFixture(t, ctx, e.api, e.devices)
	_, err := e.api.planComparison(ctx, id, b)
	require.NoError(t, err)
	e.groups.set("acme", "fleet", all...)
	_, err = e.api.planComparison(ctx, id, nil)
	require.Error(t, err)
}

func TestComparisonRefusals(t *testing.T) {
	for _, reason := range []string{"other tenant", "wrong tenant epoch", "started", "one stage", "automatic", "installed", "unknown", "assigned", "unfinished", "overlap", "replacement", "unconfirmed", "missing arm", "altered evidence"} {
		t.Run(reason, func(t *testing.T) {
			e, ctx := newRolloutEnv(t, 40), tenantCtx("acme")
			id, b := comparisonFixture(t, ctx, e.api, e.devices)
			db := e.api.RDB.DB(ctx)
			r := e.rollout(t, "trial").Rollout
			switch reason {
			case "other tenant":
				ctx = tenantCtx("globex")
			case "wrong tenant epoch":
				b.Devices[0].Before.Pin.Tenant.Epoch = time.Unix(1, 0).UTC()
			case "started":
				require.NoError(t, db.Model(&r).Where("id = ?", id).Update("state", RolloutRunning).Error)
			case "one stage", "automatic":
				stages, err := r.Cohorts()
				require.NoError(t, err)
				stages[0].ManualPromotion = false
				if reason == "one stage" {
					stages = stages[1:]
				}
				require.NoError(t, db.Model(&r).Where("id = ?", id).Update("cohort_plan", safetyJSON(stages)).Error)
			case "installed":
				version := e.rollout(t, "trial").Artifact.Version
				for i := range b.Devices {
					b.Devices[i].ConfirmedStart = version
				}
				require.NoError(t, db.Model(&DeviceInstalledComponent{}).Where("component = ?", "firmware").Update("version", version).Error)
			case "unknown":
				require.NoError(t, db.Where("device_token = ?", "dev-0").Delete(&DeviceInstalledComponent{}).Error)
			case "assigned":
				require.NoError(t, db.Create(&UpdateAssignment{Token: "fixture", ArtifactId: r.ArtifactId, Component: "firmware", DeviceToken: "dev-0"}).Error)
			case "unfinished":
				require.NoError(t, db.Create(&UpdateAssignment{Token: "fixture", ArtifactId: r.ArtifactId + 1000, Component: "firmware", DeviceToken: "dev-0"}).Error)
			case "overlap":
				e.create(t, "other", 1, nil)
				other := e.rollout(t, "other").Rollout
				require.NoError(t, db.Model(&other).Where("id = ?", other.ID).Update("state", RolloutPaused).Error)
				require.NoError(t, db.Create(&UpdateRolloutTarget{RolloutId: other.ID, DeviceToken: "dev-0", Status: TargetPending}).Error)
			case "replacement", "missing arm", "altered evidence":
				_, err := e.api.planComparison(ctx, id, b)
				require.NoError(t, err)
				switch reason {
				case "replacement":
					e.devices.incarnations["acme/dev-0"]++
				case "missing arm":
					require.NoError(t, db.Where("device_token = ?", "dev-0").Delete(&ComparisonMember{}).Error)
				case "altered evidence":
					require.NoError(t, db.Model(&RolloutComparison{}).Where("rollout_id = ?", id).Update("evidence_digest", "changed").Error)
				}
				b = nil
			case "unconfirmed":
				b.Devices[0].ConfirmedStart, b.Devices[1].ConfirmedStart = "guess", "guess"
			}
			_, err := e.api.planComparison(ctx, id, b)
			require.Error(t, err)
		})
	}
}

// The last finished update stays the current assignment. It must not bar the device.
func TestComparisonAcceptsAFinishedEarlierUpdate(t *testing.T) {
	for _, state := range []ota.State{ota.StateUpdated, ota.StateFailed, ota.StateTimedOut, ota.StateCancelled} {
		t.Run(string(state), func(t *testing.T) {
			e, ctx := newRolloutEnv(t, 40), tenantCtx("acme")
			id, b := comparisonFixture(t, ctx, e.api, e.devices)
			db := e.api.RDB.DB(ctx)
			old := UpdateAssignment{Token: "old", ArtifactId: e.rollout(t, "trial").Rollout.ArtifactId + 1000, Component: "firmware", DeviceToken: "dev-0"}
			require.NoError(t, db.Create(&old).Error)
			require.NoError(t, db.Create(&UpdateAttempt{Token: "old", AssignmentId: old.ID, DeviceToken: "dev-0", Component: "firmware", State: string(state)}).Error)
			_, err := e.api.planComparison(ctx, id, b)
			require.NoError(t, err)
		})
	}
}
