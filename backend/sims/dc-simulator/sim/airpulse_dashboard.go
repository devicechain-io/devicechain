// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

const (
	AirpulseDashboardToken = "ap-dashboard"
	airpulseBoardTitle     = airpulseCityName + " air quality"
	airpulseSlotCity       = "city"
	airpulseSlotStation    = "station"
	airpulseMapWidth       = 640
	airpulseMapHeight      = 400
	airpulseStaleSeconds   = int(airpulseSilence / time.Second)
)

var airpulseBands = []widgetThreshold{
	{Value: 0, Level: "normal", Label: "Good"},
	{Value: 70, Level: "warning", Label: "Fair"},
	{Value: 100, Level: SeverityMinor, Label: "Poor"},
	{Value: 130, Level: SeverityMajor, Label: "Very poor"},
}

// Streets, river and districts are drawn in the same coordinate space as the
// station hotspots. An embedded image keeps the map available offline.
func airpulseMap() string {
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" font-family="sans-serif">
<path d="M0 0H640V400H0Z" fill="#78909b" fill-opacity=".08"/>
<path d="M0 0H350L309 74 324 125 270 137 225 153 145 118 0 128Z" fill="#7b9b71" fill-opacity=".18"/>
<path d="M386 0H640V400H481L482 354 446 298 409 252 417 205 379 151 352 101 366 46Z" fill="#7b9b71" fill-opacity=".12"/>
<path d="M0 284L102 275 163 289 232 268 316 268 356 285 398 342 412 400H0Z" fill="#ab997d" fill-opacity=".15"/>
<g fill="none" stroke="#84939a" stroke-opacity=".26" stroke-width="1.4">
<path d="M0 92L82 82 133 87 188 70 230 24 269 0M19 0L35 46 90 68 129 67 160 110 208 122 239 151 289 157M0 196L38 199 94 176 150 181 194 204 263 188 321 197M29 400L53 327 48 285 61 235 54 190 70 145 43 110M120 400L146 356 160 309 149 245 166 199 162 151 144 115M0 356L89 350 139 366 196 354 232 365 295 352 354 367 392 359M220 400L246 331 235 283 266 237 274 186 260 147 281 103"/>
<path d="M403 79L476 61 520 69 568 56 640 63M418 126L488 122 531 135 570 112 640 119M411 215L475 202 527 211 573 186 640 196M450 289L502 286 552 315 640 294M484 0L479 61 491 109 475 157 490 199 483 243 500 287 480 336M581 0L568 56 570 112 557 152 573 186 561 240 552 315 575 365 553 400"/>
</g>
<path d="M370-10C390 36 314 66 336 117S427 183 402 231 431 282 454 328 447 371 483 415" fill="none" stroke="#5d9fba" stroke-opacity=".37" stroke-width="33"/>
<path d="M370-10C390 36 314 66 336 117S427 183 402 231 431 282 454 328 447 371 483 415" fill="none" stroke="#5d9fba" stroke-opacity=".25" stroke-width="1"/>
<g fill="none" stroke="#838c92" stroke-width="2.6" stroke-opacity=".66" stroke-linecap="round" stroke-linejoin="round">
<path d="M0 152L103 152 161 145 211 166 282 164 334 172 376 169 426 156 508 160 558 152 640 155"/>
<path d="M0 306L54 303 103 319 167 318 236 301 290 305 340 309 411 306 466 301 524 324 581 323 640 313"/>
<path d="M188 0L180 49 162 77 163 109 161 145 194 204 224 227 227 267 236 301 223 341 201 382 194 400"/>
<path d="M543 0L518 49 530 86 535 110 508 160 487 191 510 235 538 259 524 324 538 370 521 400"/>
</g>
<g fill="#667e8e" font-size="15" font-weight="600" letter-spacing="1.2">
<text x="22" y="22">NORTH RIDGE</text><text x="25" y="207">OLD TOWN</text>
<text x="438" y="36">EAST BANK</text><text x="24" y="379">SOUTH QUAYS</text>
</g>
<text x="423" y="238" transform="rotate(58 423 238)" fill="#598699" font-size="13" font-style="italic">River Lark</text>
<path d="M612 346l-6 15 6-3 6 3Z" fill="#667e8e"/>
<text x="612" y="379" text-anchor="middle" fill="#667e8e" font-weight="600" font-size="13">N</text>
</svg>`, airpulseMapWidth, airpulseMapHeight)
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}

func buildAirpulseDashboard() (string, error) {
	slots := map[string]dashboardSlot{
		airpulseSlotCity: harborAnchor(airpulseCityName, "area", AirpulseCity),
		airpulseSlotStation: {
			Type: "device", Label: "Station",
			DefaultBinding: &dashboardSlotBinding{Kind: "device", DeviceToken: airpulseMeadow},
		},
	}
	city := widgetSubject{Slot: airpulseSlotCity}
	air := widgetSubject{Slot: airpulseSlotCity, Measurements: []string{AirpulseScoreKey, AirpulseOzoneKey, AirpulseNO2Key}}
	station := func(metric string) widgetSubject {
		return widgetSubject{Slot: airpulseSlotStation, Measurements: []string{metric}}
	}

	districtMap := buildImageWidget("ap-map", box{0, 8, 0, 5}, airpulseCityName+" districts · select a station",
		airpulseMap(), "Brackenford districts and monitoring stations on both sides of the River Lark", "contain")
	districtMap.Options["selectionTarget"] = airpulseSlotStation
	scoreBands := officeBandsNamed(AirpulseScoreKey, airpulseBands)
	districtMap.Options["thresholds"] = scoreBands
	stations := airStations()
	spots := make([]map[string]any, 0, len(stations))
	for _, s := range stations {
		spots = append(spots, map[string]any{
			"x": round3(float64(s.x) / airpulseMapWidth), "y": round3(float64(s.y) / airpulseMapHeight),
			"label": s.name, "labelMode": "name", "action": "device",
			"deviceToken": s.token, "measurement": AirpulseScoreKey,
		})
	}
	districtMap.Options["hotspots"] = spots

	ranking := buildFleetTableWidget("ap-ranking", box{8, 8, 0, 5}, air, "Station ranking",
		[]map[string]any{
			{"measurement": AirpulseScoreKey, "label": "Air score", "precision": 1},
			{"measurement": AirpulseOzoneKey, "label": "Ozone", "unit": airpulseUnit, "precision": 1},
			{"measurement": AirpulseNO2Key, "label": "NO₂", "unit": airpulseUnit, "precision": 1},
		},
		scoreBands, airpulseStaleSeconds, AirpulseScoreKey)
	ranking.Options["selectionTarget"] = airpulseSlotStation
	ranking.Options["pageSize"] = len(spots)
	ranking.Options["ageLagSeconds"] = airpulseStaleSeconds

	reporting := dashboardWidget{
		Id: "ap-reporting", Type: "fleet-total", Layout: box{0, 4, 6, 3}.layout(),
		// The fleet subtitle would show the device type token. The band caption
		// gives the count its plain-language label in the body.
		Frame: &dashboardFrame{Header: "hide"},
		Datasource: &dashboardDatasource{
			Kind: "fleet", Target: &dashboardFleetTarget{Kind: "deviceType", Token: AirpulseStationType},
			Measurements: []string{AirpulseTemperatureKey},
		},
		Options: map[string]any{
			"title": "Stations reporting", "stat": "count", "fleetMaxAgeSeconds": airpulseStaleSeconds,
			"showBandLabel": true, "thresholds": []widgetThreshold{{Value: 0, Level: "normal", Label: "Stations reporting"}},
		},
	}
	alarms := buildAlarmTableWidget("ap-alarms", box{4, 12, 6, 3}, city, "Station alarms · µg/m³", airpulseSlotStation)
	alarms.Options["viewerFilters"] = true

	score := buildGaugeWidget("ap-score", box{0, 4, 9, 3}, station(AirpulseScoreKey), "Air score", AirpulseScoreKey, "", 0, 160)
	score.Options["thresholds"] = airpulseBands
	score.Options["showBandLabel"] = true
	score.Options["precision"] = 1
	score.Options["staleAfterSeconds"] = airpulseStaleSeconds

	legend := buildLabelWidget("ap-guide", box{0, 8, 5, 1},
		fmt.Sprintf("Air score (%% of demo limit) · Good below %g · Fair %g–%.1f · Poor %g–%.1f · Very poor %g+",
			airpulseBands[1].Value, airpulseBands[1].Value, airpulseBands[2].Value-0.1,
			airpulseBands[2].Value, airpulseBands[3].Value-0.1, airpulseBands[3].Value),
		"left", 13)
	limits := buildLabelWidget("ap-limits", box{8, 8, 5, 1},
		fmt.Sprintf("Demo limits (µg/m³) · Ozone %d · NO₂ %d · PM₂.₅ %d · PM₁₀ %d",
			airpulseOzoneLimit, airpulseNO2Limit, airpulsePM25Limit, airpulsePM10Limit),
		"left", 13)

	widgets := []dashboardWidget{
		officeAt(districtMap, "wide", box{0, 7, 0, 5}), officeAt(ranking, "wide", box{7, 9, 0, 4}),
		officeAt(reporting, "wide", box{0, 4, 5, 3}), officeAt(alarms, "wide", box{4, 12, 5, 3}),
		officeAt(score, "wide", box{0, 4, 8, 3}), officeAt(legend, "wide", box{7, 5, 4, 1}), officeAt(limits, "wide", box{12, 4, 4, 1}),
		officeAt(buildLabelWidget("ap-history-guide", box{4, 12, 11, 1},
			"Last 24 simulated hours   ·   One chart minute represents one simulated hour.", "left", 14),
			"wide", box{4, 12, 10, 1}),
	}
	for i, m := range []struct{ key, title, unit string }{
		{AirpulseTemperatureKey, "Temperature", "°C"},
		{AirpulseHumidityKey, "Relative humidity", "%"},
		{AirpulseWindKey, "Wind speed", "m/s"},
	} {
		card := buildLatestCardWidget("ap-weather-"+m.key, box{4 + i*4, 4, 9, 2}, station(m.key), m.title, m.key, m.unit, 1, false)
		card.Options["staleAfterSeconds"] = airpulseStaleSeconds
		widgets = append(widgets, officeAt(card, "wide", box{4 + i*4, 4, 8, 2}))
	}

	for i, pollutant := range []struct {
		key, title string
		limit, max float64
	}{
		{AirpulseOzoneKey, "Ozone", airpulseOzoneLimit, 150},
		{AirpulseNO2Key, "Nitrogen dioxide (NO₂)", airpulseNO2Limit, 160},
		{AirpulsePM25Key, "Fine particles (PM₂.₅)", airpulsePM25Limit, 35},
		{AirpulsePM10Key, "Inhalable particles (PM₁₀)", airpulsePM10Limit, 65},
	} {
		bands := []widgetThreshold{{Value: pollutant.limit, Level: SeverityMajor, Label: "Demo limit"}}
		chart := officeRoomLines("ap-history-"+pollutant.key, box{i * 4, 4, 12, 3}, station(pollutant.key),
			pollutant.title, pollutant.key, airpulseUnit, 0, pollutant.max, bands)
		chart.Options["maxSeries"] = 1
		chart.Options["precision"] = 1
		widgets = append(widgets, officeAt(chart, "wide", box{i * 4, 4, 11, 3}))
	}

	canvas := widgetlabCanvas()
	canvas.Grid.Columns = 16
	canvas.Depth = "solid"
	canvas.Breakpoints = map[string]int{"base": 0, "wide": officeWideMinWidth}
	raw, err := json.Marshal(dashboardDefinition{
		SchemaVersion: dashboardSchemaVersion,
		Title:         airpulseBoardTitle, Canvas: canvas, Slots: slots, Widgets: widgets,
		TimeRange: &dashboardTimeRange{DefaultSeconds: int(AirpulseDayLength.Seconds())},
	})
	if err != nil {
		return "", fmt.Errorf("marshal airpulse dashboard definition: %w", err)
	}
	return string(raw), nil
}
