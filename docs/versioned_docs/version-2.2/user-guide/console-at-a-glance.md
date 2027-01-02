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

After you sign in, the home page welcomes you by name. With tenant-wide `device:read`, it shows
how many **Devices** your tenant has. With tenant-wide `state:read`, it shows how many are **Online** and
**Offline**; devices that have never reported count in neither. With `alarm:read`, it shows the
number of active alarms for each severity. Select a count to open the list behind it.

Below the counts are the panels **Active alarms**, **Recent disconnects**, **Dashboards**, **Bulk
changes in progress** and **Update rollouts**. You see the ones your role can read.

<GuideShot id="console-home" alt="The console home page. The sidebar is on the left. The header reads Home, with the tenant chip 'Acme Properties' at the top right. The page is titled 'Welcome, Dana Okafor'. A row of counts shows 13 devices, 12 online, 0 offline and the active alarms per severity. Below are the panels Active alarms, Recent disconnects, Dashboards, Bulk changes in progress and Update rollouts." />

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

<GuideShot id="console-sidebar" alt="The console sidebar. Under the DeviceChain logo and the words Management Console it lists Home and Favourites, then seven collapsible sections: Monitor, Devices, Operate, Connect, Organization, Access and Settings. Monitor, Devices and Operate are open. Each section heading has an arrow showing that it opens and closes. The signed-in user's name and email are at the bottom." />

**Home** is a single page, and **Favourites** opens your own list. Every other entry is a **collapsible section** that groups related
pages. Select a section's heading to open or close it, and select a page inside it to go there.

| Entry | What it holds |
| --- | --- |
| **Home** | The home page. |
| **Favourites** (preview) | The pages, devices and dashboards you pinned; see [Favourites](#favourites). |
| **Monitor** | **Approvals** (preview) for everything that waits for your approval, **Dashboards** built by your team, **Board reports** (preview) that send a dashboard by email, **Alarms** raised by your rules, **Event history** for searching stored events, **Ingest failures** for refused events, **Notification policies** for alarm routing and quiet hours, and **Notification channels** for delivery destinations. |
| **Devices** | **Devices**, **Device types**, **Device profiles** (which hold the profile's rules, metrics and commands) and **Device groups**. |
| **Operate** | Acting on many devices: **Bulk changes**, **Command batches**, **Updates** (**Artifacts**, **Rollouts** and **Signers** for over-the-air updates), **Maintenance windows** for disruptive commands, and **Alarm maintenance**, the times when alarms notify nobody. |
| **Connect** | How devices and other systems reach the tenant: **Provisioning profiles**, **Trust anchors**, **Integrations** and **Connectors** (outbound connections to other systems). |
| **Organization** | **Assets**, **Customers** and **Areas** (including **Geofences**); **Facets**, the keys you use to describe and filter entities; and **Browse**, a query builder for finding entities by their facets. |
| **Access** | **Members**, **Service accounts**, **Roles**, **Sign-in security** and **Audit**, the tenant's record of who changed what. |
| **Settings** | **Branding**, **Map** and **Language**. |

**Approvals** (preview) appears when you may approve something on the whole tenant; see [Approvals](approvals.md). Reviewing agent proposals also needs the operator to have enabled agent actions.

You see only the entries your role allows. If your role cannot read alarms, for example,
**Alarms** is not in your sidebar. **Updates** appears only when your installation runs the update service. The **Access**
and **Settings** sections are mostly for tenant administrators; each entry in them appears according to your own permissions.

If your access is limited to some of the tenant's customers, the sidebar holds only **Home**,
**Favourites**, **Dashboards**, **Alarms**, **Event history**, **Devices** and **Alarm maintenance**. See
[What a customer user sees](/user-guide/members-roles-and-customer-users#what-a-customer-user-sees).

Your name and email address sit at the bottom of the sidebar. They open the user menu, which
is described in [Signing in](/user-guide/signing-in#the-user-menu).

To make more room for the page, use the button at the left of the page header to collapse the
sidebar to a narrow strip of icons. Use it again to expand it.

### Favourites (preview) {#favourites}

Choose the star beside the title of a page, a device or a dashboard to pin it. The star is filled while
the page is pinned; choose it again to remove the pin. A pin holds the page itself, without the filters
or the tab you had open. Pages you reach from the sidebar can be pinned, and so can any device or
dashboard you can open.

**Favourites**, under **Home**, lists what you pinned, newest first. Choose an entry to go there, or the
cross beside it to remove it. You can pin up to 10; to add another, remove one first.

The list is yours alone and belongs to the tenant you are signed in to. It is the same in every browser.
A device or dashboard shows its current name. When it was deleted, or your access no longer includes it,
the entry reads **Unavailable** and can only be removed; it comes back if your access does.

<GuideShot id="favourites-list" alt="The home page with the Favourites list open beside the sidebar. It holds the dashboard Lobby climate, the device Lobby thermostat with its ID, and the Alarms page, each with an icon for its kind and a cross to remove it." />

## The page header and the tenant chip

Every page has a header bar. On the left it says where you are: the section, the list and, on a
detail page, the record that is open. The name of the list takes you back to it.

At the far right, the tenant chip shows the tenant name. On larger screens, select the ID below it to copy it. If the tenant has no name, you see its ID instead.

<GuideShot id="console-tenant-chip" alt="The tenant chip: a small card with a building icon, the tenant name 'Acme Properties' and, below it, the ID 'sim-acme' in a monospace font with a copy icon." />

If your tenant has uploaded a logo, the chip shows the logo in place of the building icon.
If your access is limited to customers or device groups, the chip also shows those customers or groups and your roles, for example **Acme · viewer**.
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
