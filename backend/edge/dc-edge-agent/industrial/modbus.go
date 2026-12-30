// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"os"
	"slices"
	"time"

	"github.com/grid-x/modbus"
	"golang.org/x/time/rate"
)

const (
	// maxRequestsPerSecond is for all endpoints of this agent together.
	maxRequestsPerSecond = 20
	modbusTimeout        = 3 * time.Second
)

// keepOpen is the longest interval over which a connection stays open between rounds. Equipment
// closes idle connections, and often has room for only a few.
const keepOpen = 10 * time.Second

// errNotRead marks the points of a round that were given up without asking for them.
var errNotRead = errors.New("not read: the connection or this unit failed earlier in the round")

// registerRead is one request: a run of registers with no gap in it, and the points it answers.
// Registers that no point names are never asked for, because on some equipment a read has effects.
type registerRead struct {
	unit         uint8
	table        string
	first, count int
	points       []int
}

func registerReads(points []Point) []registerRead {
	order := make([]int, len(points))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		p, q := points[a], points[b]
		if *p.Unit != *q.Unit {
			return int(*p.Unit) - int(*q.Unit)
		}
		if p.Table != q.Table {
			if p.Table < q.Table {
				return -1
			}
			return 1
		}
		return int(*p.Address) - int(*q.Address)
	})
	var reads []registerRead
	for _, i := range order {
		p := points[i]
		first, end := int(*p.Address), int(*p.Address)+p.Registers()
		if n := len(reads); n > 0 {
			r := &reads[n-1]
			joined := max(r.first+r.count, end) - r.first
			if r.unit == *p.Unit && r.table == p.Table && first <= r.first+r.count && joined <= maxReadRegisters {
				r.count, r.points = joined, append(r.points, i)
				continue
			}
		}
		reads = append(reads, registerRead{*p.Unit, p.Table, first, end - first, []int{i}})
	}
	return reads
}

// NewModbus returns the Modbus TCP driver. Every source it runs shares one request rate.
func NewModbus() Driver {
	limit := rate.NewLimiter(maxRequestsPerSecond, 1)
	return func(ctx context.Context, src Source, dial Dial, emit Emit) error {
		// The library wants an address. Ours is a label: dial knows the only one there is.
		handler := modbus.NewTCPClientHandler(src.Endpoint, modbus.WithDialer(
			func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }))
		handler.Timeout = modbusTimeout
		handler.IdleTimeout = -1 // the plan ends the connection, not a timer
		// No recovery inside the library: after any broken exchange there is a new connection, so a
		// late answer can never be taken for the next one.
		handler.LinkRecoveryTimeout, handler.ProtocolRecoveryTimeout = 0, 0
		defer handler.Close()
		client := modbus.NewClient(handler)
		reads := registerReads(src.Points)

		tick := time.NewTicker(time.Duration(min(src.IntervalSeconds, MaxIntervalSeconds)) * time.Second)
		defer tick.Stop()
		for {
			samples, failed := modbusRound(ctx, limit, handler, client, src.Points, reads)
			if err := emit(samples); err != nil {
				return err
			}
			if failed != nil {
				return failed
			}
			if src.IntervalSeconds > int(keepOpen/time.Second) {
				_ = handler.Close()
			}
			select { // a tick that passed during a slow round is skipped, not made up for
			case <-tick.C:
			default:
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
		}
	}
}

// modbusRound reads every point once. An answer that refuses a request is a fault of those points
// only. A unit that does not answer is left alone for the rest of the round, on a new connection, so
// one dead unit behind a gateway does not hide the others. The error is one that ends the round: the
// connection failed, or no unit answered at all.
func modbusRound(ctx context.Context, limit *rate.Limiter, handler *modbus.TCPClientHandler, client modbus.Client,
	points []Point, reads []registerRead) (samples []Sample, failed error) {
	answered := false
	silent := map[uint8]error{}
	for _, r := range reads {
		var data []byte
		err := errNotRead
		if failed == nil && silent[r.unit] == nil {
			// The permit comes last: connects that finish together must not send together.
			if failed = handler.Connect(ctx); failed == nil {
				failed = limit.Wait(ctx)
			}
			if failed == nil {
				handler.SetSlave(r.unit)
				read := client.ReadHoldingRegisters
				if r.table == "input" {
					read = client.ReadInputRegisters
				}
				data, err = read(ctx, uint16(r.first), uint16(r.count))
				var refused *modbus.Error
				switch {
				case err == nil, errors.As(err, &refused) && refused.FunctionCode&0x80 != 0:
					answered = true
				case errors.Is(err, os.ErrDeadlineExceeded):
					silent[r.unit] = err
					_ = handler.Close()
				default:
					failed = err
				}
			}
		}
		at := time.Now()
		for _, i := range r.points {
			s := Sample{Point: i, At: at, Err: err}
			if err == nil {
				s.Value = points[i].decode(data[2*(int(*points[i].Address)-r.first):])
			}
			samples = append(samples, s)
		}
	}
	if failed == nil && !answered {
		failed = silent[reads[0].unit]
	}
	return samples, failed
}

// decode reads the point from the front of b, which holds registers as they came off the wire.
func (p Point) decode(b []byte) float64 {
	var raw [4]byte
	n := 2 * p.Registers()
	copy(raw[:], b[:n])
	if p.ByteOrder == "little" {
		raw[0], raw[1], raw[2], raw[3] = raw[1], raw[0], raw[3], raw[2]
	}
	if p.WordOrder == "little" {
		raw[0], raw[1], raw[2], raw[3] = raw[2], raw[3], raw[0], raw[1]
	}
	short, long := binary.BigEndian.Uint16(raw[:]), binary.BigEndian.Uint32(raw[:])
	switch p.Type {
	case "int16":
		return float64(int16(short))
	case "uint16":
		return float64(short)
	case "int32":
		return float64(int32(long))
	case "uint32":
		return float64(long)
	case "float32":
		return float64(math.Float32frombits(long))
	}
	return math.NaN() // Parse admits no other type; NaN is never stored
}
