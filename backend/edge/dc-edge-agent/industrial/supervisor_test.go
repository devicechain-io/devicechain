// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
)

const press = `{"enabled":true,"sources":[{"endpoint":"press7","driver":"modbus-tcp","intervalSeconds":5,"points":[
	{"child":"press7-motor","metric":"temperatureC","unit":1,"table":"input","address":12,"type":"uint16","scale":0.5,"offset":1}]}]}`

type sink struct{ got chan Reading }

func (s sink) take(_ context.Context, readings []Reading) (int, error) {
	for _, r := range readings {
		s.got <- r
	}
	return len(readings), nil
}

func supervise(t *testing.T, d Driver) (*Supervisor, sink) {
	t.Helper()
	out := sink{make(chan Reading, 64)}
	s := New("gw1", site(t, "127.0.0.1:1"), map[string]Driver{ModbusTCP: d}, out.take, func() bool { return false }, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { s.Set(nil, 0) })
	return s, out
}

func site(t *testing.T, address string) Site {
	t.Helper()
	unit, first, last := uint8(1), uint16(10), uint16(19)
	return Site{StopFile: filepath.Join(t.TempDir(), "stop"), Endpoints: []config.IndustrialEndpoint{{
		Name: "press7", Driver: ModbusTCP, Address: address, Children: []string{"press7-motor", "press7-pump"},
		Registers: []config.RegisterRange{{Unit: &unit, Table: "input", First: &first, Last: &last}},
	}}}
}

func judged(t *testing.T, s *Supervisor, raw string) *Plan {
	t.Helper()
	p, err := s.Judge([]byte(raw))
	require.NoError(t, err)
	return p
}

// A read that was under way when its plan ended comes back late, from a worker that ignores being
// told to stop. What it read must go nowhere, and its successor must not start beside it.
func TestOldWorkerEmitsNothing(t *testing.T) {
	for _, next := range []string{"", strings.ReplaceAll(press, "press7-motor", "press7-pump")} {
		t.Run(fmt.Sprintf("replaced=%t", next != ""), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release, late := make(chan struct{}), make(chan error, 1)
				workers := 0
				s, out := supervise(t, func(ctx context.Context, _ Source, _ Dial, emit Emit) error {
					workers++
					if workers == 1 {
						<-release
						late <- emit([]Sample{{At: time.Now(), Value: 40}})
						return nil
					}
					_ = emit([]Sample{{At: time.Now(), Value: 50}})
					<-ctx.Done()
					return nil
				})
				s.Set(judged(t, s, press), time.Hour)
				synctest.Wait()
				s.Set(judged(t, s, next), time.Hour)
				require.Equal(t, 1, workers)
				if next != "" {
					require.Equal(t, HaltedStopping, s.Halted())
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go s.Watch(ctx)
				close(release)
				require.ErrorIs(t, <-late, ErrStopped)
				require.Empty(t, out.got)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				require.Empty(t, s.Halted())
				if next != "" {
					require.Len(t, s.Changed(), 1)
					require.Equal(t, "press7-pump", (<-out.got).Child)
				}
				require.Empty(t, out.got)
			})
		})
	}
}

// Ending a plan waits for the value that is on its way out. (Real time: a goroutine that waits for
// a lock does not let a synctest clock advance.)
func TestEndingWaitsForTheSink(t *testing.T) {
	s, _ := supervise(t, func(ctx context.Context, _ Source, _ Dial, emit Emit) error {
		_ = emit([]Sample{{At: time.Now(), Value: 1}})
		<-ctx.Done()
		return nil
	})
	inSink := make(chan struct{})
	var stored atomic.Bool
	s.sink = func(context.Context, []Reading) (int, error) {
		close(inSink)
		time.Sleep(100 * time.Millisecond)
		stored.Store(true)
		return 1, nil
	}
	s.Set(judged(t, s, press), time.Hour)
	<-inSink
	s.joinWait = 0 // only the fence can make it wait
	s.Set(nil, 0)
	require.True(t, stored.Load())
}

func TestPlanEndsWithItsLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, out := supervise(t, func(ctx context.Context, _ Source, _ Dial, emit Emit) error {
			for ctx.Err() == nil {
				_ = emit([]Sample{{At: time.Now(), Value: 1}})
				select {
				case <-ctx.Done():
				case <-time.After(time.Hour):
				}
			}
			return nil
		})
		s.sink = func(context.Context, []Reading) (int, error) { out.got <- Reading{}; return 1, nil }
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.Watch(ctx)
		s.Set(judged(t, s, press), 3*time.Hour-time.Minute)
		time.Sleep(10 * time.Hour)
		require.Len(t, out.got, 3)
		require.Equal(t, HaltedExpired, s.Halted())
		require.Len(t, s.Changed(), 1)
		s.Renew(time.Hour)
		require.Empty(t, s.Halted())
		time.Sleep(time.Minute)
		require.Len(t, out.got, 4)
	})
}

func TestFailedReadIsNotAValue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, out := supervise(t, func(ctx context.Context, _ Source, _ Dial, emit Emit) error {
			at := time.Now()
			_ = emit([]Sample{
				{Value: 7, At: at, Err: errors.New("timeout")}, {Value: math.NaN(), At: at},
				{Value: math.Inf(1), At: at}, {Value: 3e12, At: at}, {Value: -3e12, At: at},
				{Point: 1, Value: 7, At: at}, {Point: -1, Value: 7, At: at}, {Value: 7}, {Value: 20, At: at},
			})
			<-ctx.Done()
			return nil
		})
		s.Set(judged(t, s, press), time.Hour)
		synctest.Wait()
		require.Len(t, out.got, 1)
		require.Equal(t, 11.0, (<-out.got).Value)
		kept, faults := s.Counts()
		require.Equal(t, int64(1), kept)
		require.Equal(t, int64(8), faults)
	})
}

// What could not be kept is lost and counted. It is not kept for the next round.
func TestFailedWriteIsNotRepeated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		round := 0
		s, _ := supervise(t, func(ctx context.Context, _ Source, _ Dial, emit Emit) error {
			round++
			if err := emit([]Sample{{Value: float64(round), At: time.Now()}}); err != nil {
				return err
			}
			<-ctx.Done()
			return nil
		})
		var offered []float64
		s.sink = func(_ context.Context, r []Reading) (int, error) {
			offered = append(offered, r[0].Value)
			if len(offered) == 1 {
				return 0, errors.New("disk")
			}
			return 1, nil
		}
		s.Set(judged(t, s, press), time.Hour)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Equal(t, []float64{1.5, 2}, offered)
		kept, faults := s.Counts()
		require.Equal(t, []int64{1, 2}, []int64{kept, faults}, "the lost reading and the driver's failure")
	})
	require.Less(t, SinkWait, New("gw1", Site{}, nil, nil, nil, nil).joinWait)
}

func TestFailingDriverRunsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runs := 0
		s, _ := supervise(t, func(context.Context, Source, Dial, Emit) error {
			if runs++; runs%2 == 0 {
				panic("bad frame")
			}
			return errors.New("connection refused")
		})
		s.Set(judged(t, s, press), 2*time.Hour)
		time.Sleep(time.Hour)
		synctest.Wait()
		require.Greater(t, runs, 50)
		require.Less(t, runs, 130)
	})
}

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

// While the spool belongs to other devices nothing is read at all.
func TestNothingIsReadWhileTheSpoolIsCrowded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var crowded atomic.Bool
		reading := false
		s, _ := supervise(t, func(ctx context.Context, _ Source, _ Dial, _ Emit) error {
			reading = true
			<-ctx.Done()
			reading = false
			return nil
		})
		s.crowded = crowded.Load
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.Watch(ctx)
		crowded.Store(true)
		s.Set(judged(t, s, press), time.Hour) // not even until the first look of Watch
		for range 2 {
			synctest.Wait()
			require.False(t, reading)
			require.Equal(t, HaltedSpool, s.Halted())
			require.True(t, s.Paused())
			crowded.Store(false)
			time.Sleep(1100 * time.Millisecond)
			synctest.Wait()
			require.True(t, reading)
			require.Empty(t, s.Halted())
			require.False(t, s.Paused())
			crowded.Store(true)
			time.Sleep(1100 * time.Millisecond)
		}
	})
}

func TestKeptPartOfARoundIsCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := supervise(t, func(ctx context.Context, _ Source, _ Dial, emit Emit) error {
			require.Error(t, emit([]Sample{{At: time.Now()}, {At: time.Now()}, {At: time.Now()}}))
			<-ctx.Done()
			return nil
		})
		s.sink = func(context.Context, []Reading) (int, error) { return 2, errors.New("disk") }
		s.Set(judged(t, s, press), time.Hour)
		synctest.Wait()
		kept, faults := s.Counts()
		require.Equal(t, []int64{2, 1}, []int64{kept, faults})
	})
}
