// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/test/restarttest"
	"github.com/stretchr/testify/require"
)

type trialEngine struct {
	out   []edgeTransition
	state byte
	stop  func(string)
}

func (e *trialEngine) Drain() []edgeTransition {
	if e.stop != nil {
		e.stop("before-accept")
	}
	drained := e.out
	e.out = nil
	if e.stop != nil {
		e.stop("after-commit")
	}
	return drained
}

func (e *trialEngine) Snapshot() ([]byte, error) {
	if len(e.out) != 0 {
		return []byte("undrained"), nil
	}
	if e.stop != nil {
		e.stop("before-ack")
	}
	return []byte{0, 255, e.state}, nil
}

func trialBinding(n uint64) edgeBinding {
	return edgeBinding{Owner: "site", Installation: "box", Epoch: "stream", Generation: n,
		Boundary: 10 * n, Children: map[string]string{"pump": "first"}, Digest: "plan-" + strconv.FormatUint(n, 10)}
}

func trialReplace(t *testing.T, c *gatewayConfig, n uint64) {
	t.Helper()
	rev, err := ota.DecodeConfigRevision(gatewayRevision(t, int64(n), `{"trial":`+strconv.FormatUint(n, 10)+`}`))
	require.NoError(t, err)
	next := gatewayState{Owner: c.owner, Accepted: rev, Last: ota.ConfigStatusReport{
		V: ota.ReportVersion, Kind: ota.KindConfigStatus, Revision: rev.Revision, Digest: rev.Digest, Status: ota.ConfigApplied,
	}}
	require.NoError(t, c.replaceEdge(next, trialBinding(n-1), trialBinding(n), &trialEngine{state: byte(10 * n)}))
}

func trialAdvance(c *gatewayConfig, stop func(string)) error {
	return c.advanceEdge(trialBinding(1), 10, 11, &trialEngine{state: 11, stop: stop, out: []edgeTransition{
		{Pair: "pump/hot", Raised: true, Evidence: []byte("reading")},
	}})
}

func TestEdgeCheckpointRestart(t *testing.T) {
	for _, step := range []string{"replace", "engine", "evaluate", "ack"} {
		t.Run(step, func(t *testing.T) {
			restarttest.Run(t, restarttest.Operation{
				Setup: func(t *testing.T, dir string) {
					c := openGateway(t, dir, "site", nil)
					trialReplace(t, c, 1)
					if step == "replace" || step == "ack" {
						require.NoError(t, trialAdvance(c, nil))
					}
				},
				Work: func(t *testing.T, dir string, stop func(string)) {
					c := openGateway(t, dir, "site", nil)
					s, err := c.restoreEdge(trialBinding(uint64(c.state.Accepted.Revision)))
					require.NoError(t, err)
					c.write = func(dir, name, data string) error {
						if name == gatewayFile {
							stop("after-commit") // slot durable, pointer still old
						} else {
							stop("before-accept")
						}
						return writeTokenAtomic(dir, name, data)
					}
					switch step {
					case "replace":
						if s.Revision == 1 {
							trialReplace(t, c, 2)
						}
					case "engine":
						require.NoError(t, trialAdvance(c, stop))
					case "evaluate":
						if s.Cursor == 10 {
							require.NoError(t, trialAdvance(c, nil))
						}
					case "ack":
						if len(s.Pending) != 0 {
							require.NoError(t, c.ackEdge(s.Binding, 1))
						}
					}
					stop("before-ack")
				},
				Check: func(t *testing.T, dir, point string) {
					c := openGateway(t, dir, "site", nil)
					committed := point == "before-ack" || point == ""
					want, cursor, count := trialBinding(1), uint64(11), uint64(1)
					if step == "replace" && committed {
						want, cursor = trialBinding(2), 20
					}
					if step == "evaluate" && !committed || step == "engine" && point != "" {
						cursor, count = 10, 0
					}
					s, err := c.restoreEdge(want)
					require.NoError(t, err)
					require.Equal(t, int64(want.Generation), c.state.Accepted.Revision)
					require.Equal(t, cursor, s.Cursor)
					require.Equal(t, count, s.Transitions)
					require.Equal(t, cursor == 11, s.Levels["pump/hot"])
					require.Equal(t, []byte{0, 255, byte(cursor)}, s.Snapshot)
					if count == 0 || step == "ack" && committed {
						require.Empty(t, s.Pending)
					} else {
						require.Equal(t, []edgeTransition{{1, "pump/hot", true, []byte("reading")}}, s.Pending)
					}
				},
			})
		})
	}
}

func TestEdgeDrainBeforeSnapshot(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "site", nil)
	trialReplace(t, c, 1)
	require.NoError(t, trialAdvance(c, nil))
	s, err := openGateway(t, dir, "site", nil).restoreEdge(trialBinding(1))
	require.NoError(t, err)
	require.Len(t, s.Pending, 1)
	require.Equal(t, []byte{0, 255, 11}, s.Snapshot)
}

func TestEdgeRestoreIdentity(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "site", nil)
	trialReplace(t, c, 1)
	require.NoError(t, trialAdvance(c, nil))
	for name, change := range map[string]func(*edgeBinding){
		"owner":        func(b *edgeBinding) { b.Owner = "other" },
		"epoch":        func(b *edgeBinding) { b.Epoch = "recreated" },
		"installation": func(b *edgeBinding) { b.Installation = "other" },
		"child":        func(b *edgeBinding) { b.Children["pump"] = "reused" },
		"generation":   func(b *edgeBinding) { b.Generation++ },
		"boundary":     func(b *edgeBinding) { b.Boundary-- },
		"digest":       func(b *edgeBinding) { b.Digest = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			want := trialBinding(1)
			change(&want)
			s, err := openGateway(t, dir, "site", nil).restoreEdge(want)
			require.ErrorIs(t, err, errEdgeMismatch)
			require.Nil(t, s)
		})
	}
	path := filepath.Join(dir, edgeFiles[c.state.Edge.Slot])
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	// Keep the identity and JSON valid so only the checksum detects the flip.
	require.Contains(t, string(data), "pump/hot")
	require.NoError(t, os.WriteFile(path, bytes.Replace(data, []byte("pump/hot"), []byte("pump/low"), 1), 0600))
	s, err := c.restoreEdge(trialBinding(1))
	require.ErrorIs(t, err, errEdgeMismatch)
	require.Nil(t, s)
}

func TestEdgePendingPressure(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "site", nil)
	trialReplace(t, c, 1)
	b := trialBinding(1)
	burst := make([]edgeTransition, edgePendingLimit)
	for i := range burst {
		burst[i] = edgeTransition{Pair: "pump/hot", Raised: i%2 == 0}
	}
	require.NoError(t, c.advanceEdge(b, 10, 11, &trialEngine{out: burst}))
	require.ErrorIs(t, c.advanceEdge(b, 11, 12, &trialEngine{out: burst[:1]}), errEdgeFull)
	require.ErrorIs(t, c.ackEdge(b, 2), errEdgeMismatch)
	require.ErrorIs(t, trialAdvance(c, nil), errEdgeMismatch)
	c = openGateway(t, dir, "site", nil)
	s, err := c.restoreEdge(b)
	require.NoError(t, err)
	require.Len(t, s.Pending, edgePendingLimit)
	require.Equal(t, uint64(11), s.Cursor)
	require.NoError(t, c.ackEdge(b, 1))
	require.ErrorIs(t, c.ackEdge(b, 1), errEdgeMismatch)
	require.NoError(t, c.advanceEdge(b, 11, 12, &trialEngine{out: burst[:1]}))
	s, err = c.restoreEdge(b)
	require.NoError(t, err)
	require.Equal(t, uint64(2), s.Pending[0].Serial)
	require.Equal(t, uint64(edgePendingLimit+1), s.Pending[edgePendingLimit-1].Serial)
}

func TestEdgeFailedCommit(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "site", nil)
	trialReplace(t, c, 1)
	b := trialBinding(1)
	large := edgeTransition{Pair: "pump/hot", Evidence: make([]byte, edgeRecordLimit)}
	require.ErrorIs(t, c.advanceEdge(b, 10, 11, &trialEngine{out: []edgeTransition{large}}), errEdgeFull)
	require.NoError(t, trialAdvance(c, nil))
	c.pay()
	c.receive(gatewayRevision(t, 2, "{}"))
	require.Equal(t, int64(1), c.state.Accepted.Revision)

	// Lose confirmation after the pointer rename. Even a lease charge
	// must wait for recovery, or it could resurrect the delivered head.
	c.write = func(dir, name, data string) error {
		err := writeTokenAtomic(dir, name, data)
		if err == nil && name == gatewayFile {
			return os.ErrClosed
		}
		return err
	}
	require.Error(t, c.ackEdge(b, 1))
	c.write = writeTokenAtomic
	c.pay()
	require.ErrorIs(t, c.advanceEdge(b, 11, 12, &trialEngine{}), errEdgeMismatch)
	s, err := openGateway(t, dir, "site", nil).restoreEdge(b)
	require.NoError(t, err)
	require.Empty(t, s.Pending)
	require.Equal(t, uint64(11), s.Cursor)
}
