// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"encoding/binary"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// plc is a Modbus TCP server. answer gets each request and returns the whole reply; nil is silence.
type plc struct {
	answer func(request []byte) []byte
	conns  atomic.Int32
	closed atomic.Int32
}

func (p *plc) serve(c net.Conn) {
	p.conns.Add(1)
	defer p.closed.Add(1)
	defer c.Close()
	for {
		request := make([]byte, 12)
		if _, err := io.ReadFull(c, request); err != nil {
			return
		}
		reply := p.answer(request)
		if len(reply) == 0 {
			if reply != nil { // hang up
				return
			}
			continue
		}
		if _, err := c.Write(reply); err != nil {
			return
		}
	}
}

func (p *plc) dial(context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	go p.serve(server)
	return client, nil
}

// registers answers a request with value(address) for each register it asks for.
func registers(request []byte, value func(address int) uint16) []byte {
	first, count := int(binary.BigEndian.Uint16(request[8:])), int(binary.BigEndian.Uint16(request[10:]))
	reply := append([]byte{}, request[:8]...)
	binary.BigEndian.PutUint16(reply[4:], uint16(3+2*count))
	reply = append(reply, byte(2*count))
	for i := range count {
		reply = binary.BigEndian.AppendUint16(reply, value(first+i))
	}
	return reply
}

func same(address int) uint16 { return uint16(address) }

func points(t *testing.T, unitAddress ...int) (ps []Point) {
	t.Helper()
	for i := 0; i < len(unitAddress); i += 2 {
		unit, address := uint8(unitAddress[i]), uint16(unitAddress[i+1])
		ps = append(ps, Point{Unit: &unit, Table: "input", Address: &address, Type: "uint16"})
	}
	return ps
}

// rounds runs the driver over p inside a synctest bubble.
func rounds(t *testing.T, p *plc, seconds int, ps []Point) (got chan []Sample, ended chan error) {
	t.Helper()
	got, ended = make(chan []Sample, 16), make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		ended <- NewModbus()(ctx, Source{Endpoint: "press7", IntervalSeconds: seconds, Points: ps}, p.dial,
			func(s []Sample) error { got <- s; return nil })
	}()
	return got, ended
}

// brief writes a round as "point=value" or "point=x" for a failed read.
func brief(round []Sample) string {
	var out []string
	for _, s := range round {
		if s.Err != nil {
			out = append(out, fmt.Sprintf("%d=x", s.Point))
		} else {
			out = append(out, fmt.Sprintf("%d=%v", s.Point, s.Value))
		}
	}
	return strings.Join(out, " ")
}

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		wire, kind, bytes, words string
		want                     float64
	}{
		{"\xff\xfe", "int16", "", "", -2},
		{"\xff\xfe", "uint16", "big", "", 65534},
		{"\xfe\xff", "int16", "little", "", -2},
		{"\x01\x02\x03\x04", "uint32", "", "", 0x01020304},
		{"\x02\x01\x04\x03", "uint32", "little", "big", 0x01020304},
		{"\x03\x04\x01\x02", "uint32", "", "little", 0x01020304},
		{"\x04\x03\x02\x01", "uint32", "little", "little", 0x01020304},
		{"\xff\xff\xff\xf6", "int32", "", "", -10},
		{"\xff\xff\xff\xf6", "uint32", "", "", 4294967286},
		{"\xc1\x48\x00\x00", "float32", "", "", -12.5},
		{"\x00\x00\xc1\x48", "float32", "", "little", -12.5},
	} {
		p := Point{Type: c.kind, ByteOrder: c.bytes, WordOrder: c.words}
		require.Equal(t, c.want, p.decode([]byte(c.wire+"\x55\x55")), "%+v", c)
	}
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
	drivers := map[string]Driver{ModbusTCP: NewModbus()}
	_, err := Parse([]byte(plan(1)), "gw", drivers)
	require.NoError(t, err)
	_, err = Parse([]byte(plan(2)), "gw", drivers)
	require.ErrorContains(t, err, "more than 20 requests a second")
	_, err = Parse([]byte(strings.Replace(plan(2), `"intervalSeconds":1`, `"intervalSeconds":2`, 1)), "gw", drivers)
	require.NoError(t, err)
}

// Known registers of a controller on loopback become known values, through the site's list, the
// guarded dialer and the wire check. The request spans two ranges of the site that touch.
func TestModbusKnownValues(t *testing.T) {
	memory := map[int]uint16{9: 1, 10: 0xfffe, 11: 0, 12: 0xc148, 13: 7}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	p := &plc{answer: func(r []byte) []byte {
		return registers(r, func(a int) uint16 { return memory[a] + uint16(4-r[7])*100 })
	}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	s, out := supervise(t, NewModbus())
	require.NoError(t, json.Unmarshal([]byte(`[{"name":"press7","driver":"modbus-tcp","address":"`+l.Addr().String()+`","children":["m"],"registers":[
		{"unit":1,"table":"input","first":10,"last":11},{"unit":1,"table":"input","first":12,"last":13},{"unit":1,"table":"holding","first":13,"last":13}]}]`), &s.site.Endpoints))
	began := time.Now()
	s.Set(judged(t, s, `{"enabled":true,"sources":[{"endpoint":"press7","driver":"modbus-tcp","intervalSeconds":60,"points":[
		{"child":"m","metric":"signed","unit":1,"table":"input","address":10,"type":"int16"},
		{"child":"m","metric":"swapped","unit":1,"table":"input","address":11,"type":"float32","wordOrder":"little"},
		{"child":"m","metric":"scaled","unit":1,"table":"input","address":13,"type":"uint16","scale":0.5,"offset":-1},
		{"child":"m","metric":"holding","unit":1,"table":"holding","address":13,"type":"int16"}]}]}`), time.Hour)
	got := map[string]float64{}
	for range 4 {
		select {
		case r := <-out.got:
			got[r.Metric] = r.Value
			require.False(t, r.At.Before(began))
		case <-time.After(20 * time.Second):
			t.Fatalf("only %v", got)
		}
	}
	require.Equal(t, map[string]float64{"signed": -2, "swapped": -12.5, "scaled": 2.5, "holding": 107}, got)
}

// A unit that says nothing costs its own values and is asked once in a round. Its late answer meets
// a closed connection. A refusal costs the values of that request.
func TestModbusFaultsStayWhereTheyAre(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silent := true
		asked := 0
		p := &plc{answer: func(r []byte) []byte {
			switch {
			case r[6] == 2 && silent:
				asked++
				time.Sleep(modbusTimeout + time.Second)
			case r[6] == 3 && r[9] == 5:
				return append(append([]byte{}, r[:4]...), 0, 3, 3, 0x84, 2)
			}
			return registers(r, same)
		}}
		got, _ := rounds(t, p, 5, points(t, 1, 10, 2, 20, 2, 30, 3, 5, 3, 7))
		require.Equal(t, "0=10 1=x 2=x 3=x 4=7", brief(<-got))
		require.Equal(t, 1, asked)
		require.Equal(t, int32(2), p.conns.Load())
		silent = false
		require.Equal(t, "0=10 1=20 2=30 3=x 4=7", brief(<-got))
		require.Equal(t, int32(2), p.conns.Load())
	})
}

// What was read before the connection broke is kept; the rest of the round is failed reads, and the
// driver ends so that the supervisor waits before it connects again.
func TestModbusBrokenConnectionEndsTheRound(t *testing.T) {
	for name, reply := range map[string]func(r []byte) []byte{
		"hang up":        func([]byte) []byte { return []byte{} },
		"other function": func(r []byte) []byte { b := registers(r, same); b[7] = 3; return b },
		"other request":  func(r []byte) []byte { b := registers(r, same); b[1]++; return b },
		"other unit":     func(r []byte) []byte { b := registers(r, same); b[6]++; return b },
		"too few":        func(r []byte) []byte { b := registers(r, same); b[5], b[8] = 3, 0; return b[:9] },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &plc{answer: func(r []byte) []byte {
					if r[9] == 20 {
						return reply(r)
					}
					return registers(r, same)
				}}
				got, ended := rounds(t, p, 5, points(t, 1, 10, 1, 20, 1, 30))
				require.Equal(t, "0=10 1=x 2=x", brief(<-got))
				require.Error(t, <-ended)
				require.Equal(t, int32(1), p.conns.Load())
			})
		})
	}
	synctest.Test(t, func(t *testing.T) { // nobody answers at all
		p := &plc{answer: func([]byte) []byte { return nil }}
		got, ended := rounds(t, p, 5, points(t, 1, 10, 1, 20))
		require.Equal(t, "0=x 1=x", brief(<-got))
		require.Error(t, <-ended)
	})
}

// Rounds that take longer than the interval start at the next tick, never two at once or in a row
// to catch up, and each reading has the time of its own answer.
func TestSlowRoundsSkipTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		p := &plc{answer: func(r []byte) []byte {
			time.Sleep(1250 * time.Millisecond)
			return registers(r, same)
		}}
		got, _ := rounds(t, p, 1, points(t, 1, 10, 1, 20))
		for _, want := range []string{"1.25s 2.5s", "4.25s 5.5s", "7.25s 8.5s"} {
			round := <-got
			require.Equal(t, want, fmt.Sprint(round[0].At.Sub(began), " ", round[1].At.Sub(began)))
		}
		require.Equal(t, int32(1), p.conns.Load())
	})
}

// Between rounds that are far apart no connection stays open.
func TestLongIntervalsCloseTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &plc{answer: func(r []byte) []byte { return registers(r, same) }}
		got, _ := rounds(t, p, 60, points(t, 1, 10))
		for n := int32(1); n < 4; n++ {
			require.Equal(t, "0=10", brief(<-got))
			synctest.Wait()
			require.Equal(t, []int32{n, n}, []int32{p.conns.Load(), p.closed.Load()})
		}
	})
}

func TestSourcesShareTheRequestRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asked atomic.Int32
		p := &plc{answer: func(r []byte) []byte { asked.Add(1); return registers(r, same) }}
		driver := NewModbus()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var spread []int
		for i := range 50 {
			spread = append(spread, 1, 2*i)
		}
		for range 2 {
			go func() {
				_ = driver(ctx, Source{IntervalSeconds: 60, Points: points(t, spread...)}, p.dial, func([]Sample) error { return nil })
			}()
		}
		time.Sleep(2*time.Second + time.Millisecond)
		synctest.Wait()
		require.Equal(t, int32(2*maxRequestsPerSecond+1), asked.Load())
	})
}

// spy records what the library hands to the connection it was given, one entry per Write.
type spy struct {
	net.Conn
	writes *[][]byte
}

func (c spy) Write(b []byte) (int, error) {
	*c.writes = append(*c.writes, append([]byte{}, b...))
	return c.Conn.Write(b)
}

// short is a wire that takes part of a frame and calls it done.
type short struct{ net.Conn }

func (c short) Write(b []byte) (int, error) { return c.Conn.Write(b[:5]) }

// The wire check judges one Write at a time, so the library must send every request as one Write,
// also after a reconnect. After part of a frame nothing more goes out on that connection.
func TestEveryRequestIsOneWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		drop := true
		p := &plc{answer: func(r []byte) []byte {
			if drop && r[9] == 14 {
				drop = false
				return []byte{}
			}
			return registers(r, same)
		}}
		s, _ := supervise(t, nil)
		e := &s.site.Endpoints[0]
		var writes [][]byte
		connections := 0
		partial := make(chan []byte, 1)
		dial := func(context.Context) (net.Conn, error) {
			client, server := net.Pipe()
			connections++
			if connections == 2 {
				go func() { b, _ := io.ReadAll(server); partial <- b }()
				client = short{client}
			} else {
				go p.serve(server)
			}
			return spy{&readOnlyConn{Conn: client, endpoint: e, may: func() error { return nil }, unlink: func() bool { return true }}, &writes}, nil
		}
		driver := NewModbus()
		run := func(ctx context.Context) (samples []Sample, err error) {
			err = driver(ctx, Source{IntervalSeconds: 1, Points: points(t, 1, 10, 1, 14, 1, 18)}, dial,
				func(s []Sample) error { samples = s; return nil })
			return samples, err
		}
		got, err := run(t.Context()) // the controller hangs up on the second request
		require.Error(t, err)
		require.Equal(t, "0=10 1=x 2=x", brief(got))
		got, err = run(t.Context()) // the first request goes out in part
		require.ErrorIs(t, err, io.ErrShortWrite)
		require.Equal(t, "0=x 1=x 2=x", brief(got))
		require.Len(t, <-partial, 5) // and then the connection was closed
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		got, _ = run(ctx)
		require.Equal(t, "0=10 1=14 2=18", brief(got))
		require.Equal(t, 3, connections)
		require.Len(t, writes, 2+1+6)
		for _, w := range writes {
			require.True(t, allowedRequest(e, w), "% x", w)
		}
	})
}

// Connections that come up together do not send together.
func TestRequestRateHoldsAfterSlowConnects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asked atomic.Int32
		p := &plc{answer: func(r []byte) []byte { asked.Add(1); return registers(r, same) }}
		driver := NewModbus()
		up := make(chan struct{})
		for range 8 {
			go func() {
				_ = driver(t.Context(), Source{IntervalSeconds: 60, Points: points(t, 1, 10)}, func(ctx context.Context) (net.Conn, error) {
					<-up
					return p.dial(ctx)
				}, func([]Sample) error { return nil })
			}()
		}
		time.Sleep(400 * time.Millisecond)
		close(up)
		synctest.Wait()
		require.Equal(t, int32(1), asked.Load())
		time.Sleep(time.Second)
		synctest.Wait()
		require.Equal(t, int32(8), asked.Load())
	})
}
