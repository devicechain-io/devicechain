// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import type { CodegenConfig } from '@graphql-codegen/cli';

const config: CodegenConfig = {
  ignoreNoDocuments: true,
  generates: {
    './src/gql/user-management/': {
      schema: '../../../backend/services/user-management/graphql/schema.graphql',
      documents: ['src/lib/api/user-management.ts', 'src/lib/api/members.ts', 'src/lib/api/service-accounts.ts', 'src/lib/api/mfa.ts', 'src/lib/api/agent-policy.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    './src/gql/device-management/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      // The device, asset, customer, and area registry families are all served by
      // the one device-management schema, so they share a single generated client.
      documents: [
        'src/lib/api/device-management.ts',
        'src/lib/api/assets.ts',
        'src/lib/api/customers.ts',
        'src/lib/api/areas.ts',
        'src/lib/api/relationships.ts',
        'src/lib/api/audit.ts',
        'src/lib/api/credentials.ts',
        'src/lib/api/trust-anchors.ts',
        'src/lib/api/alarms.ts',
        'src/lib/api/agent-proposals.ts',
        'src/lib/api/change-proposals.ts',
        'src/lib/api/automation-reviews.ts',
        'src/lib/api/facet-keys.ts',
        'src/lib/api/facet-import.ts',
        'src/lib/api/entity-attributes.ts',
        'src/lib/api/browse.ts',
        'src/lib/api/geofences.ts',
        'src/lib/api/local-frames.ts',
        'src/lib/api/zones.ts',
        'src/lib/api/replacements.ts',
        'src/lib/api/device-configuration.ts',
        'src/lib/api/maintenance-windows.ts',
        'src/lib/api/provisioning.ts',
        'src/lib/api/edge-agents.ts',
        'src/lib/api/integrations.ts',
        'src/lib/api/payload-decoder.ts',
        'src/lib/api/buildings-on.ts',
      ],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    './src/gql/alarm-owners/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/alarm-owners.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/alarm-directory/': {
      schema: '../../../backend/services/user-management/graphql/schema.graphql',
      documents: ['src/lib/api/alarm-directory.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    // Keep bulk-change queries behind the lazy Console routes.
    './src/gql/bulk-changes/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/bulk-changes.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    // Optional API documents have a separate artifact module: sharing the legacy
    // device-management module would pull their strings into the initial download.
    './src/gql/solution-devices/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/solution-devices.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/automation-packages/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/automation-packages.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/buildings/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/buildings.ts', 'src/lib/api/room-fences.ts', 'src/lib/api/reported-positions.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/alarm-maintenance/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/alarm-maintenance.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // The approvals inbox reads its waiting lists through documents of its own, for the same reason.
    './src/gql/approvals-inbox/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/approvals-inbox.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/approval-standing/': {
      schema: '../../../backend/services/user-management/graphql/schema.graphql',
      documents: ['src/lib/api/approval-standing.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    // A person's pins, and the names of pinned devices: read after the first page is up.
    './src/gql/favourites/': {
      schema: '../../../backend/services/user-management/graphql/schema.graphql',
      documents: ['src/lib/api/favourites.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/favourite-devices/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/favourite-devices.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/dashboard-management/': {
      schema: '../../../backend/services/dashboard-management/graphql/schema.graphql',
      documents: ['src/lib/api/dashboard-list.ts', 'src/lib/api/dashboards.ts', 'src/lib/api/dashboard-share-links.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    './src/gql/device-state/': {
      schema: '../../../backend/services/device-state/graphql/schema.graphql',
      documents: ['src/lib/api/device-state.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    './src/gql/event-management/': {
      schema: '../../../backend/services/event-management/graphql/schema.graphql',
      documents: ['src/lib/api/event-management.ts', 'src/lib/api/ingest-failures.ts', 'src/lib/api/local-dwell.ts', 'src/lib/api/parquet.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    './src/gql/command-delivery/': {
      schema: '../../../backend/services/command-delivery/graphql/schema.graphql',
      documents: ['src/lib/api/command-delivery.ts', 'src/lib/api/command-proposals.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // The DETECT rule compiler validation gate (ADR-051 / ADR-044), served by
    // event-processing. The console calls validateDetectionRules to show a rule's
    // compile/cost diagnostics inline while authoring, before the profile publish
    // re-validates authoritatively (slice 7a-2).
    './src/gql/event-processing/': {
      schema: '../../../backend/services/event-processing/graphql/schema.graphql',
      documents: ['src/lib/api/event-processing.ts', 'src/lib/api/solution-setup.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // The per-tenant outbound-connectors CRUD (ADR-060 C5), served by the
    // outbound-connectors service. Its own schema + client; the console lists a
    // tenant's connectors for the `publish` action's picker and authors them here.
    './src/gql/outbound-connectors/': {
      schema: '../../../backend/services/outbound-connectors/graphql/schema.graphql',
      documents: ['src/lib/api/connectors.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // The per-tenant notification configuration (ADR-017), served by notification-management:
    // delivery channels and the severity-routing policies. The detection-rule form reads the
    // policies to say whether an alarm severity reaches anyone, and can create one inline.
    './src/gql/notification-management/': {
      schema: '../../../backend/services/notification-management/graphql/schema.graphql',
      documents: ['src/lib/api/notifications.ts', 'src/lib/api/sms.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // Only the lazy board-report page reads these.
    './src/gql/board-reports/': {
      schema: '../../../backend/services/notification-management/graphql/schema.graphql',
      documents: ['src/lib/api/board-reports.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    // The instance-scoped, operator-managed AI inference-provider list (ADR-056),
    // served by the ai-inference service at /admin/graphql. The console lists and
    // authors providers here (create, grant to a tier, write-only API key) and
    // offers the operator smoke-test (testAiProvider).
    //
    // It generates from the service's ADMIN schema and rides the identity lane, not
    // the tenant data-plane lane — the ADR-065 correction. The service's data-plane
    // schema serves only the Console assistant to a person (its own clients, below); pointing
    // at it here is what let the provider screen be built on the wrong plane in the first place.
    './src/gql/ai-inference-admin/': {
      schema: '../../../backend/services/ai-inference/graphql/admin_schema.graphql',
      documents: ['src/lib/api/ai-inference-admin.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // The Console assistant (Preview), in modules of its own so nothing of it is in the first
    // download: the question's document is large and few open the panel.
    './src/gql/assistant/': {
      schema: '../../../backend/services/ai-inference/graphql/schema.graphql',
      documents: ['src/lib/api/assistant.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/assistant-status/': {
      schema: '../../../backend/services/ai-inference/graphql/schema.graphql',
      documents: ['src/lib/api/assistant-status.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    './src/gql/assistant-ack/': {
      schema: '../../../backend/services/user-management/graphql/schema.graphql',
      documents: ['src/lib/api/assistant-ack.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    // The opt-in OTA area, served by update-management: the artifact catalogue, the
    // signer registry, signatures and update assignments. One schema, one client; the
    // console pages that use it are gated on the area being deployed at all.
    './src/gql/update-management/': {
      schema: '../../../backend/services/update-management/graphql/schema.graphql',
      documents: ['src/lib/api/update-management.ts', 'src/lib/api/device-updates.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // The opt-in automation area: the intents AI agents propose, and the reviews of published ones.
    './src/gql/automation/': {
      schema: '../../../backend/services/automation/graphql/schema.graphql',
      documents: ['src/lib/api/intent-proposals.ts', 'src/lib/api/intent-approvals.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // Outcome intents (Preview): the publications and their reviews, read only by the lazy pages.
    './src/gql/outcome-intents/': {
      schema: '../../../backend/services/automation/graphql/schema.graphql',
      documents: ['src/lib/api/outcome-intents.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    // What outcome intents run on devices, and their Stop: device-management answers these on its own.
    './src/gql/outcome-runs/': {
      schema: '../../../backend/services/device-management/graphql/schema.graphql',
      documents: ['src/lib/api/outcome-runs.ts', 'src/lib/api/outcome-equipment.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string', onlyOperationTypes: true },
    },
    // The instance-scoped admin API (ADR-033), served by user-management at
    // /admin/graphql. Its own schema + client so the admin console's typed
    // operations never mix with the tenant-scoped user-management ones.
    './src/gql/user-management-admin/': {
      schema: '../../../backend/services/user-management/graphql/admin_schema.graphql',
      documents: ['src/lib/api/admin.ts', 'src/lib/api/identity-providers.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
    // The instance-scoped settings API (ADR-042 P2), served by user-management at
    // /settings/graphql on the same identity-token lane as the admin API. Its own
    // schema + client so its typed operations stay separate.
    './src/gql/user-management-settings/': {
      schema: '../../../backend/services/user-management/graphql/settings_schema.graphql',
      documents: ['src/lib/api/settings.ts'],
      preset: 'client',
      presetConfig: { fragmentMasking: false },
      config: { documentMode: 'string' },
    },
  },
};
export default config;
