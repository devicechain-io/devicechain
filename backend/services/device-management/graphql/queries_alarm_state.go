// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"

	"github.com/devicechain-io/dc-device-management/model"
)

type incidentCycleResolver struct{ m *model.IncidentCycle }

func (r *incidentCycleResolver) AlarmToken() string      { return r.m.AlarmToken }
func (r *incidentCycleResolver) CycleId() string         { return r.m.CycleID }
func (r *incidentCycleResolver) RaisedAt() string        { return rfc3339(r.m.RaisedAt) }
func (r *incidentCycleResolver) AcknowledgedAt() *string { return rfc3339Ptr(r.m.AcknowledgedAt) }
func (r *incidentCycleResolver) ClearedAt() *string      { return rfc3339Ptr(r.m.ClearedAt) }

func (r *SchemaResolver) IncidentCycle(ctx context.Context, args struct {
	AlarmToken string
	CycleId    string
}) (*incidentCycleResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}
	cycle, err := r.GetApi(ctx).ReadIncidentCycle(ctx, args.AlarmToken, args.CycleId)
	if err != nil {
		return nil, err
	}
	return &incidentCycleResolver{m: cycle}, nil
}

// Find alarms by unique id.
func (r *SchemaResolver) AlarmsById(ctx context.Context, args struct {
	Ids []string
}) ([]*AlarmResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	ids, err := util.AsUintIds(args.Ids)
	if err != nil {
		return nil, err
	}
	found, err := api.AlarmsById(ctx, ids)
	if err != nil {
		return nil, err
	}

	return alarmPageResolvers(alarmRows(found), r, ctx), nil
}

// Find alarms by unique token.
func (r *SchemaResolver) AlarmsByToken(ctx context.Context, args struct {
	Tokens []string
}) ([]*AlarmResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	found, err := api.AlarmsByToken(ctx, args.Tokens)
	if err != nil {
		return nil, err
	}

	return alarmPageResolvers(alarmRows(found), r, ctx), nil
}

// Count the alarms matching the criteria per originating device type and severity.
func (r *SchemaResolver) AlarmCountsByDeviceType(ctx context.Context, args struct {
	Criteria model.AlarmCountCriteria
}) ([]*AlarmDeviceTypeCountResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}

	found, err := r.GetApi(ctx).AlarmCountsByDeviceType(ctx, args.Criteria)
	if err != nil {
		return nil, err
	}
	result := make([]*AlarmDeviceTypeCountResolver, 0, len(found))
	for _, c := range found {
		result = append(result, &AlarmDeviceTypeCountResolver{M: c, S: r, C: ctx})
	}
	return result, nil
}

// AlarmDeviceTypeCountResolver resolves one (device type, severity) alarm count.
type AlarmDeviceTypeCountResolver struct {
	M model.AlarmDeviceTypeCount
	S *SchemaResolver
	C context.Context
}

func (r *AlarmDeviceTypeCountResolver) DeviceType() *DeviceTypeResolver {
	return &DeviceTypeResolver{M: *r.M.DeviceType, S: r.S, C: r.C}
}

func (r *AlarmDeviceTypeCountResolver) Severity() string { return r.M.Severity }

func (r *AlarmDeviceTypeCountResolver) Count() int32 { return int32(r.M.Count) }

// Count the alarms matching the criteria per severity, optionally only those on one device type.
func (r *SchemaResolver) AlarmCountsBySeverity(ctx context.Context, args struct {
	Criteria   model.AlarmCountCriteria
	DeviceType *string
}) ([]*AlarmSeverityCountResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}

	found, err := r.GetApi(ctx).AlarmCountsBySeverity(ctx, args.Criteria, args.DeviceType)
	if err != nil {
		return nil, err
	}
	result := make([]*AlarmSeverityCountResolver, 0, len(found))
	for _, c := range found {
		result = append(result, &AlarmSeverityCountResolver{M: c})
	}
	return result, nil
}

// AlarmSeverityCountResolver resolves one per-severity alarm count.
type AlarmSeverityCountResolver struct {
	M model.AlarmSeverityCount
}

func (r *AlarmSeverityCountResolver) Severity() string { return r.M.Severity }

func (r *AlarmSeverityCountResolver) Count() int32 { return int32(r.M.Count) }

// List all alarms that match the given criteria.
func (r *SchemaResolver) Alarms(ctx context.Context, args struct {
	Criteria model.AlarmSearchCriteria
	After    *string
}) (*AlarmSearchResultsResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	args.Criteria.After = args.After
	args.Criteria.SkipCursorTotal = !gql.HasSelectedField(ctx, "pagination.totalRecords")
	found, err := api.Alarms(ctx, args.Criteria)
	if err != nil {
		return nil, err
	}
	return &AlarmSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// List alarm disposition labels that match the criteria.
func (r *SchemaResolver) AlarmDispositions(ctx context.Context, args struct {
	Criteria model.AlarmDispositionSearchCriteria
}) (*AlarmDispositionSearchResultsResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}

	found, err := r.GetApi(ctx).AlarmDispositions(ctx, args.Criteria)
	if err != nil {
		return nil, err
	}
	return &AlarmDispositionSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}
