// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"sync"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/entity"
)

// Alarm siblings and field aliases share these reads. The lookups are lazy
// and independent so selecting a name never loads a profile snapshot.
type alarmDisplayPage struct {
	alarms []model.Alarm

	dispositionsOnce sync.Once
	dispositions     map[uint]*model.AlarmDisposition
	dispositionsErr  error

	assignmentOnce sync.Once
	assignments    map[uint]*assignmentResolver
	assignmentErr  error

	namesOnce sync.Once
	names     map[uint]*string
	namesErr  error

	valuesOnce sync.Once
	values     map[uint]model.AlarmValueDisplay
	valuesErr  error
}

func (r *AlarmResolver) displayFields() *alarmDisplayPage {
	r.displayOnce.Do(func() {
		if r.displayPage == nil {
			r.displayPage = &alarmDisplayPage{alarms: []model.Alarm{r.M}}
		}
	})
	return r.displayPage
}

func (r *AlarmResolver) OriginatorName(ctx context.Context) (*string, error) {
	if r.M.OriginatorType != string(entity.TypeDevice) {
		return nil, nil
	}
	page := r.displayFields()
	page.namesOnce.Do(func() {
		page.names, page.namesErr = r.S.GetApi(ctx).AlarmOriginatorNames(ctx, page.alarms)
	})
	return page.names[r.M.OriginatorId], page.namesErr
}

func (r *AlarmResolver) valueDisplay(ctx context.Context) (model.AlarmValueDisplay, error) {
	page := r.displayFields()
	page.valuesOnce.Do(func() {
		page.values, page.valuesErr = r.S.GetApi(ctx).AlarmValueDisplays(ctx, page.alarms)
	})
	return page.values[r.M.ID], page.valuesErr
}

func (r *AlarmResolver) AlarmName(ctx context.Context) (*string, error) {
	display, err := r.valueDisplay(ctx)
	return display.Name, err
}

func (r *AlarmResolver) LastValueMetricKey(ctx context.Context) (*string, error) {
	display, err := r.valueDisplay(ctx)
	return display.MetricKey, err
}

func (r *AlarmResolver) Unit(ctx context.Context) (*string, error) {
	display, err := r.valueDisplay(ctx)
	return display.Unit, err
}

func alarmPageResolvers(alarms []model.Alarm, s *SchemaResolver, ctx context.Context) []*AlarmResolver {
	display := &alarmDisplayPage{alarms: alarms}
	suppression := &alarmSuppressionPage{alarms: alarms}
	resolvers := make([]*AlarmResolver, 0, len(alarms))
	for _, alarm := range alarms {
		resolvers = append(resolvers, &AlarmResolver{M: alarm, S: s, C: ctx, displayPage: display, suppressionPage: suppression})
	}
	return resolvers
}

func alarmRows(alarms []*model.Alarm) []model.Alarm {
	rows := make([]model.Alarm, 0, len(alarms))
	for _, alarm := range alarms {
		rows = append(rows, *alarm)
	}
	return rows
}
