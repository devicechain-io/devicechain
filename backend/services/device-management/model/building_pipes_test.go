// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const flowPipe = `{"key":"line","label":" Feed ","floorKey":"g","diameter":0.01,` +
	`"from":{"equipmentKey":"p1","port":"out"},"to":{"equipmentKey":"v1","port":"in"},` +
	`"bends":[[6.0005,2,2]],"binding":{"device":{"id":"43","token":"meter"},"metricKey":"flow","thresholds":[],"staleAfterSeconds":60}}`

func pipeDoc(raw string, pipes ...string) string {
	valve := strings.NewReplacer("p1", "v1", "pump", "valve", "[1,2,1]", "[3,3,0]", "[0.1,10,2]", "[1,2,1]", ":90,", ":0,").Replace(pumpBody)
	doc := equipmentDoc(raw, pumpBody, valve)
	return strings.TrimSuffix(doc, "}") + `,"pipes":[` + strings.Join(pipes, ",") + `]}`
}

func TestPipeRoundTrip(t *testing.T) {
	_, doc, err := readBuildingDocument([]byte(pipeDoc(planWith(squareRoom), flowPipe)), true)
	require.NoError(t, err)
	require.Contains(t, string(doc), `"bends":[[6.001,2,2]]`)
	require.Contains(t, string(doc), `"metricKey":"flow","onAt":1`)
	_, again, err := readBuildingDocument(doc, false)
	require.NoError(t, err)
	require.Equal(t, doc, again)
}

func TestPipeVersionShape(t *testing.T) {
	for _, raw := range []string{planDraft, string(planBytes(t, twoFloors(t, planDraft)))} {
		_, _, err := readBuildingDocument([]byte(strings.TrimSuffix(raw, "}")+`,"pipes":[]}`), false)
		require.Error(t, err)
	}
}

func TestV3WithoutPipesBytes(t *testing.T) {
	want := equipmentDoc(strings.NewReplacer(`"token":"site","id":"91"`, `"id":"91","token":"site"`,
		" Ground ", "Ground", " G ", "G").Replace(planDraft))
	_, doc, err := readBuildingDocument([]byte(want), false)
	require.NoError(t, err)
	require.Equal(t, want, string(doc))
}

func TestPipeInvalid(t *testing.T) {
	raw := pipeDoc(planWith(squareRoom), flowPipe)
	for _, pair := range [][2]string{
		{`"pipes"`, `"pipes":[],"pipes"`}, {`"line"`, `"bad/"`}, {" Feed ", " "},
		{`"diameter":0.01`, `"diameter":0.009`}, {`"diameter":0.01`, `"diameter":1.001`},
		{`"v1","port"`, `"missing","port"`}, {`"v1","port"`, `"p1","port"`},
		{"[6.0005,2,2]", "[1,2]"}, {"[6.0005,2,2]", "[1,2,3,4]"}, {"[6.0005,2,2]", "[1,2,-0.001]"},
		{"[6.0005,2,2]", "[1,2,3.001]"}, {"[6.0005,2,2]", "[11,2,1]"},
		{`"flow"`, `" "`}, {`"flow"`, `"flow","min":0,"max":1`},
	} {
		_, _, err := readBuildingDocument([]byte(strings.Replace(raw, pair[0], pair[1], 1)), false)
		require.Error(t, err, "%s → %s", pair[0], pair[1])
	}
}

func TestPipeDanglingPort(t *testing.T) {
	pipe := strings.Replace(flowPipe, "out", "missing", 1)
	_, _, err := readBuildingDocument([]byte(pipeDoc(planWith(squareRoom), pipe)), false)
	require.ErrorContains(t, err, "port")
}

func TestPipeCollapsedSegment(t *testing.T) {
	for _, bends := range []string{"[4,2,0],[4,2,0.0004]", "[3,2,0.5004]"} {
		pipe := strings.Replace(flowPipe, "[6.0005,2,2]", bends, 1)
		_, _, err := readBuildingDocument([]byte(pipeDoc(planWith(squareRoom), pipe)), false)
		require.ErrorContains(t, err, "zero length")
	}
}

func TestPipeClockwiseYaw(t *testing.T) {
	// Pump centre (1,2), half-depth 5, clockwise 90° from +y.
	pipe := strings.Replace(flowPipe, "[6.0005,2,2]", "[6,2,2]", 1)
	_, _, err := readBuildingDocument([]byte(pipeDoc(planWith(squareRoom), pipe)), true)
	require.ErrorContains(t, err, "zero length")
}

func TestPipeCrossFloor(t *testing.T) {
	raw := pipeDoc(string(planBytes(t, twoFloors(t, planWith(squareRoom)))), flowPipe)
	raw = strings.NewReplacer(`"schemaVersion":2`, `"schemaVersion":3`,
		`"floorKey":"g","roomKey":"a","base":[3`, `"floorKey":"upper","roomKey":"b","base":[3`).Replace(raw)
	_, _, err := readBuildingDocument([]byte(raw), true)
	require.ErrorContains(t, err, "floor")
}

func TestPipeDuplicateKey(t *testing.T) {
	for _, pipe := range []string{strings.Replace(flowPipe, "line", "p1", 1), flowPipe + "," + flowPipe} {
		_, _, err := readBuildingDocument([]byte(pipeDoc(planWith(squareRoom), pipe)), false)
		require.ErrorContains(t, err, "duplicate pipe")
	}
}

func TestPipeSegmentBudget(t *testing.T) {
	var pipes []string
	for i := range 101 {
		pipes = append(pipes, strings.Replace(flowPipe, "line", fmt.Sprint("line", i), 1))
	}
	var bends []string
	for i := range 15 {
		bends = append(bends, fmt.Sprintf("[4,2,%.1f]", float64(i)/10))
	}
	doc := func(n int) []byte {
		return []byte(pipeDoc(planWith(squareRoom), pipes[:n]...))
	}
	_, _, err := readBuildingDocument(doc(100), true)
	require.NoError(t, err)
	_, _, err = readBuildingDocument(doc(101), true)
	require.ErrorContains(t, err, "100 pipes")
	long := strings.Replace(flowPipe, "[6.0005,2,2]", strings.Join(bends, ","), 1)
	_, _, err = readBuildingDocument([]byte(pipeDoc(planWith(squareRoom), long)), true)
	require.ErrorContains(t, err, "14 bends")
	for i := range 100 {
		pipes[i] = strings.Replace(pipes[i], "[6.0005,2,2]", strings.Join(bends[:9], ","), 1)
	}
	_, _, err = readBuildingDocument(doc(100), true)
	require.NoError(t, err)
	pipes[0] = strings.Replace(pipes[0], strings.Join(bends[:9], ","), strings.Join(bends[:10], ","), 1)
	_, _, err = readBuildingDocument(doc(100), true)
	require.ErrorContains(t, err, "segments")
}
