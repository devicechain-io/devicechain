---
title: Buildings
sidebar_position: 10.5
---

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

## Create a building {#create}

1. Make sure there is a [local frame](../concepts/geofencing.md#local-frames) for the site. It says
   where the building stands on the map and which way is ahead.
2. Choose **New building**, enter a name and an ID, and choose the local frame. None of the three can be
   changed later. The building keeps the local frame as it was at this moment, so moving
   the frame later does not move the building.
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
| Devices in a building, with those that need a place | 2,000 |
| Equipment in a building | 200, and 100 pipes with 1,000 straight pieces in all |
| Height of a floor | 0.1 to 10,000 metres |
| Picture file | PNG or JPEG, 20 MB, 20 million pixels, longest side 16,384 pixels |
| Stored pictures of all buildings of a tenant | 256 MiB |
| Size of the drawing, without its pictures | 1 MiB |
| Versions kept of a building | 1,000; after that the oldest is removed |

Pictures are stored as PNG, so a photo can take more space than its file. A picture counts as long as the
draft or a kept version uses it. Replacing it in the draft does not free its space while a published
version still shows it.

## Switching it on {#enable}

This part is for operators. Building plans have three switches, all off by default:

| Setting | What it does |
|---|---|
| `buildingsPreview.enabled` | Serves building plans with one floor, and their pictures. It needs `fleetSnapshotScalePreview.enabled` as well; without it, the upgrade is refused. |
| `buildingsPreview.v2Writes` | Also allows plans with several floors to be saved and published. It needs `buildingsPreview.enabled`. |
| `buildingsPreview.v3Writes` | Also allows plans with equipment to be saved and published. It needs `buildingsPreview.v2Writes`. |

Before you start:

- **Finish the release upgrade first.** Every pod must run a release that has building plans. Do not
  switch them on in the same upgrade that brings this release.
- **Have an object store.** The floor pictures are kept in the
  [instance object store](../deployment/bootstrap.md#object-store). Without one, no picture can be stored,
  and a plan without a picture cannot be published. A store on a `ReadWriteOnce` volume needs all pods
  that use it on one node, and device-management becomes one of them.
- **Know what the switch for bulk changes does.** `fleetSnapshotScalePreview.enabled` also opens a preview of
  [bulk changes](../guides/bulk-changes.md). Buildings need it because it checks that all device-management
  pods run the same image.

Then:

1. Add the settings to your values file, beside what is already in it, and apply it with
   `dcctl upgrade <provider> <instance> --values tuning.yaml`. The file replaces the one you gave before.

   ```yaml title="tuning.yaml"
   fleetSnapshotScalePreview:
     enabled: true
   buildingsPreview:
     enabled: true
   ```

2. Wait until all device-management pods are replaced. After about half a minute more, plans can be changed.
3. For several floors, set `buildingsPreview.v2Writes: true` in another upgrade of its own. Do this only
   when every pod, and every `dcctl` you use to restore a backup, has a release that knows plans with
   several floors.

During every later upgrade, plans can be viewed but not changed until all device-management pods run the
same image again. The console then says that the server is still being upgraded.

Switching off deletes nothing. Without `buildingsPreview.v2Writes`, plans with several floors can still be
viewed and devices placed on them, but the drawing cannot be changed. Without `buildingsPreview.enabled`,
no plan is shown until you switch it on again.

A backup of the database does not contain the pictures. Back up the
[object store](../deployment/disaster-recovery.md#object-store-backup) too. For how a values file works,
see [Tuning an instance](../deployment/tuning-an-instance.md).

## Related

- [Local frames](../concepts/geofencing.md#local-frames)
- [Dashboards](./dashboards.md)
- [Devices](./devices.md)
- [Assets, customers and areas](./assets-customers-areas.md)
- [Members, roles and customer users](./members-roles-and-customer-users.md)
