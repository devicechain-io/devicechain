---
title: Geofencing
---

import GuideShot from '@site/src/components/GuideShot';

# Geofencing

A **geofence** is a named boundary on the Earth's surface. Devices report where they are, and detection rules ask whether a reported position is inside a fence. Both halves move over time — *where the device was* and *what the fence was* — so an honest answer depends on comparing the right version of each.

:::note Status
Available: geofence authoring in the console (draw, edit, delete) or over GraphQL, `POLYGON_2D` boundaries with holes, spherical containment in detection rules, and a frozen archive of every fence set with a browsable history. Preview: [fences with a height range](#height-range) (`POLYGON_2_5D`), [boxes in a local frame](#boxes) (`BOX_3D`), [prisms and corridors](#zones) (`PRISM_3D`, `CORRIDOR_3D`) and [gate crossings](#gate-crossings), which an operator turns on. Planned: `VOXEL_3D`, a reserved name that is rejected on write today.
:::

## Drawing a fence {#drawing-a-fence}

In the console, geofences live under **Organization → Areas → Geofences**. Click the map to place a corner, click the first corner to close the shape, and save. On an existing fence, you can:

- drag a corner to move it,
- Alt-click a corner to remove it, or
- click the small handle on an edge to add a corner there.

A fence carries a **token** — the identifier rules use to name it — plus an optional name and description. The token is fixed once created: the console shows it read-only when editing, and the API refuses an update that would change it. You can change the name at any time, and changing it breaks nothing.

The token is fixed because a rule names a fence by its token, inside rule text the platform cannot rewrite for you. A rename would leave every `geo.inFence("old-token")` naming nothing. If you need a different token:

1. Create the new fence.
2. Repoint the rules that name the old one.
3. Delete the old fence.

That order makes you deal with the rules rather than discover them later.

### The map behind your fence {#no-default-basemap}

The editor draws on the tenant's **basemap**. A new instance ships with one already configured, so tiles appear without any setup.

A tenant admin changes the tile source once, for everyone, under **Settings → Map**. The fields in this editor are a personal override on top of that, remembered in your browser only, for trying a provider before committing it tenant-wide. See [Basemaps](./basemaps.md) for how the tiers resolve, why the tile URL and its attribution move together, which provider ships by default, and how to protect a provider API key.

If no tier has a tile source — an operator set the instance default to `{}` and the tenant set nothing — the editor falls back to a bundled world map. It shows public-domain continents and country borders, compiled into the console, and nothing at street zoom. Drawing still works, and the coordinates you place are exact either way, because it uses the same projection a tiled map uses.

## Boundary rules {#what-a-boundary-may-be}

Boundaries are stored as GeoJSON, with positions in `[longitude, latitude]` order and rings closed explicitly (the first position repeated as the last). The console handles this for you; an integration authoring over GraphQL supplies the document directly.

Three limits apply, and each bounds a different cost:

| Limit | Default | What it bounds |
| --- | --- | --- |
| Positions in one fence | 512 | What compiling that fence, and holding it compiled, costs |
| Fences per tenant | 100 | How large the announcement of a fence-set change is |
| Positions across your whole fence set | 51,200 | How much of the shared detection engine's geometry your fences occupy |

The position count includes each ring's closing position. The whole-set total counts **distinct** shapes: two fences drawn identically cost one shape, not two.

These are **defaults**, not fixed platform limits. Each is part of your plan, and an operator can raise or lower any of them for your tenant. The defaults are consistent with each other — 100 fences of 512 positions is exactly 51,200 — so a tenant that has never had them changed can reach all three.

The limits are checked when a fence is saved, because a rule's authoring cost gate cannot see a number that lives on a fence rather than in a rule. The fence count does not affect how long a single containment test takes: a rule names one fence, and the engine reaches that fence directly.

### Saving when you are over a limit {#saving-when-you-are-over-a-limit}

:::note Editing a fence when you are over a limit
If your tenant is already over a limit, you keep every fence you have. You can edit an existing fence if the change does not increase a count that is already over its limit. Creating a fence always requires a free slot.
:::

Your tenant can be over a limit because a plan changed, or because the fences predate the limit. In that state:

- The limits allow name and description edits. Edit room fences through the building that manages them.
- Before **deleting** a fence used as an area boundary, unlink it from the area. Delete room fences through their building.
- Making a fence *smaller* almost always works. The exception: because the whole-set total counts distinct shapes, making one of several identically-drawn fences different separates it from the others and can raise your total even though that fence got smaller. The refusal says so when it happens.
- Deleting the last copy of a shape lowers the position count. If you are over the limit, you may be unable to recreate it. To change a token, **create the new fence first** if you have a free slot. At or above the fence limit, check both limits before deleting a fence to free a slot.

### Rings must bound an area {#rings-must-bound-an-area}

A boundary must **bound an area**. A ring whose edges cross — a bow-tie — has no well-defined interior, so a containment question about it has no honest answer. Such rings are refused when you save, by the same check the detection engine applies when it compiles a fence set's geometry.

This matters more than it sounds. Before the check ran at authoring time, such a fence saved cleanly, sat in the registry looking healthy, and failed only later, when a rule finally named it.

:::tip The console warns before the server refuses
While you draw, the console flags a self-crossing shape immediately. Its check is a flat approximation of the server's spherical one, so the two can disagree on very large fences or ones spanning the antimeridian. That is why the console only *warns*; the server's answer decides.
:::

## Fences with a height range (Preview) {#height-range}

A fence can carry a lowest and a highest height, so a rule can tell a drone inside a permitted layer of air from one above it. In the console, select **Limit by height** and enter both heights. Over GraphQL, the document's kind is `POLYGON_2_5D` and it carries an `altitude`:

```json
{
  "kind": "POLYGON_2_5D",
  "geometry": { "type": "Polygon", "coordinates": [[[8.54, 47.37], [8.55, 47.37], [8.55, 47.38], [8.54, 47.37]]] },
  "altitude": { "minMeters": 400, "maxMeters": 520 }
}
```

- Heights are **metres above the WGS84 ellipsoid**, the height a satellite receiver reports. They are not heights above the ground or above sea level, which can differ from it by tens of metres.
- Both ends are inside the fence. The lowest must be below the highest, and both must be within 100,000 m of zero.
- A rule uses the same test, `geo.inFence("token")`, and the history shows the heights each version had.
- Maps draw the footprint and name the range beside the fence.

**A position without a height cannot be checked.** If the device is outside the footprint, the answer is "outside" whatever its height. If it is over the footprint and the event carries no elevation, the platform does not guess: the sample is skipped and counted as an evaluation error, and also counted in `devicechain_eventprocessing_detect_fence_missing_height_total`. The authoring preview names missing heights as the reason. To fix it, have the device send `elevation` with its position.

### Turning it on {#height-range-turn-on}

Saving such a fence is off until an operator allows it. First upgrade the instance and let every pod reach v2.1 or later, because an earlier detection engine skips these fences. Then add this setting to the instance's [values overlay](../deployment/tuning-an-instance.md) and pass the whole overlay with `--values`, in an upgrade of its own. The file you pass replaces the recorded one, so a setting you leave out of it is lost:

```yaml title="tuning.yaml"
areas3dPreview:
  enabled: true
```

The `geoFenceKinds` query lists the kinds an instance accepts, and the console shows the control only when the kind is there. Turning the setting off again refuses new height ranges; stored ones stay in force, and can be renamed or deleted.

## Boxes in a local frame (Preview) {#boxes}

Some places are easier to describe in metres than in degrees: a gate on a race course, a loading bay, a layer of racks. A **local frame** gives a site its own coordinates, and a **box** is a geofence placed in them.

### Local frames {#local-frames}

A local frame is an origin (latitude, longitude and height above the WGS84 ellipsoid) and a heading. The y axis points along the heading, the x axis to its right, and z is the height in metres above the frame's origin. With heading 0, x is east and y is north. All three are in metres. Create one in the console under **Organization → Areas → Local frames**, or with `createLocalFrame`.

Every change to the origin or the heading adds a **revision**, and the newest 200 revisions stay readable. A box keeps the revision it was saved with, so moving or deleting a frame never moves a fence that is in force. Deleting a frame deletes its revisions too, and is not refused because a box was drawn in it. You cannot delete a frame while a building uses it. To move a box to the frame's current placement, change one of its numbers in the console, or send its document again over GraphQL.

<GuideShot id="local-frame-revisions" alt="The Revisions tab of the local frame Loading dock. A table lists two placements, newest first, each with when it was saved, its latitude, longitude, height above the ellipsoid and the heading of the y axis. Revision 2 changed the heading from 0 to 12 degrees." />

### Drawing a box {#box-fence}

On a new geofence, choose **Box in a local frame**, pick the frame, and enter the centre, the heading and the size. The outline appears on the map as you type.

<GuideShot id="geofences-new-box" alt="The New geofence drawer with Box in a local frame selected. The local frame is Loading dock. Fields hold the centre x, y and z in metres, the heading, and the depth, width and height of the box. A map below shows the outline of the box on the ground." />

Over GraphQL, the kind is `BOX_3D`:

```json
{
  "kind": "BOX_3D",
  "box": {
    "frame": { "token": "race-course" },
    "center": { "x": 40, "y": 0, "z": 3 },
    "headingDegrees": 90,
    "size": { "depth": 1.4, "width": 9, "height": 6 }
  }
}
```

- **Depth** is measured along the box's heading, **width** across it, and **height** upwards. The heading turns clockwise from the frame's y axis.
- The centre is the middle of the box, so the gate above reaches from the height of the frame's origin to 6 m above it.
- Each side is between 0.1 m and 10,000 m. The centre can be up to 10,000 m from the origin horizontally and up to 10,000 m above or below it.
- The platform adds the frame's placement and the outline to the stored document. Anything you send for those is replaced.

Rules use the same `geo.inFence("token")`. A box needs a height for every position near its outline, exactly as a [height range](#height-range) does, and the [same setting](#height-range-turn-on) allows saving one.

### Prisms and corridors {#zones}

A **prism** is an outline of 3 to 64 corners between two heights. A **corridor** is everything within a radius of a line through 2 to 64 waypoints, and each waypoint has its own height. Both are placed in metres of a local frame and keep the revision they were saved with, as a box does.

**They are for alarms only.** A detection rule can use one to raise an alarm, and for nothing else. A rule that also sends a command, or acts in any other way, cannot name one.

On a new geofence, choose **Prism in a local frame** or **Corridor in a local frame**. Draw the points on the plan or type them, then select **Review and confirm**. The console shows the zone as the server would store it. A person has to confirm every save, a new name included, with a second factor used in the last five minutes. An agent or a service account cannot.

Over GraphQL, the kinds are `PRISM_3D` and `CORRIDOR_3D`:

```json
{
  "kind": "CORRIDOR_3D",
  "zone": {
    "frame": { "token": "loading-dock", "revision": 4 },
    "points": [[-30, -12, 2], [-8, -10, 6.5], [14, 4, 11]],
    "radius": 2.5
  }
}
```

A prism has `points` of two numbers, with `minZ` and `maxZ` in place of the radius. Ask `reviewZone` first: it returns the document as it would be stored and the values that the write expects in `zoneConfirmation`. If the zone, its frame or the set of fences changes in between, the write is refused and you review again.

Saving one is off until an operator sets `zones3dPreview.enabled: true` in the instance's [values overlay](../deployment/tuning-an-instance.md), in an upgrade of its own after every pod runs the new release. Pass the whole overlay with `dcctl upgrade --values`: the file you pass replaces the recorded one, so a setting you leave out of it is lost. Turned off again, stored zones stay in force and can be deleted, but not edited.

While the 3D zones preview is on, you can open **Heat map (Preview)** on a geofence if you have tenant-wide `location:read` access. It shows how long up to eight devices spent in each square of the frame.

<GuideShot id="geofences-heat-map" alt="The Heat map (Preview) tab of the geofence Loading yard. A form holds the local frame, three forklifts, the time from and to, the area, the heights and the square side. Below, a grid colored by the time spent in each square, the time counted and left out, a legend, and a table of the squares with the longest time first." />

## Spherical containment {#the-maths-is-spherical}

Containment is computed on a sphere, not on a flat map, and that is not a refinement. Treating longitude and latitude as `x` and `y` gives wrong answers in two places real fences sit:

- **Across the antimeridian.** A fence spanning 179°E to 179°W is 2° wide. Read as flat coordinates, it becomes a 358°-wide band covering most of the world — answering "inside" for a device in the Atlantic and "outside" for one standing in the fence.
- **At high latitudes.** The shortest path between two points at the same latitude bows toward the pole, so a "rectangle" drawn as four corners is not bounded by lines of constant latitude. On a box covering 10°W–10°E and 80°–81°N, a point at 80.05°N is *outside* the real fence at the centre and *inside* at the edges. Flat maths says both are inside.

### Where the edge counts {#where-the-edge-counts}

Three edge cases are each decided one way and applied uniformly:

- **The boundary is inside.** A position exactly on a fence's edge is contained. Left to the underlying geometry library, the boundary would be split between adjacent regions, so two fences sharing an edge would each claim part of it and neither would claim the rest. An explicit on-edge test avoids that, with a tolerance of about 6 mm on the ground.
- **A hole's edge is inside too**, by the same rule. A position strictly inside a hole is outside the fence; a position on the hole's ring is inside the fence. Two adjacent fences, or a fence and its own hole, never disagree about a point they share.
- **Ring direction does not matter.** Clockwise and counter-clockwise spellings of the same ring give the same answer. The winding is normalised rather than trusted, so an integration authoring GeoJSON over the API does not have to get it right. The one shape this cannot rescue is a "fence" so large it wraps most of the globe, where "the smaller region" is ambiguous. The position limit and the requirement to bound an area put that well outside anything a real fence looks like.

## Fence-set versions and history {#fences-change}

A change to the fence **set** — a fence created, a boundary edited, a fence deleted — **freezes the whole fence set into a new version**. Each version stores the geometry of every fence as it stood at that moment, so the shapes survive later edits and deletions.

Renaming a fence, or editing its description or metadata, does not create a version. A name changes how no event is judged, so a new version would freeze exactly the shapes the previous one already holds. That is why your version count can stay the same after a save that plainly changed something.

Every location event is stamped with the fence-set version in force when it arrived. That stamp makes replaying a rule over past events meaningful: last week's events are judged against last week's fences. Without it, a preview would answer from today's shapes and be quietly fictional — confident, plausible, and about a world that never existed.

The **History** tab on a geofence shows the boundary as it was at any version, with the current shape drawn behind it for comparison. It gives one of three answers:

| What you see | What it means |
| --- | --- |
| The boundary | The shape stored under this token at that version. |
| "Not in the set at version *N*" | The fence did not exist then — created later, or deleted and its token reused. Not the same as existing with no shape. |
| "Shape this viewer cannot draw" | It was in the set and was enforced; only the console cannot render it. |

Deleting a fence is permanent and frees its token for reuse. So an entry in an old version tells you the shape stored under a token at that time — not necessarily that it belonged to the fence you are looking at now.

## Using a fence in a rule {#using-a-fence-in-a-rule}

Detection rules reach a fence by token:

```text
geo.inFence("yard-perimeter")
```

The predicate answers for the position on the event being evaluated, against the fence set that event was stamped with.

A rule naming a fence that cannot be compiled, because its ring does not bound an area, still compiles and publishes. The fence stays in the set carrying its error. At evaluation, every sample against it is skipped and counted as an evaluation error rather than answered arbitrarily — the same outcome as an unknown fence token, described [below](#unknown-fence).

### A fence test and a measurement test cannot share a condition {#fences-and-measurements}

A condition that calls `geo.inFence(...)` **and** reads a measurement is refused when you publish it:

```text
geo.inFence("yard") && m["temp"] > 80    ← refused
```

This is not a style rule: no event could ever satisfy it. A location event reports a position and carries no measurements; a measurement event carries readings and reports no position. A condition needing both is fed nothing, forever, and would sit in your rule list reporting healthy while never firing. Publish is the only point where both halves are visible together; at evaluation, each is just a sample that did not qualify.

Express it as two rules instead — one on the fence, one on the measurement. Or, if the value you are testing changes rarely, put it on the device as an **attribute**, which a location event does carry.

### Unknown or missing fences {#unknown-fence}

`geo.inFence("typo")` can compile and publish with an unknown token. Publication rejects enabled rules that name a retired room fence. Rules that reference prisms or corridors can only raise alarms. When the token is missing at evaluation, the call cannot answer, and the platform will not invent an answer. The sample is **skipped and counted as an evaluation error**, never answered "outside". Answering "outside" would be worse than useless: for a rule holding a condition over time, it would look like the device leaving the fence.

Four situations produce this, and only the first is a mistake:

| Situation | What you see |
| --- | --- |
| The token is misspelled, or the fence was deleted | Evaluation errors on every location event, from the moment the rule goes live |
| Previewing a rule over events from **before the fence was drawn** | Errors for the whole stretch before it existed — the fence genuinely was not in the set then |
| A rule authored against a fence that exists in a *later* version than the events being replayed | The same, and for the same reason |
| A tenant's very first fence rule, in the seconds after it is published | Transient; the engine loads the fence set as the rule arrives |

Evaluation errors appear in two places only:

- per rule, on the authoring preview, as its evaluation-error count;
- in aggregate, on the detection engine's `devicechain_eventprocessing_detect_fanout_eval_errors_total` metric, which the `DetectFanoutEvalErrors` alert watches when the Helm chart's metrics alerts are enabled.

The rule-health view does not show them, and a rule producing errors on every sample still reads `ACTIVE` there. Nothing points at the geofence as the cause. If a fence rule is producing errors and nothing else, check the token first.

### Fence sets in memory {#fence-set-retention}

The live engine holds the **four most recent fence-set versions** per tenant: the current one plus three superseded. That is sized for events still in flight, which are seconds to minutes old. Reaching the bound takes **four changes to the fence set while an event is between the ingest path and the engine**. An event stamped with an evicted version reports the same counted evaluation error as an unknown fence.

Nothing is lost from history when that happens. Every version's snapshot is stored durably, and the preview and replay paths read from there rather than from the live cache. Only live evaluation is bounded, and it recovers on its own: the next events carry the current version.

The engine also re-reads each tenant's current fence set from stored history every few minutes. Normally that changes nothing, because a fence edit is announced to the engine as it happens. It matters in one uncommon case: saving a fence never fails because the announcement could not be sent, so if the announcement is lost, the engine would otherwise keep evaluating against the older version until it next restarted. The periodic re-read closes that gap, so **a fence edit takes effect within a few minutes at the outside, even if its announcement never arrives** — no restart, and no need to re-save the fence.

For how detection rules are authored and evaluated, see [event processing](./event-processing.md). For the location data itself, see [connecting a device](../guides/connecting-a-device.md).

## Reading a device's path (Preview) {#device-path}

`devicePath` on event-management returns where one device was over a span of time, oldest first. Give it a local frame and each position is also returned in metres of that frame:

```graphql
query Path {
  devicePath(
    deviceToken: "drone-1"
    startTime: "2027-05-01T14:00:00Z"
    endTime: "2027-05-01T14:05:00Z"
    frame: { latitude: 35.25, longitude: -115.75, elevationMeters: 800, yawDegrees: 0 }
    pageSize: 1000
  ) {
    points { location { occurredTime } x y z }
    hasMore
    endCursor
  }
}
```

Copy the frame's numbers from the local frame or one of its revisions. `z` is null when the device reported no elevation. To read the next page, pass `endCursor` as `after`. The query requires `location:read`.

## Gate crossings (Preview) {#gate-crossings}

`geo.inFence` says whether a position is inside a fence. A drone at racing speed can report one position before a gate and the next one after it, and never one inside. A **gate crossing** rule looks at the path between two positions, so it finds that passage, the time of it and its direction.

The gate is a [box](#boxes) in force. Its heading is the forward direction. In the console, create a detection rule of type **Gate crossing**, or write the definition over GraphQL:

```json
{ "name": "Lap", "type": "crossing", "gate": "start", "direction": "forward", "gap": "300ms" }
```

- **direction** is `forward`, `reverse` or `any`. Left out, it means any.
- **gap** is the longest time between two positions that are still joined, at most 10 seconds. Three times the device's reporting interval is a good start, and 300 ms is used when you leave it out. Two positions further apart are not joined, so a passage while the device was silent is not guessed and not recorded.
- Both positions need an `elevation`, and both must be judged against the same placement of the gate. A position without one, or one that arrives while the gate is missing or is not a box, ends the path: the positions before and after it are not joined. A path that goes beside, over or under the opening is not a passage.

The rule's actions run once for each passage. An alarm it raises is lowered again at the device's next position, because a passage is a moment and not a state. Publishing such a rule needs the [same setting](#height-range-turn-on) as saving a box. Turning the setting off also stops the published crossing rules, and turning it on again starts them.

Publishing a new version of the profile drops the results that are still waiting for late positions, as it does for every rule type: a passage in the last few seconds before you publish may not be recorded.

### Lap times {#lap-times}

Every passage a published rule finds is recorded once, however many rules watch the gate, and kept for 90 days. The gate's **Crossings** tab in the console lists them, newest first, with the time since the same device last passed the same way: on a start gate, the lap time. `gateCrossings` on event-processing returns the same list and requires `location:read`:

```graphql
query Laps {
  gateCrossings(
    gateToken: "start"
    startTime: "2027-05-01T14:00:00Z"
    endTime: "2027-05-01T14:05:00Z"
    pageSize: 100
  ) {
    crossings { deviceToken crossedAt direction speed }
    hasMore
    endCursor
  }
}
```

- The time is worked out from the two positions around the gate, as if the device flew straight and at constant speed between them. **It is for demonstration, not certified timing.** In our race simulator, with ten positions a second at about 34 m/s, every passage was within a millisecond of the simulator's own. A real receiver adds its position error on top.
- A passage appears a few seconds after it happened, usually within 15. The engine waits first for positions that arrive late, so the answer is final: a restart of the engine, or positions sent twice or out of order within that wait, give the same passages at the same times.

## Permissions {#permissions}

Reading geofences and their history requires `device:read`, and deleting one requires `device:write` — the same authorities that govern the rest of the device registry.

**Creating or changing a fence additionally requires `location:read`.** Drawing a fence is not only a write: it asks a question about where devices are. Someone who could create fences with `device:write` alone could place a small one, watch whether any rule reacts, move it, and read a fleet's positions out of the answers — without ever holding the authority to see a coordinate. Deleting stays on `device:write`, because removing a fence asks nothing.
