// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// The Console reads these same documents. Compare with the file throughout:
// marshalling a buildingPlan for the expectation would hide dropped fields.
var planContracts = []struct {
	name     string
	labFloor int // One-based among all floors, including the cellar.
	labZ     float64
}{
	{"v1", 1, 1},
	{"v2", 3, 4},
	{"v3-empty", 2, 4},
	{"v3-filled", 2, 4},
}

func planContract(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/building-plans/" + name + ".json")
	require.NoError(t, err)
	return string(raw)
}

func TestPlanDocumentRoundTrip(t *testing.T) {
	enableBuildingV3(t)
	_, ctx, _ := buildingFixture(t)
	for _, doc := range planContracts {
		t.Run(doc.name, func(t *testing.T) {
			want := planContract(t, doc.name)
			_, draft, err := decodeBuildingPlan(ctx, []byte(want), false)
			require.NoError(t, err)
			require.JSONEq(t, want, string(draft))

			_, published, err := readBuildingDocument(draft, true)
			require.NoError(t, err)
			require.JSONEq(t, want, string(published))
			compact, err := CompactPlan([]byte(want))
			require.NoError(t, err)
			require.Equal(t, string(published), compact)
		})
	}
}

func TestPlanDocumentHistory(t *testing.T) {
	enableBuildingV3(t)
	for i, doc := range planContracts {
		t.Run(doc.name, func(t *testing.T) {
			api, ctx, b := readyBuilding(t)
			// Frame site, area west and device mine are each the first of their kind.
			require.Equal(t, "1", bindingDevice(t, api, ctx, "mine"))
			publish := func(want string) int32 {
				t.Helper()
				saved, err := api.SaveBuildingDraft(ctx, b.Token, buildingStamp(b), want)
				require.NoError(t, err)
				require.JSONEq(t, want, string(saved.Draft))
				stored, err := api.BuildingByToken(ctx, b.Token)
				require.NoError(t, err)
				require.JSONEq(t, want, string(stored.Draft))

				v, err := api.PublishBuilding(ctx, b.Token, buildingStamp(stored), stored.PlacementEpoch, "editor")
				require.NoError(t, err)
				require.JSONEq(t, want, string(v.Document))
				live, err := api.PublishedBuilding(ctx, b.Token)
				require.NoError(t, err)
				require.Equal(t, v.Version, live.Version.Version)
				require.JSONEq(t, want, string(live.Version.Document))
				b = live.Building
				return v.Version
			}

			// Publish a different document so that a no-op rollback cannot pass.
			want := planContract(t, doc.name)
			first := publish(want)
			next := planContract(t, planContracts[(i+1)%len(planContracts)].name)
			second := publish(next)
			require.Equal(t, first+1, second)
			history, err := api.BuildingVersion(ctx, b.Token, first)
			require.NoError(t, err)
			require.JSONEq(t, want, string(history.Document))

			restored, err := api.RollbackBuilding(ctx, b.Token, first, buildingStamp(b))
			require.NoError(t, err)
			require.JSONEq(t, want, string(restored.Draft))
			stored, err := api.BuildingByToken(ctx, b.Token)
			require.NoError(t, err)
			require.JSONEq(t, want, string(stored.Draft))

			live, err := api.PublishedBuilding(ctx, b.Token)
			require.NoError(t, err)
			require.Equal(t, second, live.Version.Version)
			require.JSONEq(t, next, string(live.Version.Document))
		})
	}
}

func TestPlanDocumentLimitedView(t *testing.T) {
	enableBuildingV3(t)
	for _, doc := range planContracts {
		t.Run(doc.name, func(t *testing.T) {
			f := seedOverlay(t, newViewFixture(t))
			ctx := f.db.Statement.Context
			b, err := f.api.BuildingByToken(ctx, f.b.Token)
			require.NoError(t, err)
			saved, err := f.api.SaveBuildingDraft(ctx, b.Token, buildingStamp(b), planContract(t, doc.name))
			require.NoError(t, err)
			_, err = f.api.PublishBuilding(ctx, b.Token, buildingStamp(saved), saved.PlacementEpoch, "editor")
			require.NoError(t, err)

			all := f.read(t, ctx)
			require.Contains(t, all.Rooms, BuildingViewRoom{
				Floor: doc.labFloor, Key: "lab",
				OutlineMm: [][2]int64{{0, 0}, {4000, 0}, {4000, 4000}, {0, 4000}},
			})
			limited := f.read(t, f.member)
			require.Equal(t, []BuildingViewRoom{{
				Floor: 1, Key: "office", AreaToken: "west",
				OutlineMm: [][2]int64{{0, 0}, {4000, 0}, {4000, 4000}, {0, 4000}},
			}}, limited.Rooms)

			// The cart itself is readable. Only the room changes.
			f.at("cart", 2, 2, 1)
			here := f.devices(t, f.member, "cart")
			require.Len(t, here, 1)
			require.Equal(t, BuildingDevicePlaced, here[0].Status)
			require.Equal(t, "office", here[0].Room)
			require.Equal(t, limited.Version, here[0].Version)

			fix := f.at("cart", 7, 3, doc.labZ)
			there := f.cart(t, ctx)
			require.Equal(t, BuildingDevicePlaced, there.Status)
			require.Equal(t, "lab", there.Room)
			require.Equal(t, BuildingDevice{
				Token: "cart", Status: BuildingDeviceUnknown, Accuracy: fix.Accuracy, FixedAt: &fix.OccurredAt,
			}, f.cart(t, f.member))
		})
	}
}
