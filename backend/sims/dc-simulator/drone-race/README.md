<!--
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
-->

# Drone race

Eight drones fly three laps around twelve gates at 10 Hz. The flight model uses
smooth altitude changes, distinct seeded speeds and lanes, and banks derived
from lateral acceleration. This is a simulator fixture. The platform gains no
3D area, containment, or crossing feature.

Create a simulator handshake using `dcctl sim create drone-race --manifest drone-race`
with the instance's connection options. Use the handshake path printed by
`dcctl`, a new output directory and an explicit RFC 3339 epoch within the
instance's telemetry retention window.

```sh
dc-simulator --handshake /path/to/drone-race.json --race-start 2026-12-19T17:00:00Z --race-output ./heat-01
```

Use a fresh epoch for a new live run because the device path can deduplicate
uploads with the same device, event type and occurred time. Reuse the seed,
epoch and switches to reproduce the files. Allow about a minute for telemetry
after provisioning. The process exits after the last finish. Each active drone
publishes a Location fix and a Measurement event through the normal authenticated
HTTP device ingress. The Location includes ellipsoid elevation, 3D speed and
compass heading in addition to the explicit fix time. Measurements carry battery,
motor temperature and signal. Eight active drones produce 160 events per second
before duplicate uploads, including 240 individual measurement readings per second.

Pass any combination of these comma-separated values to `--scenario-defect`.

| Switch | Effect |
| --- | --- |
| `missed-gate` | Drone 1 flies over G04 on lap 2. |
| `reversed-gate` | Drone 2 passes G08 backwards on lap 2 and bypasses its opening on either side of that pass. |
| `jitter` | Seeded coordinate error and up to 30 ms of jitter on the shared Location and Measurement timestamp for all drones. |
| `duplicates` | Drone 4 periodically sends the same Location payload twice, including its fix time. |
| `dropout` | Drone 5 stops uploading both event types for 1.2 seconds around G11 on lap 2. |

The [course JSON](../sim/drone_race_course.json) defines the WGS84 ellipsoid
origin and local east, north, up axes in metres. Each box has a centre and half
sizes along its normal, horizontal side and vertical axes. `normalDegrees` is
measured counterclockwise from east toward north. G01 is start and finish.
G05, G09 and G01 end sectors 1, 2 and 3.

- `telemetry.ndjson` has one row per acknowledged fix and its measurements.
  Each row carries WGS84 and local coordinates, bank in degrees, and
  `locationUploads` so the same fix can be replayed once or as a duplicate.
  The bank is positive toward the left of travel. Acknowledgement means ingress
  accepted the upload for processing.
- `truth.json` is written after telemetry finishes. It contains each drone's
  start, three laps and an entry for every expected gate. A miss has an empty
  `passes` array. Passes carry a direction and the gate centre-plane time,
  rounded to the nearest nanosecond, for an opposite-face traversal. Sector
  and lap durations are elapsed nanoseconds. A reversed or missed gate marks
  its sector and lap invalid while retaining the timing at the split and finish.
  The reference solves the flight against the gate geometry in continuous time
  alongside the device run. Reporting jitter, duplicates and dropouts leave
  the reference times intact.

The Sitepulse board recording format also accepts an optional `locations.elev`
column in format version 2. Older version 2 recordings play with unknown height,
and version 1 recordings remain readable.
