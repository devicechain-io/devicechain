// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the device-management service.
import { tenantSession } from '@/auth/tenantSession';
import { listAll } from './list-all';
import { refusedAsUnserved, unservedArgument, unservedField, unservedInputField } from './rolling-upgrade';
import { gql, GraphQLRequestError, type RequestOptions } from '@devicechain/client';
import { graphql } from '@/gql/device-management';
import type {
  DevicesQuery,
  DeviceSearchCriteria,
  DeviceTypesQuery,
  DeviceTypeCreateRequest,
  DeviceTypeUpdateRequest,
  DeviceCreateRequest,
  DeviceUpdateRequest,
  DeviceBulkCreateRequest,
  DeviceImportRow,
  DeviceImportMode,
  DeviceImportOutcome,
  DeviceEsimSeedRequest,
  EntityGroupsQuery,
  EntityGroupCreateRequest,
  EntityGroupUpdateRequest,
  DeviceProfilesQuery,
  DeviceProfileByTokenQuery,
  DeviceProfilePublishedVocabularyQuery,
  DeviceProfileVersionsQuery,
  CalculatedMetricPlanQuery,
  DeviceProfileCreateRequest,
  DeviceProfileUpdateRequest,
  MetricDefinitionsQuery,
  TestMetricFormulaQuery,
  TestMetricFormulaQueryVariables,
  MetricDefinitionCreateRequest,
  MetricDefinitionUpdateRequest,
  CommandDefinitionsQuery,
  DeviceCommandVocabularyQuery,
  DeviceByTokenQuery,
  DeviceGatewayQuery,
  DeviceLocationDeclarationQuery,
  DeviceMetricVocabularyQuery,
  CommandDefinitionCreateRequest,
  CommandDefinitionUpdateRequest,
  DetectionRulesQuery,
  AuthoredVia,
  DetectionRuleCreateRequest,
  DetectionRuleUpdateRequest,
  ScopeGroupsQuery,
  EntityGroupVersionsQuery,
  GroupAccessQuery,
  DeviceGroupTargetsQuery,
  DeviceFacet,
} from '@/gql/device-management/graphql';

export type { DeviceFacet };

export type DeviceESIMFilters = Pick<DeviceSearchCriteria, 'hasEsim' | 'esimProvider' | 'eid' | 'iccid'>;

// Public types are derived from the generated operation results so they always
// reflect the actual selection sets and can never drift from the schema.
export type Device = DevicesQuery['devices']['results'][number];
export type DeviceType = DeviceTypesQuery['deviceTypes']['results'][number];
export type Pagination = DevicesQuery['devices']['pagination'];
export type DeviceSearchResults = DevicesQuery['devices'];
export type DeviceTypeSearchResults = DeviceTypesQuery['deviceTypes'];
// The uniform entity group (ADR-061). All four registry families share it,
// distinguished by memberType. DeviceGroup et al. are memberType-specialized
// aliases defined alongside their family wrappers below.
export type EntityGroup = EntityGroupsQuery['entityGroups']['results'][number];
export type EntityGroupSearchResults = EntityGroupsQuery['entityGroups'];

export type DeviceProfile = DeviceProfilesQuery['deviceProfiles']['results'][number];
export type DeviceProfileSearchResults = DeviceProfilesQuery['deviceProfiles'];
export type DeviceProfileDetail = NonNullable<DeviceProfileByTokenQuery['deviceProfilesByToken'][number]>;
export type DeviceProfileVersion = DeviceProfileVersionsQuery['deviceProfileVersions'][number];
export type MetricDefinition = MetricDefinitionsQuery['metricDefinitions']['results'][number];
export type CommandDefinition = CommandDefinitionsQuery['commandDefinitions']['results'][number];
// The published vocabulary a device accepts (ADR-043 decision 3) — distinct from
// CommandDefinition, which is the authored draft. A PublishedCommand carries no id or
// token: it is a snapshot copy, and the draft it came from may since have changed.
// Null when the token resolves to no device — a saved view can outlive its device.
export type DeviceCommandVocabulary = DeviceCommandVocabularyQuery['deviceCommandVocabulary'];
export type PublishedCommand = NonNullable<DeviceCommandVocabulary>['commands'][number];
// Whether a device reports its own position, resolved through the profile version the
// device ACTUALLY RESOLVES (its type's profile's active PUBLISHED version) — NOT the
// draft on DeviceProfile.location, which is what an author is editing. Null when the
// token resolves to no device; `declared: false` is the different, real answer that a
// live device's profile says nothing about position.
export type DeviceLocationCapability =
  DeviceLocationDeclarationQuery['deviceLocationDeclaration'];
export type DetectionRule = DetectionRulesQuery['detectionRules']['results'][number];

// Re-export the generated request inputs so forms can type their request objects
// without reaching into the generated module directly.
export type {
  DeviceTypeCreateRequest,
  DeviceTypeUpdateRequest,
  DeviceCreateRequest,
  DeviceUpdateRequest,
  DeviceBulkCreateRequest,
  EntityGroupCreateRequest,
  EntityGroupUpdateRequest,
  DeviceProfileCreateRequest,
  DeviceProfileUpdateRequest,
  MetricDefinitionCreateRequest,
  MetricDefinitionUpdateRequest,
  CommandDefinitionCreateRequest,
  CommandDefinitionUpdateRequest,
  DetectionRuleCreateRequest,
  DetectionRuleUpdateRequest,
};

// ── Devices ─────────────────────────────────────────────────────────────

const DEVICES = graphql(`
  query Devices($criteria: DeviceSearchCriteria!) {
    devices(criteria: $criteria) {
      results {
        id
        token
        name
        description
        externalId
        metadata
        createdAt
        enabled
        disabledAt
        deviceType {
          id
          token
          name
          icon
          backgroundColor
          foregroundColor
          borderColor
        }
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

const ESIM_FILTER_REFUSALS = ['hasEsim', 'esimProvider', 'eid', 'iccid'].map(
  (field) => unservedInputField('DeviceSearchCriteria', field),
);

export class ESIMFiltersUnavailable extends Error {}

export async function listDevices(opts: {
  pageNumber: number;
  pageSize: number;
  deviceType?: string;
  /** Only devices whose name or token contains this text, ignoring case. Blank is no filter. */
  nameContains?: string;
  /** Only devices holding a credential this provisioning profile issued (unscoped callers). */
  provisioningProfile?: string;
  /** Only devices earmarked for this provisioning profile (unscoped callers). */
  expectedProvisioningProfile?: string;
  esim?: DeviceESIMFilters;
}): Promise<DeviceSearchResults> {
  try {
    const data = await gql('device-management', DEVICES, {
      criteria: {
        pageNumber: opts.pageNumber,
        pageSize: opts.pageSize,
        deviceType: opts.deviceType ?? null,
        ...(opts.nameContains?.trim() ? { nameContains: opts.nameContains.trim() } : {}),
        // Omitted, not null, when unset: a scoped caller's request must not name the fields at all.
        ...(opts.provisioningProfile ? { provisioningProfile: opts.provisioningProfile } : {}),
        ...(opts.expectedProvisioningProfile
          ? { expectedProvisioningProfile: opts.expectedProvisioningProfile }
          : {}),
        ...opts.esim,
      },
    });
    return data.devices;
  } catch (err) {
    // Keep the selected filters authoritative, including for an in-progress export.
    if (refusedAsUnserved(err, ESIM_FILTER_REFUSALS)) throw new ESIMFiltersUnavailable();
    throw err;
  }
}

const DEVICES_BY_TOKEN_ROWS = graphql(`
  query DevicesByTokenRows($tokens: [String!]!) {
    devicesByToken(tokens: $tokens) {
      id
      token
      name
      description
      externalId
      metadata
      createdAt
      enabled
      disabledAt
      deviceType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
  }
`);

/** Device rows shaped like a list page's, for the tokens given (those that no longer exist are omitted). */
export async function getDeviceRows(tokens: string[]): Promise<DeviceSearchResults['results']> {
  if (tokens.length === 0) return [];
  const data = await gql('device-management', DEVICES_BY_TOKEN_ROWS, { tokens });
  return data.devicesByToken;
}

const DEVICE_NAMES = graphql(`
  query DeviceNames($tokens: [String!]!) {
    devicesByToken(tokens: $tokens) {
      token
      name
    }
  }
`);

export async function getDeviceNames(tokens: string[]) {
  const data = await gql('device-management', DEVICE_NAMES, { tokens });
  return data.devicesByToken;
}

const DEVICE_BY_TOKEN = graphql(`
  query DeviceByToken($tokens: [String!]!) {
    devicesByToken(tokens: $tokens) {
      id
      token
      name
      description
      externalId
      aliases {
        scheme
        value
      }
      metadata
      createdAt
      enabled
      disabledAt
      gateway {
        token
        name
      }
      deviceType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
  }
`);

// A device as the detail page reads it: the listing's fields plus the gateway it is behind.
export type DeviceDetail = NonNullable<DeviceByTokenQuery['devicesByToken'][number]>;

const DEVICE_INSTALLED_POSITION = graphql(`
  query DeviceInstalledPosition($tokens: [String!]!) {
    devicesByToken(tokens: $tokens) {
      installedPosition {
        latitude
        longitude
      }
    }
  }
`);

export async function getDeviceInstalledPosition(token: string) {
  const data = await gql('device-management', DEVICE_INSTALLED_POSITION, { tokens: [token] });
  return data.devicesByToken[0]?.installedPosition ?? null;
}

export async function getDevice(token: string): Promise<DeviceDetail | null> {
  const data = await gql('device-management', DEVICE_BY_TOKEN, { tokens: [token] });
  return data.devicesByToken[0] ?? null;
}

const DEVICE_ESIM = graphql(`
  query DeviceESIM($tokens: [String!]!) {
    devicesByToken(tokens: $tokens) {
      esim {
        eid
        iccid
        activeProfile
        connectivityProvider
        source
        observedAt
      }
    }
  }
`);
const DEVICE_ESIM_REFUSALS = [unservedField('Device', 'esim')];

export async function getDeviceESIM(token: string) {
  try {
    const data = await gql('device-management', DEVICE_ESIM, { tokens: [token] });
    const device = data.devicesByToken[0];
    return device ? { inventory: device.esim ?? null } : null;
  } catch (err) {
    // The base device query remains usable even when this optional panel is unavailable.
    if (refusedAsUnserved(err, DEVICE_ESIM_REFUSALS) ||
        (err instanceof GraphQLRequestError && err.errors?.some(({ extensions }) => extensions?.code === 'FORBIDDEN'))) {
      return null;
    }
    throw err;
  }
}

export type DeviceESIMInventory = NonNullable<Awaited<ReturnType<typeof getDeviceESIM>>>['inventory'];

const SEED_DEVICE_ESIM = graphql(`
  mutation SeedDeviceEsim($request: DeviceESIMSeedRequest!) {
    seedDeviceEsim(request: $request)
  }
`);
const SEED_ESIM_REFUSALS = [
  unservedField('Mutation', 'seedDeviceEsim'),
  /Unknown type "DeviceESIMSeedRequest"/,
];

export async function seedDeviceESIM(request: DeviceEsimSeedRequest) {
  try {
    const data = await gql('device-management', SEED_DEVICE_ESIM, { request });
    return data.seedDeviceEsim ? 'recorded' : 'skipped';
  } catch (err) {
    if (refusedAsUnserved(err, SEED_ESIM_REFUSALS)) return 'unavailable';
    throw err;
  }
}

const DEVICE_TOKEN_QUARANTINE = graphql(`
  query DeviceTokenQuarantine($token: String!) {
    deviceTokenQuarantine(token: $token) {
      quarantined
    }
  }
`);
const DEVICE_TOKEN_QUARANTINE_REFUSAL = [unservedField('Query', 'deviceTokenQuarantine')];

export async function isDeviceTokenAvailable(token: string): Promise<boolean> {
  if (await getDevice(token)) return false;
  try {
    const data = await gql('device-management', DEVICE_TOKEN_QUARANTINE, { token });
    return data.deviceTokenQuarantine?.quarantined !== true;
  } catch (err) {
    // Older pods only support the existing-device lookup above. The create still enforces quarantine.
    if (refusedAsUnserved(err, DEVICE_TOKEN_QUARANTINE_REFUSAL)) return true;
    throw err;
  }
}

const CREATE_DEVICE = graphql(`
  mutation CreateDevice($request: DeviceCreateRequest) {
    createDevice(request: $request) {
      id
      token
      name
      description
      externalId
      metadata
      createdAt
      enabled
      disabledAt
      deviceType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
  }
`);

export async function createDevice(request: DeviceCreateRequest): Promise<Device> {
  const data = await gql('device-management', CREATE_DEVICE, { request });
  return data.createDevice;
}

const CREATE_DEVICES = graphql(`
  mutation CreateDevices($request: DeviceBulkCreateRequest!) {
    createDevices(request: $request) {
      id
      token
      name
    }
  }
`);

// createDevices renders and creates a whole fleet from a template in one
// transaction (server-side expansion). Returns the created devices; the whole
// batch fails if any rendered token collides or the request is malformed.
export async function createDevices(request: DeviceBulkCreateRequest): Promise<{ token: string }[]> {
  const data = await gql('device-management', CREATE_DEVICES, { request });
  return data.createDevices;
}

const IMPORT_DEVICES = graphql(`
  mutation ImportDevices($rows: [DeviceImportRow!]!, $mode: DeviceImportMode!, $dryRun: Boolean!) {
    importDevices(rows: $rows, mode: $mode, dryRun: $dryRun) {
      dryRun
      created
      exists
      conflict
      invalid
      refused
      rows {
        row
        token
        outcome
        code
        message
      }
    }
  }
`);

export type { DeviceImportRow, DeviceImportMode, DeviceImportOutcome };

export interface DeviceImportRowResult {
  /** 1-based position within the call. */
  row: number;
  token: string;
  outcome: DeviceImportOutcome;
  code?: string | null;
  message?: string | null;
}

// importDevices sends up to 1000 rows; each row is its own transaction on the server, so a
// bad row never fails the others. dryRun decides every row the same way and writes nothing.
// The rows may carry credential secrets: they are passed through and not retained here.
export async function importDevices(
  rows: DeviceImportRow[],
  mode: DeviceImportMode,
  dryRun: boolean,
  options?: RequestOptions,
): Promise<DeviceImportRowResult[]> {
  const data = await gql('device-management', IMPORT_DEVICES, { rows, mode, dryRun }, options);
  return data.importDevices.rows;
}

const UPDATE_DEVICE = graphql(`
  mutation UpdateDevice($token: String!, $request: DeviceUpdateRequest!, $breakGlassReason: String) {
    updateDevice(token: $token, request: $request, breakGlassReason: $breakGlassReason) {
      id
      token
      name
      description
      externalId
      metadata
      createdAt
      enabled
      disabledAt
      deviceType {
        id
        token
        name
        icon
        backgroundColor
        foregroundColor
        borderColor
      }
    }
  }
`);

// updateDevice is a PARTIAL update: pass only the fields being changed. An omitted
// field is left alone, an explicit null clears it.
//
// 🔴 Callers must NOT carry forward the fields they do not edit. The `devicePreserved`
// projection that used to sit here was the right fix for a full replace and is the
// WRONG one now: a form that re-sends fields it never showed is writing them back
// from a snapshot it read minutes ago, so two operators on two tabs each silently
// overwrite the other. Absence is the carry-forward.
export async function updateDevice(
  token: string,
  request: DeviceUpdateRequest,
  breakGlassReason?: string,
): Promise<Device> {
  const data = await gql('device-management', UPDATE_DEVICE, { token, request, ...(breakGlassReason !== undefined && { breakGlassReason }) });
  return data.updateDevice;
}

// ── Gateways ────────────────────────────────────────────────────────────
//
// A gateway is an ordinary device that fronts other devices: the credential at a site
// publishes for each device behind it. Which devices those are is the `gateway` of each
// device, written only by assignDeviceGateway / clearDeviceGateway.

const DEVICE_GATEWAY = graphql(`
  query DeviceGateway($tokens: [String!]!, $pagination: PaginationInput!) {
    devicesByToken(tokens: $tokens) {
      token
      gateway {
        token
        name
        enabled
      }
      children(pagination: $pagination) {
        results {
          token
          name
          enabled
        }
        pagination {
          totalRecords
        }
      }
    }
  }
`);

export type DeviceGatewayInfo = NonNullable<DeviceGatewayQuery['devicesByToken'][number]>;

// getDeviceGateway reads the gateway a device is behind and the first page of the devices
// behind it. Null when no device has the token.
export async function getDeviceGateway(
  token: string,
  pageSize = 100,
): Promise<DeviceGatewayInfo | null> {
  const data = await gql('device-management', DEVICE_GATEWAY, {
    tokens: [token],
    pagination: { pageNumber: 1, pageSize },
  });
  return data.devicesByToken[0] ?? null;
}

const ASSIGN_DEVICE_GATEWAY = graphql(`
  mutation AssignDeviceGateway($deviceToken: String!, $gatewayToken: String!) {
    assignDeviceGateway(deviceToken: $deviceToken, gatewayToken: $gatewayToken) {
      token
    }
  }
`);

// assignDeviceGateway puts a device behind a gateway. The server refuses a device as its own
// gateway, a gateway that is itself behind a gateway, and a device that is itself a gateway.
export async function assignDeviceGateway(deviceToken: string, gatewayToken: string): Promise<void> {
  await gql('device-management', ASSIGN_DEVICE_GATEWAY, { deviceToken, gatewayToken });
}

const CLEAR_DEVICE_GATEWAY = graphql(`
  mutation ClearDeviceGateway($deviceToken: String!) {
    clearDeviceGateway(deviceToken: $deviceToken) {
      token
    }
  }
`);

// clearDeviceGateway takes a device out from behind its gateway.
export async function clearDeviceGateway(deviceToken: string): Promise<void> {
  await gql('device-management', CLEAR_DEVICE_GATEWAY, { deviceToken });
}

// setDeviceEnabled disables (false) or re-enables (true) a device: a partial update
// that names `enabled` and nothing else.
export function setDeviceEnabled(token: string, enabled: boolean): Promise<Device> {
  return updateDevice(token, { enabled });
}


const DELETE_DEVICE = graphql(`
  mutation DeleteDevice($token: String!) {
    deleteDevice(token: $token)
  }
`);

export async function deleteDevice(token: string, options?: RequestOptions): Promise<boolean> {
  const data = await gql('device-management', DELETE_DEVICE, { token }, options);
  return data.deleteDevice;
}

// ── Device types ────────────────────────────────────────────────────────

const DEVICE_TYPES = graphql(`
  query DeviceTypes($criteria: DeviceTypeSearchCriteria!) {
    deviceTypes(criteria: $criteria) {
      results {
        id
        token
        name
        description
        icon
        backgroundColor
        foregroundColor
        borderColor
        imageUrl
        manufacturer
        model
        metadata
        profile {
          token
          name
          category
        }
        maintenanceWindow {
          token
          name
          timezone
        }
        createdAt
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listDeviceTypes(opts: {
  pageNumber: number;
  pageSize: number;
  /** Only device types whose name or token contains this text, ignoring case. Blank is no filter. */
  nameContains?: string;
}): Promise<DeviceTypeSearchResults> {
  const data = await gql('device-management', DEVICE_TYPES, {
    criteria: {
      pageNumber: opts.pageNumber,
      pageSize: opts.pageSize,
      ...(opts.nameContains?.trim() ? { nameContains: opts.nameContains.trim() } : {}),
    },
  });
  return data.deviceTypes;
}

// The device-type getter and mutations select the same shape as the DeviceTypes
// query so their results stay assignable to the shared DeviceType type.
const DEVICE_TYPE_BY_TOKEN = graphql(`
  query DeviceTypeByToken($tokens: [String!]!) {
    deviceTypesByToken(tokens: $tokens) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      manufacturer
      model
      metadata
      profile {
        token
        name
        category
      }
      maintenanceWindow {
        token
        name
        timezone
      }
      createdAt
    }
  }
`);

export async function getDeviceType(token: string): Promise<DeviceType | null> {
  const data = await gql('device-management', DEVICE_TYPE_BY_TOKEN, { tokens: [token] });
  return data.deviceTypesByToken[0] ?? null;
}

const CREATE_DEVICE_TYPE = graphql(`
  mutation CreateDeviceType($request: DeviceTypeCreateRequest) {
    createDeviceType(request: $request) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      manufacturer
      model
      metadata
      profile {
        token
        name
        category
      }
      maintenanceWindow {
        token
        name
        timezone
      }
      createdAt
    }
  }
`);

export async function createDeviceType(request: DeviceTypeCreateRequest, options?: RequestOptions): Promise<DeviceType> {
  const data = await gql('device-management', CREATE_DEVICE_TYPE, { request }, options);
  return data.createDeviceType;
}

const UPDATE_DEVICE_TYPE = graphql(`
  mutation UpdateDeviceType($token: String!, $request: DeviceTypeUpdateRequest!, $breakGlassReason: String) {
    updateDeviceType(token: $token, request: $request, breakGlassReason: $breakGlassReason) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      manufacturer
      model
      metadata
      profile {
        token
        name
        category
      }
      maintenanceWindow {
        token
        name
        timezone
      }
      createdAt
    }
  }
`);

// updateDeviceType is a PARTIAL update: pass only the fields being changed. An
// omitted field is left alone, an explicit null clears it. Callers must NOT carry
// forward the fields they do not edit — doing so re-creates the lost-update problem
// the carry-forward existed to work around, because two operators editing different
// tabs would each write the other's fields back from their own stale snapshot.
export async function updateDeviceType(
  token: string,
  request: DeviceTypeUpdateRequest,
  breakGlassReason?: string,
): Promise<DeviceType> {
  const data = await gql('device-management', UPDATE_DEVICE_TYPE, { token, request, ...(breakGlassReason !== undefined && { breakGlassReason }) });
  return data.updateDeviceType;
}

const DELETE_DEVICE_TYPE = graphql(`
  mutation DeleteDeviceType($token: String!) {
    deleteDeviceType(token: $token)
  }
`);

export async function deleteDeviceType(token: string, options?: RequestOptions): Promise<boolean> {
  const data = await gql('device-management', DELETE_DEVICE_TYPE, { token }, options);
  return data.deleteDeviceType;
}

// ── Entity groups (ADR-061) ─────────────────────────────────────────────────
//
// The four registry families (device / asset / area / customer) share one uniform
// EntityGroup on the backend, distinguished by memberType. These are the canonical
// group operations; each family's API module re-exports thin wrappers that bake in
// their memberType (see the Device-group wrappers below and areas/assets/customers).

// A group form supplies presentation fields only; the family wrapper injects
// memberType. membershipMode/selector are omitted — dynamic groups are not yet
// authorable (they land with the selector engine, ADR-061 G3/G4).
export type GroupFormRequest = Omit<
  EntityGroupCreateRequest,
  'memberType' | 'membershipMode' | 'selector'
>;

const ENTITY_GROUPS = graphql(`
  query EntityGroups($criteria: EntityGroupSearchCriteria!) {
    entityGroups(criteria: $criteria) {
      results {
        id
        token
        name
        description
        icon
        backgroundColor
        foregroundColor
        borderColor
        imageUrl
        metadata
        createdAt
        updatedAt
        memberType
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listEntityGroups(opts: {
  memberType: string;
  pageNumber: number;
  pageSize: number;
}): Promise<EntityGroupSearchResults> {
  const data = await gql('device-management', ENTITY_GROUPS, {
    criteria: {
      memberType: opts.memberType,
      pageNumber: opts.pageNumber,
      pageSize: opts.pageSize,
    },
  });
  return data.entityGroups;
}

// The getter and mutations select the same shape as the EntityGroups query so
// their results stay assignable to the shared EntityGroup type.
const ENTITY_GROUP_BY_TOKEN = graphql(`
  query EntityGroupByToken($tokens: [String!]!) {
    entityGroupsByToken(tokens: $tokens) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
      updatedAt
      memberType
    }
  }
`);

export async function getEntityGroup(token: string): Promise<EntityGroup | null> {
  const data = await gql('device-management', ENTITY_GROUP_BY_TOKEN, { tokens: [token] });
  return data.entityGroupsByToken[0] ?? null;
}

// getEntityGroupOfType loads a group and confirms it belongs to the expected
// member family, so a cross-family token (e.g. an asset group's token opened under
// /device-groups) resolves to null rather than mis-rendering in the wrong screen.
// The four family getters below are specializations of it.
export async function getEntityGroupOfType(
  token: string,
  memberType: string,
): Promise<EntityGroup | null> {
  const group = await getEntityGroup(token);
  return group && group.memberType === memberType ? group : null;
}

const CREATE_ENTITY_GROUP = graphql(`
  mutation CreateEntityGroup($request: EntityGroupCreateRequest) {
    createEntityGroup(request: $request) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
      updatedAt
      memberType
    }
  }
`);

export async function createEntityGroup(request: EntityGroupCreateRequest): Promise<EntityGroup> {
  const data = await gql('device-management', CREATE_ENTITY_GROUP, { request });
  return data.createEntityGroup;
}

const UPDATE_ENTITY_GROUP = graphql(`
  mutation UpdateEntityGroup(
    $token: String!
    $request: EntityGroupUpdateRequest!
    $expectedUpdatedAt: String
  ) {
    updateEntityGroup(token: $token, request: $request, expectedUpdatedAt: $expectedUpdatedAt) {
      id
      token
      name
      description
      icon
      backgroundColor
      foregroundColor
      borderColor
      imageUrl
      metadata
      createdAt
      updatedAt
      memberType
    }
  }
`);

/**
 * A PARTIAL update: a field this request does not name keeps its stored value, an
 * explicit null clears it.
 *
 * 🔴 THE REQUEST CARRIES NO token, memberType OR membershipMode, and it is the input
 * type — not this function — that says so. All three are identity: a rename would
 * strand every reference held by token, a member-family change would leave the group
 * collecting a family its members do not belong to, and a static/dynamic conversion
 * would orphan its members. The server used to refuse each of those; now there is no
 * request that expresses one.
 */
// expectedUpdatedAt is an optimistic-concurrency precondition: pass the updatedAt the
// caller loaded and the update is refused (STALE_WRITE) if another writer changed it since.
// Omitted (undefined or null), the update is last-write-wins, as before.
export async function updateEntityGroup(
  token: string,
  request: EntityGroupUpdateRequest,
  expectedUpdatedAt?: string | null,
): Promise<EntityGroup> {
  const data = await gql('device-management', UPDATE_ENTITY_GROUP, {
    token,
    request,
    expectedUpdatedAt: expectedUpdatedAt ?? null,
  });
  return data.updateEntityGroup;
}

const DELETE_ENTITY_GROUP = graphql(`
  mutation DeleteEntityGroup($token: String!) {
    deleteEntityGroup(token: $token)
  }
`);

export async function deleteEntityGroup(token: string): Promise<boolean> {
  const data = await gql('device-management', DELETE_ENTITY_GROUP, { token });
  return data.deleteEntityGroup;
}

// ── Device groups (memberType = 'device') ───────────────────────────────────
export type DeviceGroup = EntityGroup;

export const listDeviceGroups = (opts: { pageNumber: number; pageSize: number }) =>
  listEntityGroups({ ...opts, memberType: 'device' });
export const getDeviceGroup = (token: string) => getEntityGroupOfType(token, 'device');
export const createDeviceGroup = (request: GroupFormRequest) =>
  createEntityGroup({ ...request, memberType: 'device' });
export const updateDeviceGroup = (
  token: string,
  request: EntityGroupUpdateRequest,
  expectedUpdatedAt?: string | null,
) => updateEntityGroup(token, request, expectedUpdatedAt);
export const deleteDeviceGroup = deleteEntityGroup;

// ── Access scopes (a group a member's access can be limited to) ─────────────
//
// SEPARATE documents rather than fields added to ENTITY_GROUPS, for the same reason as the
// batch-target picker below: every group screen reads ENTITY_GROUPS, and only these need the
// membership mode, the published version and the access-scope flag.

const GROUP_ACCESS = graphql(`
  query GroupAccess($tokens: [String!]!) {
    entityGroupsByToken(tokens: $tokens) {
      token
      memberType
      membershipMode
      activeVersion
      accessScope
    }
  }
`);

export type GroupAccess = GroupAccessQuery['entityGroupsByToken'][number];

/** What decides whether a group can be an access scope, and whether it is one; null when there is no such group. */
export async function getGroupAccess(token: string): Promise<GroupAccess | null> {
  const data = await gql('device-management', GROUP_ACCESS, { tokens: [token] });
  return data.entityGroupsByToken[0] ?? null;
}

/**
 * Whether a group can be made an access scope: only a dynamic group of devices that has
 * been published (the server refuses any other with INVALID_VALUE).
 */
export function accessScopeEligibility(g: GroupAccess): 'eligible' | 'notDevices' | 'static' | 'unpublished' {
  if (g.memberType !== 'device') return 'notDevices';
  if (g.membershipMode !== 'dynamic') return 'static';
  if (g.activeVersion == null) return 'unpublished';
  return 'eligible';
}

const SET_GROUP_ACCESS_SCOPE = graphql(`
  mutation SetEntityGroupAccessScope($token: String!, $enabled: Boolean!) {
    setEntityGroupAccessScope(token: $token, enabled: $enabled) {
      token
      memberType
      membershipMode
      activeVersion
      accessScope
    }
  }
`);

/**
 * Make a group an access scope, or stop it being one. A tenant may have at most
 * MAX_ACCESS_SCOPE_GROUPS (LIMIT_EXCEEDED past that).
 */
export async function setGroupAccessScope(token: string, enabled: boolean): Promise<GroupAccess> {
  const data = await gql('device-management', SET_GROUP_ACCESS_SCOPE, { token, enabled });
  return data.setEntityGroupAccessScope;
}

/** The most groups one tenant may have as access scopes (the server's limit). */
export const MAX_ACCESS_SCOPE_GROUPS = 32;

const PUBLISH_ENTITY_GROUP = graphql(`
  mutation PublishEntityGroup($token: String!, $expectedActiveVersion: Int) {
    publishEntityGroup(token: $token, expectedActiveVersion: $expectedActiveVersion) {
      version
    }
  }
`);

/**
 * Publish a dynamic group's filter as a new version, which becomes the one its members follow.
 * `expectedActiveVersion` is the version the caller saw (0 for a group never published): if
 * the group has moved on, the server refuses (STALE_WRITE) rather than publishing again.
 */
export async function publishEntityGroup(token: string, expectedActiveVersion: number): Promise<number> {
  const data = await gql('device-management', PUBLISH_ENTITY_GROUP, { token, expectedActiveVersion });
  return data.publishEntityGroup.version;
}

const ACCESS_SCOPE_GROUPS = graphql(`
  query AccessScopeGroups($criteria: EntityGroupSearchCriteria!) {
    entityGroups(criteria: $criteria) {
      results {
        token
        name
      }
    }
  }
`);

/** The groups a member's access can be limited to: the tenant's access scopes (at most MAX_ACCESS_SCOPE_GROUPS). */
export async function listAccessScopeGroups(): Promise<{ token: string; name?: string | null }[]> {
  const data = await gql('device-management', ACCESS_SCOPE_GROUPS, {
    criteria: { pageNumber: 1, pageSize: MAX_ACCESS_SCOPE_GROUPS, accessScope: true },
  });
  return data.entityGroups.results;
}

const GROUP_NAMES = graphql(`
  query GroupNames($tokens: [String!]!) {
    entityGroupsByToken(tokens: $tokens) {
      token
      name
    }
  }
`);

/**
 * Display names for group tokens, by token; a group with no name, or that does not exist, is
 * absent. Answered to a member limited to a group too, for the groups their scope names.
 */
export async function getGroupNames(tokens: string[]): Promise<Record<string, string>> {
  if (tokens.length === 0) return {};
  const data = await gql('device-management', GROUP_NAMES, { tokens });
  const out: Record<string, string> = {};
  for (const g of data.entityGroupsByToken) if (g.name) out[g.token] = g.name;
  return out;
}

// A device group as the command-batch target picker needs it (ADR-061 / ADR-043).
//
// A SEPARATE document rather than a field added to ENTITY_GROUPS, because the two
// answer different questions and only this one needs the membership mode. Every group
// screen in the console reads ENTITY_GROUPS, so widening it would change the shape they
// all compile against to serve one picker.
//
// 🔴 `membershipMode` IS THE FIELD THIS EXISTS FOR. A batch may pin `groupVersion`, but
// only a DYNAMIC group is versioned at all — naming a version for a static one is
// REFUSED by the service rather than ignored. So the picker has to know the mode before
// it can decide whether a version input is even offerable, and there is no way to infer
// it from a group's name, its members or its `activeVersion` (which is null both for a
// static group and for a dynamic one that was never published).
const DEVICE_GROUP_TARGETS = graphql(`
  query DeviceGroupTargets($criteria: EntityGroupSearchCriteria!) {
    entityGroups(criteria: $criteria) {
      results {
        token
        name
        membershipMode
        activeVersion
      }
      pagination { totalRecords }
    }
  }
`);

export type DeviceGroupTarget = DeviceGroupTargetsQuery['entityGroups']['results'][number];

// listDeviceGroupTargets returns the device groups a command batch may be fired at.
//
// The target picker filters complete options; refuse an incomplete read.
export async function listDeviceGroupTargets(): Promise<DeviceGroupTarget[]> {
  return (await listAll(async page => {
    const data = await gql('device-management', DEVICE_GROUP_TARGETS, { criteria: { ...page, memberType: 'device' } });
    return data.entityGroups;
  })).results;
}

// ── Device profiles (ADR-045) ─────────────────────────────────────────────

const DEVICE_PROFILES = graphql(`
  query DeviceProfiles($criteria: DeviceProfileSearchCriteria!) {
    deviceProfiles(criteria: $criteria) {
      results {
        id
        token
        name
        description
        category
        activeVersion
        deviceTypeCount
        metadata
        location {
          expectedAccuracyMeters
          expectedUpdateIntervalSeconds
        }
        createdAt
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listDeviceProfiles(opts: {
  pageNumber: number;
  pageSize: number;
}): Promise<DeviceProfileSearchResults> {
  const data = await gql('device-management', DEVICE_PROFILES, {
    criteria: { pageNumber: opts.pageNumber, pageSize: opts.pageSize },
  });
  return data.deviceProfiles;
}

// The getter + mutations select the same shape as the list so results stay
// assignable to the shared DeviceProfile type.
const DEVICE_PROFILE_BY_TOKEN = graphql(`
  query DeviceProfileByToken($tokens: [String!]!) {
    deviceProfilesByToken(tokens: $tokens) {
      id
      token
      name
      description
      category
      activeVersion
      deviceTypeCount
      metadata
      location {
        expectedAccuracyMeters
        expectedUpdateIntervalSeconds
      }
      createdAt
    }
  }
`);

export async function getDeviceProfile(token: string): Promise<DeviceProfileDetail | null> {
  const data = await gql('device-management', DEVICE_PROFILE_BY_TOKEN, { tokens: [token] });
  return data.deviceProfilesByToken[0] ?? null;
}

const DEVICE_PROFILE_PUBLISHED_VOCABULARY = graphql(`
  query DeviceProfilePublishedVocabulary($tokens: [String!]!) {
    deviceProfilesByToken(tokens: $tokens) {
      activeProfileVersion {
        version
        metrics {
          metricKey
          dataType
          unit
          calculated
        }
        commands {
          commandKey
          name
          description
          parameterSchema
          impact
        }
      }
    }
  }
`);

export type ProfilePublishedVocabulary = NonNullable<
  DeviceProfilePublishedVocabularyQuery['deviceProfilesByToken'][number]['activeProfileVersion']
>;

// getProfilePublishedVocabulary reads the metrics and commands frozen into a profile's ACTIVE
// published version, by profile token: the same snapshot a device of the profile resolves
// through, with no device needed. null when the profile has never been published (or no
// profile has the token) — there is then no published answer, only the draft.
export async function getProfilePublishedVocabulary(token: string): Promise<ProfilePublishedVocabulary | null> {
  const data = await gql('device-management', DEVICE_PROFILE_PUBLISHED_VOCABULARY, { tokens: [token] });
  return data.deviceProfilesByToken[0]?.activeProfileVersion ?? null;
}

const CREATE_DEVICE_PROFILE = graphql(`
  mutation CreateDeviceProfile($request: DeviceProfileCreateRequest) {
    createDeviceProfile(request: $request) {
      id
      token
      name
      description
      category
      activeVersion
      deviceTypeCount
      metadata
      location {
        expectedAccuracyMeters
        expectedUpdateIntervalSeconds
      }
      createdAt
    }
  }
`);

export async function createDeviceProfile(
  request: DeviceProfileCreateRequest,
  options?: RequestOptions,
): Promise<DeviceProfile> {
  const data = await gql('device-management', CREATE_DEVICE_PROFILE, { request }, options);
  return data.createDeviceProfile;
}

// updateDeviceProfile is a PARTIAL update. Every field is three-state: leave it
// `undefined` to say nothing about it (the stored value is kept), pass `null` to clear
// it, or pass a value to set it.
//
// 🔴 `undefined` AND `null` ARE NOW DIFFERENT REQUESTS, and `location` is why this
// matters most. It is the profile's position declaration, no console form edits it, and
// the previous full-replace input made OMITTING it the clear — so an operator editing a
// profile's name silently un-declared position for every device built on it, and the
// only visible consequence was that fleet's map surfaces going quiet. That is why this
// file used to carry deviceProfilePreserved(), which rebuilt the whole request from the
// loaded profile on every save. Omission now preserves, so the workaround is gone with
// the hazard — do NOT reintroduce `?? null`, which would turn "unchanged" back into
// "clear this".
const UPDATE_DEVICE_PROFILE = graphql(`
  mutation UpdateDeviceProfile($token: String!, $request: DeviceProfileUpdateRequest!) {
    updateDeviceProfile(token: $token, request: $request) {
      id
      token
      name
      description
      category
      activeVersion
      deviceTypeCount
      metadata
      location {
        expectedAccuracyMeters
        expectedUpdateIntervalSeconds
      }
      createdAt
    }
  }
`);

export async function updateDeviceProfile(
  token: string,
  request: DeviceProfileUpdateRequest,
): Promise<DeviceProfile> {
  const data = await gql('device-management', UPDATE_DEVICE_PROFILE, { token, request });
  return data.updateDeviceProfile;
}

// renameDeviceProfile changes a profile's token and nothing else. It is the capability
// updateDeviceProfile's payload token used to carry: a blank newToken is refused,
// renaming to the current token is an idempotent success, and a token another profile
// holds is refused by name. It is REFUSED outright once the profile has been published
// or adopted by a device type — from that point the token is the key published rules
// are filed under and rostered devices are tracked by.
const RENAME_DEVICE_PROFILE = graphql(`
  mutation RenameDeviceProfile($token: String!, $newToken: String!) {
    renameDeviceProfile(token: $token, newToken: $newToken) {
      id
      token
    }
  }
`);

export async function renameDeviceProfile(
  token: string,
  newToken: string,
): Promise<{ token: string }> {
  const data = await gql('device-management', RENAME_DEVICE_PROFILE, { token, newToken });
  return data.renameDeviceProfile;
}

const DELETE_DEVICE_PROFILE = graphql(`
  mutation DeleteDeviceProfile($token: String!) {
    deleteDeviceProfile(token: $token)
  }
`);

export async function deleteDeviceProfile(token: string, options?: RequestOptions): Promise<boolean> {
  const data = await gql('device-management', DELETE_DEVICE_PROFILE, { token }, options);
  return data.deleteDeviceProfile;
}

// ── Device-profile versions (ADR-045 slice c) ─────────────────────────────

const DEVICE_PROFILE_VERSIONS = graphql(`
  query DeviceProfileVersions($token: String!) {
    deviceProfileVersions(token: $token) {
      automationReviewToken
      version
      label
      description
      publishedAt
      publishedBy
    }
  }
`);

export async function listDeviceProfileVersions(token: string): Promise<DeviceProfileVersion[]> {
  const data = await gql('device-management', DEVICE_PROFILE_VERSIONS, { token });
  return data.deviceProfileVersions;
}

// The list is newest first, so the version numbered `version` sits at offset
// (latest - version); asking for one row there renders one Thing Model, not every
// version's.
const DEVICE_PROFILE_THING_MODEL = graphql(`
  query DeviceProfileThingModel($token: String!, $offset: Int) {
    deviceProfileVersions(token: $token, limit: 1, offset: $offset) {
      version
      thingModel
    }
  }
`);

// getDeviceProfileThingModel returns one published version of a profile as a W3C Web of
// Things Thing Model (JSON-LD text). latest is the newest version number, which places
// the requested one in the newest-first list. It fails rather than return another
// version's model if the list moved underneath (a publish in between).
export async function getDeviceProfileThingModel(
  token: string,
  version: number,
  latest: number,
): Promise<string> {
  const data = await gql('device-management', DEVICE_PROFILE_THING_MODEL, {
    token,
    offset: latest - version,
  });
  const row = data.deviceProfileVersions[0];
  if (!row || row.version !== version) {
    throw new Error(`version ${version} of profile ${token} was not found`);
  }
  return row.thingModel;
}

// ── Discovery facets (ADR-045 decision 8) ─────────────────────────────────

const FACET_VALUES = graphql(`
  query FacetValues($facet: DeviceFacet!) {
    facetValues(facet: $facet)
  }
`);

// The distinct in-use values of a facet (manufacturer/model/category), suggested
// under the free-text facet inputs. Fetched fresh per input mount so a value just
// added elsewhere shows up next time; the list is small and off any hot path.
export async function getFacetValues(facet: DeviceFacet): Promise<string[]> {
  const data = await gql('device-management', FACET_VALUES, { facet });
  return data.facetValues;
}

const PUBLISH_DEVICE_PROFILE = graphql(`
  mutation PublishDeviceProfile($token: String!, $label: String, $description: String, $automationReviewToken: String) {
    publishDeviceProfile(token: $token, label: $label, description: $description, automationReviewToken: $automationReviewToken) {
      version
    }
  }
`);

export async function publishDeviceProfile(
  token: string,
  label?: string,
  description?: string,
  automationReviewToken?: string,
  options?: RequestOptions,
): Promise<number> {
  const data = await gql('device-management', PUBLISH_DEVICE_PROFILE, {
    token,
    label: label ?? null,
    description: description ?? null,
    ...(automationReviewToken !== undefined && { automationReviewToken }),
  }, options);
  return data.publishDeviceProfile.version;
}

const ROLLBACK_DEVICE_PROFILE = graphql(`
  mutation RollbackDeviceProfile($token: String!, $version: Int!, $breakGlassReason: String) {
    rollbackDeviceProfile(token: $token, version: $version, breakGlassReason: $breakGlassReason) {
      token
      activeVersion
    }
  }
`);

export async function rollbackDeviceProfile(token: string, version: number, breakGlassReason?: string): Promise<void> {
  await gql('device-management', ROLLBACK_DEVICE_PROFILE, { token, version, ...(breakGlassReason !== undefined && { breakGlassReason }) });
}

// ── Metric definitions (ADR-016) ──────────────────────────────────────────

const METRIC_DEFINITIONS = graphql(`
  query MetricDefinitions($criteria: MetricDefinitionSearchCriteria!) {
    metricDefinitions(criteria: $criteria) {
      results {
        id
        token
        name
        description
        metricKey
        dataType
        unit
        minValue
        maxValue
        enum
        descriptor
        metadata
        expression
        calculated
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

// The vocabulary is rendered whole and supplies pickers; load every page or refuse.
export async function listMetricDefinitions(profileToken: string): Promise<MetricDefinition[]> {
  return (await listAll(async page => {
    const data = await gql('device-management', METRIC_DEFINITIONS, { criteria: { ...page, deviceProfile: profileToken } });
    return data.metricDefinitions;
  })).results;
}

const CREATE_METRIC_DEFINITION = graphql(`
  mutation CreateMetricDefinition($request: MetricDefinitionCreateRequest) {
    createMetricDefinition(request: $request) {
      id
      token
    }
  }
`);

export async function createMetricDefinition(request: MetricDefinitionCreateRequest, options?: RequestOptions): Promise<void> {
  await gql('device-management', CREATE_METRIC_DEFINITION, { request }, options);
}

const UPDATE_METRIC_DEFINITION = graphql(`
  mutation UpdateMetricDefinition($token: String!, $request: MetricDefinitionUpdateRequest!) {
    updateMetricDefinition(token: $token, request: $request) {
      id
      token
    }
  }
`);

export async function updateMetricDefinition(
  token: string,
  request: MetricDefinitionUpdateRequest,
): Promise<void> {
  await gql('device-management', UPDATE_METRIC_DEFINITION, { token, request });
}

const TEST_METRIC_FORMULA = graphql(`
  query TestMetricFormula(
    $profileToken: String!
    $expression: String!
    $dataType: String!
    $metricKey: String
    $minValue: Float
    $maxValue: Float
    $sample: [MetricValueInput!]!
    $constants: [MetricValueInput!]
    $windows: [MetricValueInput!]
  ) {
    testMetricFormula(
      profileToken: $profileToken
      expression: $expression
      dataType: $dataType
      metricKey: $metricKey
      minValue: $minValue
      maxValue: $maxValue
      sample: $sample
      constants: $constants
      windows: $windows
    ) {
      compileError
      value
      skippedReason
      inputs
      chain
      measuredInputs
      constants
      windows
      warnings
      estimatedCost
    }
  }
`);

// The previous release serves no time functions; a formula without them is checked the same there.
const TEST_METRIC_FORMULA_PREVIOUS = graphql(`
  query TestMetricFormulaPrevious(
    $profileToken: String!
    $expression: String!
    $dataType: String!
    $metricKey: String
    $minValue: Float
    $maxValue: Float
    $sample: [MetricValueInput!]!
    $constants: [MetricValueInput!]
  ) {
    testMetricFormula(
      profileToken: $profileToken
      expression: $expression
      dataType: $dataType
      metricKey: $metricKey
      minValue: $minValue
      maxValue: $maxValue
      sample: $sample
      constants: $constants
    ) {
      compileError
      value
      skippedReason
      inputs
      chain
      measuredInputs
      constants
      warnings
      estimatedCost
    }
  }
`);

const FORMULA_WINDOWS_REFUSALS = [
  unservedArgument('Query', 'testMetricFormula', 'windows'),
  unservedField('MetricFormulaTest', 'windows'),
];

export type MetricFormulaTest = TestMetricFormulaQuery['testMetricFormula'];

/** Checks a draft calculated-metric formula and evaluates it for a hand-typed sample. Stores nothing. */
export async function testMetricFormula(
  vars: TestMetricFormulaQueryVariables,
): Promise<MetricFormulaTest> {
  try {
    const data = await gql('device-management', TEST_METRIC_FORMULA, vars);
    return data.testMetricFormula;
  } catch (err) {
    if (!refusedAsUnserved(err, FORMULA_WINDOWS_REFUSALS)) throw err;
    const { windows: _windows, ...previous } = vars;
    const data = await gql('device-management', TEST_METRIC_FORMULA_PREVIOUS, previous);
    return { ...data.testMetricFormula, windows: [] };
  }
}

const DELETE_METRIC_DEFINITION = graphql(`
  mutation DeleteMetricDefinition($token: String!) {
    deleteMetricDefinition(token: $token)
  }
`);

export async function deleteMetricDefinition(token: string, options?: RequestOptions): Promise<boolean> {
  const data = await gql('device-management', DELETE_METRIC_DEFINITION, { token }, options);
  return data.deleteMetricDefinition;
}

// ── Command definitions (ADR-043) ─────────────────────────────────────────

const COMMAND_DEFINITIONS = graphql(`
  query CommandDefinitions($criteria: CommandDefinitionSearchCriteria!) {
    commandDefinitions(criteria: $criteria) {
      results {
        id
        token
        name
        description
        commandKey
        parameterSchema
        impact
        metadata
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listCommandDefinitions(profileToken: string): Promise<CommandDefinition[]> {
  return (await listAll(async page => {
    const data = await gql('device-management', COMMAND_DEFINITIONS, { criteria: { ...page, deviceProfile: profileToken } });
    return data.commandDefinitions;
  })).results;
}

const DEVICE_COMMAND_VOCABULARY = graphql(`
  query DeviceCommandVocabulary($deviceToken: String!) {
    deviceCommandVocabulary(deviceToken: $deviceToken) {
      constrained
      commands {
        commandKey
        name
        description
        parameterSchema
      }
    }
  }
`);

// getDeviceCommandVocabulary returns the commands a device ACCEPTS RIGHT NOW — its
// profile's active PUBLISHED version (ADR-043 decision 3), which is what the enqueue
// gate validates against. Prefer this over listCommandDefinitionsForDevice anywhere the
// user is choosing a command to SEND: the draft list can offer commands the server will
// then reject.
//
// `constrained: false` means the profile restricts nothing and the gate accepts any
// command key, with `commands` empty. Do NOT read an empty list as "this device takes no
// commands" — check `constrained`.
export async function getDeviceCommandVocabulary(
  deviceToken: string,
): Promise<DeviceCommandVocabulary> {
  const data = await gql('device-management', DEVICE_COMMAND_VOCABULARY, { deviceToken });
  return data.deviceCommandVocabulary;
}

const DEVICE_LOCATION_DECLARATION = graphql(`
  query DeviceLocationDeclaration($deviceToken: String!) {
    deviceLocationDeclaration(deviceToken: $deviceToken) {
      declared
      declaration {
        expectedAccuracyMeters
        expectedUpdateIntervalSeconds
      }
    }
  }
`);

// getDeviceLocationDeclaration answers "does THIS device report its position?" in one
// hop, through the profile version the device actually resolves.
//
// 🔴 Do NOT reach for `getDeviceProfile(...).location` instead. That is the editable
// DRAFT: a surface keyed off it appears and disappears on an unpublished edit, and it
// costs two extra sequential round-trips to reach (device → type → profile).
//
// 🔴 `declared: false` means "nothing on record says this device reports a position".
// It does NOT mean the device has no position — ingest never gates on the declaration,
// so an undeclared device's fixes are stored like any other. Never render this as "no
// position"; check for a stored position too.
export async function getDeviceLocationDeclaration(
  deviceToken: string,
): Promise<DeviceLocationCapability> {
  const data = await gql('device-management', DEVICE_LOCATION_DECLARATION, { deviceToken });
  return data.deviceLocationDeclaration ?? null;
}

const DEVICE_METRIC_VOCABULARY = graphql(`
  query DeviceMetricVocabulary($deviceToken: String!) {
    deviceMetricVocabulary(deviceToken: $deviceToken) {
      metrics {
        metricKey
        dataType
        unit
        minValue
        maxValue
        allowedValues
        calculated
      }
    }
  }
`);

export type PublishedMetric = NonNullable<
  DeviceMetricVocabularyQuery['deviceMetricVocabulary']
>['metrics'][number];

// getDeviceMetricVocabulary lists the metrics a device's measurements are validated
// against: its profile's ACTIVE PUBLISHED version, the same reading ingest uses. Not the
// draft (listMetricDefinitions), whose unpublished edits ingest does not know. null when
// no device has the token.
export async function getDeviceMetricVocabulary(deviceToken: string): Promise<PublishedMetric[] | null> {
  const data = await gql('device-management', DEVICE_METRIC_VOCABULARY, { deviceToken });
  return data.deviceMetricVocabulary?.metrics ?? null;
}

// listCommandDefinitionsForDevice resolves a device to the command definitions AUTHORED
// on its profile, following the device → type → profile chain (ADR-045): the definitions
// live on the device profile, so a device with no type, or a type with no profile, has
// none. Returns [] when the chain doesn't resolve.
//
// These are DRAFTS. A definition here is not necessarily one the device accepts — it
// accepts what was published. Use getDeviceCommandVocabulary to offer a command for
// sending; use this only to reason about what an author has written down.
export async function listCommandDefinitionsForDevice(
  deviceToken: string,
): Promise<CommandDefinition[]> {
  const device = await getDevice(deviceToken);
  const typeToken = device?.deviceType?.token;
  if (!typeToken) return [];
  const deviceType = await getDeviceType(typeToken);
  const profileToken = deviceType?.profile?.token;
  if (!profileToken) return [];
  return listCommandDefinitions(profileToken);
}

const CREATE_COMMAND_DEFINITION = graphql(`
  mutation CreateCommandDefinition($request: CommandDefinitionCreateRequest) {
    createCommandDefinition(request: $request) {
      id
      token
    }
  }
`);

export async function createCommandDefinition(
  request: CommandDefinitionCreateRequest,
): Promise<void> {
  await gql('device-management', CREATE_COMMAND_DEFINITION, { request });
}

const UPDATE_COMMAND_DEFINITION = graphql(`
  mutation UpdateCommandDefinition($token: String!, $request: CommandDefinitionUpdateRequest!) {
    updateCommandDefinition(token: $token, request: $request) {
      id
      token
    }
  }
`);

export async function updateCommandDefinition(
  token: string,
  request: CommandDefinitionUpdateRequest,
): Promise<void> {
  await gql('device-management', UPDATE_COMMAND_DEFINITION, { token, request });
}

const DELETE_COMMAND_DEFINITION = graphql(`
  mutation DeleteCommandDefinition($token: String!) {
    deleteCommandDefinition(token: $token)
  }
`);

export async function deleteCommandDefinition(token: string): Promise<boolean> {
  const data = await gql('device-management', DELETE_COMMAND_DEFINITION, { token });
  return data.deleteCommandDefinition;
}

// ── Detection rules (ADR-051 / ADR-057) ───────────────────────────────────
//
// A DETECT rule authored on a profile — the single alarm-authoring path since the
// 6d cutover (the retired AlarmDefinition's replacement). `definition` is the opaque
// rules.Rule JSON document; device-management stores it whole and checks only JSON
// well-formedness on write, while event-processing performs the authoritative
// type/cost/injection validation when the profile is published. Like the metric and
// command definitions these are DRAFT edits that take effect only on publish.

const DETECTION_RULES = graphql(`
  query DetectionRules($criteria: DetectionRuleSearchCriteria!) {
    detectionRules(criteria: $criteria) {
      results {
        id
        token
        name
        description
        definition
        authoringGraph
        enabled
        metadata
        entityGroupToken
        entityGroupVersion
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

// ── ADR-062 S4 rule scope picker ──────────────────────────────────────────
// A saved dynamic entity group, across ALL member families (device / area / customer /
// asset), that a detection rule can be scoped to. Unlike browse's per-family listing, the
// rule-scope picker lets an author pin a rule to any anchor-able group (e.g. an AREA group
// for the geographic "run this rule for devices in an arid area" case).
export type ScopeGroup = ScopeGroupsQuery['entityGroups']['results'][number];
export type ScopeGroupVersion = EntityGroupVersionsQuery['entityGroupVersions'][number];

const SCOPE_GROUPS = graphql(`
  query ScopeGroups($criteria: EntityGroupSearchCriteria!) {
    entityGroups(criteria: $criteria) {
      results {
        token
        name
        memberType
        activeVersion
      }
      pagination { totalRecords }
    }
  }
`);

// listScopeGroups returns every dynamic entity group (all families) a rule may scope to.
export async function listScopeGroups(): Promise<ScopeGroup[]> {
  return (await listAll(async page => {
    const data = await gql('device-management', SCOPE_GROUPS, { criteria: { ...page, membershipMode: 'dynamic' } });
    return data.entityGroups;
  })).results;
}

const ENTITY_GROUP_VERSIONS = graphql(`
  query EntityGroupVersions($token: String!) {
    entityGroupVersions(token: $token) {
      version
      selector
      memberType
      label
    }
  }
`);

// listEntityGroupVersions returns a group's published versions (newest first), each with its
// FROZEN selector — the exact set the pinned version matches, used to preview the scoped count.
export async function listEntityGroupVersions(token: string): Promise<ScopeGroupVersion[]> {
  const data = await gql('device-management', ENTITY_GROUP_VERSIONS, { token });
  return data.entityGroupVersions;
}

// The rule set is rendered whole; load every page or refuse.
export async function listDetectionRules(profileToken: string): Promise<DetectionRule[]> {
  return (await listAll(async page => {
    const data = await gql('device-management', DETECTION_RULES, { criteria: { ...page, deviceProfile: profileToken } });
    return data.detectionRules;
  })).results;
}

const CREATE_DETECTION_RULE = graphql(`
  mutation CreateDetectionRule($request: DetectionRuleCreateRequest!) {
    createDetectionRule(request: $request) {
      id
      token
    }
  }
`);

export async function createDetectionRule(request: DetectionRuleCreateRequest, options?: RequestOptions): Promise<void> {
  await withDoorFallback(request, (r, fallbackOptions) =>
    gql('device-management', CREATE_DETECTION_RULE, { request: r }, {
      ...options,
      ownsSession: () => fallbackOptions.ownsSession?.() !== false && options?.ownsSession?.() !== false,
    }));
}

// ── The save door on an older device-management ───────────────────────────
// authoredVia (the door a rule was saved through) is newer than some device-management pods a
// rolling upgrade still runs, and their validator refuses a request that names it. A save the
// old pod refuses for that reason alone is sent again without the door: that pod would not have
// recorded it anyway, and the rule is otherwise saved exactly as asked. The one exception is a
// rule drafted with Describe: its door is how the rule is marked as AI-assisted, so it is not
// saved without it; the save is refused with RuleDoorUnavailableError until the upgrade completes.

const AUTHORED_VIA_REFUSAL = [
  unservedInputField('DetectionRuleCreateRequest', 'authoredVia'),
  unservedInputField('DetectionRuleUpdateRequest', 'authoredVia'),
];

/** A Describe-drafted rule was not saved: the device-management that answered cannot record its door yet. */
export class RuleDoorUnavailableError extends Error {
  constructor() {
    super('This rule was drafted with Describe, and the server cannot record that yet. Save it again after the upgrade completes.');
    this.name = 'RuleDoorUnavailableError';
  }
}

async function withDoorFallback<R extends { authoredVia?: AuthoredVia | null }>(
  request: R,
  send: (request: R, options: RequestOptions) => Promise<unknown>,
): Promise<void> {
  const owner = tenantSession;
  const options = { ownsSession: () => owner === tenantSession };
  try {
    await send(request, options);
    return;
  } catch (err) {
    if (request.authoredVia == null || !refusedAsUnserved(err, AUTHORED_VIA_REFUSAL)) throw err;
  }
  if (request.authoredVia === 'DESCRIBE') throw new RuleDoorUnavailableError();
  const withoutDoor = { ...request };
  delete withoutDoor.authoredVia;
  if (!options.ownsSession()) throw new Error('session changed');
  await send(withoutDoor, options);
}

const UPDATE_DETECTION_RULE = graphql(`
  mutation UpdateDetectionRule($token: String!, $request: DetectionRuleUpdateRequest!) {
    updateDetectionRule(token: $token, request: $request) {
      id
      token
    }
  }
`);

export async function updateDetectionRule(
  token: string,
  request: DetectionRuleUpdateRequest,
): Promise<void> {
  await withDoorFallback(request, (r, options) =>
    gql('device-management', UPDATE_DETECTION_RULE, { token, request: r }, options));
}

const DELETE_DETECTION_RULE = graphql(`
  mutation DeleteDetectionRule($token: String!) {
    deleteDetectionRule(token: $token)
  }
`);

export async function deleteDetectionRule(token: string, options?: RequestOptions): Promise<boolean> {
  const data = await gql('device-management', DELETE_DETECTION_RULE, { token }, options);
  return data.deleteDetectionRule;
}

const CALCULATED_METRIC_PLAN = graphql(`
  query CalculatedMetricPlan($profileToken: String!, $version: Int) {
    calculatedMetricPlan(profileToken: $profileToken, version: $version) {
      version
      activeSince
      calculated {
        key
        unit
        expression
        dataType
        minValue
        maxValue
        newInVersion
        changedSinceEarlier
        nameSharedWithOtherProfiles
        inputs
        measuredInputs
        constants
        windows
      }
      measured {
        key
        dataType
      }
    }
  }
`);

const CALCULATED_METRIC_PLAN_PREVIOUS = graphql(`
  query CalculatedMetricPlanPrevious($profileToken: String!, $version: Int) {
    calculatedMetricPlan(profileToken: $profileToken, version: $version) {
      version
      activeSince
      calculated {
        key
        unit
        expression
        dataType
        minValue
        maxValue
        newInVersion
        changedSinceEarlier
        nameSharedWithOtherProfiles
        inputs
        measuredInputs
        constants
      }
      measured {
        key
        dataType
      }
    }
  }
`);

const PLAN_WINDOWS_REFUSAL = [unservedField('CalculatedMetricPlanMetric', 'windows')];

export type CalculatedMetricPlanResult = CalculatedMetricPlanQuery['calculatedMetricPlan'];

/** The calculated metrics of a published profile version (the active one when `version` is omitted). */
export async function getCalculatedMetricPlan(
  profileToken: string,
  version?: number,
): Promise<CalculatedMetricPlanResult> {
  try {
    const data = await gql('device-management', CALCULATED_METRIC_PLAN, { profileToken, version });
    return data.calculatedMetricPlan;
  } catch (err) {
    if (!refusedAsUnserved(err, PLAN_WINDOWS_REFUSAL)) throw err;
    const { calculatedMetricPlan: plan } = await gql('device-management', CALCULATED_METRIC_PLAN_PREVIOUS, { profileToken, version });
    return { ...plan, calculated: plan.calculated.map((m) => ({ ...m, windows: [] })) };
  }
}
