// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/mock"
)

// Microservice information used for testing.
var DeviceManagementMicroservice = &core.Microservice{
	StartTime:                    time.Now(),
	InstanceId:                   "devicechain",
	TenantId:                     "tenant1",
	TenantName:                   "Tenant 1",
	MicroserviceId:               "device-management",
	MicroserviceName:             "Device Management",
	FunctionalArea:               "device-management",
	InstanceConfiguration:        config.InstanceConfiguration{},
	MicroserviceConfigurationRaw: make([]byte, 0),
}

/**
 * Mock for device management API.
 */

type MockApi struct {
	mock.Mock
	// ProfileScopeResult is the scope half of what ProfileResolutionByDeviceType
	// returns (ADR-051). A nil value (the default) yields an empty scope, so the many
	// resolver tests that predate the denormalization need not set it; a test asserting
	// scope stamping sets it. A plain field (not a testify expectation) keeps it
	// lock-free and deterministic — the suite news a fresh MockApi per test, so it
	// never leaks.
	ProfileScopeResult *model.ProfileScope
	// MetricDefsResult is the metrics half: the published version's metric
	// definitions, projected the way the real loader projects them. Nil (the default)
	// declares none.
	MetricDefsResult []*model.MetricDefinition
	// ProfileResolutionArg captures the deviceTypeId last passed to
	// ProfileResolutionByDeviceType, so a test can assert the resolver keys on the
	// device's TYPE id (not, say, its row id).
	ProfileResolutionArg uint
	// ProfileResolutionCalls counts the reads, so a test can assert one per event.
	ProfileResolutionCalls int
	// ProfileResolutionErr, when set, makes ProfileResolutionByDeviceType fail — so a
	// test can assert profile resolution runs (and aborts) before any state mutation.
	ProfileResolutionErr error

	// LocationDeclarationResult is returned by LocationDeclarationByDeviceType
	// (ADR-078). Nil (the default) means the profile declares no location — the state
	// the undeclared-position warning fires on.
	LocationDeclarationResult *model.LocationDeclaration
	// LocationDeclarationArg captures the deviceTypeId last passed, so a test can
	// assert the check keys on the device's TYPE rather than its row id.
	LocationDeclarationArg uint
	// LocationDeclarationCalls counts the lookups, so a test can prove the memo spares
	// the hot path a query per event rather than only sparing it a log line.
	LocationDeclarationCalls int
	// LocationDeclarationErr, when set, makes the lookup fail — so a test can assert an
	// unanswerable check degrades to silence and never touches the event.
	LocationDeclarationErr error

	// MembershipsFn, when set, returns an entity's dynamic-group memberships (ADR-062)
	// per (entityType, entityId) — so a resolver test can give the device and an anchor
	// different memberships and assert the stamped union. Nil returns MembershipsResult.
	MembershipsFn func(entityType string, entityId uint) []model.GroupMembership
	// MembershipsResult is the default memberships returned when MembershipsFn is unset
	// (nil → empty, so a test that does not care gets no scope stamp).
	MembershipsResult []model.GroupMembership
	// MembershipsErr, when set, makes MembershipsForEntity fail.
	MembershipsErr error
	// AnyScopedGroupsResult forces the pay-nothing gate open; otherwise the gate is open
	// iff the suite configured any memberships, so a membership test needn't set both.
	AnyScopedGroupsResult bool
	// AnyScopedGroupsErr, when set, makes AnyScopedGroups fail.
	AnyScopedGroupsErr error
}

// AnyScopedGroups (ADR-062 Decision 7) reports whether the resolver's pay-nothing gate is
// open: true when explicitly forced or when the suite configured any memberships (so a
// membership-stamp test does not have to set both). Default false → the resolver
// short-circuits and stamps nothing.
func (api *MockApi) AnyScopedGroups(ctx context.Context) (bool, error) {
	if api.AnyScopedGroupsErr != nil {
		return false, api.AnyScopedGroupsErr
	}
	return api.AnyScopedGroupsResult || api.MembershipsFn != nil || len(api.MembershipsResult) > 0, nil
}

// MembershipsForEntity (ADR-062) returns the suite-configured memberships for the
// entity — MembershipsFn if set, else MembershipsResult — or an error. The default
// (both unset) is empty: a resolver test that does not care stamps no scope.
func (api *MockApi) MembershipsForEntity(ctx context.Context, entityType string, entityId uint) ([]model.GroupMembership, error) {
	if api.MembershipsErr != nil {
		return nil, api.MembershipsErr
	}
	if api.MembershipsFn != nil {
		return api.MembershipsFn(entityType, entityId), nil
	}
	return api.MembershipsResult, nil
}

// EventScope assembles the scope facts configured by the resolver test.
func (api *MockApi) EventScope(ctx context.Context, deviceId uint) (model.EventScopeSnapshot, error) {
	edges, err := api.TrackedRelationshipsForDevice(ctx, deviceId)
	if err != nil {
		return model.EventScopeSnapshot{}, err
	}
	snapshot := model.EventScopeSnapshot{Relationships: edges.Results}
	any, err := api.AnyScopedGroups(ctx)
	if err != nil || !any {
		return snapshot, err
	}
	snapshot.Memberships, err = api.MembershipsForEntity(ctx, "device", deviceId)
	if err != nil {
		return model.EventScopeSnapshot{}, err
	}
	for _, edge := range snapshot.Relationships {
		if edge.TargetToken == "" {
			continue
		}
		memberships, err := api.MembershipsForEntity(ctx, edge.TargetType, edge.TargetId)
		if err != nil {
			return model.EventScopeSnapshot{}, err
		}
		for _, m := range memberships {
			m.AccessScope = false
			snapshot.Memberships = append(snapshot.Memberships, m)
		}
	}
	return snapshot, nil
}

func (api *MockApi) DeviceTypesById(ctx context.Context, ids []uint) ([]*model.DeviceType, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.DeviceType), args.Error(1)
}

func (api *MockApi) DeviceTypesByToken(ctx context.Context, tokens []string) ([]*model.DeviceType, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.DeviceType), args.Error(1)
}

func (api *MockApi) DeviceTypes(ctx context.Context, criteria model.DeviceTypeSearchCriteria) (*model.DeviceTypeSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceTypeSearchResults), args.Error(1)
}

func (api *MockApi) DevicesById(ctx context.Context, ids []uint) ([]*model.Device, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.Device), args.Error(1)
}

func (api *MockApi) DevicesByToken(ctx context.Context, tokens []string) ([]*model.Device, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.Device), args.Error(1)
}

func (api *MockApi) Devices(ctx context.Context, criteria model.DeviceSearchCriteria) (*model.DeviceSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceSearchResults), args.Error(1)
}

func (api *MockApi) AnchorDevices(ctx context.Context, criteria model.AnchorDeviceSearchCriteria) (*model.DeviceSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceSearchResults), args.Error(1)
}

func (api *MockApi) CustomerDevices(ctx context.Context, criteria model.CustomerDeviceSearchCriteria) (*model.DeviceSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceSearchResults), args.Error(1)
}

func (api *MockApi) CreateDeviceCredential(ctx context.Context, request *model.DeviceCredentialCreateRequest) (*model.DeviceCredential, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceCredential), args.Error(1)
}

func (api *MockApi) UpdateDeviceCredential(ctx context.Context, token string, request *model.DeviceCredentialUpdateRequest) (*model.DeviceCredential, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceCredential), args.Error(1)
}

func (api *MockApi) DeviceCredentialsById(ctx context.Context, ids []uint) ([]*model.DeviceCredential, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.DeviceCredential), args.Error(1)
}

func (api *MockApi) DeviceCredentialsByToken(ctx context.Context, tokens []string) ([]*model.DeviceCredential, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.DeviceCredential), args.Error(1)
}

func (api *MockApi) DeviceCredentials(ctx context.Context, criteria model.DeviceCredentialSearchCriteria) (*model.DeviceCredentialSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceCredentialSearchResults), args.Error(1)
}

func (api *MockApi) DeviceCredentialByCredentialId(ctx context.Context, credentialType string, credentialId string) (*model.DeviceCredential, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceCredential), args.Error(1)
}

func (api *MockApi) AuthenticateDevice(ctx context.Context, presented *model.PresentedCredential, now time.Time) (*model.Device, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.Device), args.Error(1)
}

func (api *MockApi) AuthenticateDeviceConnect(ctx context.Context, presented *model.PresentedCredential, now time.Time) (*model.Device, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.Device), args.Error(1)
}

func (api *MockApi) ResolveX509Connect(ctx context.Context, fingerprint string, now time.Time) (*model.X509Connect, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.X509Connect), args.Error(1)
}

func (api *MockApi) CompleteX509Renewal(ctx context.Context, found *model.X509Connect, verified *x509trust.Verified,
	now time.Time, admission *model.X509Admission, confirm func(context.Context) error) error {
	return api.Mock.Called().Error(0)
}

func (api *MockApi) ResolveX509Revocation(ctx context.Context, anchor *model.DeviceTrustAnchor, keys x509trust.RevocationQuery, now time.Time) (x509trust.RevocationState, error) {
	args := api.Mock.Called()
	return args.Get(0).(x509trust.RevocationState), args.Error(1)
}

func (api *MockApi) AuthenticateIntegration(ctx context.Context, integrationToken, presented string) (*model.Integration, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.Integration), args.Error(1)
}

func (api *MockApi) DeviceHoldsAlias(ctx context.Context, deviceId uint, scheme, value string) (bool, error) {
	args := api.Mock.Called()
	return args.Bool(0), args.Error(1)
}

func (api *MockApi) RecordIntegrationUndecoded(ctx context.Context, integrationToken, presented string, count int64, sampleHex string) error {
	args := api.Mock.Called()
	return args.Error(0)
}

func (api *MockApi) ResolveDeviceCredential(ctx context.Context, presented *model.PresentedCredential, now time.Time) (*model.Device, string, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.Device), args.String(1), args.Error(2)
}

func (api *MockApi) EntityRelationshipsById(ctx context.Context, ids []uint) ([]*model.EntityRelationship, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.EntityRelationship), args.Error(1)
}

func (api *MockApi) EntityRelationshipsByToken(ctx context.Context, tokens []string) ([]*model.EntityRelationship, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.EntityRelationship), args.Error(1)
}

func (api *MockApi) EntityRelationships(ctx context.Context,
	criteria model.EntityRelationshipSearchCriteria) (*model.EntityRelationshipSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.EntityRelationshipSearchResults), args.Error(1)
}

func (api *MockApi) TrackedRelationshipsForDevice(ctx context.Context,
	deviceId uint) (*model.EntityRelationshipSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.EntityRelationshipSearchResults), args.Error(1)
}

func (api *MockApi) CreateEntityRelationship(ctx context.Context, request *model.EntityRelationshipCreateRequest) (*model.EntityRelationship, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.EntityRelationship), args.Error(1)
}

func (api *MockApi) EntityRelationshipTypesByToken(ctx context.Context, tokens []string) ([]*model.EntityRelationshipType, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.EntityRelationshipType), args.Error(1)
}

func (api *MockApi) CreateMetricDefinition(ctx context.Context, request *model.MetricDefinitionCreateRequest) (*model.MetricDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.MetricDefinition), args.Error(1)
}

func (api *MockApi) UpdateMetricDefinition(ctx context.Context, token string, request *model.MetricDefinitionUpdateRequest) (*model.MetricDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.MetricDefinition), args.Error(1)
}

func (api *MockApi) MetricDefinitionsById(ctx context.Context, ids []uint) ([]*model.MetricDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.MetricDefinition), args.Error(1)
}

func (api *MockApi) MetricDefinitionsByToken(ctx context.Context, tokens []string) ([]*model.MetricDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.MetricDefinition), args.Error(1)
}

func (api *MockApi) MetricDefinitions(ctx context.Context, criteria model.MetricDefinitionSearchCriteria) (*model.MetricDefinitionSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.MetricDefinitionSearchResults), args.Error(1)
}

func (api *MockApi) TestMetricFormula(ctx context.Context, request *model.MetricFormulaTestRequest) (*model.MetricFormulaTestResult, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.MetricFormulaTestResult), args.Error(1)
}

// ProfileResolutionByDeviceType returns the suite-set ProfileScopeResult and
// MetricDefsResult as one resolution, or an empty one when neither is set (the default
// for tests that don't care about it).
func (api *MockApi) ProfileResolutionByDeviceType(ctx context.Context, deviceTypeId uint) (model.ProfileResolution, error) {
	api.ProfileResolutionArg = deviceTypeId
	api.ProfileResolutionCalls++
	if api.ProfileResolutionErr != nil {
		return model.ProfileResolution{}, api.ProfileResolutionErr
	}
	scope := model.ProfileScope{}
	if api.ProfileScopeResult != nil {
		scope = *api.ProfileScopeResult
	}
	return model.NewProfileResolution(scope, api.MetricDefsResult), nil
}

// LocationDeclarationByDeviceType (ADR-078) returns the suite-set declaration, or nil
// (undeclared) when unset — the default, so every resolver test that predates the
// declaration behaves as an undeclared profile without setting anything. Plain fields
// rather than testify expectations, matching ProfileResolutionByDeviceType above: the
// resolver may call this zero or one time per event depending on its memo, and a
// strict expectation would make the memo's own correctness look like a mock failure.
func (api *MockApi) LocationDeclarationByDeviceType(ctx context.Context, deviceTypeId uint) (*model.LocationDeclaration, error) {
	api.LocationDeclarationArg = deviceTypeId
	api.LocationDeclarationCalls++
	if api.LocationDeclarationErr != nil {
		return nil, api.LocationDeclarationErr
	}
	return api.LocationDeclarationResult, nil
}

// DeviceLocationDeclaration (ADR-078) is the per-device-token read of the same
// published declaration. It uses testify expectations rather than the plain fields
// above because nothing in the ingest path calls it — it is a query surface, so a
// test that exercises it is asserting on it deliberately.
func (api *MockApi) DeviceLocationDeclaration(ctx context.Context, deviceToken string) (*model.DeviceLocationCapability, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceLocationCapability), args.Error(1)
}

func (api *MockApi) CreateCommandDefinition(ctx context.Context, request *model.CommandDefinitionCreateRequest) (*model.CommandDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.CommandDefinition), args.Error(1)
}

func (api *MockApi) UpdateCommandDefinition(ctx context.Context, token string, request *model.CommandDefinitionUpdateRequest) (*model.CommandDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.CommandDefinition), args.Error(1)
}

func (api *MockApi) CommandDefinitionsById(ctx context.Context, ids []uint) ([]*model.CommandDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.CommandDefinition), args.Error(1)
}

func (api *MockApi) CommandDefinitionsByToken(ctx context.Context, tokens []string) ([]*model.CommandDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.CommandDefinition), args.Error(1)
}

func (api *MockApi) CommandDefinitions(ctx context.Context, criteria model.CommandDefinitionSearchCriteria) (*model.CommandDefinitionSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.CommandDefinitionSearchResults), args.Error(1)
}

func (api *MockApi) CommandDefinitionsByDeviceType(ctx context.Context, deviceTypeId uint) ([]*model.CommandDefinition, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.CommandDefinition), args.Error(1)
}

func (api *MockApi) DeviceCommandVocabulary(ctx context.Context, deviceToken string) (*model.CommandVocabulary, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.CommandVocabulary), args.Error(1)
}

func (api *MockApi) AlarmsById(ctx context.Context, ids []uint) ([]*model.Alarm, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.Alarm), args.Error(1)
}

func (api *MockApi) AlarmsByToken(ctx context.Context, tokens []string) ([]*model.Alarm, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.Alarm), args.Error(1)
}

func (api *MockApi) Alarms(ctx context.Context, criteria model.AlarmSearchCriteria) (*model.AlarmSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.AlarmSearchResults), args.Error(1)
}

func (api *MockApi) AlarmCountsByDeviceType(ctx context.Context, criteria model.AlarmCountCriteria) ([]model.AlarmDeviceTypeCount, error) {
	args := api.Mock.Called()
	return args.Get(0).([]model.AlarmDeviceTypeCount), args.Error(1)
}

func (api *MockApi) AlarmCountsBySeverity(ctx context.Context, criteria model.AlarmCountCriteria, deviceType *string) ([]model.AlarmSeverityCount, error) {
	args := api.Mock.Called()
	return args.Get(0).([]model.AlarmSeverityCount), args.Error(1)
}

func (api *MockApi) AcknowledgeAlarm(ctx context.Context, token string, by *string) (*model.Alarm, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.Alarm), args.Error(1)
}

func (api *MockApi) ClearAlarm(ctx context.Context, token string) (*model.Alarm, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.Alarm), args.Error(1)
}

func (api *MockApi) ApplyAlarmContributorEdge(ctx context.Context, deviceId uint, alarmKey, metricKey, ruleID, edge, severity string, value *float64, occurredTime time.Time, requiresPosition *bool) error {
	args := api.Mock.Called()
	return args.Error(0)
}

func (api *MockApi) SetEntityAttribute(ctx context.Context, request *model.EntityAttributeSetRequest) (*model.EntityAttribute, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.EntityAttribute), args.Error(1)
}

func (api *MockApi) EntityAttributes(ctx context.Context,
	criteria model.EntityAttributeSearchCriteria) (*model.EntityAttributeSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.EntityAttributeSearchResults), args.Error(1)
}

func (api *MockApi) DeleteEntityAttribute(ctx context.Context, entityType string, entity string, scope string, attrKey string) (bool, error) {
	args := api.Mock.Called()
	return args.Get(0).(bool), args.Error(1)
}

func (api *MockApi) EntityAttributesByEntity(ctx context.Context, entityType string, entityId uint, scope *string) ([]*model.EntityAttribute, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.EntityAttribute), args.Error(1)
}

func (api *MockApi) CreateProvisioningProfile(ctx context.Context, request *model.ProvisioningProfileCreateRequest) (*model.ProvisioningProfile, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.ProvisioningProfile), args.Error(1)
}

func (api *MockApi) UpdateProvisioningProfile(ctx context.Context, token string, request *model.ProvisioningProfileUpdateRequest) (*model.ProvisioningProfile, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.ProvisioningProfile), args.Error(1)
}

func (api *MockApi) ProvisioningProfilesById(ctx context.Context, ids []uint) ([]*model.ProvisioningProfile, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.ProvisioningProfile), args.Error(1)
}

func (api *MockApi) ProvisioningProfilesByToken(ctx context.Context, tokens []string) ([]*model.ProvisioningProfile, error) {
	args := api.Mock.Called()
	return args.Get(0).([]*model.ProvisioningProfile), args.Error(1)
}

func (api *MockApi) ProvisioningProfiles(ctx context.Context, criteria model.ProvisioningProfileSearchCriteria) (*model.ProvisioningProfileSearchResults, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.ProvisioningProfileSearchResults), args.Error(1)
}

func (api *MockApi) InitiateDeviceClaim(ctx context.Context, request *model.DeviceClaimInitiateRequest) (*model.DeviceClaim, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceClaim), args.Error(1)
}

func (api *MockApi) ClaimDevice(ctx context.Context, request *model.DeviceClaimRequest, now time.Time) (*model.EntityRelationship, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.EntityRelationship), args.Error(1)
}

func (api *MockApi) CancelDeviceClaim(ctx context.Context, deviceToken string) (bool, error) {
	args := api.Mock.Called()
	return args.Get(0).(bool), args.Error(1)
}

func (api *MockApi) DeviceClaimByDeviceToken(ctx context.Context, deviceToken string) (*model.DeviceClaim, error) {
	args := api.Mock.Called()
	return args.Get(0).(*model.DeviceClaim), args.Error(1)
}

func (api *MockApi) AlarmLifecycles(ctx context.Context, tokens []string) ([]model.AlarmLifecycle, error) {
	args := api.Mock.Called()
	return args.Get(0).([]model.AlarmLifecycle), args.Error(1)
}
