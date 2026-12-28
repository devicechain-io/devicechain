# DeviceChain roadmap

This page lists what the project intends to work on. It reflects current intent and can change as we
learn from people running the platform. It is not a schedule: no item here has a date, and an item
can move between sections, shrink, or be dropped.

It lists only work that has not shipped. What already exists is described in the
[documentation](https://docs.devicechain.io), and each release's notes say what changed in it. Gaps
that the docs already state plainly, such as on
[Why DeviceChain](https://docs.devicechain.io/why-devicechain#not-yet), are repeated here only when
work is planned against them.

**Propose or argue for an item** in [Discussions, under Ideas](https://github.com/devicechain-io/devicechain/discussions/categories/ideas).
Say what you are trying to do and what stops you, rather than only naming a feature. A concrete use
case moves an item up faster than a vote. If you want to build one yourself, start with
[CONTRIBUTING.md](CONTRIBUTING.md).

## Now

Version 1.0 shipped on 2026-11-01 and was about trust more than breadth: a stable interface, an
upgrade path that does not require recreating an instance, and evidence for the claims the
documentation makes. What remains in this section is evidence still being gathered.

- **Tenant deletion: finishing the evidence.** Deleting a tenant erases its data, and that is
  tested. The count of work blocked per storage system, the completion signal (`erasedAt`, and
  `dcctl tenant-deletion status`) and a first measurement of erasing a large tenant on one node are
  published. Still to do: the same measurement on a replicated multi-node cluster, which is the
  figure a data-processing agreement should quote. See
  [tenant deletion](https://docs.devicechain.io/deployment/tenant-deletion).

## Next

Work we expect to start next, roughly in the order we expect to reach it. The order follows
what people ask for, so tell us if it should change.

**Connecting and decoding**

- **Acknowledged MQTT telemetry is durable by default.** The setting that makes a QoS 1
  acknowledgement mean "the platform holds this message" exists and is measured, and for now it
  stays opt-in. With it on, an instance keeps up with less traffic than with it off, and when
  traffic goes past that limit the broker runs out of memory and loses messages instead of
  refusing them. Turning it on by default needs overload to push back first. Until then the
  documentation states how much each path can lose with it off, and the limit measured with it on.
  See [quality of service](https://docs.devicechain.io/guides/connecting-a-device#quality-of-service).
- **Certificate sign-in for the edge agent.** The agent's uplink authenticates with an `MQTT_BASIC`
  credential today and has no client-certificate setting. See
  [edge services](https://docs.devicechain.io/deployment/edge-services).
- **Text readings in charts.** A reading from a `STRING` metric is stored in history and kept as
  the latest value, but it cannot be charted or aggregated. We intend to make it chartable. See
  [text readings](https://docs.devicechain.io/guides/connecting-a-device#text-readings).

**Commands and updates**

- **Scheduled rollouts.** Update rollouts to a device group run a capped number of devices at a
  time, with pause, resume, abort and a failure threshold. An operator can also turn on staged
  rollouts, with a manual approval between stages. Scheduled starts are not there yet. See
  [over-the-air updates](https://docs.devicechain.io/concepts/over-the-air-updates).
- **Managed updates beyond MQTT devices.** Only a device connected over MQTT can receive a managed
  update today.
- **Campaign controls for command batches.** A command to many devices is tracked per device,
  can be scheduled as a campaign, and its unsuccessful targets can be retried. Pacing, staged
  cohorts and a failure-rate halt are planned. See
  [commanding a fleet](https://docs.devicechain.io/guides/commanding-a-fleet).
- **Scheduled jobs beyond commands.** A campaign sends commands on a cron, calendar or sun
  schedule. Interval schedules, and schedules for other platform actions, are not there yet. See
  [scheduling a fleet](https://docs.devicechain.io/guides/scheduling-a-fleet).

**Rules and alarms**

- **Sequence detection.** Rules that match "A, then B within a time" over a device's events. See
  [event processing](https://docs.devicechain.io/concepts/event-processing).
- **Alarm operations views.** Queries over alarm history for noisy sources, flapping, time to
  acknowledge and clear, and the aging backlog.
- **Device-reported alerts that raise alarms** without a rule in between.

**Dashboards and the console**

- **Layouts authored per screen size.** The console editor writes one layout, which is
  rearranged automatically in narrower containers. See
  [dashboards](https://docs.devicechain.io/concepts/dashboards).
- **Widget text in German.** The built-in widgets have Spanish and Chinese text. In German, much of
  it is still English.

**Accounts and operations**

- **SAML sign-in.** Single sign-on speaks OpenID Connect today. Some of its settings, such as
  just-in-time account creation and group-to-role mapping, are API-only and are to get console
  screens. See [single sign-on](https://docs.devicechain.io/concepts/single-sign-on).
- **More per-tenant limits:** retention windows per tenant, and API and subscription rate ceilings.
  See [governance](https://docs.devicechain.io/concepts/governance).
- **Tenant data export,** so a tenant's entities and events can leave as a portable archive.
- **More actions for AI assistants over MCP.** In Preview, and off by default, an assistant can
  propose acknowledging or clearing alarms, or sending one command to one device, and a person
  approves it in the console. Proposals for other changes, such as rules and update rollouts, are
  not there yet. See [MCP](https://docs.devicechain.io/concepts/mcp#agent-actions).
- **More console languages.** Brazilian Portuguese and Japanese are the candidates.
- **A Unity package that installs without staging assemblies by hand.**

## Later

Ideas we think are worth doing and have not scheduled, or that wait on demand or measurement. Treat
these as open questions, not promises.

- **A curated device catalogue.** A library of ready-made device profiles that a tenant adopts as its
  own copy and can later update.
- **Three-dimensional regions and location heatmaps,** extending
  [geofencing](https://docs.devicechain.io/concepts/geofencing).
- **Geospatial search** over stored locations, if a use case needs more than rule-time geofencing.
- **Cloud and edge as one:** the same rules and entities running at the edge and in the cloud, with
  synchronization between them. See [edge services](https://docs.devicechain.io/deployment/edge-services).
- **Plain CoAP and WebSocket device transports.** CoAP reaches the platform through LwM2M only, and
  WebSocket ingest is not available. See the
  [transport matrix](https://docs.devicechain.io/reference/transport-matrix).
- **Sharding detection by tenant,** for instances with very large numbers of tenants.
- **A control plane over many clusters,** for a provider operating DeviceChain for several
  customers. A Preview console can view an inventory and accept plans for observation only.
  Creating and operating instances from it is not there yet. See the
  [fleet manager](https://docs.devicechain.io/deployment/fleet-manager).
- **A support "sign in as" action** for operators debugging a permission problem, with an audit
  record.
- **A second, hourly rollup tier** for long-range charts, and a **store-and-forward spool** for
  adapters.
- **An external key manager** for the instance root key. See
  [secret handling](https://docs.devicechain.io/concepts/architecture#secret-handling).

## What is not on this page

Bug fixes, security work and internal hardening are continuous and are not listed. Security reports
go to the address in [SECURITY.md](SECURITY.md). Protocol drivers for industrial fieldbuses (BACnet,
Modbus, OPC-UA), SNMP collection and a native mobile application are described as gaps on
[Why DeviceChain](https://docs.devicechain.io/why-devicechain#not-yet) and are not planned work; if
one blocks you, say so under Ideas.
