// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"encoding/json"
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

func trialState(t *testing.T, c *gatewayConfig, n uint64) gatewayState {
	t.Helper()
	rev, err := ota.DecodeConfigRevision(gatewayRevision(t, int64(n), `{"trial":`+strconv.FormatUint(n, 10)+`}`))
	require.NoError(t, err)
	return gatewayState{Owner: c.owner, Accepted: rev, Last: ota.ConfigStatusReport{
		V: ota.ReportVersion, Kind: ota.KindConfigStatus, Revision: rev.Revision, Digest: rev.Digest, Status: ota.ConfigApplied,
	}}
}

func trialReplace(t *testing.T, c *gatewayConfig, n uint64) {
	t.Helper()
	require.NoError(t, c.replaceEdge(trialState(t, c, n), trialBinding(n-1), trialBinding(n), &trialEngine{state: byte(10 * n)}))
}

func trialAdvance(c *gatewayConfig, stop func(string)) error {
	return c.advanceEdge(trialBinding(1), 10, 11, &trialEngine{state: 11, stop: stop, out: []edgeTransition{
		{Pair: "pump/hot", Kind: "raised", Evidence: []byte("reading")},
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
						want, cursor, count = trialBinding(2), 20, 2
					}
					if step == "evaluate" && !committed || step == "engine" && point != "" {
						cursor, count = 10, 0
					}
					s, err := c.restoreEdge(want)
					require.NoError(t, err)
					require.Equal(t, int64(want.Generation), c.state.Accepted.Revision)
					require.Equal(t, cursor, s.Cursor)
					require.Equal(t, count, s.Transitions)
					_, active := s.Levels["pump/hot"]
					require.Equal(t, cursor == 11, active)
					require.Equal(t, []byte{0, 255, byte(cursor)}, s.Snapshot)
					if count == 0 || step == "ack" && committed {
						require.Empty(t, s.Pending)
					} else {
						events := []edgeTransition{{1, "pump/hot", "raised", []byte("reading")}}
						if count == 2 {
							events = append(events, edgeTransition{2, "pump/hot", "ended", []byte("reading")})
						}
						require.Equal(t, events, s.Pending)
					}
				},
			})
		})
	}
}

func TestEdgeReplacementEndsRaisedPairs(t *testing.T) {
	c := openGateway(t, t.TempDir(), "site", nil)
	trialReplace(t, c, 1)
	b := trialBinding(1)
	require.NoError(t, c.advanceEdge(b, 10, 11, &trialEngine{out: []edgeTransition{
		{Pair: "z", Kind: "raised", Evidence: []byte("old")},
		{Pair: "b", Kind: "raised"}, {Pair: "b", Kind: "cleared"},
		{Pair: "a", Kind: "raised"},
	}}))
	require.NoError(t, c.ackEdge(b, 1))
	trialReplace(t, c, 2)
	s, err := c.restoreEdge(trialBinding(2))
	require.NoError(t, err)
	require.Empty(t, s.Levels)
	require.Len(t, s.Pending, 5)
	require.Equal(t, "cleared", s.Pending[1].Kind)
	require.Equal(t, []edgeTransition{
		{5, "a", "ended", nil}, {6, "z", "ended", []byte("old")},
	}, s.Pending[3:])
}

func TestEdgeDisableDrainsBeforeOrdinaryPlan(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "site", nil)
	trialReplace(t, c, 1)
	require.NoError(t, trialAdvance(c, nil))
	off := trialBinding(2)
	off.Children = nil
	next := trialState(t, c, 2)
	require.ErrorIs(t, c.replaceEdge(next, trialBinding(1), off, &trialEngine{}), errEdgeMismatch)
	off.Disabled = true
	require.ErrorIs(t, c.replaceEdge(next, trialBinding(1), off, &trialEngine{}), errEdgeMismatch)
	require.NoError(t, c.replaceEdge(next, trialBinding(1), off, nil))
	require.NoError(t, c.ackEdge(off, 1))
	c = openGateway(t, dir, "site", nil)
	plain := gatewayRevision(t, 3, "{}")
	c.receive(plain)
	require.Equal(t, int64(2), c.state.Accepted.Revision)
	s, err := c.restoreEdge(off)
	require.NoError(t, err)
	require.Empty(t, s.Levels)
	require.Equal(t, []edgeTransition{{2, "pump/hot", "ended", []byte("reading")}}, s.Pending)
	require.NoError(t, c.ackEdge(off, 2))
	c = openGateway(t, dir, "site", nil)
	c.receive(plain)
	require.Equal(t, int64(3), c.state.Accepted.Revision)
}

func TestEdgeRetryDigestFence(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "site", nil)
	trialReplace(t, c, 1)
	next := trialState(t, c, 3)
	rejected := c.state
	rejected.Last = next.Last
	rejected.Last.Status, rejected.Last.Errors = ota.ConfigRejected, []string{"fixture refusal"}
	require.True(t, c.save(rejected))
	c = openGateway(t, dir, "site", nil)
	attempt := func(state gatewayState) error {
		return c.replaceEdge(state, trialBinding(1), trialBinding(3), &trialEngine{})
	}
	require.ErrorIs(t, attempt(trialState(t, c, 2)), errEdgeMismatch)
	other := next
	rev, err := ota.DecodeConfigRevision(gatewayRevision(t, 3, "{}"))
	require.NoError(t, err)
	other.Accepted, other.Last.Digest = rev, rev.Digest
	require.ErrorIs(t, attempt(other), errEdgeMismatch)
	require.NoError(t, attempt(next))
	require.ErrorIs(t, attempt(next), errEdgeMismatch)
}

func TestEdgeCommitAfterEndedGateway(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "site", nil)
	c.receive(gatewayRevision(t, 1, "{}"))
	c.end()
	c = openGateway(t, dir, "site", nil)
	require.Equal(t, writeFailed, c.unrunnable)
	trialReplace(t, c, 2)
	require.Equal(t, ota.ConfigApplied, c.outcome().Status)
	require.NoFileExists(t, filepath.Join(dir, gatewayEndedFile))
}

func TestEdgeStoreTempNames(t *testing.T) {
	dir := t.TempDir()
	child := (&Uplink{instanceID: "demo", tenant: "site", gateway: "box"}).childConfigFile()
	targets := []string{installIdFile, streamEpochFile, ackedCountFile, gatewayFile, child, edgeFiles[0], edgeFiles[1]}
	for _, name := range targets {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".tmp-123"), nil, 0600))
	}
	sub := filepath.Join(dir, gatewayFile+".tmp-9")
	require.NoError(t, os.Mkdir(sub, 0700))
	link := filepath.Join(dir, "edge-state-0.tmp-77")
	require.NoError(t, os.Symlink("fixture", link))
	keep := []string{gatewayFile, gatewayEndedFile, "foreign.tmp-2", "edge-state-2.tmp-2",
		"edge-state-0.tmp-", "edge-state-0.tmp-1.bak", "edge-state-1.tmp-004", "gateway-config.tmp-4294967296",
		"gateway-config.ended.tmp-5", "child-config-other.tmp-1", filepath.Join(filepath.Base(sub), "gateway-config.tmp-1")}
	for _, name := range keep {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	}
	require.NoError(t, cleanTokenTemps(dir, child))
	for _, name := range targets {
		require.NoFileExists(t, filepath.Join(dir, name+".tmp-123"))
	}
	for _, name := range keep {
		require.FileExists(t, filepath.Join(dir, name))
	}
	_, err := os.Lstat(link)
	require.NoError(t, err)
}

func TestEdgeBoundedGatewayRead(t *testing.T) {
	for _, name := range []string{gatewayFile, gatewayEndedFile} {
		c := newGateway(t.TempDir(), "site", nil)
		state := trialState(t, c, 1)
		payload, err := json.Marshal(state)
		require.NoError(t, err)
		// Include the checksum and both newlines. One byte beyond the cap
		// must fail even with valid JSON and an intact checksum.
		payload = append(payload, bytes.Repeat([]byte(" "), edgeRecordLimit-len(state.record()))...)
		record := gatewaySum(payload) + "\n" + string(payload)
		require.Equal(t, edgeRecordLimit+1, len(record)+1)
		require.NoError(t, writeTokenAtomic(c.dir, name, record))
		require.Error(t, c.load())
		require.True(t, c.blocked)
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
		burst[i] = edgeTransition{Pair: "pump/hot", Kind: "raised"}
	}
	require.NoError(t, c.advanceEdge(b, 10, 11, &trialEngine{out: burst}))
	require.ErrorIs(t, c.advanceEdge(b, 11, 12, &trialEngine{out: burst[:1]}), errEdgeFull)
	require.ErrorIs(t, c.replaceEdge(trialState(t, c, 2), b, trialBinding(2), &trialEngine{}), errEdgeFull)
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
	large := edgeTransition{Pair: "pump/hot", Kind: "raised", Evidence: make([]byte, edgeRecordLimit)}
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
