// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
)

// plannedStatements records every statement the API's database runs, with its arguments inlined.
type plannedStatements struct {
	logger.Interface
	all []string
}

func (c *plannedStatements) LogMode(logger.LogLevel) logger.Interface { return c }

func (c *plannedStatements) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	statement, _ := fc()
	c.all = append(c.all, statement)
}

// recordPlanned starts recording the API's statements from now on.
func recordPlanned(t *testing.T, e *driveEnv) *plannedStatements {
	t.Helper()
	c := &plannedStatements{Interface: logger.Discard}
	prev := e.api.RDB.Database.Logger
	e.api.RDB.Database.Logger = c
	t.Cleanup(func() { e.api.RDB.Database.Logger = prev })
	return c
}

var (
	// The predicate both shapes share, and nothing else: an operation's PLANNED lines.
	plannedOfOperation = regexp.MustCompile("WHERE \\(operation_id = \\d+ AND posting = [\"']PLANNED[\"']\\)")
	plannedProbe       = regexp.MustCompile("^SELECT `operation_id` FROM `fleet_operation_lines` .* LIMIT 1$")
	plannedCount       = regexp.MustCompile("^SELECT count\\(\\*\\) FROM `fleet_operation_lines` ")
)

// split sorts the recorded statements over an operation's PLANNED lines into the probes and the
// counts over the same predicate (the shape every caller asked before the probe replaced it).
func (c *plannedStatements) split() (probes, counts []string) {
	for _, s := range c.all {
		switch {
		case !plannedOfOperation.MatchString(s):
		case plannedProbe.MatchString(s):
			probes = append(probes, s)
		case plannedCount.MatchString(s):
			counts = append(counts, s)
		}
	}
	return probes, counts
}

// The driver asks "is anything still PLANNED?" in three places: before the pass (an operation with
// nothing left to post completes at once), after it (the pass posted the last lines), and under the
// DISPATCHED fence (a cancel or a retry cannot have added one). Each must ask with the probe, which
// stops at the first PLANNED entry, never with the count it replaced, which reads every one; a
// reverted caller costs every pass of a large change and still answers right, so only the
// statement shows it.
func TestEveryPlannedQuestionOfThePassIsTheOneEntryProbe(t *testing.T) {
	t.Run("an operation with nothing PLANNED completes before the pass", func(t *testing.T) {
		e := driveFixture(t, 2, FleetSafetyRequest{})
		sys := e.api.RDB.DB(core.WithSystemContext(e.ctx))
		require.NoError(t, sys.Model(&FleetOperationLine{}).Where("operation_id = ?", e.op.ID).Update("posting", "SKIPPED").Error)
		c := recordPlanned(t, e)
		r := e.drive(t)
		require.True(t, r.Dispatched)
		require.Zero(t, r.Posted)
		probes, counts := c.split()
		require.Empty(t, counts, "no caller counts the PLANNED lines")
		require.Len(t, probes, 2, "the completion check before the pass, then the fence's: %v", probes)
	})
	t.Run("a pass that posts the last lines completes after it", func(t *testing.T) {
		e := driveFixture(t, 2, FleetSafetyRequest{})
		c := recordPlanned(t, e)
		r := e.drive(t)
		require.Equal(t, 2, r.Posted)
		require.True(t, r.Dispatched)
		probes, counts := c.split()
		require.Empty(t, counts, "no caller counts the PLANNED lines")
		require.Len(t, probes, 3, "before the pass, after it, then under the fence: %v", probes)
	})
	t.Run("the fence refuses DISPATCHED while lines remain", func(t *testing.T) {
		e := driveFixture(t, 2, FleetSafetyRequest{})
		op := e.current(t)
		c := recordPlanned(t, e)
		res, err := e.api.finishDriven(e.ctx, &FleetDriveResult{}, op)
		require.NoError(t, err)
		require.False(t, res.Dispatched)
		require.Equal(t, FleetDispatchRunning, e.current(t).Dispatch)
		probes, counts := c.split()
		require.Empty(t, counts, "the fence does not count the PLANNED lines")
		require.Len(t, probes, 1, "the fence's own probe: %v", probes)
	})
	// The classifier sees a count when one is issued: without this, a regexp that matched nothing
	// would pass every assertion above.
	t.Run("a count over the same predicate is recognised", func(t *testing.T) {
		e := driveFixture(t, 1, FleetSafetyRequest{})
		c := recordPlanned(t, e)
		require.Equal(t, int64(1), e.count(t, FleetPostingPlanned))
		_, err := fleetPlannedRemains(e.api.RDB.DB(e.ctx), e.op.ID)
		require.NoError(t, err)
		probes, counts := c.split()
		require.Len(t, counts, 1, "%v", c.all)
		require.Len(t, probes, 1, "%v", c.all)
	})
}
