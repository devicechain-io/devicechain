---
title: Buildings
sidebar_position: 10.5
---

import GuideShot from '@site/src/components/GuideShot';

# Buildings

A **building plan** is a drawing of the floors of one building, to scale, with your devices where they
stand. It shows what each device last sent and its active alarms. You make the plan yourself: you upload
a picture of a floor, for example a scanned drawing, and trace the rooms over it.

A plan has two parts that change separately:

- **The drawing**: floors, pictures and rooms. You change it in a draft. Others see it only after you
  [publish](#publish) it as a new version.
- **The devices** in the rooms. You [place them](#devices) on the published plan, and each change is live
  at once.

:::note Preview
Building plans are in the [preview tier](../deployment/versioning-policy.md#preview-interfaces): they may
change in a minor release. They are off until an operator [switches them on](#enable).
:::

Open **Organization → Areas → Buildings** in the sidebar. If the page says that buildings are not
switched on, ask your operator.

## Look at a building {#view}

The list shows every building and which version of its plan is live. Open one to see:

- **The drawing.** Every device has a mark. Where there is room, one reading stands beside it: the one its
  most severe alarm is about, or else its first by name. A square with "!" is a critical or major alarm, a
  round "!" is a less severe one, a dot is a device that has sent readings, and a dashed "?" is a device
  without a reading.
- **The list of rooms and devices.** It says the same as text. Choose a room to highlight it on the
  drawing, or a device to see all its readings and alarms.
- **The floor buttons.** A building with several floors has one button per floor, from the lowest to the
  highest. A mark on a button says that devices on that floor have an alarm. The list always covers all
  floors, with the active alarms first. Choose a device or an alarm in it to go to its floor.

Readings and alarms are read again every minute. In a building with more than 200 devices, you see only the
readings of the floor shown. If that floor has more than 200 devices too, or is the only one, choose a room
to see its readings.

Devices that move can also appear where they report they are, and not only where you placed them. On the flat
plan a **dashed diamond** with a number marks such a **reported position**, with its age beside it where there is
room; the **Reported positions** list has the same number with the room, the age and the accuracy. A position older
than 5 minutes no longer says where the device is: if it gets that old while you look, the diamond turns dotted and
its label says *old*, and with the next reading the device leaves the plan and is listed under **Position too old**.
A floor is only named when the device reports its height and a vertical accuracy that fits inside one floor.
Otherwise the device is not drawn, and the list says why. The page looks up at most 500 devices, those of the plan
first, and says when others are left out. You need `location:read` to see reported positions.

<GuideShot id="buildings-plan" alt="The building Northwind headquarters with its ground floor as a flat plan over the floor picture. Rooms with an active alarm are shaded, devices are marked with one reading each, and the plant room shows a tank, a pump, a valve and a fan joined by pipes. Beside the plan, Rooms and devices lists the active alarms and then each room with its devices and readings." />

## Flat, stacked and 3D views {#stacked}

The buttons above the drawing change the view. Your choice of floor, room and device stays.

- **Flat plan** shows one floor from above, over its picture.
- **Stacked floors** shows all floors at once, pulled apart. Alarms on every floor have a marker. A
  building with one floor does not have this view.
- **3D with walls** shows the floors at their real height, without those above the chosen one, and the
  devices of the chosen floor. The walls follow the outlines of the rooms. Doors, windows and the true
  thickness of the walls are not shown.

Drag to turn the building, and click a floor, a room or a device to choose it. The keys are listed below
the picture. If a building has more alarms than the view has markers for, a line below the picture says
how many are missing; the list always has all of them. The 3D views need a browser with WebGL 2. Without
it, the flat plan stays.

<GuideShot id="buildings-stacked" alt="The same building in the Stacked floors view: the first floor and the ground floor drawn apart in 3D, alarm markers with their readings on the rooms in alarm, and the tank, pump and fan standing in the plant room." />

## Create a building {#create}

1. Make sure there is a [local frame](../concepts/geofencing.md#local-frames) for the site. It says
   where the building stands on the map and which way is ahead.
2. Choose **New building**, enter a name and an ID, and choose the local frame. None of the three can be
   changed later. The building keeps the local frame as it was at this moment, so moving
   the frame later does not move the building, unless you [agree to that](#moved-frame).
3. The editor opens. What you draw goes into a draft. It is not on the live plan until you publish it.

:::warning A published building cannot be deleted
You can delete a building only while it was never published. After that it stays, and so does its local
frame. Try things out in a draft first.
:::

## Picture and scale {#picture}

Under **Picture and scale**, choose a PNG or JPEG of the floor, up to 20 MB and 20 million pixels.
Only the picture itself is stored. The place where a photo was taken and other details in the file
are left out. A detailed photo may be stored at a smaller size.

Then tell the plan how large the picture is:

1. Mark the **zero point**, for example a corner of the building. All places are measured from it.
2. Mark a **second point** whose distance from the first you know, such as the other end of a long wall.
3. Enter the **true distance** in metres. When the top of the picture is not ahead, enter the direction
   to the second point too: 0 is ahead and 90 is right.
4. Choose **Use this scale**.

You can change the picture or its scale later. Rooms you have already drawn keep their size and place
in metres and only the picture under them moves, so check that they still lie on their walls.

## Rooms {#rooms}

Choose **Draw a room** and click its corners one after the other. Click the first corner again, or
choose **Close room**, to finish, and give the room a name. Corners snap to the walls of rooms beside
them. You can also use the arrow keys and Enter, or type the corners in metres.

You can also take the rooms [from an IFC file](#ifc) of the building.

Rooms may share a wall but may not lie over each other, and the walls of one room may not cross. A room
that needs work is marked, and the plan can be neither saved nor published before it is corrected.

### Link a room to an area {#areas}

With the field **Area** you can link a room to one of your [areas](./assets-customers-areas.md). Do this
when members who are [limited to some customers](#customers) should see the room: they see a room only
through its area. The link does not assign the room's devices to the area. You do that
[on each device](../guides/managing-assignments.md#assign-a-device-console).

An area cannot be deleted while the live plan or the draft links a room to it. If the ID of an area was
changed, choose the area again or remove the link.

## Several floors {#floors}

If the instance allows several floors, **Picture and scale** has the buttons **Add floor above** and
**Add floor below**. If the buttons are missing, see [Switching it on](#enable).

- **Name and elevation.** Each floor has a name, a short name for its button, a height and an elevation,
  which is measured in metres from the ground floor and is negative below it. The ground floor is always
  at 0 and cannot be removed. There may be a gap between two floors, but a floor cannot start below the
  ceiling of the one under it.
- **Picture and scale.** Each floor has its own picture and scale. Use the same zero point and the same
  direction on every floor, for example a corner or a shaft that goes through all of them. The rooms of
  a neighbouring floor are shown as dashed lines so that you can check this. Every floor needs a picture
  before you publish.
- **Rooms and devices.** Choose the floor with its button, then draw its rooms or place its devices.
- **Remove floor.** The floor and its rooms leave the draft. When you publish, its devices are listed
  under **Needs a place**.

Saving and publishing always cover the whole building with all its floors.

## Rooms from an IFC file {#ifc}

If you have the building as an IFC file, for example from the architect, you can take its rooms from there and
do not have to trace them. The console reads the file in your browser. The file is never uploaded.

What you need: an IFC2x3 or IFC4 file with the ending `.ifc`, of up to 25 MB, in which the rooms are there as
spaces (`IfcSpace`) on a storey. Each room needs one upright shape with straight walls. Doors, walls, furniture
and devices in the file are not read. Reading stops after 30 seconds; if that happens, export a smaller part of
the building.

### Take rooms into the draft {#ifc-import}

1. Open **Picture and scale** with the ground floor chosen. Under **Rooms from a building file**, choose
   **Choose an IFC file**. If you have just chosen a new floor picture, set its scale first.
2. Choose which storey of the file is the ground floor.
3. If the instance allows [several floors](#floors), tick under **Take other storeys too** what else to take.
   Each storey becomes a new floor or goes into the floor that the page names.
4. If the plan already has a picture or rooms, set two **landmarks**: places that you find both in the file and
   on the plan, far apart, such as two outer corners. Click them in both drawings or type them in metres. They
   decide where the rooms lie. In an empty plan you do not need landmarks.
5. Check what comes in and what stays out. Each room that stays out has its reason, such as a hole, a curved
   wall, or another room in the same place. Nothing is repaired or guessed.
6. Choose the button that adds the rooms to the draft. Look at them under **Rooms**, then choose **Save**.
   Until you save, nothing is stored, and only [publishing](#publish) changes the live plan.

All storeys come in together or not at all. If one of them is not ready yet, the page says which. Every floor
still needs a [picture](#picture) before you can publish.

### When there is a newer file {#ifc-again}

Choose the newer file in the same way, with landmarks at the same places as last time. The console knows the rooms
again by their IDs in the file, not by their names, and shows what is different:

- **New rooms** come in when you add them.
- **Rooms that differ from the file** keep your name and outline unless you tick the one from the file. The
  link to an [area](#areas) always stays.
- **Rooms that are no longer in the file** stay unless you tick them to be removed.
- **Rooms you drew yourself**, and rooms from the file of another building, are left alone.

A room that is now on another storey stays where it is. To move it, remove it under **Rooms** and import the
file again. Its link to an area is lost, and its devices need to be placed again.

### About the reader {#ifc-reader}

The console reads IFC files with [web-ifc](https://github.com/ThatOpen/engine_web-ifc) 0.0.79, which is under the
Mozilla Public License 2.0. DeviceChain changed it: some of its geometry functions are replaced by our own, under
the same license, and one that nothing used is removed. The rest of web-ifc is unchanged. Your console serves
the full notice, with the list of changes, where to get their source code, and the licenses of the
libraries in it, at `/building-import/web-ifc-notice.txt`.

## Save, publish and go back {#publish}

**Save** stores the draft. **Publish** makes it a new version that everyone who can see the building
gets at once. A plan needs at least one room before you can publish it. Before it publishes, the console
lists the devices that lose their place.

- **Someone else saved in the meantime.** Nothing is overwritten. Your drawing stays, and you choose:
  **Keep my drawing**, so that your next save replaces their changes, or **Load their plan**.
- **Leaving with unsaved changes.** The console asks first. Unsaved changes are only in this browser
  tab. They are gone when you close it, reload the page or sign out.
- **Going back.** **Versions** lists the 50 newest versions, with the time and the person who published
  each one. **Copy to draft** puts an earlier version into the draft. The live plan changes only when you
  publish the draft, and that makes another new version. A version that links a room to an area that was
  deleted or changed its ID cannot be copied.
- **A device whose room is gone.** If a new version removes a room, or changes it so that a device
  stands outside it, the device stays with the building but is no longer on the drawing. It is listed
  under **Needs a place** until someone places it again. Going back does not place it again either.

## Place devices {#devices}

Under **Devices** you put devices on the live plan, so publish the plan first. Choose a device, click where
it stands inside a room, enter its height above the floor, and choose **Place here**. **Move here** and
**Take off the plan** change it later. A device can be on the
plan of one building only. To move it to another building, take it off the first plan and then place it on
the other one.

A device that has no installed position of its own also gets this one, and it follows when you move the
device on the plan. Taking the device off the plan removes that position again. A position that someone
entered for the device itself is never changed.

## Alarms for a room {#room-alarms}

A [detection rule](./detection-rules.md) can raise an alarm when a device enters or leaves a room, for example
when a visitor's badge is in the cold store. It uses the position that the device reports, not the place you
gave it on the plan. So the device must send its position with its height (`elevation`). A
position without a height counts neither as inside nor as outside.

If you do not see the list described here, publish the plan first, or see [Switching it on](#enable).

### Use a room in rules {#room-alarms-use}

1. In the editor, open the **Rooms** tab and choose the floor. The list **Rooms in alarm rules** has the rooms
   as they are published, not as you have just drawn them.
2. Choose **Use in rules** beside the room. The console shows the space from the floor to the ceiling. Check it
   and choose **Use in rules** again. You need a [second factor](./signing-in.md#two-factor) that you used in the
   last five minutes.
3. The room is now marked **Usable in rules**, but nothing watches it yet. Copy the ID of its geofence, which
   starts with `room-`, with the button beside the room. **Geofence** opens the page of the geofence.
4. In the profile of the devices, create a detection rule with an advanced condition and the action **Raise
   alarm**, then publish the profile:

| The alarm is active while the device is | Condition |
|---|---|
| in the room | `geo.inFence("room-0123456789abcdef")` |
| anywhere else, also on another floor or outside the building | `!geo.inFence("room-0123456789abcdef")` |

**Create rule** beside the room does the first of these for you: choose the device profile, and the form opens
with the condition and the alarm key filled in. Save the rule, then publish the profile.

Such a rule can only raise alarms. A rule that also sends a command or calls another system is refused.

The page of the geofence says *This geofence belongs to*, with the room, the floor and the building. You cannot
change or delete it there, because it follows the plan. **Open the building** takes you to the plan.

### When you publish a changed room {#room-alarms-publish}

Rules keep watching the published room while you draw. If the draft changes the outline, the floor level or the
height of a room used in rules, **Publish** shows each such room as it is now and as it will be, with where the
local frame puts it then and now. A room that keeps its shape and only moves with its frame is said to change its
place. Tick every room that is right, then publish. Its rules use the new shape or place from then on, and you do
not have to change them. If you do not agree, choose **Cancel**: nothing is published.

A room used in rules cannot disappear from the plan. If it did, its rules would have nothing left to watch and
would stay silent. So a draft without the room is not published. [Stop using the room](#room-alarms-stop) first,
or copy an earlier version that has it to the draft.

### The local frame has moved {#moved-frame}

Moving the [local frame](../concepts/geofencing.md#local-frames) of a site does not move its buildings. The console
asks about it only when you publish a change to a room used in rules, or choose **Use in rules** for another room,
because rules compare the room with real positions on the map and so need to know where the building stands now.

- **Take the new place** if the frame was corrected and the building stands where the frame is now. The whole draft
  moves with it: every floor, room and device keeps its place inside the building. Nothing
  changes for others until you publish. If you were publishing, the console first shows the rooms again. If you
  wanted to use a room in rules, publish the plan, then choose **Use in rules** once more.
- **Cancel** if the frame is wrong. Correct the frame first, then try again. The console asks once more,
  because the frame has changed again.

### Stop using a room {#room-alarms-stop}

First take the geofence out of every rule and publish the profiles, or disable those rules and publish. Then
choose **Stop using** in the list and confirm. While a published rule still uses the geofence, this is refused.
The message does not name the rule, so look for the ID of the geofence in your rules.

The room stays on the plan. Its geofence is gone for good: if you use the room in rules again, it gets a new ID.

You can also stop using a room when your operator has switched this function off. The list then shows only the
rooms that are still in use. If the drawing cannot be changed either, you find it under **Devices**.

## Equipment {#equipment}

A published plan can also have pumps, fans, valves and tanks, and the pipes between them. Each can be linked
to one metric of a device, and shows what the last reading of that metric means:

- a pump or a fan is running or stopped, and a valve is open or closed;
- a tank shows how full it is, if the plan has the readings for empty and full;
- a pipe shows whether something flows and in which direction;
- a reading in a major or critical range marks any of them as faulty, and an active alarm of the linked device adds
  the same mark as on a device.

You see them in the flat plan, the stacked view and the 3D view, and in the list beside the drawing. Choose
one there or on the drawing to see its reading and a link to its device. If its state is not known, it is
grey and the text says why: no device is linked, the linked device was deleted, there is no number to read,
or the last reading is too old. A new device with the ID of a deleted one is not linked by itself.

**What you need.** `device:read` shows the equipment and pipes in the list, with their room. Where
they stand, and so everything on the drawing, needs `location:installed:read` or `location:read`. The state
needs `state:read`, and alarms need `alarm:read`. [Members limited to some customers](#customers) and the
[dashboard widget](#dashboard) do not get equipment.

**Drawing it.** The **Equipment** tab of the editor places equipment, joins it with pipes and links it to
devices. Plans with equipment have their own switch for that, separate from the one for several floors and
off by default. While it is off, a plan with equipment cannot be saved or published; one that is live
already stays visible. To see or change such a draft you also need `location:installed:read` or
`location:read`.

<GuideShot id="buildings-equipment" alt="The Equipment tab of the building editor. Buttons place a new pump, fan, valve, tank or pipe. The plan shows a buffer tank, a circulation pump, a supply valve and an extract fan in the plant room, with two pipes that carry arrows for their direction, and a list on the right names each piece and pipe." />

## A building on a dashboard {#dashboard}

The **Building** widget (in Preview too) shows a building on a [dashboard](./dashboards.md):

1. Open the dashboard, choose **Edit**, then **Add widget**, and choose **Building** in the group **Location**.
2. Under **Building** in its settings, choose the building. If the list cannot be read, you can type the
   building's ID.
3. Save and publish the dashboard. Members limited to some customers see it only when it is also
   [shared with them](./dashboards.md#sharing-with-customers).

The dashboard stores the title you give the widget and the building's ID, nothing else of the building. Its
name, rooms and devices are read for each person who opens the dashboard, with that person's rights. So two
people can see different rooms on the same dashboard. An exported dashboard keeps the ID. In another tenant,
choose the building again.

**What it shows.** Each room is drawn by itself, from above, with its devices, and beside or below the
drawings there is a list of rooms and devices. The marks are those of the [building page](#view), and
readings have no units. A building with several floors has a button per floor. For everyone, also for those
who see the whole building, a room is called after its area, or *Room 1*, *Room 2* and so on without one, and
floors are numbered from 1. The widget has no floor picture and no stacked or 3D view, and you cannot change
the building in it.

**Which moment it shows.** The current state. It cannot show the past: with a
[custom range](./viewing-dashboards-in-dash.md#custom-range) it does not show the readings of that time, and says
so. **Pause** and a custom range both hold the readings and alarms that the widget shows at that moment, until you
return to the live dashboard. Rooms and the places of the devices are not read again either in that time. The rule for
more than 200 devices is the same as on the building page.

**Rights.** The viewer needs `device:read`, `state:read` for readings, `alarm:read` for alarms, and
`location:installed:read` or `location:read` for the marks on the drawing. If one of the last three is missing,
the widget says what is not shown. Without `device:read` it says that you cannot see buildings.

If the widget shows no building, it says why:

| Text | What it means |
|---|---|
| Choose a building in the widget's settings. | No building is chosen yet. |
| This building is not available. | The building is gone, is not published, or has no room this person may see. |
| Buildings are not switched on for this installation. | See [Switching it on](#enable). |
| This server is still being upgraded. | The building appears when the upgrade is finished. |
| The building could not be read. | The read failed. The widget tries again every minute. |

A member limited to some customers gets *This building is not available* also when buildings are switched off.
The widget does not tell them which reason it is.

**Where it is not shown.** The preview with synthetic data and the playback of a recording show a short text
instead of the building. A dashboard with this widget gets no
[public link](./dashboards.md#public-dashboard-share-links), also when the widget is only in a detail view that
can be opened from the dashboard.

## What a member limited to some customers sees {#customers}

A member who is [limited to customers or groups of devices](./members-roles-and-customer-users.md#customer-users)
has no **Buildings** entry in the sidebar. Send them the address of the building, which ends in
`/buildings/` and the building's ID, or share a [dashboard that shows it](#dashboard). They can look, but not
change anything.

They see:

- **Rooms** of the live plan that are linked to an area to which at least one device they can see is
  assigned now.
- **Devices** in those rooms, but only their own, with the readings and alarms that their role lets them
  read.
- **The name of the building**, and the names of those areas. Keep confidential details out of both.

They do not see:

- the floor picture, the names of rooms and floors, or how many other rooms and floors there are. A room is
  called after its area, and floors are numbered from 1 among those they can see;
- where the rooms are in the building. Each room is drawn by itself;
- the stacked and 3D views.

With `location:installed:read` they can compare the positions of their own devices, and so work out how far
apart two of their rooms are.

If they can see no room at all, the page says that the building is not available. Check these three things:
the plan is published, the room is linked to an area, and one of their devices is assigned to that area.

## Who may do what {#permissions}

| To do this | You need |
|---|---|
| See buildings, rooms and which room a device is in | `device:read`. A member limited to some customers sees only [their part](#customers). |
| See the floor picture and where devices and equipment stand | `location:installed:read` or `location:read` as well |
| See readings and alarms | `state:read` for readings, `alarm:read` for alarms |
| Create and draw buildings, save drafts, copy a version to the draft, and delete a building that was never published | `device:read` and `device:write`, for the whole tenant |
| Publish, place devices, and open or change a draft with equipment | the same, and `location:installed:read` or `location:read` |
| Use a room in alarm rules, stop using it, and publish a plan that changes such a room | `device:read`, `device:write` and `location:read`, for the whole tenant, and a second factor used in the last five minutes |

Without the right to read positions you still see which room each device is in, but neither the picture
nor the marks on the drawing. In the editor you can then enter corners as numbers and save, but not publish.

Only a person who is signed in can change a building. Service accounts cannot.

## Limits {#limits}

| What | Limit |
|---|---|
| Buildings in a tenant | 10,000 |
| Floors in a building | 60 |
| Rooms in a building, all floors together | 2,000 |
| Corners of a room | 3 to 64 |
| Rooms used in alarm rules | Each counts as a geofence, see [boundary rules](../concepts/geofencing.md#what-a-boundary-may-be) |
| Devices in a building, with those that need a place | 2,000 |
| Equipment in a building | 200, and 100 pipes with 1,000 straight pieces in all |
| Height of a floor | 0.1 to 10,000 metres |
| IFC file | 25 MB, 200 storeys, 10,000 rooms |
| Picture file | PNG or JPEG, 20 MB, 20 million pixels, longest side 16,384 pixels |
| Stored pictures of all buildings of a tenant | 256 MiB |
| Size of the drawing, without its pictures | 1 MiB |
| Versions kept of a building | 1,000; after that the oldest is removed |

Pictures are stored as PNG, so a photo can take more space than its file. A picture counts as long as the
draft or a kept version uses it. Replacing it in the draft does not free its space while a published
version still shows it. If a building is deleted while building plans are switched off, its picture files can
stay in storage until plans are on again and the next building is deleted or an upload finds the space full.

## Switching it on {#enable}

This part is for operators. Building plans have four switches, all off by default:

| Setting | What it does |
|---|---|
| `buildingsPreview.enabled` | Serves building plans with one floor, and their pictures. Buildings check the device-management pods before accepting writes. |
| `buildingsPreview.v2Writes` | Also allows plans with several floors to be saved and published. It needs `buildingsPreview.enabled`. |
| `buildingsPreview.v3Writes` | Also allows plans with equipment to be saved and published. It needs `buildingsPreview.v2Writes`. |
| `buildingsPreview.roomFences` | Also allows [rooms to be used in alarm rules](#room-alarms). It needs `buildingsPreview.v3Writes`, also for plans without equipment, and `zones3dPreview.enabled`; without them, the upgrade is refused. |

Importing [rooms from an IFC file](#ifc) has no switch of its own: it is there when building plans are on, and other storeys
can be taken when `buildingsPreview.v2Writes` is on.

Before you start:

- **Finish the release upgrade first.** Every pod must run a release that has building plans. Do not
  switch them on in the same upgrade that brings this release.
- **Have an object store.** The floor pictures are kept in the
  [instance object store](../deployment/bootstrap.md#object-store). Without one, no picture can be stored,
  and a plan without a picture cannot be published. A store on a `ReadWriteOnce` volume needs all pods
  that use it on one node, and device-management becomes one of them.
- **Check pod permissions.** Buildings give device-management permission to list pods in the instance namespace. Writes require all device-management pods to run the same image with buildings enabled. The [snapshot bulk changes](../guides/bulk-changes.md) Preview has its own switch, `fleetSnapshotScalePreview.enabled`.

Then:

1. Add the settings to your values file, beside what is already in it, and apply it with
   `dcctl upgrade <provider> <instance> --values tuning.yaml`. The file replaces the one you gave before.

   ```yaml title="tuning.yaml"
   buildingsPreview:
     enabled: true
   ```

2. Wait until all device-management pods are replaced. After about half a minute more, plans can be changed.
3. For several floors, set `buildingsPreview.v2Writes: true` in another upgrade of its own. Do this only
   when every pod, and every `dcctl` you use to restore a backup, has a release that knows plans with
   several floors.
4. For equipment, set `buildingsPreview.v3Writes: true` in a later upgrade, with the same care.
5. For rooms in alarm rules, first set `zones3dPreview.enabled: true` in an upgrade of its own. When that is
   done, set `buildingsPreview.roomFences: true` in another one. Before each, every pod, and above all every
   device-management and event-processing pod, must run a release that has this function.

During every later upgrade, plans can be viewed but not changed until all device-management pods run the
same image again. The console then says that the server is still being upgraded.

Switching off deletes nothing. Without `buildingsPreview.v2Writes`, plans with several floors can still be
viewed and devices placed on them, but the drawing cannot be changed. Without `buildingsPreview.roomFences`,
rooms already used in rules keep raising alarms. You can stop using them, but not add others, and a plan that
changes such a room cannot be published. Switch it off before, or together with, `buildingsPreview.v3Writes` or
`zones3dPreview.enabled`. Without `buildingsPreview.enabled`, no plan is shown until you
switch it on again. Rooms already used in rules keep raising alarms then too. To end that, take the geofence out of
the rule and publish the profile.

Before you switch `buildingsPreview.enabled` off, delete the buildings that were never published and that
you do not want to keep. While building plans are on, deleting a building also removes its pictures. A building that
stays keeps its local frame and its linked areas in use. To clean up later, switch building plans on again, delete
those buildings, and switch the plans off.

A backup of the database does not contain the pictures. Back up the
[object store](../deployment/disaster-recovery.md#object-store-backup) too. For how a values file works,
see [Tuning an instance](../deployment/tuning-an-instance.md).

## Related

- [Local frames](../concepts/geofencing.md#local-frames)
- [Dashboards](./dashboards.md)
- [Devices](./devices.md)
- [Detection rules](./detection-rules.md)
- [Geofences](./geofences.md)
- [Assets, customers and areas](./assets-customers-areas.md)
- [Members, roles and customer users](./members-roles-and-customer-users.md)
