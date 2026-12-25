---
title: The console at a glance
sidebar_position: 2
---

import GuideShot from '@site/src/components/GuideShot';

# The console at a glance

This chapter is a short tour of the parts of the console you see on every page: the home page,
the sidebar, the page header with its tenant chip, and the message you get when part of the
console is not available on your installation.

It is for anyone new to the console. Read it once, and the later chapters will make more sense.

## The home page

After you sign in, you land on the home page. It welcomes you by name and shows how many
**Devices** and **Device types** your tenant has. Select either count to open that list.
With `state:read`, it also shows **Devices online** and **Devices offline**; devices that have
never reported count in neither. With `alarm:read`, **Active alarms by severity** shows a count
per severity; select one to open the alarm list filtered to that severity and the active state.

<GuideShot id="console-home" alt="The console home page. The sidebar is on the left. The header reads Home, with the tenant chip 'acme (sim)' at the top right. The page is titled 'Welcome, Dana Okafor' and shows two cards: 13 Devices and 1 Device types." />

The **Home** entry at the top of the sidebar always brings you back here. It is not the
same as **Dashboards**, which holds the dashboards your team builds.

Recent disconnects need `state:read` and `event:read` and show devices with a recorded disconnect in the last 24 hours that are still offline. With `device:read`, the list shows device names when available. A dash in the presence totals means the count is unavailable.

Bulk changes need tenant-wide `device:read`. Rollouts need tenant-wide `artifact:read` and the update area. Alarm and command approvals appear only when agent approvals are enabled and you have the corresponding access. With `dashboard:read`, open a dashboard directly from Home. An empty registry shows first-device setup if you have tenant-wide `device:read`.

### Live demo {#live-demo}

In an empty tenant, choose **Start live demo** and then **Open demo dashboard** to watch 12 cold-storage sensors report temperatures and door readings and raise an alarm. Use an unscoped account with `device:read`, `device:write`, `dashboard:read`, `dashboard:write`, `alarm:read`, and `event:read`. The device-management, event-sources, event-management, event-processing and dashboard-management areas must be available.

The demo runs in the browser tab for up to 20 minutes. After a reload, choose **Resume** if time remains. **Remove demo data** stops the demo and removes its resources. Stored readings follow normal retention.

## Search and narrow screens {#search-and-narrow-screens}

Open the search button in the header or press Ctrl+K or ⌘K. Search for a page or a resource by name or ID. Use the arrow keys and Enter to open a result. Search follows your access and returns up to four results per resource kind. The palette also offers theme switching and creation shortcuts when you have the relevant write permission.

On a phone, use the list filters button to see the active filters and the dashboard actions menu to reach board actions. Wide tables can scroll within the page.

## The sidebar

The sidebar on the left is how you move around the console. It lists the areas of your tenant
in a fixed order.

<GuideShot id="console-sidebar" alt="The console sidebar. Under the DeviceChain logo and the words Management Console it lists Home, then six collapsible sections: Monitor, Devices, Connect, Organization, Access and Settings. Each section heading has an arrow showing that it opens and closes. The signed-in user's name and email are at the bottom." />

**Home** is a single page. Every other entry is a **collapsible section** that groups related
pages. Select a section's heading to open or close it, and select a page inside it to go there.

| Entry | What it holds |
| --- | --- |
| **Home** | The home page. |
| **Monitor** | **Approvals** (preview) for reviewing agent proposals, **Dashboards** built by your team, **Alarms** raised by your rules, **Event history** for searching stored events, **Ingest failures** for refused events, **Notification policies** for alarm routing and quiet hours, and **Notification channels** for delivery destinations. |
| **Devices** | **Devices**, **Device types**, **Device profiles** (which hold the profile's rules, metrics and commands) and **Device groups**. |
| **Operate** | Acting on many devices: **Change settings** (bulk changes), **Send commands** (command batches), **Update software** (**Artifacts**, **Rollouts** and **Signers** for over-the-air updates), **Maintenance windows** for disruptive commands, and **Alarm maintenance**, the times when alarms notify nobody. |
| **Connect** | How devices and other systems reach the tenant: **Provisioning profiles**, **Trust anchors**, **Integrations** and **Connectors** (outbound connections to other systems). |
| **Organization** | **Assets**, **Customers** and **Areas** (including **Geofences**); **Facets**, the keys you use to describe and filter entities; and **Browse**, a query builder for finding entities by their facets. |
| **Access** | **Members**, **Service accounts**, **Roles**, **Sign-in security** and **Audit**, the tenant's record of who changed what. |
| **Settings** | **Branding**, **Map** and **Language**. |

The [Approvals inbox (preview)](../concepts/mcp.md#approvals-inbox) needs an unscoped tenant membership and either `agent:admin` or current approver standing (an approver role, `alarm:write` and an active second factor). Agent actions must also be enabled by the operator before you can use it.

You see only the entries your role allows. If your role cannot read alarms, for example,
**Alarms** is not in your sidebar. **Update software** appears only when your installation runs the update service. The **Access**
and **Settings** sections are mostly for tenant administrators; each entry in them appears according to your own permissions.

If your access is limited to some of the tenant's customers, the sidebar holds only **Home**,
**Dashboards**, **Alarms**, **Event history**, **Devices** and **Alarm maintenance**. See
[What a customer user sees](/user-guide/members-roles-and-customer-users#what-a-customer-user-sees).

Your name and email address sit at the bottom of the sidebar. They open the user menu, which
is described in [Signing in](/user-guide/signing-in#the-user-menu).

To make more room for the page, use the button at the left of the page header to collapse the
sidebar to a narrow strip of icons. Use it again to expand it.

## The page header and the tenant chip

Every page has a header bar. On the left is the name of the section you are in. On a detail
page, such as one device, a link on the right takes you back to the list.

At the far right, the tenant chip shows the name of the current tenant. Select the ID underneath to copy it. If the tenant has no name, the chip shows its copyable ID.

<GuideShot id="console-tenant-chip" alt="The tenant chip: a small card with a building icon, the tenant name 'acme (sim)' and, below it, the ID 'sim-acme' in a monospace font." />

If your tenant has uploaded a logo, the chip shows the logo in place of the building icon.
If your access is limited to some of the tenant's customers, the chip also shows those customers and your role, for example **Acme · viewer**.
Everything you see and change in the console belongs to this tenant. To work in a different
tenant, sign out and choose it when you sign in again.

## When an area is unavailable

DeviceChain is made of several services, and whoever installs it decides which ones to run. Some
are optional, such as the AI service or the outbound connectors service. If a page needs a service
your installation does not run, the page shows **Not deployed** instead of its usual content.

<GuideShot id="console-area-unavailable" alt="The AI providers page of the admin console showing an empty state titled 'Not deployed'. The text explains that the instance was deployed without the ai-inference service, so the feature is unavailable, that nothing is wrong with the session, and that an administrator chooses which services an instance runs." />

The message names the missing service. Nothing is wrong with your session or your account. If
you need the feature, ask your administrator, using the service name from the message.

The screenshot shows an instance-administration page, but tenant pages behave the same way. For
example, **Connectors** shows this message when the outbound connectors service is not running.

## Related

- [Architecture](/concepts/architecture): the services that make up DeviceChain
- [Multi-tenancy](/concepts/multi-tenancy)
- [Signing in](/user-guide/signing-in)
