// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

func TestShadowBrokerReal(t *testing.T) {
	f := newX509Fixture(t)
	conn, err := nats.Connect(f.srv.ClientURL(), nats.UserInfo(natsauth.ServiceUser, f.creds.ServicePassword), nats.Name("command-delivery/boot-long"))
	require.NoError(t, err)
	defer conn.Close()
	for _, id := range []string{"boot", "boot-long"} {
		look := cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: id}, LookID: "attempt"}
		out, err := f.resp.ObserveShadowBoot(t.Context(), look, 1)
		require.NoError(t, err)
		require.Equal(t, look.LookID, out.LookID)
		require.Equal(t, id, out.BootID)
		s := out.Servers[f.srv.Name()]
		require.Equal(t, f.srv.ID(), s.ID)
		require.Positive(t, s.Connections)
		require.Equal(t, id == "boot", s.Absent)
	}
}

func TestShadowBrokerPages(t *testing.T) {
	key, err := nkeys.CreateServer()
	require.NoError(t, err)
	id, err := key.PublicKey()
	require.NoError(t, err)
	look := cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: "boot"}, LookID: "look"}
	for _, fault := range []string{"", "timeout", "malformed", "error", "envelope", "identity", "renamed", "offset", "limit", "missing total", "count", "empty", "truncated", "repeated", "zero CID"} {
		t.Run("last page "+fault, func(t *testing.T) {
			calls := 0
			request := func(ctx context.Context, subject string, body []byte) (*nats.Msg, error) {
				require.Equal(t, "$SYS.REQ.SERVER."+id+".CONNZ", subject)
				var q struct{ Offset, Limit int }
				require.NoError(t, json.Unmarshal(body, &q))
				require.Equal(t, calls*224, q.Offset)
				require.Equal(t, 256, q.Limit)
				calls++
				require.LessOrEqual(t, calls, 2)
				var rows []map[string]any
				for i := q.Offset; i < min(q.Offset+q.Limit, 258); i++ {
					rows = append(rows, map[string]any{"cid": i + 1})
				}
				s := map[string]any{"id": id, "name": "dc-nats-0"}
				d := map[string]any{"server_id": id, "offset": q.Offset, "limit": 256, "total": 258, "num_connections": len(rows), "connections": rows}
				reply := map[string]any{"server": s, "data": d}
				if q.Offset > 0 {
					rows[33]["name"] = "command-delivery/boot"
					switch fault {
					case "timeout":
						return nil, errors.New("partition")
					case "malformed":
						return &nats.Msg{Data: []byte("{")}, nil
					case "error":
						reply["error"] = map[string]int{"code": 500}
					case "envelope":
						s["id"] = "other"
					case "identity":
						d["server_id"] = "other"
					case "renamed":
						s["name"] = "new"
					case "offset":
						d["offset"] = 0
					case "limit":
						d["limit"] = 1
					case "missing total":
						delete(d, "total")
					case "count":
						// Report the expected length but omit the last socket.
						d["connections"] = rows[:1]
					case "empty":
						d["connections"], d["num_connections"] = rows[:0], 0
					case "truncated":
						d["connections"], d["num_connections"] = rows[:1], 1
					case "repeated":
						rows[1]["cid"] = rows[0]["cid"]
					case "zero CID":
						rows[0]["cid"] = 0
					}
				}
				b, err := json.Marshal(reply)
				require.NoError(t, err)
				return &nats.Msg{Data: b}, nil
			}
			got, err := observeShadowServers(t.Context(), look, 1, []string{id}, request)
			require.Equal(t, 2, calls)
			if fault != "" {
				require.Error(t, err)
				switch fault {
				case "renamed":
					require.ErrorContains(t, err, "name changed")
				case "count", "empty", "truncated", "limit", "offset", "missing total":
					require.ErrorContains(t, err, "incomplete connection page")
				}
				require.Empty(t, got.Servers)
			} else {
				require.NoError(t, err)
				require.Equal(t, cj.ShadowServerObservation{ID: id, Connections: 258, Absent: false}, got.Servers["dc-nats-0"])
			}
		})
	}
	for _, count := range []int{0, 3} {
		_, err := observeShadowServers(t.Context(), look, count, []string{id}, nil)
		require.Error(t, err)
	}
}

// A model of one server: each call returns a page of the connections open at that moment.
type churningServer struct {
	open  []uint64 // ascending
	next  uint64
	calls int
	step  func(s *churningServer, call int) // what changes after each answer
}

func (s *churningServer) replace(n int) { // the n oldest leave and n new ones arrive
	s.open = slices.Clone(s.open[n:])
	for range n {
		s.open = append(s.open, s.next)
		s.next++
	}
}

func (s *churningServer) request(id string, target uint64) connzRequest {
	return func(_ context.Context, _ string, body []byte) (*nats.Msg, error) {
		var q struct{ Offset, Limit int }
		if err := json.Unmarshal(body, &q); err != nil {
			return nil, err
		}
		from := min(q.Offset, len(s.open))
		rows := []map[string]any{}
		for _, cid := range s.open[from:min(from+q.Limit, len(s.open))] {
			row := map[string]any{"cid": cid}
			if cid == target {
				row["name"] = "command-delivery/boot"
			}
			rows = append(rows, row)
		}
		b, err := json.Marshal(map[string]any{"server": map[string]any{"id": id, "name": "dc-nats-0"},
			"data": map[string]any{"server_id": id, "offset": q.Offset, "limit": q.Limit, "total": len(s.open), "num_connections": len(rows), "connections": rows}})
		s.calls++
		if s.step != nil {
			s.step(s, s.calls)
		}
		return &nats.Msg{Data: b}, err
	}
}

func connected(n int) *churningServer {
	s := &churningServer{next: 1}
	for range n {
		s.open = append(s.open, s.next)
		s.next++
	}
	return s
}

func TestShadowBrokerChurn(t *testing.T) {
	const target = 513
	walk := func(s *churningServer) (cj.ShadowServerObservation, error) {
		_, out, err := observeShadowServer(t.Context(), s.request("id", target), "id", "command-delivery/boot")
		return out, err
	}
	// One connection leaves and one arrives, so every page is full, the total never changes and
	// the IDs only rise. Walking by offset alone steps over the target.
	for after := range 4 {
		s := connected(target)
		s.step = func(s *churningServer, call int) {
			if call == after {
				s.replace(1)
			}
		}
		out, err := walk(s)
		require.NoError(t, err)
		require.False(t, out.Absent, "missed a connection that never closed")
	}
	// The same across both looks: nothing but the target, which never closes, stays the whole time.
	both := connected(target)
	both.step = func(s *churningServer, call int) {
		if call == 2 {
			s.replace(1)
		}
	}
	first, err := walk(both)
	require.NoError(t, err)
	both.replace(255)
	both.calls, both.step = 0, func(s *churningServer, call int) {
		if call == 1 {
			s.replace(1)
		}
	}
	second, err := walk(both)
	require.NoError(t, err)
	require.False(t, first.Absent || second.Absent, "both looks missed a connection that never closed")
	// Many leave at once, more than the pages overlap, or the list shrinks to the next offset
	// (289) or past it.
	for _, leaves := range []int{33, 200, 255, 289, 500, 512} {
		for after := 1; after < 4; after++ {
			for _, arrive := range []bool{true, false} {
				s := connected(target)
				s.step = func(s *churningServer, call int) {
					switch {
					case call != after:
					case arrive:
						s.replace(leaves)
					default:
						s.open = s.open[leaves:]
					}
				}
				out, err := walk(s)
				require.NoError(t, err)
				require.False(t, out.Absent, "%d left after page %d", leaves, after)
			}
		}
	}
	gone := connected(2000)
	gone.open = slices.Delete(gone.open, target-1, target)
	gone.step = func(s *churningServer, _ int) { s.replace(7) }
	out, err := walk(gone)
	require.NoError(t, err, "ordinary churn must not stop a clean answer")
	require.True(t, out.Absent)
	// So many change that no page meets the one before it.
	fast := connected(5000)
	fast.step = func(s *churningServer, _ int) { s.replace(4000) }
	_, err = walk(fast)
	require.ErrorContains(t, err, "too fast")
}
