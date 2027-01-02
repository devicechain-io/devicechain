---
title: Running DeviceChain as a service
---

# Running DeviceChain as a service

If you run DeviceChain for several customers, each customer has its own **tenant** on your
instance. The tenants share the instance's services, and each has its own devices, events,
settings and members (see [Multi-tenancy](../concepts/multi-tenancy.md)).

As the **instance operator**, you decide which tenants to admit, what each one is entitled to,
and who can enter it. You can also export a daily record of what each tenant used.

This page follows one tenant, `acme`, from the day it joins to the day its service ends. The
screens it mentions are described in full in
[Administering the instance](../user-guide/administering-the-instance.md); this page puts them in
the order an operator uses them, and adds the usage record and its export.

## The lifecycle at a glance

| Stage | Where | Details |
| --- | --- | --- |
| Decide what you offer | **Tenants → Tiers** | [Tiers](../user-guide/administering-the-instance.md#tiers) |
| Bring a tenant on board | **Tenants → List**, then **Identities → List** | [Creating a tenant](../user-guide/administering-the-instance.md#creating-a-tenant) |
| Change its service | The tenant's page | [A tenant's settings](../user-guide/administering-the-instance.md#a-tenants-settings) |
| Report what it used | `dcctl usage export` | [Exporting usage](#exporting-usage) below |
| End its service | The tenant's page, then **Tenants → Tenant deletions** | [Tenant deletion](./tenant-deletion.md) |

Sign in as a superuser to reach these screens. You land in the admin console without choosing a
tenant.

## Deciding what a tenant gets

A **tier** is a named package of limits and entitlements, and you define the tiers yourself. You
might offer a *Pilot* tier for evaluations and a *Standard* tier for customers in production.

A tier carries the default **ceilings** its tenants inherit: the ingest, outbound and AI drafting
rates and bursts, the held command ceiling, the geofence limits and the other single-number
limits. Leave a field blank to use the platform default, which is a real limit, never unlimited.
A tier can also:

- set a **Shed priority**, which decides which tenants keep running longest when the platform is
  under strain. It is a preference, not a limit;
- require two-factor authentication for password sign-ins, which a tenant on the tier cannot turn
  off;
- choose which AI models its tenants may use, on an instance that runs the optional AI service.

A tier's colour and its position in the list are for display only. Defining a tier changes nothing
until tenants are created at it or moved to it. See [Tenant tiers](../concepts/tenant-tiers.md)
and [Governance and quotas](../concepts/governance.md).

## Bringing a tenant on board

Creating a tenant adds a record to the instance's registry. There is nothing to install for each
customer.

1. Open **Tenants → List** and choose **New tenant**.
2. Enter the customer's name. DeviceChain generates the **Tenant ID** (a UUID), which identifies the
   tenant across the platform and cannot change later; copy it from the tenant's page. The rest of
   this page calls the example tenant `acme` for readability.
3. Choose its **Tier**.
4. Leave the individual limits blank wherever the tenant should inherit its tier's value.
5. Choose **Create tenant**.

To let someone in, open **Identities → List**, open an existing identity or create one with
**New identity**, and under **Memberships** pick the tenant under **Add to tenant**, choose the
person's tenant roles and choose **Add membership**. One person can belong to several tenants, with
different roles in each, and an ordinary member needs no system role.

From then on, the customer's own administrators can manage their members, invitations and roles
themselves. See [Members, roles and customer users](../user-guide/members-roles-and-customer-users.md).

## Changing a tenant's service

Open `acme` under **Tenants → List**. Its **Basic** tab moves it to another tier. Its **Settings**
tab makes an exception for this tenant alone: for example, a larger ingest burst while the other
tenants on the same tier keep theirs. **Save changes** saves both tabs together, and a change of
tier applies within a minute, without a restart.

A setting is resolved in this order:

1. The tenant's own override.
2. The tenant's tier.
3. The platform default.

The **Effective settings** tab shows, for each limit, the tier's value, the tenant's override and
the value in force. Clear an override and save to make the tenant inherit again. When you change a
tier, every tenant inheriting that setting picks up the change; a tenant with its own override
keeps it. A tier cannot be deleted while any tenant is on it.

To suspend access without ending the service, choose **Disable** on the tenant's page. Its members
cannot enter it until you choose **Enable**. An instance superuser can still enter a disabled
tenant, and each such entry is audited.

## Reading a tenant's usage

DeviceChain keeps a daily record of the events it received for each tenant and the devices that
sent them. A day runs from midnight to midnight UTC, and every event figure is counted by the
time the platform **received** an event, not the time the event is dated: a reading dated Monday and
received on Tuesday counts towards Tuesday.

The record is read with `dcctl usage export` (below), or with the `tenantEventUsage` query on the
event-management admin API at `/api/event-management/admin/graphql`, which takes an identity token
with the `usage:read` authority. See the [GraphQL API](../reference/graphql-api.md).

Each day carries four figures from those events.

| Field | What it counts |
| --- | --- |
| `eventsIngested` | Events received during the day. An event carrying several readings counts once, and a redelivered duplicate is stored once and counted once. |
| `devicesActive` | Distinct devices that sent at least one event during the day. |
| `devicesPeak` | The largest number of distinct devices with an event in any one UTC hour of the day. |
| `devicesAvg` | The average of the day's 24 hourly distinct-device counts. An hour with no events, or one not yet final, counts as zero. |

DeviceChain also records an event each time a device connects and each time it disconnects, and
these count like any other event. A device that only connects is therefore an active device that
day. A registered device that neither connects nor sends anything appears in none of these four figures;
it is counted in [`registeredDevices`](#dimensions).

For example, if the same ten devices stay connected and each send one event in every hour of a whole
day, the day reads 240 events, 10 active devices, a peak of 10 and an average of 10. Each connection
or disconnection during the day adds one event.

The record reports and never enforces: nothing in it limits, throttles or bills anyone.

### Registered devices and accepted commands {#dimensions}

The same day also has two figures that do not come from events. `tenantEventUsage` returns them,
`dcctl usage export` adds them with `--include-dimensions`, and the
[published report](#publishing-usage) holds them.

| Field | What it counts |
| --- | --- |
| `registeredDevices` | Devices registered to the tenant at the end of the UTC day, including silent and disabled ones. |
| `commandsAccepted` | Commands accepted for the tenant during the day. A batch counts one for each device it admits; refusals, idempotent replays and delivery attempts add nothing. |

A figure that is not available is empty (`null` in the API and in JSON), never zero, and `complete`
says nothing about these two. `registeredDevices` is empty for a day before counting started, or one
whose midnight snapshot was missed.

Accepted commands are counted from the first full UTC day after the counter is installed: the day
after you install the instance, or after you upgrade it from a release without the counter. The
install or upgrade day itself has no figure, so a provider that collects your
[published reports](#publishing-usage) shows one missing day for that month.

Admitted AI inference calls and attempted connector dispatches are counted separately, as lower
bounds (Preview): `--include-admissions ai,connectors` adds them to an export. There is no figure for
storage.

### When a day's figures are final {#complete}

Each day also carries `complete`. Check it before you use the day's event figures.

- **`true`** means all 24 hours of the day are final. A complete day's event figures never change.
- **`false`** means the day is still in progress or has not been fully measured. A zero on such a
  day means *not measured yet*, not *nothing used*.

An hour becomes final ten minutes after it ends, and the platform looks for hours ready to finalise
every five minutes, so a day in progress lags by a little over an hour. After an interruption it
catches up a few hours at a time.

Two kinds of event are stored and served like any other but fall outside the record:

- an event stored more than ten minutes after its hour ended, because that hour was already final;
- on an instance upgraded from an older release, an event received after the upgrade but dated
  within the part of the event store that the older release had already compressed.

So `complete` says the counting has finished; it does not certify that every stored event was
counted. For a monthly statement, check every day of the month, and if the last day is still in
progress, export the period again once it is complete.

## Exporting usage {#exporting-usage}

`dcctl usage export` writes the record for every tenant, or for one, as CSV or JSON. The identity
you sign in as needs `tenant:read` on user-management and `usage:read` on event-management.

Give the first and last day as `YYYY-MM-DD`; both are included. One export covers at most 366 days,
starting on or after 1970-01-01. To export November for every registered tenant, disabled ones
included:

```bash
dcctl usage export \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --from 2026-11-01 --to 2026-11-30 \
  --output november.csv
```

Add `--otp` when your sign-in needs a second factor. To export one tenant as JSON, give its exact
token with `--tenant`:

```bash
dcctl usage export \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --tenant acme \
  --from 2026-11-01 --to 2026-11-30 \
  --format json --output acme-november.json
```

CSV is the default, and without `--output` the result goes to standard output. There is one row
per tenant per day, ordered by tenant token and then by day. The CSV header is:

```csv
tenant,tier,day,eventsIngested,devicesActive,devicesPeak,devicesAvg,complete
```

With `--include-dimensions`, the `registeredDevices` and `commandsAccepted` columns come last, after
any admission columns. Use it once all serving pods are upgraded.

:::note Which tier appears in the export?

The `tier` column is the tenant's tier when the command reads the registry, not the tier it was on
that day. If you move `acme` from Pilot to Standard and then export last month, every row says
Standard. If your charges depend on the tier in force on a given day, keep a record of when you
change a tenant's tier.

:::

The export is published only after every selected tenant and day has been read and checked. If a
selected tenant's deletion has started, before or during the export, the command fails: it exits
with status 1, writes nothing to standard output and leaves an existing output file untouched. A
successful export can still hold rows with `complete=false`, so check that column.

All the flags are in the [`dcctl usage export` reference](../reference/dcctl.md#dcctl-usage-export).

## Ending a tenant's service

**Disable** the tenant if the customer may come back. **Delete** it when its service is over;
deletion cannot be undone.

:::caution Export before you delete

A deletion erases the tenant's usage record along with the rest of its data, and
`dcctl usage export` refuses a tenant whose deletion has started. Export and check every period you
need first.

:::

1. Remove the tenant's memberships: on each member's identity page, under **Memberships**, choose
   **Remove**, including for a disabled membership. A tenant that still has memberships is refused.
   A membership managed by an identity provider connection cannot be removed while that connection
   still serves the tenant; stop the connection serving it first.
2. Open `acme` under **Tenants → List**, choose **Delete** and confirm.

The tenant is disabled and marked **Deleting**, and its members can no longer sign in to it or
refresh their sessions. An access token already issued can stay valid until it expires, 15 minutes
from issuance by default. The tenant's data is erased in the background and its token is permanently
retired. With the default settings, deletion completes after at least 12 hours.

### Following a deletion

The tenant's **Deletion** tab, and **Tenants → Tenant deletions**, show what the deletion is waiting for
and the state of each storage system; see
[Deleting a tenant](../user-guide/administering-the-instance.md#deleting-a-tenant). Two milestones
matter when you close a customer's account:

- **Erased**: every storage system has reported clean and stayed clean for the settle window, five
  minutes by default. The token is still held.
- **Complete**: the deletion has finished and the token is permanently retired. The record stays under
  **Tenants → Tenant deletions**, where **Completed** filters it.

The same check runs from the command line, and exits non-zero unless the target is reached:

```bash
dcctl tenant-deletion status acme \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD"
```

By default it checks for erased. To wait for completion and print the record as JSON:

```bash
dcctl tenant-deletion status acme \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --wait --until complete --timeout 24h -o json
```

Legacy histories can contain multiple deletions. Once the tenant is gone, the command reports the latest completed deletion
of the token and prints its epoch. Pass `--epoch` to bind to one particular deletion. See
[Tenant deletion](./tenant-deletion.md) for the full timeline and what can hold a deletion open.

## Letting a provider collect usage (Preview) {#publishing-usage}

An instance can publish its sealed daily usage for a provider that looks after several instances.
The provider needs no DeviceChain sign-in on your instance. It reads the figures from Kubernetes with
the read-only access it already has for the inventory.

1. Add this to your values file and apply it with `dcctl upgrade --values`. The file replaces the
   instance's earlier values file, so keep your other settings in it.

   ```yaml
   usageReports:
     enabled: true
   ```

2. Let the provider's Kubernetes identity read the reports. Replace the instance ID `acme` and the
   user name with your own.

   ```bash
   kubectl create rolebinding provider-usage --namespace dci-acme \
     --role dc-acme-usage-reader --user provider@example.com
   ```

Once an hour, event-management writes each finished UTC day to one of 62 ConfigMaps named
`dc-<instance ID>-usage-00` to `-61`, so the last 62 days stay readable. A report holds each tenant's
ID with its ingested events, registered devices and accepted commands. A figure that is not final is
left empty, never written as zero. A tenant appears from the day it was created. AI calls and connector dispatches are lower bounds, so they are
not in the report.

Anyone who can read ConfigMaps in the instance's namespace can read the reports. A deleted tenant is
removed from them within about an hour of the start of its deletion. To stop publishing, set
`enabled: false` and upgrade again; this deletes the ConfigMaps.

If one of the ConfigMaps is deleted, the other days are still published and read, and the provider
marks the instance as `damaged`. Event-management has no right to create ConfigMaps. Run
`dcctl upgrade` with the same values file to restore the missing one. The day returns to it with the
next hourly run.

A day with more than 10,000 tenants, or one that does not fit in a ConfigMap, is not published. The
event-management log names the day.

## Looking across instances (Preview)

If you look after several DeviceChain instances, the fleet provider Preview serves an
inventory of them. From its console you can also upgrade an instance or change its areas, after the
instance's owner allows it. See
[Provider inventory and adoption planning](./kubernetes-operator.md#provider-inventory) and
[Change an instance from the provider console](./kubernetes-operator.md#provider-changes).

## Operator checklist

1. **Before deleting a tenant**, export and check its usage, then remove its memberships.
2. **Before closing a reporting period**, check `complete` on every day, check that any registered
   device or command figure you rely on is not empty, and check which tier each tenant was on during
   the period.
3. **After changing a tier**, check the affected tenants' **Effective settings**, including any
   overrides.
4. **For a replacement tenant**, choose a fresh token.
