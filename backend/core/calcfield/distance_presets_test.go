// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The Console's "distance from average" formulas, as its own test writes them to be
// (unusual-reading.test.ts compares the same file). Each must compile and give the distance of the
// reading from a mean that includes it, whichever side of the mean the reading is on.
func TestConsoleDistanceFormulas(t *testing.T) {
	raw, err := os.ReadFile("testdata/distance-presets.txt")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(raw), "\r", "")), "\n")
	require.Len(t, lines, 5)
	types := map[string]Type{"DOUBLE": Double, "INTEGER": Integer}
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		require.Len(t, fields, 4, line)
		key, formula := fields[0], fields[3]
		p, err := NewPlan([]Input{{Key: key, Type: types[fields[1]]}}, []Definition{def("gap", formula, Double)})
		require.NoError(t, err, formula)
		require.Empty(t, p.Problems(), formula)
		f := p.Step(0).Formula
		window, ok := f.Window()
		require.True(t, ok, formula)
		require.Equal(t, key, window.Metric, formula)
		length, err := time.ParseDuration(fields[2])
		require.NoError(t, err)
		require.Equal(t, length, window.Length, formula)
		w := NewAverageWindow(length)
		// 20, 20, 32 and then 8: the means are 20, 20, 24 and 20.
		for i, tc := range [][2]string{{"20", "0"}, {"20", "0"}, {"32", "8"}, {"8", "12"}} {
			s := fill(t, p, map[string]string{key: tc[0]})
			got, emit := f.EvalWindow(s, time.Unix(int64(i)*10, 0), w)
			s.Release()
			require.True(t, emit, formula)
			require.Equal(t, tc[1], got.Value, "%s, reading %d", formula, i)
		}
	}
}
