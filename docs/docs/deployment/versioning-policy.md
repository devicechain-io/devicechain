---
sidebar_position: 4.5
title: Versioning and Upgrade Policy
---

# Versioning and Upgrade Policy {#versioning-and-upgrade-policy}

From **v1.0.0**, DeviceChain versions follow [semantic versioning](https://semver.org). This page
says what each part of the number promises, which interfaces the promise covers, how you move from one
release to the next, how long a feature is deprecated before it goes, and how a breaking change is announced.

Before v1.0.0 none of this applies. See [Pre-1.0 stability](./releases-and-upgrades.md#pre-10-stability)
for what a pre-1.0 release may change.

## What a version number means {#version-numbers}

A release is one version tag, `vMAJOR.MINOR.PATCH`. The service images, the Helm chart, the operator and
`dcctl` are all published at that same version, so a deployment is one coherent number. See
[Versioning model](./releases-and-upgrades.md#versioning-model).

| Part | What it may contain | What it will not contain |
| --- | --- | --- |
| **Patch** (`1.4.1`) | Bug fixes, security fixes and performance work. | A change to a covered interface, or a removal. |
| **Minor** (`1.5.0`) | New features, new fields and operations, new optional settings, new database migrations, and deprecations. | The removal of anything covered below, or a change in what an existing call means. |
| **Major** (`2.0.0`) | Removals and changes of meaning, including the things a minor deprecated. | Nothing is promised across a major beyond what its release notes and upgrade section say. |

## What the promise covers {#compatibility-surfaces}

The promise is not the same strength for every part of the platform. Some interfaces are what your
devices, your code and your scripts are written against, and those change only in a major release.
Others are tuning and operating surfaces, and those can move in a minor release as long as the
release notes say so.

### Covered: changed incompatibly only in a major release {#covered-interfaces}

| Interface | What is covered |
| --- | --- |
| **Device wire** | The MQTT and HTTP payloads a device sends and receives, the topic and subject layout, and the credential types. A device that works against `1.x` keeps working against every later `1.y`. |
| **GraphQL API** | Every field, argument, type and operation in the served schemas. A minor release adds to the schema; it does not remove or rename anything, change a type, make an optional argument required, or change what an existing field returns. |
| **npm packages** | The public exports of `@devicechain/client`, `@devicechain/dashboards`, `@devicechain/widgets`, `@devicechain/widget-sdk` and `@devicechain/brand`. The widget SDK also carries its own `sdkApiVersion`, which decides whether a stored widget still renders; see [Widget versions and compatibility](../guides/widget-versions-and-compatibility.md). |
| **C# SDK** | The public API of the `DeviceChain.Sdk` NuGet package, which the Unity package builds on. |
| **`dcctl`** | Its commands, subcommands and flags. A flag is not removed or given a different meaning in a minor release. |
| **Instance API (from v2.0)** | `core.devicechain.io/v1 Instance`: spec and status fields, condition types and reasons, and the documented annotations and finalizer. |

Two rules apply to what a minor release may add, so write your clients to tolerate them:

- **New fields and types** appear in GraphQL responses. Ignore the ones you do not know.
- **New values** can appear in an enumeration. Treat an unknown value as "something I do not handle yet",
  not as an error.

The following interfaces are **covered from v2.0**:

- **In-session verification.** `stepUp(refreshToken, code)` and its `AuthToken` result. The caller must use their own eligible password session with an enrolled authenticator.
- **Recorded command provenance.** `Command.originClass`, `CommandBatch.originClass` and the classification meanings of `OriginClass`. Older rows can return null. `EMERGENCY` and `SAFETY` are reserved. Control-admission enforcement remains in Preview.
- **Stream and object backup.** `dcctl backup`, `dcctl backup inspect --verify` and `dcctl restore --plan`, their flags and result meanings, and the readable backup manifest format. Verification checks the listed bytes. Planning checks identity and inventory and makes no changes. These operations do not establish a coordinated recovery checkpoint.
- **MCP skills.** Skill names, `skill://` resource URIs and prompt names. Skill text can change in any release.
- **Automation area opt-in and discovery.** The opt-in entry point (`--enable-area automation` and `dcctl enable-area` for `automation`), plus `automationInfo` and its dedicated types, including the limits, `compilerBuild` and the meaning of `activationServed`. The flag reports availability in the running release. Intent promotion review and activation remain in Preview.
- **X.509 in-place renewal.** `setProvisioningProfileRenewal`, `X509RenewalPolicyInput`, the `x509RenewalEnabled`, `x509RenewalGraceSeconds` and `x509RetireOnFirstUse` fields, and the documented MQTT renewal behavior. Renewal remains opt-in and requires an anchor with OCSP disabled. Grace applies to renewal only.
- **German in the Console.** German locale support and the persisted `de` selection. Translated wording can change in any release.
- **Profile capabilities.** `deviceCapabilityDiscovery`, `setDeviceProfileCapabilityBindings`, their binding fields and dedicated types, the `SETPOINT` and `MEASURE` roles, and the `DEVICECHAIN_LIGHTING` pack identifier. Writing bindings still requires capability authoring to be enabled.
- **MCP intent reads.** `list_intents`, `get_intent`, `get_intent_versions` and `get_intent_shadow_report`, including their arguments and result fields, paging, lifecycle filtering, the `untrusted` wrapper and report windows. These join the covered `list_intent_events`, `get_intent_configuration_counts` and `list_intent_plans` tools. The automation area and the required OAuth scope and tenant permissions still apply.

### Not covered: described in the release notes {#best-effort-interfaces}

These can change in a minor release. When they do, the release notes and that release's section in
[Releases & Upgrades](./releases-and-upgrades.md) say so, and say what you need to do:

- Helm chart values and the instance configuration document
- Metric names and alert names
- The MCP tool catalog (tool names, inputs and result shapes), with the covered exceptions listed above

### Preview: may change in a minor release, for a limited time {#preview-interfaces}

A new served surface can spend its first minor release in a **preview** tier before it is covered by
the promise above. A surface in the preview tier says so where you read about it, in its reference or
guide page and, for each GraphQL operation, field, argument, type and enum value in that surface,
in its description. While a surface is in preview it can change
incompatibly in a minor release; when it does, that release's section in
[Releases & Upgrades](./releases-and-upgrades.md) says what changed and what to do. A surface stays in
preview until its own stated promotion condition is met, then becomes covered. The **default**
condition is two minors after it joined the preview tier; a surface may state a different condition
below. Each listed surface states which condition applies. An incompatible change to a preview surface is not exempt from the project's
compatibility checks: it is declared there as an intended break, the same way as any other, so no
preview change ships unnoticed. A file format in the preview tier carries a version, such as
`v1alpha1`, and a tool that does not know the version refuses the file rather than guessing.

#### Instance API compatibility {#instance-api-compatibility}

**Instance `v1` is covered starting in v2.0.** It is the storage version.
The existing status promise continues: all status fields are optional, changes are additive only,
and readers treat unknown condition types and reasons as Unknown.
Instance `v1beta1` is deprecated starting in v2.0 and remains served throughout v2.x. Use `core.devicechain.io/v1` for Instance manifests.
`spec.grafanaSSO`, `spec.compact` and the `InstanceConfiguration` kind are not removed at v2.0.
They remain available while deprecated; removal is a v3 project and must satisfy the two-minor
deprecation window in [Deprecation](#deprecation). From v1.16, `dcctl install` stores new Instance writes as `v1`; existing Instances move to `v1` storage as they are next written, and both versions stay served.

#### Executor API promotion {#executor-api-promotion}

**`ExecutorEnrollment` and `InstanceOperation` remain `core.devicechain.io/v1beta1`, and are covered from v2.1.**
They are an explicit exception to the two-minor Preview limit: coverage starts
when action execution is enabled in a released build, after the checks that refuse unsafe instance actions have shipped and
explicit provider privileges are in place. Their served interfaces are covered from that release;
any later API-version promotion must preserve existing persisted objects. Instance v1 promotion
alone does not promote the executor kinds. Upgrades and area changes can be executed from v2.1
(see [Run approved requests](./kubernetes-operator.md#executor-runner)). The commands and the provider
console that use them are in Preview from v2.1.

Rule testing and product as code are **covered from v1.10** and are no longer Preview from that release.
Rule testing includes the `evaluateRules` operation of the
event-processing API, the scenario and test file formats, and the `dcctl test` command that reads them
(see [Testing your rules](../guides/testing-your-rules.md)).
Product as code includes `dcctl product export`,
`plan` and `apply`, and their bundle format (see [Product as Code](../guides/product-as-code.md));
both surfaces joined Preview in v1.3.

Other Preview surfaces include agent actions: the `act:*` OAuth scopes and their derived proposal authorities; the agent policy
operations (`agentPolicy`, `agentPolicyVersions`, `saveAgentPolicyDraft`, `publishAgentPolicy`,
`rollbackAgentPolicy`, `setAgentActuation`) and its document (format `v1alpha1`); the
`agentActuationDecision` and `agentExecutionDecision` queries; the operator's per-tenant controls
(`tenantAgentActuation`, `setTenantAgentActuationSuspended`); agent service-account creation
(`ServiceAccountCreateRequest.agent`) and the agent-specific token authorities described by
`ServiceAccount.roles`; and the agent proposal operations (`proposeAlarmAction`, `approveAgentProposal`,
`rejectAgentProposal`, `agentProposals`, `agentProposal`) and command-delivery's `proposeCommand`,
`approveAgentProposal`, `rejectAgentProposal`, `agentProposals` and `agentProposal`
(see [Agent actions](../concepts/mcp.md#agent-actions)); promotion: **in a later minor, after approvals move to a common approval model**.
When enabled, MCP serves the Preview proposal tools `propose_alarm_action`, `propose_command`
(which calls `proposeCommand`), `propose_bulk_change` (which calls `proposeBulkChange`) and `propose_intent` (which calls `proposeIntent`), plus `get_proposal` and `list_my_proposals` for reading proposals.
They are promoted **in a later minor, after approvals move to a common approval model**. People approve in the
console; MCP offers no approval, rejection or execution tool. The ordinary MCP read tools remain
in the not-covered catalog above.

In **v2.1** the MCP [views](../concepts/mcp.md#views) join the preview tier: the `ui://devicechain/telemetry-chart`
resource, its link from `aggregate_measurements`, and that tool's `window`, `units` and
`unitsUnavailable` result fields; and the `get_device_status` tool with its
`ui://devicechain/device-status` resource; and `ui://devicechain/proposal-review` with the `submit` and `reviewUrl`
result fields of the proposal tools, and their `expectedDigest` argument with the GraphQL input fields of the
same name on `AgentAlarmProposalInput`, `AgentCommandProposalInput`, `AgentBulkChangeProposalInput` and `AgentIntentProposalInput`. Promotion: the default two-minor rule.

In **v2.1** favourites join the preview tier: user-management's `myFavourites` query and `setFavourite` mutation with
`Favourite`, `FavouriteTarget` and `FavouriteKind`; dashboard-management's `ids` in `DashboardSearchCriteria` and `id` on
`PublishedDashboard`; and the console's [Favourites](../user-guide/console-at-a-glance.md#favourites) list. Promotion: the default two-minor rule.

Automation review: device-management's `automationReviewPolicy`, `automationReviewBreakGlass`,
`automationReview`, `automationReviews`, `setAutomationReviewPolicy`,
`approveAutomationReviewPolicyChange`, `cancelAutomationReviewPolicyChange`, `runAutomationReview`,
`approveAutomationReview` and `rejectAutomationReview`, and event-processing's `compareRuleVersions`
(service-identity only; see [Automation Change Review](../concepts/automation-change-review.md));
promotion: **in a later minor, after approvals move to a common approval model**.

**Delegated alarm acknowledgement (Preview).** The user-management queries `delegatedAlarmAckProposalAuthority` and
`delegatedAlarmAckReviewAuthority` return null unless enabled. In device-management, proposers use
`previewDelegatedAlarmAck` and `submitDelegatedAlarmAck`, then read their submissions with
`delegatedAlarmAckReceipt` or `delegatedAlarmAckReceipts`. Reviewers use `delegatedAlarmAckForReview`,
`approveDelegatedAlarmAck` and `rejectDelegatedAlarmAck`. The entire workflow is promoted **in a later minor, after approvals move to a common approval model**.

**Alarm owners (Preview).** The user-management queries `alarmOwnerSession`, `alarmOwnerCandidates`, `alarmOwnerMembers` and `alarmOwnerTarget` are off by default. Their contract may change in a minor release. Device-management adds `assignment` on alarms, the `owner` filter, `alarmAssignmentHistory` and `setAlarmOwner` under the same Preview.

**Building plans (Preview).** In device-management: the queries `buildings`, `buildingsByToken`, `publishedBuilding`,
`buildingView`, `buildingReportedPositions`, `buildingVersions`, `buildingVersion` and `buildingDraft`; the mutations `createBuilding`, `saveBuildingDraft`, `refreshBuildingFrame`,
`publishBuilding`, `rollbackBuilding`, `deleteBuilding`, `placeDevice` and `unplaceDevice`; the plan document they carry
(`schemaVersion` 1 to 3); the addresses that store and read floor pictures; and the console's
[Buildings](../user-guide/buildings.md) pages. Promotion: the default two-minor rule.

The room fence Preview includes `roomFences` on `publishedBuilding`, `roomOwner` on `GeoFence`, `roomRules` on `buildingDraft`, `bindRoomFence`, `retireRoomFence`, `previewBuildingPublication` and the optional `roomConfirmations` argument of `publishBuilding`.

The building widget for dashboards is in Preview too: the widget ID `building` with its options; in `@devicechain/dashboards`
the types `BuildingRead`, `BuildingRoomView` and `BuildingView`, and the method `readBuilding` of `WidgetDataSource` and
`DashboardHub`; and the settings control `building-token`. Promotion: the default two-minor rule.

Two npm entry points are in Preview: `@devicechain/widgets/scada`, which turns a reading into the state of a process symbol,
and `@devicechain/widget-sdk/thresholds`, which finds the severity band of a value without React. Promotion: the default
two-minor rule. The other [entry points](../reference/npm-packages.md) of both packages stay covered.

The GraphQL preview surfaces include their dedicated input and result types, fields, arguments and
enum values, under the same promotion condition as their operations. The `ServiceAccount.agent`
field is not in preview: it is covered from the release that adds it. Ordinary service-account roles remain covered.

Bulk change readiness joined the preview tier in **v1.9**, when its preview clock started.
In **v1.10** the device-side surface is called bulk changes: the `bulkChangeReadiness` query,
`BulkChangeReadiness` and `BulkChangeEnforcement`, including their fields and enum values,
and `dcctl bulk-change readiness`. The deprecated `fleetOperationReadiness`,
`FleetOperationReadiness`, `FleetOperationEnforcement` and `dcctl fleet-op readiness` keep
working for compatibility, including v1.9 clients. The rename does not restart the preview
clock.
Covered since **v1.11** under the default two-minor rule. They require `fleet:operate`; scoped members are refused.

In **v1.10** the original bulk-change operations joined the preview tier: the queries `bulkChange`,
`bulkChanges`, `bulkChangeLines`, `planBulkChange`, `previewBulkChangeResume` and
`previewBulkChangeReversal`, the mutations `createBulkChange`, `startBulkChange`,
`pauseBulkChange`, `resumeBulkChange`, `abortBulkChange`, `reverseBulkChange` and
`resolveAmbiguousBulkChangeLines`, with their dedicated types, inputs, enum values and error codes,
and the original `dcctl bulk-change` commands, excluding `readiness`, `state` and `evidence`.
Covered since **v1.12** under the default two-minor rule.
Planning, creating, starting, resuming, reversing and resolving require
`device:write` and `fleet:operate`; pausing and aborting require `device:write`; reads require
`device:read`. Agent and service identities and scoped members are refused. Some types of [bulk changes](../guides/bulk-changes.md) need extra permissions, and some actions need a recent second-factor check.

In **v1.11** the device-management intent observation queries join the preview tier: `configurationKeyStateDigest`, `configurationKeyState`, `groupTargetsIntersect`, `previewIntentBulkChange`, `bulkChangeGranteeStanding` and `intentBulkChangeReadiness`,
with their dedicated input and result types and refusal codes. They are for internal use by the
platform's automation service: each answers only a service token whose subject is that service,
and people, scoped members and agents are refused. Covered since **v1.13** under the default two-minor rule.

In **v1.11** the automation area's `previewIntent` query joins the preview tier, with its
`IntentPreview` and `IntentPreviewDeclaration` types and its eligibility codes. It requires
`intent:write` and `device:read` together; agent and service identities and scoped members are
refused. Covered since **v1.13** under the default two-minor rule.

In **v1.12** the automation area's `Intent.status` field and its `intentPlans` and `intentShadowReport` queries join the preview tier, with their dedicated types (`IntentStatus`, `IntentPlan`, `IntentState`, `IntentHealth`, `IntentPlanSearchCriteria`, `IntentPlanSearchResults`, `IntentShadowReport`, `IntentShadowStatusTime`, `IntentShadowCodeCount`), the status codes they serve and the refusal codes `INVALID_WINDOW` and `WINDOW_TOO_LARGE`. They require `intent:read`; service tokens and scoped members are refused. Covered since **v1.14** under the default two-minor rule.

In **v1.13** three more intent surfaces join the preview tier. The intent event feed: the automation area's `intentEvents` query with its dedicated types and cursors, the MCP `list_intent_events` tool, and `dcctl intent status TOKEN --watch` with its `--after` flag; it requires `intent:read`, and scoped members and service tokens are refused. The intent configuration counts: the `intentConfigurationCounts` query with its dedicated types, `dcctl intent counts` with its flags and output, and the MCP `get_intent_configuration_counts` tool; they require tenant-wide `intent:read` and `device:read`. The MCP `list_intent_plans` tool. Covered since **v1.15** under the default two-minor rule.

In **v1.13** the rollout fence's read side joins the preview tier: `dcctl rollout-fence status` with its flags (`--instance`, `--kube-context`, `--output`), its JSON output with stable reason codes, and its exit statuses (0, 1 and 2). The fence is dormant: no feature reads a protocol floor yet, and the command that raises a floor is hidden and not covered. Covered since **v1.15** under the default two-minor rule.

In **v1.11** `dcctl doctor` joins the preview tier: the command, its flags (`--instance`,
`--kube-context`, `--json`, `--expect-fail`, `--timeout`), the check ids it prints (`db-secret`,
`migration`, `privileges`, `serving-pods`, `config-wiring`, `config-document`, `runtime-load`,
`broker-anonymous`), their statuses and its exit statuses (0, 1 and 2). It adds no served interface
of the platform: it reads the cluster. Covered since **v1.13** under the default two-minor rule.

In **v1.11** fleet target snapshots joined the preview tier: the queries `fleetTargetSnapshot` and
`fleetTargetSnapshotMembers` and the mutation `createFleetTargetSnapshot`, with their dedicated
types, input and error codes (see
[Fleet target snapshots](../reference/graphql-api.md#fleet-target-snapshots)).
Covered since **v1.13** under the default two-minor rule.
All three require `device:read`; a scoped member is limited
to a group its access names, and agent and service identities cannot create a snapshot.

In **v1.12** fleet state summaries joined the preview tier: the query `fleetStateSummary` with its
dedicated types, input and enum, and the `dcctl bulk-change state` command with its flags and
output (see [Fleet state summaries](../reference/graphql-api.md#fleet-state-summaries)).
Covered since **v1.14** under the default two-minor rule.
The query requires `device:read`; a scoped member is
counted only the devices it can read.

In **v1.10** `dcctl setup local` joins the preview tier: the `dcctl setup` and `dcctl setup local`
commands, their flags (`--kube-context`, `--cluster`, `--compact`, `--ha`, `--expose-lan`,
`--no-splash`), their
screens and their exit statuses (see [the guided set-up](./install-terminal-ui.md#setup-local)).
Covered since **v1.12** under the default two-minor rule. `dcctl install` and `dcctl bootstrap`, which it
runs, stay covered and are unchanged by it.

The `dcctl intent list`, `dcctl intent get` and `dcctl intent versions` commands join the Preview tier with their flags and output. They require `intent:read`; scoped members and service tokens are refused. So do the commands that change an intent, `dcctl intent create`, `edit`, `publish`, `rollback`, `suspend`, `resume` and `retire`, and `dcctl intent preview`, with their flags, their output and the intent file format (`apiVersion: automation.devicechain.io/v1alpha1`, `kind: Intent`). These commands require `intent:write`, though you can use `alarm:write` instead for `suspend`. `preview`, `publish` and `rollback` also require `device:read`. You also need `intent:read` for `edit` and for `publish` without `--draft-digest`. Scoped members, agents and service tokens are refused. Covered since **v1.13** under the default two-minor rule. See [reading intents](../guides/intents.md).

In **v1.11** control holds join the preview tier: device-management's `controlClaim` and `controlClaims` queries and its `placeControlHold`, `renewControlHold` and `releaseControlHold` mutations, with their dedicated types, inputs and enum values, and the `control:hold` authority that every one of them requires. The read-only `controlAdmission` query, which needs `device:read` instead, joins with them: it answers what control admission would say about an effect, as evidence only. When `enforced` is false, a hold records activity and blocks nothing. When it is true, the hold blocks the shared configuration writes and commands it covers, except when a person acts directly. Only a person signed in directly places, renews or releases one; a scoped member acts on the holds inside its scope. Covered since **v1.13** under the default two-minor rule. See [control holds](../guides/control-holds.md).

In **v1.14** signed bulk-change evidence joined the preview tier: device-management's
`bulkChangeEvidenceExport` query with its dedicated type and codes, the evidence download route and
the evidence file format, the admin API's `initializeBulkChangeEvidenceIssuer` and
`bulkChangeEvidenceTrust`, and `dcctl bulk-change evidence` with its subcommands, flags and output.
Covered since **v1.16** under the default two-minor rule. See
[signed evidence](../guides/bulk-changes.md#signed-evidence).

Public dashboard share links have been covered since **v1.16**, two minor releases after their
**v1.14** introduction. Coverage includes dashboard-management's
`dashboardShareLinks` query and its `createDashboardShareLink`, `revokeDashboardShareLink` and
`revokeDashboardShareLinks` mutations with their dedicated types, the public viewer page
`/dash/share.html` and the public endpoint's `sharedDashboard`, `sharedLatest` and `sharedHistory`
operations. See
[public dashboard share links](../user-guide/dashboards.md#public-dashboard-share-links).

In **v1.16** snapshot bulk-change capability discovery joined the preview tier: device-management's
`bulkChangeSnapshotCapabilities` query with its `BulkChangeSnapshotCapabilities` type. It reports the
review contract version, driver protocol, supported kinds and limits separately from whether snapshot
start is activated. It requires `fleet:operate`. Scoped members are refused. Discovery was in
Preview in v1.17 and is covered from **v1.18** under the default two-minor rule.

The following additions to [bulk changes](../guides/bulk-changes.md) are in Preview and have no promotion date yet.
Existing operations and flags keep their original guarantees.

| Addition | Entered Preview |
| --- | --- |
| `facets.set` on explicit device lists, including `dcctl bulk-change` support | v1.16 |
| `devices.setEnabled` and `groups.membership` on explicit device lists, including their `devicesSetEnabled` and `groupsMembership` inputs | v1.17 |
| Opt-in `config.set` execution against a snapshot using `snapshotToken`, `snapshotKeys` and `snapshotWaves` on `createBulkChange` | v1.17 |
| Snapshot tier limits on `tenantGovernance` (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` and `fleetAttemptsPerSecond`) | v1.17 |

The default two-minor rule has an exception for these additions. Coverage starts when a release
note announces their promotion.

In **v1.17**, two admin queries enter Preview. The ai-inference query `tenantInferenceUsage` reports
inference admissions. The outbound-connectors query `tenantConnectorUsage` reports attempted dispatches.
Both require `usage:read`. Covered from **v2.0**, the first release after the default two minors.

In **v1.17** the fleet manager joins the preview tier: the `FleetManager` kind
(`core.devicechain.io/v1alpha1`), the `devicechain-fleet` chart and its values, and the
`dcctl fleet-manager install` and `dcctl fleet-manager uninstall` commands with their flags and output.
In this release the fleet manager is observation-only. Covered from **v2.0**, the first release after the default two minors. See [Fleet manager](./fleet-manager.md).

**Still in Preview in v2.0.** The four approval surfaces above (agent actions with the MCP proposal tools, automation review, and delegated alarm acknowledgement) and opt-in `config.set` execution against a snapshot are targeted for a later minor: approvals when they use the common model, snapshot execution once it has passed qualification. Neither is covered before then. The remaining bulk-change kinds and tier limits in the table above, the fleet provider, intent activation, pending control holds and enforcement, and rollout-fence writes stay in Preview and are reviewed for promotion in v2.2. `dcctl usage export --include-admissions` also stays in Preview.

In **v3.0** tenant placement joins the preview tier: the fleet provider's `/placements` routes with their request and response fields and refusal codes, the `placements:write` project grant, and the tenant pages of the provider console. It is part of the fleet provider, is promoted no earlier than the provider itself, and has no promotion date yet. See [Tenants across several clusters](./many-clusters.md).

## Supported upgrade paths {#upgrade-paths}

- **Within a minor** (`1.4.0` to `1.4.3`) and **to the next minor** (`1.4.x` to `1.5.0`) are the supported paths.
  Run them with `dcctl install` and then `dcctl upgrade`, as described in
  [Rolling upgrades](./releases-and-upgrades.md#rolling-upgrades).
- **Skipping a minor** is not a tested path. To go from `1.4.x` to `1.7.0`, upgrade through `1.5.x`
  and `1.6.x` first. A release's upgrade section says when it requires a particular release first, as the
  [event wire format](./releases-and-upgrades.md#event-wire-format) section does today.
  `dcctl upgrade` enforces this: it refuses a move more than one minor ahead of the version the
  instance's workloads run (read from the running images, not from the declared version), and
  across a major allows only the major's first minor (`x.0`). The `--allow-skipped-minor` flag
  overrides the refusal; that path is unsupported and untested, and the flag never disables a
  protection the database enforces.
- **Database migrations always upgrade.** From v1.0.0 an instance is never recreated to take a new
  release. A schema change is a migration that is appended to the area's chain, never an edit to an
  earlier one, and every migration can be re-run after a failure. Before v1.0.0 a few releases
  could not be upgraded into at all; that ends with v1.0.0.
- **Upgrades are checked against real data.** Each release's upgrade is exercised by seeding an instance on an
  earlier release, upgrading it, and reading every row back. The release workflow runs this check from the
  previous stable release. If it fails, the release is stopped: no GitHub release, `dcctl` binaries or SDK packages
  are published for it. Its container images and chart may already be in the registry, but they are not a release.
- **There is no downgrade.** A new release may migrate the database in ways an earlier release cannot read.
  dcctl enforces this: `dcctl upgrade`, and a `dcctl bootstrap` re-run over an existing instance, refuse a
  release older than the one the instance is declared at,
  and `dcctl install` refuses to run with a dcctl older than the one that last installed the cluster.
  A release tag is a release on any registry, so this holds for an instance pulling from a mirror too.
  Neither check has an override. A dcctl older than this policy does not carry these checks, so use
  the current release's dcctl.
  If an upgrade goes wrong, roll forward to a fixed release, or restore from backup using the
  [disaster recovery](./disaster-recovery.md) procedure. Do not use `helm rollback` to go back.
  For a stalled Helm upgrade at any version, follow the [pending release recovery procedure](./releases-and-upgrades.md#v1170-before-upgrade).

Read the upgrade section for the release you are moving to before you run the upgrade. It lists what
the upgrade checks, what it refuses and anything you must do first.

## Deprecation {#deprecation}

Before something covered above is removed in a major release, a minor release marks it deprecated.

- **A deprecation lasts at least two minor releases** before the removal, and the removal happens only in a major release.
  Something deprecated in `1.5.0` is not removed before `2.0.0`, and not before `1.7.0` has shipped.
- **A deprecated GraphQL field or argument** is marked with the `@deprecated` directive and a reason that names its
  replacement. The reason is visible in the schema, in introspection and in the
  [GraphQL API reference](../reference/graphql-api.md).
- **A deprecated flag, package export or setting** is documented as deprecated, with its replacement,
  in the release notes of the release that deprecates it.
- **A deprecated thing keeps working** exactly as before for the whole window.

A security problem is the one exception. A fix that cannot be made compatibly is released as soon as it
is ready, in the release notes' first lines, with the steps to move to the replacement.

## Support window {#support-window}

| Release | What it receives |
| --- | --- |
| The **latest minor release** | Bug fixes, and security fixes of every severity |
| The **minor release before it** | Security fixes rated High or Critical, for 90 days after the next minor release ships |
| Anything older | Nothing. Upgrade to a supported release |

Fixes ship as patch releases of each supported minor. Keep within one minor release of the latest; upgrading to
the next minor is the supported path, so staying current is never more than one step at a time. The same window
is stated in the [security policy](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md), with how
to report a vulnerability and how quickly a fix is targeted.

## How breaking changes are announced {#announcing-breaking-changes}

- **Release notes.** Every release has hand-written highlights at the top of its notes on the GitHub
  release page. A deprecation, a required step before upgrading, or a refused upgrade is stated there first,
  before the list of changes.
- **The upgrade section.** Each release has a section in [Releases & Upgrades](./releases-and-upgrades.md)
  with the procedure, the checks it makes and anything you must change.
- **The schema.** A deprecated GraphQL field is marked in the served schema, so a tool that reads the schema
  sees it before a person reads the notes.
- **Release candidates.** A release candidate (`vX.Y.Z-rc.N`) is a build you can try an upgrade on before the stable release. It
  never moves the `:latest` image tag.

Because the notes are where a change is announced, read them for each release you install, including
patches.
