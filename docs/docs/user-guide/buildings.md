---
title: Buildings
sidebar_position: 10.5
---

# Buildings

**Buildings** shows a floor of a building as a drawing, with your devices where they stand, what they
last sent and their active alarms. You draw the rooms over a picture of the floor, for example a
scanned plan. A floor is shown from above, or the whole building [in 3D](#stacked). A building can have [several floors](#floors) once an
operator has allowed it. This page is a Preview: it may change in a minor release.

Open **Organization → Areas → Buildings** in the sidebar. If the page says that buildings are not
switched on, see [Switching it on](#enable).

## Look at a building {#view}

The list shows every building and which version of its plan is live. Open one to see:

- **The drawing.** Every device has a mark, with its first reading beside it where there is room. A
  square with "!" is a critical or major alarm, a round "!" is a less severe one, and a dashed "?" is a
  device without a reading.
- **The list of rooms and devices.** It says the same as text. Choose a room to see only its devices, or
  a device to see all its readings and alarms.
- **The floor buttons.** A building with several floors has one button per floor, from the lowest to the
  highest. A mark on a button says that devices on that floor have an alarm. The list always covers all
  floors, with the active alarms first. Choose a device or an alarm in it to go to its floor.

Readings and alarms are read again every minute. On a floor with more than 200 devices, choose a room
to see readings.

## Look at it in 3D {#stacked}

The buttons above the drawing change the view. Your choice of floor, room and device stays.

- **Flat plan** shows one floor from above, over its picture.
- **Stacked floors** shows all floors at once, pulled apart. Alarms on every floor have a marker.
- **3D with walls** shows the floors at their real height, without those above the chosen one. The walls
  follow the outlines of the rooms; doors and windows are not shown.

Drag to turn the building, and click a floor, a room or a device to choose it. The keys are listed below
the picture. If a building has more alarms than the view has markers for, a line below the picture says
how many are missing; the list always has all of them. If your browser cannot show 3D, the flat plan stays.

## Create a building {#create}

1. Make sure there is a [local frame](../concepts/geofencing.md#local-frames) for the site. It says
   where the building stands on the map and which way is ahead.
2. Choose **New building**, enter a name and an ID, and choose the local frame. The ID cannot be
   changed later.
3. The editor opens. What you draw goes into a draft. It is not on the live plan until you publish it.

A building can be deleted only while it was never published.

## Picture and scale {#picture}

Under **Picture and scale**, choose a PNG or JPEG of the floor, up to 20 MB and 20 million pixels.
Only the picture itself is stored. The place where a photo was taken and other details in the file
are left out.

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

A room can be linked to one of your [areas](./assets-customers-areas.md) with the field **Area**. Customers
see a room only through its area, so a room without one stays hidden from them. The link does not put the
room's devices into the area. If the area is deleted or changes its ID, choose another one or remove the link.

## Several floors {#floors}

If the instance allows several floors, **Picture and scale** has the buttons **Add floor above** and
**Add floor below**. A building can have up to 60 floors. If the buttons are missing, see
[Switching it on](#enable).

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

## Save and publish {#publish}

**Save** stores the draft. **Publish** makes it a new version that everyone who can see the building
gets at once.

- **Someone else saved in the meantime.** Nothing is overwritten. Your drawing stays, and you choose:
  **Keep my drawing**, so that your next save replaces their changes, or **Load their plan**.
- **Leaving with unsaved changes.** The console asks first. Unsaved changes are only in this browser
  tab. They are gone when you close it, reload the page or sign out.
- **Going back.** Under **Versions**, **Copy to draft** puts an earlier version into the draft. The
  live plan changes only when you publish it.
- **A device whose room is gone.** If a new version removes a room, or changes it so that a device
  stands outside it, the device stays with the building but is no longer on the drawing. It is listed
  under **Needs a place** until someone places it again.

## Place devices {#devices}

Under **Devices** you put devices on the live plan. Choose a device, click where it stands inside a
room, enter its height above the floor, and choose **Place here**. **Move here** and **Take off the
plan** change it later. Unlike the drawing, each of these changes is live at once. A device that has no
installed position of its own also gets this one.

## Who may do what {#permissions}

| To do this | You need |
|---|---|
| See buildings, rooms and which room a device is in | `device:read` for all devices of the tenant. Members limited to some customers do not see buildings. |
| See the floor picture and where devices stand | `location:installed:read` or `location:read` as well |
| See readings and alarms | `state:read` for readings, `alarm:read` for alarms |
| Create and draw buildings, and save drafts | `device:write` as well |
| Publish, and place devices | `device:write`, and `location:installed:read` or `location:read` |

Without the right to read positions you still see which room each device is in, but neither the picture
nor the marks on the drawing. In the editor you can then enter corners as numbers and save, but not publish.

## Switching it on {#enable}

Buildings are off by default. An operator sets `buildingsPreview.enabled` and
`fleetSnapshotScalePreview.enabled` in an upgrade of its own, after every pod runs a release that has
them. For several floors, the operator also sets `buildingsPreview.v2Writes`, in a later upgrade of its
own. The floor pictures go into the instance object store. See
[Tuning an instance](../deployment/tuning-an-instance.md).

## Related

- [Local frames](../concepts/geofencing.md#local-frames)
- [Devices](./devices.md)
- [Assets, customers and areas](./assets-customers-areas.md)
