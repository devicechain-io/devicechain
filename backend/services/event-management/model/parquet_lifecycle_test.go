// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestParquetRotationPinsTarget(t *testing.T) {
	api, s, d := lifecycleDB(t)
	e := changeDelivery(t, api, s, 0, ParquetActive)
	changed := target
	changed.Bucket = "elsewhere"
	_, err := s.SaveDestination(d.Incarnation, d.Generation, changed, []byte("new"))
	require.ErrorIs(t, err, ErrDestination)
	next, err := s.SaveDestination(d.Incarnation, d.Generation, target, []byte("new"))
	require.NoError(t, err)
	require.Equal(t, d.DestinationID, next.DestinationID)
	require.Equal(t, d.Prefix, next.Prefix)
	var current ParquetExport
	require.NoError(t, s.DB.First(&current).Error)
	require.Equal(t, e.Revision+1, current.Revision)
	require.Equal(t, e.Generation, current.Generation)
	require.Equal(t, e.Token, current.Token)
}

func lifecycleDB(t *testing.T) (*Api, ParquetDestinations, ParquetDestination) {
	t.Helper()
	s := destinationDB(t)
	db := s.DB.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, NewParquetLifecycleSchema().Migrate(db))
	d := initialDestination(t, s)
	require.NoError(t, s.RecordProbe(d))
	api := NewApi(&rdb.RdbManager{Database: db})
	api.ParquetExportEnabled = true
	return api, s, d
}

func changeDelivery(t *testing.T, api *Api, s ParquetDestinations, rev int64, state string) ParquetExport {
	t.Helper()
	e, err := api.SetParquetExport(s.DB.Statement.Context, time.Time{}, rev, state != ParquetDraining,
		ParquetOptions{Schedule: ParquetHourly, Paused: state == ParquetPaused})
	require.NoError(t, err)
	require.Equal(t, state, e.Delivery)
	require.Equal(t, rev+1, e.Revision)
	return e
}

func TestParquetOldProbe(t *testing.T) {
	api, s, d := lifecycleDB(t)
	newer, err := s.SaveDestination(d.Incarnation, d.Generation, target, []byte("new"))
	require.NoError(t, err)
	_, err = api.SetParquetExport(s.DB.Statement.Context, d.Incarnation, 0, true)
	require.ErrorIs(t, err, ErrDestination)
	require.NoError(t, s.RecordProbe(newer))
	e := changeDelivery(t, api, s, 0, ParquetActive)
	var job ParquetJob
	require.NoError(t, s.DB.First(&job).Error)
	require.Equal(t, newer.DestinationID, job.DestinationID)
	require.NotEmpty(t, e.Token)
	require.Equal(t, e.Token, job.ExportID)
	require.True(t, job.NextCycle.After(e.CoverageStart))
}

func TestParquetPauseCapture(t *testing.T) {
	api, s, _ := lifecycleDB(t)
	active := changeDelivery(t, api, s, 0, ParquetActive)
	paused := changeDelivery(t, api, s, 1, ParquetPaused)
	require.True(t, paused.Enabled)
	require.Equal(t, active.Token, paused.Token)
	sys := ParquetClaims{DB: s.DB.WithContext(core.WithSystemContext(t.Context()))}
	due, err := sys.Due(active.CoverageStart.Add(48*time.Hour), 1)
	require.NoError(t, err)
	require.Empty(t, due)
	require.NoError(t, NewParquetLifecycleSchema().Migrate(s.DB))
	got, err := api.SetParquetExport(s.DB.Statement.Context, time.Time{}, 1, true, ParquetOptions{Paused: true})
	require.ErrorIs(t, err, ErrParquetRevision)
	require.Equal(t, paused.Delivery, got.Delivery)
	require.Equal(t, paused.Revision, got.Revision)
}

func TestParquetPauseFencesOwner(t *testing.T) {
	api, s, _ := lifecycleDB(t)
	e := changeDelivery(t, api, s, 0, ParquetActive)
	c := ParquetClaims{DB: s.DB}
	require.NoError(t, s.DB.Create(&ParquetMarker{TenantId: e.TenantId, ExportID: e.Token, BatchID: 1, Count: 1}).Error)
	require.NoError(t, s.DB.Model(&ParquetJob{}).Where("export_id = ?", e.Token).Update("next_cycle", e.CoverageStart).Error)
	old := firstClaim(t, c)
	changeDelivery(t, api, s, 1, ParquetPaused)
	_, err := c.Claim("two")
	require.ErrorIs(t, err, ErrParquetLeaseLost)
	changeDelivery(t, api, s, 2, ParquetActive)
	require.ErrorIs(t, c.Renew(old), ErrParquetLeaseLost)
	next := firstClaim(t, c)
	require.Equal(t, old.RunID, next.RunID)
	require.Equal(t, old.Revision, next.Revision)
	require.Greater(t, next.Epoch, old.Epoch)
	require.NoError(t, c.Transition(next, ParquetRunHold, nil, "CONFLICT"))
	changeDelivery(t, api, s, 3, ParquetPaused)
	var held ParquetRun
	require.NoError(t, s.DB.Where("run_id = ?", next.RunID).Take(&held).Error)
	require.Equal(t, ParquetRunHold, held.State)
	changeDelivery(t, api, s, 4, ParquetActive)
	var resumed ParquetRun
	require.NoError(t, s.DB.Where("run_id = ?", next.RunID).Take(&resumed).Error)
	require.Equal(t, ParquetRunActive, resumed.State)
	require.Nil(t, resumed.NextRetry)
	run, err := c.Claim("two")
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, next.RunID, run.RunID)
	require.Empty(t, run.ErrorClass)
	require.ErrorIs(t, c.Renew(next), ErrParquetLeaseLost)
	require.NoError(t, c.Transition(*run, ParquetRunHold, nil, "CONFLICT"))
}

func TestParquetRetryHeldRun(t *testing.T) {
	for _, delivery := range []string{ParquetActive, ParquetDraining} {
		t.Run(delivery, func(t *testing.T) {
			api, s, _ := lifecycleDB(t)
			e := changeDelivery(t, api, s, 0, ParquetActive)
			c := ParquetClaims{DB: s.DB}
			require.NoError(t, s.DB.Create(&ParquetMarker{TenantId: e.TenantId, ExportID: e.Token, BatchID: 1, Count: 1}).Error)
			require.NoError(t, s.DB.Model(&ParquetJob{}).Where("export_id = ?", e.Token).Update("next_cycle", e.CoverageStart).Error)
			run := firstClaim(t, c)
			if delivery == ParquetDraining {
				e = changeDelivery(t, api, s, 1, delivery)
			}
			retry := func() (ParquetExport, error) {
				return api.SetParquetExport(s.DB.Statement.Context, e.Incarnation, e.Revision, true, ParquetOptions{Action: "RESUME"})
			}
			_, err := retry()
			require.ErrorIs(t, err, ErrParquetState, "nothing is held")
			require.NoError(t, c.Transition(run, ParquetRunHold, nil, "CONFLICT"))
			got, err := retry()
			require.NoError(t, err)
			require.Equal(t, delivery, got.Delivery)
			require.Equal(t, e.Enabled, got.Enabled)
			require.Equal(t, run.RunID, firstClaim(t, c).RunID)
		})
	}
}

func stoppedExport(t *testing.T) (*Api, ParquetDestinations, ParquetExport) {
	t.Helper()
	api, s, _ := lifecycleDB(t)
	e := changeDelivery(t, api, s, 0, ParquetActive)
	require.NoError(t, s.DB.Create(&ParquetMarker{TenantId: e.TenantId, ExportID: e.Token, BatchID: 1, Count: 1}).Error)
	stop := changeDelivery(t, api, s, 1, ParquetDraining)
	require.False(t, stop.Enabled)
	return api, s, stop
}

func TestParquetRestartDuringDrain(t *testing.T) {
	api, s, stop := stoppedExport(t)
	got, err := api.SetParquetExport(s.DB.Statement.Context, stop.Incarnation, stop.Revision, true)
	require.ErrorIs(t, err, ErrParquetState)
	require.Equal(t, stop.Token, got.Token)
}

func TestParquetDrainClaim(t *testing.T) {
	api, s, stop := stoppedExport(t)
	sys := ParquetClaims{DB: s.DB.WithContext(core.WithSystemContext(t.Context()))}
	due, err := sys.Due(time.Now(), 1)
	require.NoError(t, err)
	require.Equal(t, []string{stop.TenantId}, due)
	c := ParquetClaims{DB: s.DB}
	run := firstClaim(t, c)
	require.Equal(t, stop.Token, run.ExportID)
	require.NoError(t, c.Renew(run))
	require.NoError(t, s.DB.Model(&run).Update("state", ParquetRunPublished).Error)
	_, err = c.Claim("other")
	require.ErrorIs(t, err, ErrParquetState, "an assigned marker prevents close")
	require.NoError(t, s.DB.Model(&run).Update("state", ParquetRunActive).Error)
	require.NoError(t, s.DB.Where("export_id = ?", stop.Token).Delete(&ParquetMarker{}).Error)
	_, err = c.Claim("other")
	require.NoError(t, err)
	require.NoError(t, c.Renew(run))
	require.NoError(t, s.DB.Model(&run).Update("state", ParquetRunPublished).Error)
	closed := closeEmptyDrain(t, c)
	next := changeDelivery(t, api, s, closed.Revision, ParquetActive)
	require.NotEqual(t, stop.Token, next.Token)
}

func closeEmptyDrain(t *testing.T, c ParquetClaims) ParquetExport {
	t.Helper()
	empty, err := c.Claim("other")
	require.NoError(t, err)
	require.Nil(t, empty)
	var closed ParquetExport
	require.NoError(t, c.DB.First(&closed).Error)
	require.Equal(t, ParquetClosed, closed.Delivery)
	return closed
}

func TestParquetEnableLocksReviewedGeneration(t *testing.T) {
	api, s, d := lifecycleDB(t)
	next, err := s.SaveDestination(d.Incarnation, d.Generation, target, []byte("replacement"))
	require.NoError(t, err)
	require.NoError(t, s.RecordProbe(next))
	_, err = api.SetParquetExport(s.DB.Statement.Context, d.Incarnation, 0, true, ParquetOptions{Action: "ENABLE", Reviewed: d.Generation})
	require.ErrorIs(t, err, ErrParquetRevision)
}
