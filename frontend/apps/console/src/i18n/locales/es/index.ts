// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import alarmMaintenance from './alarmMaintenance.json';
import zones from './zones.json';

// The Spanish catalogs as ONE module, so the bundler emits them as one on-demand chunk (see
// ../catalogLoaders.ts) instead of folding ~70 kB gzip into the first download.

import esCommon from './common.json';
import esAssistant from './assistant.json';
import esHome from './home.json';
import consoleSearch from './consoleSearch.json';
import esLogin from './login.json';
import esNav from './nav.json';
import esAdminNav from './adminNav.json';
import esUserMenu from './userMenu.json';
import esTheme from './theme.json';
import deviceEsim from './deviceEsim.json';
import deviceSilence from './deviceSilence.json';
import esDevices from './devices.json';
import esApprovals from './approvals.json';
import approvalsInbox from './approvalsInbox.json';
import automationPackages from './automationPackages.json';
import esAutomationReview from './automationReview.json';
import esAlarms from './alarms.json';
import esDashboards from './dashboards.json';
import esDeviceProfiles from './deviceProfiles.json';
import esSolutionSetup from './solutionSetup.json';
import esTenants from './tenants.json';
import esTiers from './tiers.json';
import esConnectors from './connectors.json';
import esProvisioning from './provisioning.json';
import esTrustAnchors from './trustAnchors.json';
import esBoardReports from './boardReports.json';
import esEdgeAgents from './edgeAgents.json';
import esIntegrations from './integrations.json';
import esCommandBatches from './commandBatches.json';
import esBulkChanges from './bulkChanges.json';
import esOutcomeIntents from './outcomeIntents.json';
import esIngestFailures from './ingestFailures.json';
import esUpdateSigners from './updateSigners.json';
import esBranding from './branding.json';
import esBasemap from './basemap.json';
import esLocale from './locale.json';
import esBrowse from './browse.json';
import esFacets from './facets.json';
import esAudit from './audit.json';
import esIdentities from './identities.json';
import esRoles from './roles.json';
import esMembers from './members.json';
import esParquet from './parquet.json';
import esSecurity from './security.json';
import esAiProviders from './aiProviders.json';
import esIdentityProviders from './identityProviders.json';
import esAiPackaging from './aiPackaging.json';
import esAdminSettings from './adminSettings.json';
import esAdminAudit from './adminAudit.json';
import esEntities from './entities.json';
import esVersions from './versions.json';
import esUpdates from './updates.json';
import esExplorer from './explorer.json';

const es = {
    alarmMaintenance,
    zones,
    common: esCommon,
    assistant: esAssistant,
    home: esHome,
  consoleSearch,
    login: esLogin,
    nav: esNav,
    adminNav: esAdminNav,
    userMenu: esUserMenu,
    theme: esTheme,
    deviceEsim, deviceSilence,
    devices: esDevices,
    alarms: esAlarms,
    approvals: esApprovals,
    approvalsInbox,
    automationPackages,
    automationReview: esAutomationReview,
    dashboards: esDashboards,
    deviceProfiles: esDeviceProfiles,
    solutionSetup: esSolutionSetup,
    tenants: esTenants,
    tiers: esTiers,
    connectors: esConnectors,
    provisioning: esProvisioning,
    trustAnchors: esTrustAnchors,
    boardReports: esBoardReports,
    edgeAgents: esEdgeAgents,
    integrations: esIntegrations,
    commandBatches: esCommandBatches,
    bulkChanges: esBulkChanges,
    outcomeIntents: esOutcomeIntents,
    ingestFailures: esIngestFailures,
    updateSigners: esUpdateSigners,
    branding: esBranding,
    basemap: esBasemap,
    locale: esLocale,
    browse: esBrowse,
    facets: esFacets,
    audit: esAudit,
    identities: esIdentities,
    roles: esRoles,
    aiProviders: esAiProviders,
    identityProviders: esIdentityProviders,
    aiPackaging: esAiPackaging,
    adminSettings: esAdminSettings,
    adminAudit: esAdminAudit,
    entities: esEntities,
    versions: esVersions,
    updates: esUpdates,
    members: esMembers,
    parquet: esParquet,
    security: esSecurity,
    explorer: esExplorer,
} as const;

export default es;
