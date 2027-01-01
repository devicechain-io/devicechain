// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/processor/parquet"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

type parquetUnavailable struct{ busy bool }

func (parquetUnavailable) Error() string { return "Parquet export unavailable" }
func (e parquetUnavailable) Extensions() map[string]any {
	ext := map[string]any{"code": model.CodeUnavailable}
	if e.busy {
		ext["reason"] = "BUSY"
	}
	return ext
}

func parquetError(err error) error {
	switch {
	case rdb.IsLockNotAvailable(err):
		return parquetUnavailable{busy: true}
	case errors.Is(err, model.ErrParquetRevision):
		return rdb.NewStaleWriteError("Parquet export")
	case errors.Is(err, model.ErrParquetState):
		return integrity.NewRefusal(integrity.ClassInvalid, "invalid Parquet transition. RESUME requires PAUSED or a held run. ABANDON requires a held run or RESTORE_HOLD")
	case errors.Is(err, model.ErrDestination):
		return integrity.NewRefusal(integrity.ClassInvalid, "invalid Parquet destination or credential")
	default:
		log.Error().Err(err).Msg("Parquet export request failed.")
		return parquetUnavailable{}
	}
}

func (r *SchemaResolver) reviewed(ctx context.Context, expected string, requiresSwitch bool) (model.ParquetExpected, error) {
	if err := authorizeParquet(ctx); err != nil {
		return model.ParquetExpected{}, err
	}
	if requiresSwitch && !r.GetApi(ctx).ParquetExportEnabled {
		return model.ParquetExpected{}, parquetUnavailable{}
	}
	p, err := model.DecodeParquetExpected(expected)
	if err != nil {
		return p, parquetError(err)
	}
	return p, nil
}

func (r *SchemaResolver) refreshed(ctx context.Context, err error) (*parquetExport, error) {
	if err != nil {
		return nil, parquetError(err)
	}
	return r.ParquetExport(ctx)
}

func (r *SchemaResolver) SaveParquetDestination(ctx context.Context, a struct {
	Expected   string
	Target     model.ParquetTarget
	Credential struct{ AccessKeyID, SecretAccessKey string }
}) (*parquetExport, error) {
	p, err := r.reviewed(ctx, a.Expected, true)
	if err != nil {
		return nil, err
	}
	if r.Destinations.Store == nil {
		return nil, parquetUnavailable{}
	}
	data, err := parquet.Credential(a.Credential.AccessKeyID, a.Credential.SecretAccessKey)
	if err != nil {
		return nil, parquetError(err)
	}
	defer clear(data)
	s := r.Destinations
	s.DB = r.GetApi(ctx).RDB.DB(ctx)
	_, err = s.SaveDestination(p.Incarnation, p.Generation, a.Target, data)
	return r.refreshed(ctx, err)
}

func (r *SchemaResolver) SetParquetExport(ctx context.Context, a struct {
	Expected, Action string
	Schedule         *string
}) (*parquetExport, error) {
	p, err := r.reviewed(ctx, a.Expected, a.Action == "ENABLE" || a.Action == "RESUME")
	if err != nil {
		return nil, err
	}
	switch a.Action {
	case "ENABLE", "PAUSE", "RESUME", "STOP", "ABANDON":
	default:
		return nil, parquetError(model.ErrParquetState)
	}
	opt := model.ParquetOptions{Action: a.Action, Reviewed: p.Generation, Paused: a.Action == "PAUSE"}
	if a.Schedule != nil {
		if a.Action != "ENABLE" || (*a.Schedule != model.ParquetHourly && *a.Schedule != model.ParquetDaily) {
			return nil, parquetError(model.ErrParquetState)
		}
		opt.Schedule = *a.Schedule
	}
	enabled := a.Action != "STOP" && a.Action != "ABANDON"
	_, err = r.GetApi(ctx).SetParquetExport(ctx, p.Incarnation, p.Revision, enabled, opt)
	return r.refreshed(ctx, err)
}

type parquetTest struct {
	result string
	export *parquetExport
}

func (p *parquetTest) Result() string         { return p.result }
func (p *parquetTest) Export() *parquetExport { return p.export }

var probing sync.Map

func (r *SchemaResolver) TestParquetDestination(ctx context.Context, a struct{ Expected string }) (*parquetTest, error) {
	p, err := r.reviewed(ctx, a.Expected, true)
	if err != nil {
		return nil, err
	}
	if r.Probe == nil || (r.Pressure != nil && r.Pressure()) || !gqlcore.TakeRequestBudget(ctx, "Parquet probe", 1, 1) {
		return nil, parquetUnavailable{}
	}
	tenant, _ := core.TenantFromContext(ctx)
	if _, busy := probing.LoadOrStore(tenant, true); busy {
		return nil, parquetUnavailable{}
	}
	defer probing.Delete(tenant)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s := r.Destinations
	s.DB = r.GetApi(ctx).RDB.DB(ctx)
	var pin model.ParquetDestination
	if err := s.DB.Where("tenant_id = ?", tenant).Find(&pin).Error; err != nil {
		return nil, parquetError(err)
	}
	if pin.Generation != p.Generation || (pin.DestinationID != "" && !pin.Incarnation.Equal(p.Incarnation)) {
		return nil, parquetError(model.ErrParquetRevision)
	}
	if pin.DestinationID == "" {
		return nil, parquetError(model.ErrDestination)
	}
	result, err := r.Probe(ctx, s, pin)
	if err == nil && result == parquetstore.ProbeOK {
		err = s.RecordProbe(pin)
	}
	current, err := r.refreshed(ctx, err)
	if err != nil {
		return nil, err
	}
	return &parquetTest{string(result), current}, nil
}
