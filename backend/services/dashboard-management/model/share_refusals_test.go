// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The person publishing a link reads these sentences. The part of the compiler that finds a
// widget's device is shared with other readers (core/boarddef) and answers with a code, so the
// whole text is pinned here, for every way a widget can fail to name one device.
func TestShareRefusalSentencesForAWidgetsData(t *testing.T) {
	const prefix = "this version cannot be published as a public link: "
	compile := func(typ, datasource string) error {
		_, _, err := compileSharePayload([]byte(`{"canvas":{"grid":{"columns":12}},
			"slots":{"dev":{"type":"device","defaultBinding":{"kind":"device","deviceToken":"pump-1"}},
			         "open":{"type":"device"},
			         "scoped":{"type":"device","scope":{"slot":"dev"},"defaultBinding":{"kind":"device","deviceToken":"pump-1"}},
			         "site":{"type":"anchor","defaultBinding":{"kind":"device","deviceToken":"pump-1"}},
			         "anchored":{"type":"device","defaultBinding":{"kind":"anchor"}}},
			"widgets":[{"id":"w","type":"` + typ + `","layout":{"base":{"mode":"grid","col":0,"row":0,"cols":4,"rows":2}}` + datasource + `}]}`))
		return err
	}
	require.NoError(t, compile("gauge", `,"datasource":{"kind":"slot","slot":"dev","measurements":["temp"]}`), "control")
	require.NoError(t, compile("timeseries-chart", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["a","b"]}`), "control")

	const noSlot = `widget "w" reads a slot with no fixed device`
	const count = `widget "w" names no measurement, or more than it can show`
	const names = `widget "w" names an invalid or repeated measurement`
	for name, tc := range map[string]struct{ typ, datasource, want string }{
		"label with data":     {"label", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp"]}`, `label "w" reads data`},
		"label with location": {"label", `,"datasource":{"location":{"a":1}}`, `label "w" reads data`},
		"no datasource":       {"gauge", ``, `widget "w" reads no device`},
		"location":            {"gauge", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp"],"location":{"a":1}}`, `widget "w" reads a location`},
		"unknown slot":        {"gauge", `,"datasource":{"kind":"slot","slot":"nope","measurements":["temp"]}`, noSlot},
		"unbound slot":        {"gauge", `,"datasource":{"kind":"slot","slot":"open","measurements":["temp"]}`, noSlot},
		"scoped slot":         {"gauge", `,"datasource":{"kind":"slot","slot":"scoped","measurements":["temp"]}`, noSlot},
		"slot of another type": {"gauge", `,"datasource":{"kind":"slot","slot":"site","measurements":["temp"]}`,
			noSlot},
		"slot bound to an anchor": {"gauge", `,"datasource":{"kind":"slot","slot":"anchored","measurements":["temp"]}`, noSlot},
		"fleet":                   {"gauge", `,"datasource":{"kind":"fleet","measurements":["temp"]}`, `widget "w" totals a group of devices, which a public link cannot show`},
		"another kind":            {"gauge", `,"datasource":{"kind":"group","measurements":["temp"]}`, `widget "w" reads "group", which has no fixed device`},
		"invalid device":          {"gauge", `,"datasource":{"kind":"device","deviceToken":"a b","measurements":["temp"]}`, `widget "w" names no valid device`},
		"invalid device and count": {"gauge", `,"datasource":{"kind":"device","deviceToken":"","measurements":[]}`,
			`widget "w" names no valid device`},
		"no measurement":   {"gauge", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":[]}`, count},
		"two on one value": {"gauge", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["a","b"]}`, count},
		"too many": {"timeseries-chart", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["a1","a2","a3","a4","a5","a6","a7","a8","a9","a10","a11","a12","a13","a14","a15","a16","a17","a18","a19","a20","a21"]}`,
			count},
		"repeated": {"timeseries-chart", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["a","a"]}`, names},
		"invalid":  {"gauge", `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":[""]}`, names},
	} {
		t.Run(name, func(t *testing.T) {
			require.EqualError(t, compile(tc.typ, tc.datasource), prefix+tc.want)
		})
	}
}
