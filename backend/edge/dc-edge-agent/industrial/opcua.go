// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"time"

	"github.com/gopcua/opcua/ua"
	"golang.org/x/time/rate"

	"github.com/devicechain-io/dc-edge-agent/config"
)

// uaKeepOpen is the longest interval over which a session stays open between rounds. Opening one
// is hard work for a small controller, and each open one takes one of its few places.
const uaKeepOpen = 5 * time.Minute

func newOPCUA(limit *rate.Limiter) Driver {
	return func(ctx context.Context, src Source, dial Dial, emit Emit) error {
		var session *uaSession
		end := func() {
			if session != nil {
				session.close()
				session = nil
			}
		}
		defer end()
		tick := time.NewTicker(src.interval())
		defer tick.Stop()
		for {
			var failed error
			if session == nil {
				session, failed = dialSession(ctx, dial, limit, 2*min(src.interval(), uaKeepOpen)+4*uaTimeout)
			}
			samples, err := uaRound(ctx, session, src.Points, failed)
			if err := emit(samples); err != nil {
				return err
			}
			if err != nil {
				return err
			}
			if src.interval() > uaKeepOpen || src.interval() >= session.revised {
				end()
			}
			var broken <-chan error
			if session != nil {
				broken = session.broken
			}
			if err := nextRound(ctx, tick, broken); err != nil {
				return err
			}
		}
	}
}

func dialSession(ctx context.Context, dial Dial, limit *rate.Limiter, idle time.Duration) (*uaSession, error) {
	conn, err := dial(ctx)
	if err != nil {
		return nil, err
	}
	c, ok := conn.(*uaConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("the endpoint is not set up for %s", OPCUA)
	}
	return openSession(ctx, c, limit, idle)
}

// uaRound reads every point once. After the first failure the rest are not asked for. A bad answer
// for one node is a fault of that point only.
func uaRound(ctx context.Context, session *uaSession, points []Point, failed error) ([]Sample, error) {
	samples := make([]Sample, 0, len(points))
	for part := range slices.Chunk(points, maxReadNodes) {
		var values []*ua.DataValue
		if failed == nil {
			nodes := make([]config.OPCUANode, len(part))
			for i, p := range part {
				nodes[i] = p.node()
			}
			values, failed = session.read(ctx, nodes)
		}
		at := time.Now()
		for i := range part {
			s := Sample{Point: len(samples), At: at, Err: failed}
			if failed == nil {
				s.Value, s.Err = number(values[i])
			}
			samples = append(samples, s)
		}
	}
	return samples, failed
}

// number takes one number of plain Good quality and nothing else. Uncertain is not good enough, and
// neither is Good with a remark, such as a value somebody set by hand or one stuck at its limit.
func number(v *ua.DataValue) (float64, error) {
	if v.Status != ua.StatusOK {
		return 0, fmt.Errorf("the value is not Good: %w", v.Status)
	}
	if v.Value == nil {
		return 0, errors.New("there is no value")
	}
	n, exact := math.NaN(), true
	switch x := v.Value.Value().(type) { // an array or a matrix is a slice here, and no number
	case int8:
		n = float64(x)
	case uint8:
		n = float64(x)
	case int16:
		n = float64(x)
	case uint16:
		n = float64(x)
	case int32:
		n = float64(x)
	case uint32:
		n = float64(x)
	case int64:
		n, exact = float64(x), fits(uint64(max(x, -x))) // -x of the lowest is itself, and right as a uint64
	case uint64:
		n, exact = float64(x), fits(x)
	case float32:
		n = float64(x)
	case float64:
		n = x
	default:
		return 0, fmt.Errorf("the value is a %T, not one number", x)
	}
	if !exact {
		return 0, errors.New("the value has too many digits to be stored exactly")
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, errors.New("the value is not finite")
	}
	return n, nil
}

// fits reports whether a float64 holds this size exactly.
func fits(u uint64) bool { return bits.Len64(u)-bits.TrailingZeros64(u) <= 53 }
