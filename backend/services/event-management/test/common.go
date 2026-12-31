// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"context"
	"time"

	emmodel "github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/mock"
	"gorm.io/gorm"
)

// Microservice information used for testing.
var EventManagementMicroservice = &core.Microservice{
	StartTime:                    time.Now(),
	InstanceId:                   "devicechain",
	TenantId:                     "tenant1",
	TenantName:                   "Tenant 1",
	MicroserviceId:               "event-management",
	MicroserviceName:             "Event Management",
	FunctionalArea:               "event-management",
	InstanceConfiguration:        config.InstanceConfiguration{},
	MicroserviceConfigurationRaw: make([]byte, 0),
}

/**
 * Mock for event management API.
 */

type MockApi struct {
	mock.Mock
}

func (api *MockApi) CaptureMeasurements() bool { return false }

func (api *MockApi) CreateLocationEvent(ctx context.Context, request *emmodel.LocationEventCreateRequest) (*emmodel.LocationEvent, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.LocationEvent), args.Error(1)
}

func (api *MockApi) CreateMeasurementEvent(ctx context.Context, request *emmodel.MeasurementEventCreateRequest) (*emmodel.MeasurementEvent, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.MeasurementEvent), args.Error(1)
}

func (api *MockApi) CreateAlertEvent(ctx context.Context, request *emmodel.AlertEventCreateRequest) (*emmodel.AlertEvent, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.AlertEvent), args.Error(1)
}

func (api *MockApi) CreateEnvelopeEvents(ctx context.Context, db *gorm.DB, events []*emmodel.Event) error {
	return api.Mock.Called(events).Error(0)
}

func (api *MockApi) CreateLocationEvents(ctx context.Context, db *gorm.DB, requests []*emmodel.LocationEventCreateRequest) ([]*emmodel.LocationEvent, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*emmodel.LocationEvent), args.Error(1)
}

func (api *MockApi) CreateMeasurementEvents(ctx context.Context, db *gorm.DB, requests []*emmodel.MeasurementEventCreateRequest) ([]*emmodel.MeasurementEvent, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*emmodel.MeasurementEvent), args.Error(1)
}

func (api *MockApi) CreateAlertEvents(ctx context.Context, db *gorm.DB, requests []*emmodel.AlertEventCreateRequest) ([]*emmodel.AlertEvent, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*emmodel.AlertEvent), args.Error(1)
}

func (api *MockApi) CreateStateChangeEvents(ctx context.Context, db *gorm.DB, requests []*emmodel.StateChangeEventCreateRequest) ([]*emmodel.StateChangeEvent, int64, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*emmodel.StateChangeEvent), args.Get(1).(int64), args.Error(2)
}

func (api *MockApi) CreateEventAnchors(ctx context.Context, db *gorm.DB, anchors []*emmodel.EventAnchor) error {
	args := api.Mock.Called()
	return args.Error(0)
}

func (api *MockApi) DeleteAnchorsForEntity(ctx context.Context, entityType string, entityToken string, before time.Time) (int64, error) {
	args := api.Mock.Called(entityType, entityToken, before)
	return int64(args.Int(0)), args.Error(1)
}

func (api *MockApi) AnchorsForEvent(ctx context.Context, eventId []byte, occurredTime time.Time) ([]emmodel.EventAnchor, error) {
	args := api.Mock.Called()
	return args.Get(0).([]emmodel.EventAnchor), args.Error(1)
}

func (api *MockApi) DistinctAnchorTenants(ctx context.Context) ([]string, error) {
	args := api.Mock.Called()
	return args.Get(0).([]string), args.Error(1)
}

// The two paged anchor reads pass their CURSOR to Called, so an expectation is set per
// cursor value. That is deliberate: a sweep that failed to advance its cursor, or
// advanced it to the wrong ref, would call with an argument no expectation matches and
// the mock fails the test — which is the failure a stub that ignored the cursor and
// replayed one canned page could not produce.
func (api *MockApi) DistinctAnchorTargetsAfter(ctx context.Context, afterType, afterToken string) ([]emmodel.AnchorRef, error) {
	args := api.Mock.Called(afterType, afterToken)
	return args.Get(0).([]emmodel.AnchorRef), args.Error(1)
}

func (api *MockApi) DistinctAnchorDeviceTokensAfter(ctx context.Context, after string) ([]emmodel.AnchorRef, error) {
	args := api.Mock.Called(after)
	return args.Get(0).([]emmodel.AnchorRef), args.Error(1)
}

func (api *MockApi) AnchorKeysForSweep(ctx context.Context, refs []emmodel.AnchorRef, after *emmodel.EventAnchor) ([]emmodel.EventAnchor, error) {
	args := api.Mock.Called(refs, after)
	return args.Get(0).([]emmodel.EventAnchor), args.Error(1)
}

func (api *MockApi) DeleteObservedAnchors(ctx context.Context, rows []emmodel.EventAnchor) (int64, error) {
	args := api.Mock.Called(rows)
	return int64(args.Int(0)), args.Error(1)
}

func (api *MockApi) RecordDeviceTokenHeld(ctx context.Context, token string, since time.Time) error {
	args := api.Mock.Called(token, since)
	return args.Error(0)
}

func (api *MockApi) DeletedDeviceTokenTenants(ctx context.Context) ([]string, error) {
	args := api.Mock.Called()
	return args.Get(0).([]string), args.Error(1)
}

func (api *MockApi) UnheldDeletedDeviceTokensAfter(ctx context.Context, after string, now time.Time) ([]emmodel.DeletedDeviceToken, error) {
	args := api.Mock.Called(after)
	return args.Get(0).([]emmodel.DeletedDeviceToken), args.Error(1)
}

func (api *MockApi) RecordDeviceTokenAbsent(ctx context.Context, d emmodel.DeletedDeviceToken, now time.Time) error {
	return api.Mock.Called(d, now).Error(0)
}

// PersistInTx runs fn directly (no real database in tests) passing a nil *gorm.DB
// handle. The batch create mocks above ignore the handle, so this preserves the
// all-or-nothing semantics that the production transaction provides while
// letting the .On(...) expectations record the persistence side effect.
func (api *MockApi) PersistInTx(ctx context.Context, fn func(db *gorm.DB) error) error {
	return fn(nil)
}

// EventExistsByAltId defaults to "not persisted" so the idempotent-ingestion
// dedup check never short-circuits a persistence test; a test exercising the
// dedup path can override it with an .On("EventExistsByAltId") expectation.
func (api *MockApi) EventExistsByAltId(ctx context.Context, db *gorm.DB, deviceToken string, altId string, occurred time.Time) (bool, error) {
	return false, nil
}

// EventsExistByAltId defaults to "none persisted", like EventExistsByAltId above.
func (api *MockApi) EventsExistByAltId(ctx context.Context, db *gorm.DB, keys []emmodel.AltIdKey) ([]bool, error) {
	return make([]bool, len(keys)), nil
}

// CreateEventRows is the persistence writer's grouped batch write; a test drives it with
// an .On("CreateEventRows") expectation.
func (api *MockApi) CreateEventRows(ctx context.Context, db *gorm.DB, rows *emmodel.EventRows) error {
	args := api.Mock.Called()
	return args.Error(0)
}

func (api *MockApi) Events(ctx context.Context, criteria emmodel.EventSearchCriteria) (*emmodel.EventSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.EventSearchResults), args.Error(1)
}

func (api *MockApi) LocationEvents(ctx context.Context, criteria emmodel.EventSearchCriteria) (*emmodel.LocationEventSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.LocationEventSearchResults), args.Error(1)
}

func (api *MockApi) MeasurementEvents(ctx context.Context, criteria emmodel.EventSearchCriteria) (*emmodel.MeasurementEventSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.MeasurementEventSearchResults), args.Error(1)
}

func (api *MockApi) StateChangeEvents(ctx context.Context, criteria emmodel.EventSearchCriteria) (*emmodel.StateChangeEventSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.StateChangeEventSearchResults), args.Error(1)
}

func (api *MockApi) AlertEvents(ctx context.Context, criteria emmodel.EventSearchCriteria) (*emmodel.AlertEventSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*emmodel.AlertEventSearchResults), args.Error(1)
}
