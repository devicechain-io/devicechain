// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

const SitepulseTruckBoardToken = "sp-haul-truck"

// A haul truck takes a little under four minutes to drive its loop.
const sitepulseTripRangeSeconds = 300

// buildSitepulseTruckBoard replays the first haul truck's trips on a map, beside what it carried
// and its fuel. It is a board of its own because the site board is laid out to fill one screen. The map is
// low enough that its play controls show on a 1440 by 900 screen, and the board opens on a
// range of little more than one lap, so the path reads as a single line.
// Both the Unity scene and --play-devices drive this truck round the haul road.
func buildSitepulseTruckBoard(devices []DeviceInstance) (string, error) {
	truck, err := firstOfType(devices, SitepulseHaulerTypeToken)
	if err != nil {
		return "", err
	}
	const slot = "truck"
	chart := func(id string, b box, title, measurement, unit string) dashboardWidget {
		w := buildTimeSeriesChartWidget(id, b, widgetSubject{Slot: slot, Measurements: []string{measurement}}, title)
		delete(w.Options, "windowSeconds") // the board's range, as the map
		w.Options["unit"] = unit
		return w
	}
	return marshalBoard(dashboardDefinition{
		Title:  "Haul truck",
		Canvas: widgetlabCanvas(),
		Slots:  map[string]dashboardSlot{slot: sitepulseDeviceSlot("Haul truck", truck, nil)},
		Widgets: []dashboardWidget{
			buildTripMapWidget("sp-trip", box{0, 8, 0, 6}, slot, "Route"),
			chart("sp-trip-payload", box{8, 4, 0, 3}, "Payload", SitepulsePayloadKey, "t"),
			chart("sp-trip-fuel", box{8, 4, 3, 3}, "Fuel", SitepulseFuelKey, "%"),
		},
		TimeRange: &dashboardTimeRange{DefaultSeconds: sitepulseTripRangeSeconds},
	})
}
