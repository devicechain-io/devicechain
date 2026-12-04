// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

// The legacy prefix below is the chain
// exactly as it stood when migrations began to register themselves, and it is FROZEN: never
// reorder, remove or append to it (testdata/frozen-migration-ids.txt pins it byte-for-byte, and
// an existing database's pending work depends on that order). A NEW migration lives in its own
// file and registers itself there, with an ID that sorts after every ID below:
//
//	var _ = MigrationChain.Register(NewFooSchema())
//
// The registered migrations run after the prefix, in ID order (core/rdb/migrationreg).
//
// This area was collapsed to a single baseline pre-GA (see NewBaselineSchema): the TWENTY-SIX
// migration chain that preceded it — the largest of the nine areas — existed only to walk
// developer databases forward, and until v1.0.0 there is no released version to upgrade from. An
// existing instance is recreated, not migrated ONTO THE BASELINE — which is not the same claim as
// "an existing instance is never migrated", and reading it as the second one is how the geometry
// archive shipped without the backfill an upgraded instance needed. Everything APPENDED below the
// baseline runs on live databases: v0.11.0 and v0.12.0 were each reached with `helm upgrade`. The
// IDs of those removed migrations stay recorded in any database that ran them, which gormigrate
// tolerates because the RdbManager runs with ValidateUnknownMigrations off (backend/core/rdb).
// Don't enable that validation without first reconciling those orphaned rows.
//
// CHANGING THE SCHEMA: register a migration (above). Do NOT rely on the baseline's AutoMigrate to
// converge a model change, and never edit the baseline — it builds from its own frozen snapshot
// types precisely so it does not track the live models (see baseline_snapshot.go and
// .agent-os/product/data-modeling.md).
var (
	legacyMigrations = []*gormigrate.Migration{
		NewBaselineSchema(),
		NewProfileLocationDeclarationSchema(),
		NewGeoFencesSchema(),
		NewListOrderIndexesSchema(),
		NewGeoFenceGeometryBlobsSchema(),
		NewGeoFenceSnapshotBackfill(),
		NewDeviceReplacementsSchema(),
		NewAssetPropertySchemaSchema(),
		NewDropAlarmMessageSchema(),
		NewDetectReconcileInstantsSchema(),
		NewProfileConfigurationDeclarationSchema(),
		NewDeviceConfigurationSchema(),
		NewCredentialSecretDigestSchema(),
		NewDeviceDisabledSchema(),
		NewDeviceDisabledIndexSchema(),
		NewMaintenanceWindowsSchema(),
		NewCommandImpactSchema(),
		NewAlarmScopeAnchorsSchema(),
		NewIssuedCustomerTokensSchema(),
		NewGroupAccessScopeSchema(),
		NewIssuedGroupTokensSchema(),
		NewPendingOwnershipFactsSchema(),
		NewMetricExpressionSchema(),
		NewProfileActivationsSchema(),
		NewDeviceTypeIndexSchema(),
		NewDeviceGatewaySchema(),
		NewEnrollmentSecretDigestSchema(),
		NewSelfRegistrationSchema(),
		NewIntegrationsSchema(),
		NewDeviceAliasesSchema(),
		NewPendingSessionKicksSchema(),
		NewDeviceTrustAnchorsSchema(),
		NewX509RevocationSchema(),
		NewProfileDecodersSchema(),
		NewRevocationKickQueueSchema(),
		NewDeviceTypeCommandChannelSchema(),
		NewRevocationExpansionMarkersSchema(),
		NewAnchorOcspSchema(),
		NewAlarmDispositionsSchema(),
		NewInstalledPositionSchema(),
		NewSemanticBindingsSchema(),
		NewAgentProposalsSchema(),
		NewCommandEncoderSchema(),
		NewAgentSafetySchema(),
		NewAutomationReviewsSchema(),
		NewAutomationReviewEnforcementSchema(),
		NewEntityAttributeUniqueKeySchema(),
		NewPendingEntityDeletionsSchema(),
		NewAlarmPositionDerivedSchema(),
		NewAlarmPositionStampSchema(),
		NewDeletionAlarmCascadeSchema(),
		NewAlarmSuppressionSchema(),
		NewPendingAlarmEventsSchema(),
		NewDeviceAttributeLockSchema(),
		NewDeviceConfigurationReportsSchema(),
		NewDecoderHealthWindowIndexesSchema(),
		NewAttributeGenerationsSchema(),
		NewFleetOperationsSchema(),
		NewAttributeWriterProtocolSchema(),
		NewDeviceAttributeTryLockSchema(),
		NewEffectGenerationsSchema(),
		NewRuleProvenanceSchema(),
		NewFleetLineTenantAwaitingIndexSchema(),
		NewFleetLineUnsettledIndexSchema(),
		NewFleetOperationPurgedLineCountSchema(),
		NewFleetLineEvidenceOpenIndexSchema(),
		NewFleetLineEvidenceCloseIndexSchema(),
		NewAttributeWriterOriginSchema(),
		NewAttributeOriginSchema(),
		NewAttributeDeletedEntityIndexSchema(),
		NewControlClaimsSchema(),
		NewFleetTargetSnapshotsSchema(),
		NewAttributeValueDigestIndexSchema(),
		NewX509RenewalSchema(),
		NewX509RenewalAdmissionSchema(),
	}
)

// MigrationChain registers migrations after the frozen device-management prefix.
var MigrationChain = migrationreg.NewChain("device-management", legacyMigrations...)

// Migrations is the chain gormigrate runs: MigrationChain's frozen prefix, then every registered
// migration in ID order. It is assembled in init, which Go runs after every package-level
// variable — every registration included — is initialized; an assembly fault panics there, so a
// process with a bad chain never starts.
var Migrations []*gormigrate.Migration

func init() { Migrations = MigrationChain.MustAssemble() }
