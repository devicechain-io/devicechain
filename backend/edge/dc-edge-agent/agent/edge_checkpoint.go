// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"

	"github.com/devicechain-io/dc-microservice/ota"
)

const (
	edgePendingLimit = 1024
	edgeRecordLimit  = 4 << 20
)

var (
	errEdgeMismatch = errors.New("edge checkpoint missing, damaged or mismatched; coverage interrupted")
	errEdgeFull     = errors.New("edge checkpoint capacity exhausted")
)

// The gateway record selects one of two bounded slots. Never search for a
// fallback: the other slot may contain an uncommitted replacement or an
// already acknowledged delivery.
type edgePointer struct {
	Slot int
	Sum  string
}

var edgeFiles = [...]string{"edge-state-0", "edge-state-1"}

type edgeBinding struct {
	Owner, Installation, Epoch string
	Children                   map[string]string // child ID to incarnation
	Generation, Boundary       uint64            // last sequence excluded at activation
	Digest                     string            // pinned rule plan
}

func (b edgeBinding) valid() bool {
	if b.Owner == "" || b.Installation == "" || b.Epoch == "" || b.Generation == 0 || b.Digest == "" {
		return false
	}
	for id, incarnation := range b.Children {
		if id == "" || incarnation == "" {
			return false
		}
	}
	return true
}

// Evidence carries the immutable origin and destination for delivery even
// across plan replacement. Serial is the FIFO acknowledgement fence.
type edgeTransition struct {
	Serial   uint64
	Pair     string
	Raised   bool
	Evidence []byte
}

type edgeCheckpoint struct {
	Binding      edgeBinding
	Revision     int64
	ConfigDigest string
	Cursor       uint64
	Transitions  uint64
	Pending      []edgeTransition
	Levels       map[string]bool
	Snapshot     []byte
}

// The adapter owns the snapshot format. Discard the working engine after
// any failure and rebuild from the committed bytes before another step.
type edgeEngine interface {
	Drain() []edgeTransition
	Snapshot() ([]byte, error)
}

// Called by the single gateway owner. Quarantine in place: leave the
// referenced evidence pinned and refuse progress until reconciled.
func (c *gatewayConfig) restoreEdge(want edgeBinding) (*edgeCheckpoint, error) {
	p := c.state.Edge
	if c.blocked || p == nil || p.Slot < 0 || p.Slot >= len(edgeFiles) || !want.valid() || want.Owner != c.owner {
		return nil, errEdgeMismatch
	}
	f, err := os.Open(filepath.Join(c.dir, edgeFiles[p.Slot]))
	if err != nil {
		return nil, errors.Join(errEdgeMismatch, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, edgeRecordLimit+1))
	var s edgeCheckpoint
	if err != nil || len(data) > edgeRecordLimit || gatewaySum(data) != p.Sum || json.Unmarshal(data, &s) != nil {
		return nil, errEdgeMismatch
	}
	b := s.Binding
	rev := c.state.Accepted
	if b.Owner != want.Owner || b.Installation != want.Installation || b.Epoch != want.Epoch ||
		b.Generation != want.Generation || b.Boundary != want.Boundary || b.Digest != want.Digest ||
		!maps.Equal(b.Children, want.Children) || s.Cursor < b.Boundary || len(s.Snapshot) == 0 ||
		len(s.Pending) > edgePendingLimit || s.Revision != rev.Revision || s.ConfigDigest != rev.Digest || !rev.DigestMatches() {
		return nil, errEdgeMismatch
	}
	return &s, nil
}

// replaceEdge takes the judged gateway state from activation. The owner
// fences workers first. Carry the unacknowledged prefix through a revision
// change, starting the new engine and its levels at the activation cut.
func (c *gatewayConfig) replaceEdge(next gatewayState, old, binding edgeBinding, engine edgeEngine) error {
	rev := next.Accepted
	if c.blocked || !binding.valid() || binding.Owner != c.owner || next.Owner != c.owner ||
		rev.Validate() != nil || !rev.DigestMatches() || next.Last.Validate() != nil ||
		next.Last.Revision != rev.Revision || next.Last.Digest != rev.Digest || next.Last.Status != ota.ConfigApplied ||
		rev.Revision <= c.state.Last.Revision {
		return errEdgeMismatch
	}
	s := edgeCheckpoint{Binding: binding, Cursor: binding.Boundary, Revision: rev.Revision,
		ConfigDigest: rev.Digest, Levels: make(map[string]bool)}
	if c.state.Edge != nil {
		prior, err := c.restoreEdge(old)
		if err != nil || old.Installation != binding.Installation || old.Epoch != binding.Epoch ||
			old.Generation >= binding.Generation || binding.Boundary < prior.Cursor {
			return errEdgeMismatch
		}
		s.Pending, s.Transitions = prior.Pending, prior.Transitions
	}
	return c.captureEdge(next, &s, engine)
}

// advanceEdge records one complete capture. The evaluator supplies an engine
// restored from this cursor and advanced through seq, including all entries.
func (c *gatewayConfig) advanceEdge(want edgeBinding, from, seq uint64, engine edgeEngine) error {
	s, err := c.restoreEdge(want)
	if err != nil {
		return err
	}
	if from != s.Cursor || seq <= from {
		return errEdgeMismatch
	}
	s.Cursor = seq
	return c.captureEdge(c.state, s, engine)
}

func (c *gatewayConfig) captureEdge(next gatewayState, s *edgeCheckpoint, engine edgeEngine) error {
	drained := engine.Drain()
	if len(drained) > edgePendingLimit-len(s.Pending) {
		return errEdgeFull
	}
	for _, event := range drained {
		s.Transitions++
		event.Serial = s.Transitions
		s.Pending = append(s.Pending, event)
		s.Levels[event.Pair] = event.Raised
	}
	snapshot, err := engine.Snapshot()
	if err != nil {
		return err
	}
	if len(snapshot) == 0 {
		return errEdgeMismatch
	}
	s.Snapshot = snapshot
	return c.commitEdge(next, s)
}

func (c *gatewayConfig) ackEdge(want edgeBinding, serial uint64) error {
	s, err := c.restoreEdge(want)
	if err != nil {
		return err
	}
	if len(s.Pending) == 0 || s.Pending[0].Serial != serial {
		return errEdgeMismatch
	}
	s.Pending = s.Pending[1:]
	return c.commitEdge(c.state, s)
}

func (c *gatewayConfig) commitEdge(next gatewayState, s *edgeCheckpoint) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if len(data)+1 > edgeRecordLimit {
		return errEdgeFull
	}
	slot := 0
	if c.state.Edge != nil {
		slot = 1 - c.state.Edge.Slot
	}
	if err := c.write(c.dir, edgeFiles[slot], string(data)); err != nil {
		return err
	}
	if err := syncStore(c.dir); err != nil {
		return err
	}
	next.Edge = &edgePointer{Slot: slot, Sum: gatewaySum(append(data, '\n'))}
	if !c.save(next) {
		// The rename may have succeeded before sync failed. Reopen before
		// choosing a slot or allowing a lease write from stale memory.
		c.blocked = true
		return errors.New(writeFailed)
	}
	c.state = next
	c.have.Store(next.Accepted.Revision)
	return nil
}
