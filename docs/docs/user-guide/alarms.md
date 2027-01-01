---
title: Alarms
sidebar_position: 6
---

import GuideShot from '@site/src/components/GuideShot';

# Alarms

An alarm is what a detection rule raises when something needs a person's attention. The **Alarms**
page lists every alarm in the tenant and updates as alarms are raised, change and clear. This
chapter is for operators who watch and handle alarms: reading the list, filtering it,
acknowledging and clearing alarms, and exporting the list.

## The alarm list

Choose **Monitor → Alarms** in the sidebar. Each row is one alarm.

<GuideShot id="alarms-list" alt="The Alarms page with the filters All states, All severities, Any acknowledgement and Any maintenance history and an Export CSV button. A green Live indicator sits beside the description. The table lists Warning alarms named Early heat warning and Major alarms named Building Pulse over-temperature, all on the temperature metric, each with the thermostat it is about, its value and when it was raised. The newest are Active with Acknowledge and Clear buttons, the rest are Cleared." />

The columns:

- **Severity**: Critical, Major, Minor, Warning or Indeterminate, set by the rule that raised it.
- **Status**: **Active** while the condition holds, **Cleared** once it has resolved or someone
  cleared it, and **Acknowledged** for an active alarm that someone has taken on.
- **Originator**: the device that raised the alarm.
- **Alarm**: the alarm name, or its key if it has no name, with the metric underneath.
- **Value**: the latest reading the alarm saw.
- **Raised**: when the alarm was raised.
- **Actions**: **Acknowledge** and **Clear**, for an active alarm.

The **Live** indicator beside the description shows that the page is receiving changes as they
happen. If the connection drops, it shows that it is reconnecting, and the page catches up when it
is back. The page also refreshes itself every 30 seconds, so a missed change does not linger.

One alarm stays one row. If the condition stops and starts again, the same alarm becomes active
again rather than a new row appearing. Rules that share an alarm key can also raise or lower the
severity of a single alarm. The [alarm lifecycle](/concepts/event-processing#the-alarm-lifecycle)
explains both.

Console Home shows alarm and device names when available. The device overview uses the alarm name, and dashboard alarm tables and timelines can also show the device name and reading unit. These views fall back to the alarm key when the name is missing. A raise by an old pod during rollout can leave the name or reading details empty until the next v2.0 raise with that information. The Console retries the newer fields during refresh. In an alarm-table widget, severity and state filters apply to the rows already loaded.

In device-management GraphQL, add `alarmName`, `originatorName`, `lastValueMetricKey` and `unit` to an alarm selection. These nullable fields require tenant-wide `device:read` in addition to the alarm’s access check. Older records and raises without reading details can return null.

## Filtering

You can filter by state (**Active** or **Cleared**), severity,
acknowledgement (**Unacknowledged** or **Acknowledged**), and maintenance history. Each opens a short list you can search.

<GuideShot id="alarms-filter" alt="The Alarms page with the state filter open, offering Active and Cleared, above the alarm list." />

Filters combine. For example, choose **Active** and **Unacknowledged** to find active alarms
that still need acknowledgement. Clear a filter with the × inside it.

## Acknowledging and clearing

**Acknowledge** says "I've got this". The alarm stays active, its status changes to
**Acknowledged**, and the platform records who acknowledged it and when. Acknowledging also stops
repeat notifications for that alarm.

**Clear** closes the alarm by hand. Most alarms clear themselves when the rule's condition stops
holding, so you rarely need it, but it is there for an alarm you know is resolved.

<GuideShot id="alarms-acknowledged" alt="The Alarms page filtered to Acknowledged, showing one Major alarm, Building Pulse over-temperature on a thermostat, with status Acknowledged and a Clear button. Showing 1–1 of 1 result." />

Things to expect:

- An acknowledged alarm keeps its **Clear** button but loses **Acknowledge**.
- If an acknowledged alarm clears and its condition later returns, the platform re-opens the same
  alarm with its acknowledgement cleared, so it needs acknowledging again.
- The buttons appear only if your role lets you change alarms. Without that right the page is read
  only.

## Alarm owners (v2.3 Preview) {#alarm-owners}

The **Owner** column shows who is responsible for an active alarm.
Taking an alarm does not acknowledge it.
Escalation and notifications continue according to policy.
Ownership grants no extra permissions.
If the alarm clears and comes back, it starts without an owner.

Only people signed in with access to the whole tenant can use this feature.
With `alarm:read`, you can see whether an alarm is assigned to you, to someone else or to nobody.
The owner filter lets you find your active alarms or those without an owner.
The owner history records who changed each assignment and when.
You can also review changes from earlier cycles while the system retains them.

To take, hand over or release an active alarm, you need both `alarm:read` and `alarm:write`.

- **Take** makes you the owner if the alarm has no owner.
- **Assign to...** hands the alarm to another eligible member of your tenant.
  The recipient also needs tenant-wide `alarm:read` and `alarm:write`.
  You need `member:read` to choose another member or see names in the list and history.
- **Release** leaves the alarm without an owner.
  Anyone who can change the assignment can release it.

You need `location:read` to become the owner of a location-based alarm or an alarm awaiting classification.
If the owner's account is disabled or the owner is removed from the tenant, the alarm stays assigned.
People with `member:read` can see that the owner is unavailable.
Release the alarm or assign it to someone else.

If two people take the same alarm at once, only the first change succeeds.
A message that the assignment changed means your view is out of date.
The alarm may also have cleared or started a new cycle.
Refresh the list and check the owner before trying again.

**For operators.** The Preview is off by default.
Wait until every pod of `device-management` and `user-management` runs v2.3 or later.
Keep your existing settings in `values.yaml` because `--values` replaces the saved settings.
Add `alarmOwnersPreview: {enabled: true}` at the top level.
Run a separate upgrade with `dcctl upgrade <provider> <instance> --values values.yaml`.
To turn the Preview off, set `enabled` to `false` and repeat the command.
Turning it off keeps the recorded history.

## Exporting the list

**Export CSV** saves every alarm that matches the current filters, not just the page you are
looking at, up to 10,000 rows. If more alarms match, the console says the export stopped at the
limit, and you narrow the filters to get the rest. The file holds each alarm's ID, severity,
status, whether it is acknowledged, originator, alarm key, metric, value, and the raised and
cleared times.

## Related

- [Detection rules](/user-guide/detection-rules), which raise these alarms
- [Event processing and alarms](/concepts/event-processing#the-alarm-lifecycle): the alarm lifecycle and escalation
- [Configuring notification channels](/guides/notification-channels), to have alarms emailed or posted to a webhook
- [Notification policies](/user-guide/notification-policies), to hold a policy's pages during quiet hours
