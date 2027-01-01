// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const press = `{"enabled":true,"sources":[{"endpoint":"press7","driver":"modbus-tcp","intervalSeconds":5,"points":[
	{"child":"press7-motor","metric":"temperatureC","unit":1,"table":"input","address":12,"type":"uint16","scale":0.5,"offset":1}]}]}`

func TestParse(t *testing.T) {
	drivers := map[string]Driver{ModbusTCP: func(context.Context, Source, Dial, Emit) error { return nil }}
	parse := func(raw string) (*Plan, error) { return Parse([]byte(raw), "gw1", drivers) }
	p, err := parse(press)
	require.NoError(t, err)
	require.True(t, p.reads())
	for _, raw := range []string{"", "{}"} {
		p, err := parse(raw)
		require.NoError(t, err)
		require.Nil(t, p)
	}
	p, err = parse(strings.Replace(press, "true", "false", 1))
	require.NoError(t, err)
	require.False(t, p.reads())
	_, err = Parse([]byte(press), "gw1", nil)
	require.ErrorIs(t, err, ErrUnsupported)

	point := press[strings.Index(press, `{"child"`) : strings.LastIndex(press, "}]}]}")+1]
	source := press[strings.Index(press, `{"endpoint"`) : strings.LastIndex(press, "}]}")+1]
	many := strings.Repeat(point+",", MaxPoints)
	for i := range MaxPoints {
		many = strings.Replace(many, `"temperatureC"`, fmt.Sprintf(`"m%d"`, i), 1)
	}
	for _, c := range []struct{ old, new, want string }{
		{`"press7-motor"`, `"gw1"`, "sources[0].points[0].child is the gateway itself"},
		{`"press7-motor"`, `"a.b"`, "child is not a valid"},
		{`"enabled":true,`, ``, "enabled must be"},
		{`"enabled"`, `"url":"http://10.0.0.1","enabled"`, "unknown setting"},
		{`"enabled"`, `"Enabled"`, "unknown setting"},
		{`"unit":1`, `"unit":1,"unit":2`, "must be an object"},
		{`"unit":1`, `"unit":256`, "wrong type"},
		{`"unit":1,`, ``, "unit is required"},
		{`"address":12,`, ``, "address is required"},
		{`"address":12`, `"address":-1`, "wrong type"},
		{`"address":12,"type":"uint16"`, `"address":65535,"type":"int32"`, "past the last register"},
		{`"uint16"`, `"int64"`, "type is not supported"},
		{`"input"`, `"coil"`, "table must be"},
		{`"scale":0.5`, `"scale":0`, "scale must not be 0"},
		{`"scale":0.5`, `"scale":1e999`, "must be an object"},
		{`"scale":0.5`, `"wordOrder":"little"`, "wordOrder needs"},
		{`"scale":0.5`, `"byteOrder":"middle"`, "byteOrder and wordOrder"},
		{`"temperatureC"`, `""`, "metric must be"},
		{`"temperatureC"`, `"a\u0007"`, "metric must be"},
		{`"modbus-tcp"`, `"opc-ua"`, "driver is not one"},
		{`"press7"`, `"10.0.0.1:502"`, "endpoint is not a valid alias"},
		{`:5,`, `:0,`, "intervalSeconds must be"},
		{`:5,`, `:86401,`, "intervalSeconds must be"},
		{point, ``, "points is empty"},
		{point, point + "," + point, "points[1] writes a child's metric"},
		{point, many + point, "a plan has at most"},
		{source, source + "," + source, "sources[1].endpoint is used twice"},
		{source, strings.Repeat(source+",", MaxSources) + source, "1 to 8"},
		{source, ``, "1 to 8"},
	} {
		raw := strings.Replace(press, c.old, c.new, 1)
		require.NotEqual(t, press, raw, c.old)
		_, err := parse(raw)
		require.ErrorContains(t, err, c.want, "%s -> %s", c.old, c.new)
	}
	for _, raw := range []string{"null", "[]", "1", `{"x":"` + strings.Repeat("x", MaxPlanBytes) + `"}`} {
		_, err := parse(raw)
		require.ErrorContains(t, err, "must be an object", raw[:1])
	}
}

func points(t *testing.T, unitAddress ...int) (ps []Point) {
	t.Helper()
	for i := 0; i < len(unitAddress); i += 2 {
		unit, address := uint8(unitAddress[i]), uint16(unitAddress[i+1])
		ps = append(ps, Point{Unit: &unit, Table: "input", Address: &address, Type: "uint16"})
	}
	return ps
}

// A request never asks for a register that no point names, never splits a value, and stays in bounds.
func TestRegisterReads(t *testing.T) {
	ps := points(t, 1, 12, 1, 10, 1, 14, 2, 15, 1, 11, 1, 11)
	ps[4].Type = "float32" // 11 and 12
	holding := points(t, 1, 13)[0]
	holding.Table = "holding"
	require.Equal(t, []registerRead{
		{1, "holding", 13, 1, []int{6}},
		{1, "input", 10, 3, []int{1, 4, 5, 0}},
		{1, "input", 14, 1, []int{2}},
		{2, "input", 15, 1, []int{3}},
	}, registerReads(append(ps, holding)))

	var long []int
	for i := range 101 {
		long = append(long, 1, i)
	}
	ps = points(t, long...)
	ps[99].Type = "uint32" // 99 and 100
	reads := registerReads(ps)
	require.Len(t, reads, 2)
	require.Equal(t, []int{0, 99, 99, 2}, []int{reads[0].first, reads[0].count, reads[1].first, reads[1].count})
}

func TestPlanWithinTheRequestRate(t *testing.T) {
	plan := func(gap int) string {
		var ps []string
		for i := range 21 {
			ps = append(ps, fmt.Sprintf(`{"child":"m","metric":"%d","unit":1,"table":"input","address":%d,"type":"uint16"}`, i, i*gap))
		}
		return `{"enabled":true,"sources":[{"endpoint":"e","driver":"modbus-tcp","intervalSeconds":1,"points":[` + strings.Join(ps, ",") + `]}]}`
	}
	drivers := map[string]Driver{ModbusTCP: func(context.Context, Source, Dial, Emit) error { return nil }}
	_, err := Parse([]byte(plan(1)), "gw", drivers)
	require.NoError(t, err)
	_, err = Parse([]byte(plan(2)), "gw", drivers)
	require.ErrorContains(t, err, "more than 20 requests a second")
	_, err = Parse([]byte(strings.Replace(plan(2), `"intervalSeconds":1`, `"intervalSeconds":2`, 1)), "gw", drivers)
	require.NoError(t, err)
}
