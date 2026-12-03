// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package migrationreg assembles a functional area's migration chain from two parts: a FROZEN
// legacy prefix, which is the chain exactly as it stood when registration replaced the
// hand-written list, and a tail of migrations that each register themselves, run in ID order.
//
// Why: gormigrate runs a chain in slice order, so every area kept one hand-written list and every
// pull request that added a migration appended a line to the end of it. Two such pull requests
// always conflicted, and the tests that pinned "this migration is the last one" conflicted with
// each other too. A migration now registers itself from its own file:
//
//	var _ = MigrationChain.Register(NewFooSchema())
//
// and its position follows from its ID alone. No shared line is edited, so two migrations
// written in parallel do not touch the same file.
//
// What stays fixed: the legacy prefix is never reordered or extended (each area pins it
// byte-for-byte against a committed list), a registered ID must sort after every legacy ID, and
// hack/check-migration-chains.py refuses a change whose chain does anything but append to the
// chain it replaces. Together they mean an existing database sees exactly the pending sequence
// it would have seen before, and a new migration lands after everything already released.
package migrationreg

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// A tail ID is a UTC timestamp (YYYYMMDDhhmmss). Allocate it above the area's
// highest legacy and landed ID, even when the wall clock is behind that ID.
// One calendar year of headroom allows that allocation without letting a typo
// exhaust the usable ID space. The bound only applies to registered entries.
const idLayout = "20060102150405"

// Chain is one area's migration chain: the frozen legacy prefix and the registered tail.
type Chain struct {
	area   string
	legacy []*gormigrate.Migration

	mu        sync.Mutex
	tail      []*gormigrate.Migration
	assembled bool
}

// NewChain returns area's chain with legacy as its frozen prefix, in exactly the order given.
func NewChain(area string, legacy ...*gormigrate.Migration) *Chain {
	return &Chain{area: area, legacy: append([]*gormigrate.Migration(nil), legacy...)}
}

// Area is the functional area the chain belongs to.
func (c *Chain) Area() string { return c.area }

// Legacy returns a copy of the frozen prefix.
func (c *Chain) Legacy() []*gormigrate.Migration {
	return append([]*gormigrate.Migration(nil), c.legacy...)
}

// Register adds m to the chain's tail and returns it, so it can be called from a package-level
// variable declaration:
//
//	var _ = MigrationChain.Register(NewFooSchema())
//
// Register from a variable declaration, not from an init function. Go initializes every
// package-level variable before it runs any init function, and the area assembles its chain in
// an init function, so a registration made from a variable is always in it whatever the file is
// called. One made from an init function after assembly panics rather than being left out.
func (c *Chain) Register(m *gormigrate.Migration) *gormigrate.Migration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.assembled {
		id := "<nil>"
		if m != nil {
			id = m.ID
		}
		panic(fmt.Sprintf("migrationreg: %s: migration %s was registered after the chain was assembled, so it "+
			"would never run; register it from a package-level variable (var _ = MigrationChain.Register(...)), "+
			"not from an init function", c.area, id))
	}
	c.tail = append(c.tail, m)
	return m
}

// Assemble returns the chain gormigrate runs: the legacy prefix in its frozen order, then the
// registered migrations sorted by ID. It refuses, listing every problem, a chain with
// rdb.CheckMigrationIDs' faults (an empty chain, a nil entry, an empty or reserved ID, a duplicate
// ID — within the tail or across the boundary with the prefix), a registered ID that is not a
// 14-digit timestamp, and a registered ID that does not sort after every legacy ID.
//
// The checks run over the entries as registered, before anything is sorted or keyed, so a
// duplicate is reported rather than silently collapsed.
func (c *Chain) Assemble() ([]*gormigrate.Migration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.assembled = true

	all := make([]*gormigrate.Migration, 0, len(c.legacy)+len(c.tail))
	all = append(append(all, c.legacy...), c.tail...)
	var errs []error
	if err := rdb.CheckMigrationIDs(all); err != nil {
		errs = append(errs, err)
	}
	highWater, inLegacy := "", map[string]bool{}
	limit := time.Now().UTC().AddDate(1, 0, 0)
	for _, m := range c.legacy {
		if m != nil {
			inLegacy[m.ID] = true
			if m.ID > highWater {
				highWater = m.ID
			}
		}
	}
	for _, m := range c.tail {
		if m == nil || m.ID == "" || inLegacy[m.ID] {
			continue // reported by CheckMigrationIDs (a reused legacy ID is a duplicate, said once)
		}
		date, err := time.Parse(idLayout, m.ID)
		if err != nil || len(m.ID) != len(idLayout) || date.Year() == 0 {
			errs = append(errs, fmt.Errorf("registered migration %q is not a 14-digit UTC timestamp (YYYYMMDDhhmmss); "+
				"the tail runs in ID order, so its IDs must sort the way time does", m.ID))
			continue
		}
		if date.After(limit) {
			errs = append(errs, fmt.Errorf("registered migration %q is more than one year ahead of the current UTC time", m.ID))
		}
		if m.ID <= highWater {
			errs = append(errs, fmt.Errorf("registered migration %q does not sort after the frozen prefix, whose "+
				"highest ID is %q; give it an ID after that one", m.ID, highWater))
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("migrationreg: %s: %w", c.area, errors.Join(errs...))
	}

	tail := append([]*gormigrate.Migration(nil), c.tail...)
	sort.SliceStable(tail, func(i, j int) bool { return tail[i].ID < tail[j].ID })
	return append(all[:len(c.legacy)], tail...), nil
}

// MustAssemble is Assemble for an area's init function: a chain that cannot be assembled panics,
// so the process refuses to start and every test of the area's package fails, naming the fault.
func (c *Chain) MustAssemble() []*gormigrate.Migration {
	chain, err := c.Assemble()
	if err != nil {
		panic(err.Error())
	}
	return chain
}

// IDs renders a chain the way the frozen lists are committed: one ID per line, each ending in
// "\n", in chain order.
func IDs(chain []*gormigrate.Migration) string {
	var b strings.Builder
	for _, m := range chain {
		if m == nil {
			b.WriteString("<nil>\n")
			continue
		}
		b.WriteString(m.ID)
		b.WriteByte('\n')
	}
	return b.String()
}

// CheckFrozen proves the chain still starts with the list it was frozen from. frozen is that
// list's committed bytes (one ID per line, each line terminated; a CRLF checkout is read as LF).
// It refuses a legacy prefix that is not byte-for-byte those lines — a reordered, removed,
// inserted or appended legacy entry — and an assembled chain (migrations, the value the area
// hands its RdbManager) that does not start with them, entry for entry.
//
// Appending to the legacy list instead of registering is refused on purpose: it is the shared
// line this package exists to retire.
func (c *Chain) CheckFrozen(frozen []byte, migrations []*gormigrate.Migration) error {
	want := strings.ReplaceAll(string(frozen), "\r\n", "\n")
	if got := IDs(c.legacy); got != want {
		return fmt.Errorf("migrationreg: %s: the legacy prefix no longer matches its frozen list; it is never "+
			"edited — register a new migration instead (%s)", c.area, firstDifference(want, got))
	}
	if len(migrations) < len(c.legacy) {
		return fmt.Errorf("migrationreg: %s: the assembled chain has %d migrations, fewer than the %d of its "+
			"frozen prefix", c.area, len(migrations), len(c.legacy))
	}
	if got := IDs(migrations[:len(c.legacy)]); got != want {
		return fmt.Errorf("migrationreg: %s: the assembled chain does not start with its frozen prefix (%s)",
			c.area, firstDifference(want, got))
	}
	for i, m := range c.legacy {
		if migrations[i] != m {
			return fmt.Errorf("migrationreg: %s: assembled migration %d (%s) is not the legacy entry itself", c.area, i, m.ID)
		}
	}
	return nil
}

// firstDifference names the first line at which two LF-delimited lists differ.
func firstDifference(want, got string) string {
	w := strings.Split(strings.TrimSuffix(want, "\n"), "\n")
	g := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		switch {
		case i >= len(w):
			return fmt.Sprintf("line %d: %q is not in the frozen list", i+1, g[i])
		case i >= len(g):
			return fmt.Sprintf("line %d: frozen %q is missing", i+1, w[i])
		case w[i] != g[i]:
			return fmt.Sprintf("line %d: frozen %q, found %q", i+1, w[i], g[i])
		}
	}
	return "they differ only in line endings"
}
