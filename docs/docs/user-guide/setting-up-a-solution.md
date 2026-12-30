---
title: Setting up a solution
sidebar_position: 3.9
---

import GuideShot from '@site/src/components/GuideShot';

# Setting up a solution

**Set up a solution** creates a device profile, a device type, alarms and a dashboard in one go, so
that a new kind of device is ready to connect. You start from a template or a
description in your own words, change what does not fit,
see every alarm tested, and approve exactly what will be created. This page is a Preview: it may
change in a minor release.

Open **Devices** in the sidebar, then **Set up a solution**. You need permission to change devices
and dashboards (`device:write` and `dashboard:write`).

## 1. Choose a starting point {#choose}

| Template | What it starts with |
|---|---|
| **Cold room** | Temperature and battery, an alarm when the room stays too warm, an alarm for a low battery, and an overview dashboard. |
| **Device detail** | Temperature and humidity, an alarm when it stays too warm, and a dashboard that shows one device closely. |
| **Alarm watch** | Temperature and whether the machine is running, alarms for overheating and stopping, and a dashboard of all active alarms. |

<GuideShot id="solution-setup-choose" alt="The Set up a solution page. Choose a starting point offers three cards, each with a preview of its dashboard: Cold room, Device detail and Alarm watch, with one line on what each is for." />

### Describe it instead {#describe}

If the AI service is installed, you can write what the devices measure and when an alarm should be
raised, for example: *"Freezers that report temperature in °C. Critical alarm when one stays above
-15 °C for 10 minutes."* **Draft with AI** fills in the same form that a template does. The AI
creates nothing: you still check the form, test it and approve it.

- **It does not guess limits.** If the text does not say at which value an alarm is raised, you are
  asked for it.
- **Its work is bounded.** A draft that does not pass the checks goes back to the model with the
  reasons. After three attempts or 45 seconds it stops and tells you so. The text can be up to 1200
  bytes long.
- **Only your text is sent.** The model does not see your devices, readings or other resources.
- **It needs an administrator.** The tenant must be allowed to use external AI and have a model, as
  for [drafting a detection rule](../concepts/ai-authoring.md). The administrator can choose a
  separate model for solution drafting. Without this, the page says that AI drafting is not
  available, and the templates work as usual.

## 2. Fill it in {#configure}

- **What it is**: a name, an ID, and which dashboard to start with. The ID is used for the device
  profile, the device type and the dashboard.
- **Readings**: what each device sends. The **key** must be the name the device uses in its
  messages. A setup holds up to eight readings.
- **Alarms**: which reading to watch, the limit, how long the reading must stay past it, and how
  severe the alarm is. A setup holds up to eight alarms. An alarm clears by itself when the reading
  goes back.

## 3. Test and review {#review}

**Test and review** changes nothing. It shows:

- every resource that will be created, with **Show the exact content** for the documents themselves;
- what each alarm did when it was tested with a value on both sides of its limit. No real alarm is
  raised. If an alarm does not behave as expected, the setup cannot be created;
- the dashboard, drawn with made-up sample values.

If the ID is already in use, choose another one. Go back to change anything; the plan is then
tested again.

<GuideShot id="solution-setup-review" alt="The review of a Cold room setup. What will be created lists the device profile, the readings Temperature and Battery, the alarms Too warm and Low battery with their limits, the device type and the dashboard, with Show the exact content below. How the alarms behaved lists what happened for a value on each side of each limit, every line with a green tick." />

## 4. Approve and create {#create}

**Approve and create** creates what you saw, and nothing else. The device profile and the dashboard
are drafts: nothing runs until you publish them.

If the browser closes or the connection drops while this happens, open the page again in the same
browser. It shows the unfinished setup, and **Finish creating** creates only what is missing. It
never creates anything twice and never overwrites a dashboard that someone else made with the same
ID. If the device profile, the device type or an alarm is gone by then, it stops and says so. Other
changes someone made to them in the meantime are kept, so check the drafts before you publish.

## 5. Make it live {#next}

1. Publish the [device profile](./device-types-and-profiles.md). Its alarms start working then.
2. Add [devices](./devices.md) of the new device type.
3. Open the [dashboard](./dashboards.md), choose a device for it, and publish it. The **Alarms** layout
   covers all your devices, so it needs no device.

From here on these are ordinary resources: change them on their own pages. Setting up a solution
only creates new ones; it never changes existing ones.

## Over the API {#api}

The page uses two operations that are also Preview. `compileSolution` on the event-processing API
turns a recipe into a device bundle and tests its alarms, and `stageSolutionDevices` on the
device-management API creates that bundle. Send `stageSolutionDevices` again with the same
`requestId` and the same bundle after a lost answer: it returns what the first call created.

`draftSolutionFromText` on the event-processing API, also Preview, drafts a recipe from a
description. Its `status` says what happened, and the recipe it returns has an empty `token` for you
to fill in before you pass it to `compileSolution`.
