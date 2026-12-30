// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/gopcua/opcua/ua"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
)

const line = `{"enabled":true,"sources":[{"endpoint":"line","driver":"opc-ua","intervalSeconds":1,"points":[` +
	`{"child":"line-motor","metric":"one","namespace":"urn:line1","node":"s=Temperature","scale":10},` +
	`{"child":"line-motor","metric":"two","namespace":"urn:line2","node":"s=Temperature"}]}]}`

func TestUAPlan(t *testing.T) {
	s, o := uaSite(t, "127.0.0.1:1", "", party{})
	p := judged(t, s, line)
	require.Equal(t, config.OPCUANode{Namespace: uaLine1, ID: "s=Temperature"}, p.Sources[0].Points[0].node())
	require.Equal(t, 1, p.Sources[0].requests())
	for _, c := range []struct{ old, new, want string }{
		{`"scale":10`, `"unit":1`, "points[0].unit, table"},
		{`"scale":10`, `"type":"int16"`, "points[0].unit, table"},
		{`"scale":10`, `"scale":0`, "points[0].scale"},
		{`"namespace":"urn:line1",`, ``, "points[0].namespace and node"},
		{`s=Temperature`, `ns=2;s=Temperature`, "points[0].namespace and node"},
		{`s=Temperature`, `s=Pressure`, "points[0] reads a node that is not on the site's list"},
		{`urn:line1`, `urn:line3`, "points[0] reads a node that is not on the site's list"},
		{`line-motor`, `line-pump`, "child is not on the site's list"},
		{`opc-ua`, `modbus-tcp`, "points[0].namespace and node are for OPC UA only"},
	} {
		raw := strings.Replace(line, c.old, c.new, 1)
		require.NotEqual(t, line, raw)
		_, err := s.Judge([]byte(raw))
		require.ErrorContains(t, err, c.want)
	}
	o.Nodes = nil
	_, err := s.Judge([]byte(line))
	require.Error(t, err)
	require.Equal(t, 3, Source{Driver: OPCUA, Points: make([]Point, 201)}.requests())
}

func TestUANumbers(t *testing.T) {
	for _, v := range []any{int8(7), uint8(7), int16(7), uint16(7), int32(7), uint32(7), int64(7), uint64(7), float32(7), float64(7)} {
		n, err := number(&ua.DataValue{Value: ua.MustVariant(v)})
		require.NoError(t, err, "%T", v)
		require.Equal(t, 7.0, n)
	}
	for _, v := range []any{true, "7", time.Now(), []float64{7}, []uint8{7}, []int32{7, 8}, ua.StatusCode(7), math.NaN(), math.Inf(1), float32(math.Inf(-1))} {
		_, err := number(&ua.DataValue{Value: ua.MustVariant(v)})
		require.Error(t, err, "%T", v)
	}
	_, err := number(&ua.DataValue{})
	require.Error(t, err)
	const goodAtItsHighLimit = ua.StatusCode(0x00000600)
	for _, status := range []ua.StatusCode{ua.StatusBad, ua.StatusUncertain, ua.StatusUncertainLastUsableValue, ua.StatusGoodLocalOverride, goodAtItsHighLimit} {
		_, err := number(&ua.DataValue{Value: ua.MustVariant(7.0), Status: status})
		require.Error(t, err, "%x", uint32(status))
	}
}

func next(t *testing.T, out sink) Reading {
	t.Helper()
	select {
	case r := <-out.got:
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("no reading")
	}
	return Reading{}
}

// From the plan to the readings: a point that is Bad stores nothing and does not stop the others,
// and after a restart with the namespaces in another order each value is still its own.
func TestUAReadsAcrossARestart(t *testing.T) {
	who := newParty(t, "server", time.Now().Add(time.Hour))
	elsewhere, strayed := controller(t)
	u := startUA(t, who, "", elsewhere, uaLine1, uaLine2)
	s, _ := uaSite(t, u.address, who.cert, who)
	out := sink{make(chan Reading, 64)}
	s.sink = out.take
	s.Set(judged(t, s, line), time.Hour)
	pair := func() {
		one, two := next(t, out), next(t, out)
		require.Equal(t, []any{"one", 10.0, "two", 2.0}, []any{one.Metric, one.Value, two.Metric, two.Value})
	}
	pair()
	pair()
	require.Equal(t, int32(1), u.accepted.Load(), "one session for all rounds")

	s.Set(nil, 0)
	require.NoError(t, u.Close())
	for len(out.got) > 0 {
		<-out.got
	}
	u = startUA(t, who, u.address, elsewhere, uaLine2, uaLine1)
	s.Set(judged(t, s, line), time.Hour)
	pair()
	u.add("urn:new3") // the numbers may have moved under an open session: it starts over
	pair()
	require.Eventually(t, func() bool { return u.accepted.Load() == 2 }, 10*time.Second, 10*time.Millisecond)
	pair()

	_, before := s.Counts()
	u.spoil(uaLine1)
	require.Eventually(t, func() bool { _, now := s.Counts(); return now >= before+2 }, 10*time.Second, 10*time.Millisecond)
	for len(out.got) > 0 {
		<-out.got
	}
	for range 2 {
		require.Equal(t, "two", next(t, out).Metric)
	}
	require.Empty(t, strayed)
	s.Set(nil, 0) // the server waits for its clients to leave
}

// A session is not kept over a long interval, nor over one the server will not keep it for.
func TestUALongIntervalsCloseTheSession(t *testing.T) {
	who := newParty(t, "server", time.Now().Add(time.Hour))
	u := startUA(t, who, "", "127.0.0.1:1", uaLine1, uaLine2)
	s, _ := uaSite(t, u.address, who.cert, who)
	for i, c := range []struct {
		seconds int
		revised time.Duration
		closed  bool
	}{{301, 0, true}, {60, 30 * time.Second, true}, {60, 0, false}} {
		u.revised.Store(int64(c.revised))
		before := u.ended.Load()
		s.Set(judged(t, s, strings.Replace(line, `"intervalSeconds":1`, fmt.Sprintf(`"intervalSeconds":%d`, c.seconds), 1)), time.Hour)
		require.Eventually(t, func() bool { kept, _ := s.Counts(); return kept == int64(2*(i+1)) }, 10*time.Second, 10*time.Millisecond)
		if c.closed {
			require.Eventually(t, func() bool { return u.ended.Load() == before+1 }, 10*time.Second, 10*time.Millisecond)
		}
		s.Set(nil, 0)
		if !c.closed {
			require.Equal(t, before, u.ended.Load())
		}
	}
}
