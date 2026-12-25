# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
The Towerpulse campus on paper: building footprints, the 24 zones, where the rooftop units, chillers,
furniture and paths go. Pure Python (no Blender), so the model scripts, the checks, the preview and
the committed `campus_layout.json` all read one source.

Frame: Unity metres, X east, Y up, Z north. Every building is authored with its origin on the ground at
the centre of its footprint and is placed unrotated, so a point local to a building is the world point
minus the building's position.

Zone naming. The scenario's zone ids are `tower-f4-east` and `annex-f1-laba`; the node that carries a
zone's tint volume is named from them by `node_name`:

    tower-f4-east  ->  Zone_F4-East          (in tower.glb)
    annex-f1-laba  ->  Zone_F1-LabA          (in annex.glb)

Floor, then the wing or lab, each capitalised. A zone id is the same string with the building first, so
Unity looks a node up as `node_name(id)` in the building named by the id's first segment.
"""
import json
import math
import random

FLOOR_H = 3.8           # floor to floor, m
SLAB_T = 0.30           # floor slab thickness, m
ZONE_INSET = 0.04       # a zone volume sits this far inside its room, so neighbours never share a face
ZONE_Y0, ZONE_Y1 = 0.03, 3.45     # zone volume bottom and top above the floor level

HOT_ZONE = "tower-f4-east"

WINGS = ("north", "east", "south", "west")


def cap(s):
    return s[:1].upper() + s[1:]


def node_name(zone_id):
    """Zone id -> the tint-volume node's name."""
    parts = zone_id.split("-")
    if len(parts) != 3:
        raise ValueError("not a zone id: " + zone_id)
    return "Zone_" + parts[1].upper() + "-" + (cap(parts[2][:-1]) + parts[2][-1].upper() if parts[2].startswith("lab") else cap(parts[2]))


# ---- building footprints -------------------------------------------------------------------------
TOWER = dict(name="tower", floors=5, hx=9.5, hz=9.5, pos=(17.0, 0.0, 2.0),
             core=dict(x0=-2.5, x1=2.5, z0=-2.5, z1=2.5, kind="interior"),
             entrance=dict(side="west", at=0.0, width=4.5))
ANNEX = dict(name="annex", floors=2, hx=9.0, hz=5.0, pos=(-17.0, 0.0, 0.0),
             core=dict(x0=-1.75, x1=1.75, z0=5.16, z1=8.16, kind="exterior"),
             entrance=dict(side="east", at=0.0, width=3.6))
BUILDINGS = {"tower": TOWER, "annex": ANNEX}


def roof_y(b):
    return b["floors"] * FLOOR_H


def floor_y(floor):
    """Finished floor level of floor n (1-based), m above the ground."""
    return (floor - 1) * FLOOR_H


def _tower_wing_rect(wing):
    """The four wings pinwheel round the 5 m core: each is 12 m x 7 m."""
    h, c = TOWER["hx"], TOWER["core"]["x1"]
    return {
        "north": (-h, c, c, h),
        "east": (c, h, -c, h),
        "south": (-c, h, -h, -c),
        "west": (-h, -c, -h, c),
    }[wing]


def zones():
    """Every zone: id, node, anchor node, building, floor, rectangle (building-local), capacity."""
    out = []
    for floor in range(1, TOWER["floors"] + 1):
        for wing in WINGS:
            x0, x1, z0, z1 = _tower_wing_rect(wing)
            zid = "tower-f%d-%s" % (floor, wing)
            out.append(_zone(zid, "tower", floor, x0, x1, z0, z1, 6 if zid == HOT_ZONE else 8))
    for floor in range(1, ANNEX["floors"] + 1):
        for lab, (x0, x1) in (("a", (0.0, ANNEX["hx"])), ("b", (-ANNEX["hx"], 0.0))):
            zid = "annex-f%d-lab%s" % (floor, lab)
            out.append(_zone(zid, "annex", floor, x0, x1, -ANNEX["hz"], ANNEX["hz"], 6))
    return out


def _zone(zid, building, floor, x0, x1, z0, z1, capacity):
    n = node_name(zid)
    return dict(id=zid, node=n, anchor="Anchor_" + n[len("Zone_"):], building=building, floor=floor,
                x0=x0, x1=x1, z0=z0, z1=z1, cx=(x0 + x1) / 2, cz=(z0 + z1) / 2,
                w=x1 - x0, d=z1 - z0, capacity=capacity)


def volume_rect(z):
    """The tint volume's rectangle: the room less the inset (and the facade skin on outer walls)."""
    i = ZONE_INSET
    return (z["x0"] + i, z["x1"] - i, z["z0"] + i, z["z1"] - i)


# ---- furniture -----------------------------------------------------------------------------------
def _rot(yaw_deg, x, z):
    """Unity yaw about +Y (positive turns +Z toward +X) applied to an offset."""
    a = math.radians(yaw_deg)
    return (x * math.cos(a) + z * math.sin(a), -x * math.sin(a) + z * math.cos(a))


def zone_furniture(z):
    """Desks, chairs and the rest, in building-local coordinates. Returns (items, seats): items are dicts prop/x/z/yaw; seats are
    the chairs, in order. Three office arrangements take turns round the tower so no floor repeats its neighbour; the annex has
    laboratory benches; the hot zone is a meeting room."""
    items, seats = [], []
    cx, cz = z["cx"], z["cz"]
    long_x = z["w"] >= z["d"]
    L, D = (z["w"], z["d"]) if long_x else (z["d"], z["w"])      # along and across the long axis
    rot = 0.0 if long_x else 90.0                                # the whole arrangement turns with the room
    rng = random.Random(z["id"])

    def put(prop, u, v, yaw, bucket=items):
        dx, dz = _rot(rot, u, v)
        item = dict(prop=prop, x=round(cx + dx, 3), z=round(cz + dz, 3), yaw=round((yaw + rot) % 360, 1))
        bucket.append(item)

    def seat(u, v, yaw):
        put("chair", u, v, yaw + rng.uniform(-14, 14), seats)

    if z["id"] == HOT_ZONE:
        put("meeting_table", 0.0, 0.0, 0)
        for k, u in enumerate((-1.05, 0.0, 1.05)):
            put("chair", u, -0.98, 0, seats)           # one side, facing the table
            put("chair", u, 0.98, 180, seats)          # the other
        put("wall_screen", -4.6, 0.0, 90)
        put("credenza", 0.6, -3.05, 0)
        put("plant", 5.2, -2.6, 0)
        put("plant", 5.3, 2.5, 140)
        put("sofa", 5.0, 0.0, 270)
        items.extend(seats)
        return items, seats
    n = z["capacity"] // 2                                       # desks per row
    if z["building"] == "annex":
        us = [(k - (n - 1) / 2) * 2.9 for k in range(n)]
        for u in us:
            put("lab_bench", u, -0.45, 0)              # two rows back to back
            put("lab_bench", u, 0.45, 180)
            seat(u, -1.2, 0)
            seat(u, 1.2, 180)
        for u in (-3.6, -1.8, 1.8):
            put("fume_cupboard", u, D / 2 - 0.75, 180)
        put("shelf", 2.4, -D / 2 + 0.7, 0)
        put("shelf", -2.4, -D / 2 + 0.7, 0)
        put("round_table", 4.0, 3.2, 0)
        items.extend(seats)
        return items, seats
    style = (z["floor"] + WINGS.index(z["id"].split("-")[2]) * 2) % 3

    def desk(u, v, yaw):
        put(rng.choice(("desk", "desk", "desk_b")), u, v, yaw)
        back = 0.70 if yaw == 180 else -0.70
        seat(u, v + back, yaw)

    if style == 0:                                               # along both long walls, a table and plants down the middle
        for k in range(n):
            u = (k - (n - 1) / 2) * 2.6
            desk(u, -D / 2 + 1.15, 180)
            desk(u, D / 2 - 1.15, 0)
        put("round_table", 1.4, 0.0, 0)
        put("plant", -5.3, 0.4, rng.uniform(0, 360))
        put("shelf", -2.0, 0.0, 90)
    elif style == 1:                                             # one long island, desks face to face, storage on the walls
        for k in range(n):
            u = -1.0 + (k - (n - 1) / 2) * 1.68
            desk(u, -0.42, 0)
            desk(u, 0.42, 180)
        put("sofa", 4.7, 0.0, 270)
        put("shelf", 0.2, D / 2 - 0.75, 180)
        put("shelf", -2.6, -D / 2 + 0.75, 0)
        put("plant", 5.2, -2.3, rng.uniform(0, 360))
    else:                                                        # two islands of four, a gap to walk through
        for u0 in (-3.4, 2.2):
            for du in (-0.84, 0.84):
                desk(u0 + du, -1.0, 0)
                desk(u0 + du, -0.16, 180)
        put("credenza", -0.4, D / 2 - 0.75, 180)
        put("plant", 4.9, 2.2, rng.uniform(0, 360))
        put("plant", -5.2, 2.3, rng.uniform(0, 360))
        put("round_table", 3.6, 2.0, 0)
    items.extend(seats)
    return items, seats


# ---- campus --------------------------------------------------------------------------------------
# Rooftop units and chillers, by device id. Positions are building-local for rooftop units (y is the
# roof level) and world for chillers. yaw is degrees about +Y.
AHUS = [
    dict(id="ahu-tower-low", building="tower", x=-5.5, z=6.0, yaw=0, serves="floors 1-3"),
    dict(id="ahu-tower-high", building="tower", x=5.5, z=-6.0, yaw=0, serves="floors 4-5"),
    dict(id="ahu-annex", building="annex", x=-3.5, z=-1.0, yaw=0, serves="annex"),
]
CHILLERS = [
    dict(id="chiller-tower", x=31.0, z=4.0, yaw=90),
    dict(id="chiller-annex", x=-17.0, z=-10.0, yaw=0),
]

# Ground: rectangles (x0, x1, z0, z1, material key, top y). The lawn is the lowest; kerbs stand
# 0.12 m proud of it.
LAWN = (-62.0, 66.0, -42.0, 46.0)
LAWN_TOP = -0.15
PAVE_TOP = -0.03
ROAD_TOP = -0.13
PLAZA = (-7.2, 6.8, -12.0, 12.0)
PATHS = [
    (-1.4, 1.4, -42.0, -12.0),          # the spine out to the street
    (-1.4, 1.4, 12.0, 20.0),            # north link
    (6.8, 7.5, 0.4, 3.6),               # tower entrance step across the gap to the facade
    (-8.0, -7.2, -1.8, 1.8),            # annex entrance
    (7.5, 29.0, 15.5, 17.5),            # service path behind the tower
    (28.8, 33.2, -2.5, 17.5),           # to the tower chiller
    (-23.0, -11.0, -13.0, -11.5),       # beside the annex chiller
    (-17.9, -16.1, -11.5, -5.2),        # annex chiller to the annex
]
ROADS = [
    (-90.0, 100.0, -51.0, -44.0),       # the street
    (43.0, 49.0, -44.0, -8.0),          # the drive in from it
    (37.0, 55.0, -8.0, 27.0),           # the car park
]
KERBS = [
    (-90.0, 43.0, -44.0, -43.8), (49.0, 100.0, -44.0, -43.8), (-90.0, 100.0, -51.2, -51.0),
    (42.8, 43.0, -43.8, -8.2), (49.0, 49.2, -43.8, -8.2),
    (36.8, 43.0, -8.2, -8.0), (49.0, 55.2, -8.2, -8.0), (36.8, 37.0, -8.0, 27.0), (55.0, 55.2, -8.0, 27.0), (36.8, 55.2, 27.0, 27.2),
]
FOOTWAYS = [(-90.0, 43.0, -43.8, -41.6), (49.0, 100.0, -43.8, -41.6)]
PATHS = PATHS + FOOTWAYS
GRAVEL = [
    (6.9, 27.1, -8.2, 12.2), (-26.7, -7.4, -5.7, 5.7),              # a margin round each building
    (-21.0, -13.0, -12.2, -7.9),                                    # and under the annex chiller
]
HEDGES = [
    (-26.2, -20.5, -7.4, -6.6), (-13.5, -8.6, -7.4, -6.6),          # either side of the annex chiller's path
    (3.2, 41.5, -41.0, -40.0), (-40.0, -3.2, -41.0, -40.0),         # along the street
    (34.6, 35.6, -6.0, 26.0),                                       # screening the car park
]
BAY_W, BAY_D = 2.6, 5.0


def markings():
    """Road paint: a dashed centre line, a crossing at the spine, bay lines."""
    out = [(x, x + 2.0, -47.56, -47.44) for x in range(-88, 98, 5) if abs(x + 1) > 5]
    out += [(-2.2 + 0.9 * k, -1.75 + 0.9 * k, -50.4, -44.6) for k in range(6)]
    for k in range(14):
        z = -8.0 + 0.3 + k * BAY_W
        out += [(37.1, 37.1 + BAY_D, z - 0.05, z + 0.05), (55.0 - 0.1 - BAY_D, 54.9, z - 0.05, z + 0.05)]
    return out


# Trees stand clear of the storyboard's cameras: the campus wide from the south-east, the push-in on the tower's south-east corner,
# and the approach to the annex chiller from the south-east.
TREES = [(-9.5, 17.0), (-14.0, 22.0), (-22.0, 17.0), (-30.5, 11.0), (-32.0, -5.0), (-29.0, -18.0), (-24.0, -26.0), (-35.0, 2.0),
         (-36.5, -11.0), (-20.0, -33.0), (-5.0, -34.0), (5.5, -34.5), (13.0, -31.0), (21.0, -34.0), (30.0, -30.0), (37.5, -36.0),
         (22.0, 27.0), (8.0, 25.0), (-3.0, 24.5), (31.0, 24.0), (15.0, 32.0), (0.0, 36.0), (-12.0, 34.0), (-26.0, 30.0), (28.0, 36.0),
         (58.5, -4.0), (59.0, 6.0), (58.0, 16.0), (59.5, 26.0), (46.0, 32.0), (38.0, 34.0), (54.0, 34.0), (-42.0, 18.0), (-44.0, -12.0),
         (-40.0, -30.0), (-50.0, 34.0), (56.0, -24.0), (62.0, -34.0), (-52.0, 6.0), (-54.0, -26.0)]
PLANTERS = [(-5.2, 9.5), (4.8, 9.5), (-5.2, -9.5), (4.8, -9.5)]
BOLLARDS = [(-3.0, y) for y in (-9.0, -4.5, 0.0, 4.5, 9.0)] + [(3.0, y) for y in (-9.0, -4.5, 0.0, 4.5, 9.0)]


# The town round it: masses for the haze, none of them in front of a storyboard camera. model, x, z, yaw, scale (x, y, z).
NEIGHBOURS = [
    ("block_c", -84, 86, 0, (1.0, 1.0, 1.0)), ("block_b", -42, 98, 0, (1.0, 0.75, 1.0)), ("block_a", -4, 132, 0, (1.0, 1.0, 1.0)),
    ("block_c", 58, 146, 0, (1.0, 1.25, 1.0)), ("block_b", 92, 92, 0, (1.0, 0.75, 1.0)), ("block_a", 122, 46, 90, (1.0, 0.75, 1.0)),
    ("block_c", 118, -8, 90, (1.0, 0.75, 1.0)), ("block_a", -108, 34, 90, (1.0, 1.0, 1.0)), ("block_c", -106, -20, 90, (1.0, 1.0, 1.0)),
    ("block_b", -150, 72, 0, (1.0, 1.25, 1.0)), ("block_a", -70, 160, 0, (1.0, 1.75, 1.0)), ("block_b", -14, 176, 0, (1.0, 1.5, 1.0)),
    ("block_c", 34, 170, 0, (0.75, 2.5, 1.0)), ("block_a", 98, 168, 90, (1.0, 1.75, 1.0)), ("block_b", 164, 104, 0, (1.0, 1.25, 1.0)),
    ("block_b", -158, -6, 90, (1.0, 1.0, 1.0)), ("block_c", 176, 30, 90, (1.0, 1.5, 1.0)), ("block_a", -140, -62, 0, (1.0, 0.75, 1.0)),
]


def scenery():
    """Everything that stands on the ground and tells no story: trees, shrubs, cars, lamp posts, people outside, the neighbours."""
    r = random.Random(20)
    out = []

    def put(model, x, y, z, yaw=0.0, scale=(1, 1, 1)):
        out.append(dict(model=model, position=[round(x, 3), round(y, 3), round(z, 3)], yaw=round(yaw % 360, 1), scale=[round(s, 3) for s in scale]))

    for i, (x, z) in enumerate(TREES):
        s = r.uniform(0.85, 1.18)
        put(("tree_a", "tree_b", "tree_a", "tree_c")[i % 4], x, LAWN_TOP, z, r.uniform(0, 360), (s, s * r.uniform(0.92, 1.1), s))
    for k in range(34):                                             # a belt along the north and the sides, closing the campus off
        x = -60 + 4.0 * k
        put(("tree_a", "tree_c", "tree_b")[k % 3], x + r.uniform(-1.2, 1.2), LAWN_TOP, 47 + r.uniform(-2, 5), r.uniform(0, 360), (1.1, r.uniform(1.0, 1.3), 1.1))
    for k in range(30):                                             # and a thinner one farther out, at the feet of the town
        put(("tree_c", "tree_a")[k % 2], -120 + 9.0 * k + r.uniform(-3, 3), -0.3, 74 + r.uniform(-8, 14), r.uniform(0, 360), (1.5, r.uniform(1.1, 1.5), 1.5))
    for k in range(20):
        z = -36 + 4.2 * k
        put(("tree_c", "tree_a")[k % 2], -62 + r.uniform(-3, 2), LAWN_TOP, z, r.uniform(0, 360), (1.1, r.uniform(1.0, 1.25), 1.1))
        put(("tree_a", "tree_c")[k % 2], 69 + r.uniform(-2, 3), LAWN_TOP, z, r.uniform(0, 360), (1.1, r.uniform(1.0, 1.25), 1.1))
    for x, z in PLANTERS:
        put("tree_b", x, 0.46, z, r.uniform(0, 360), (0.55, 0.55, 0.55))
    for x, z in ((-25.6, -8.6), (-23.6, -9.0), (-9.6, -8.4), (-10.8, -9.0), (28.4, -9.2), (6.0, -14.0), (8.4, -10.6), (13.0, -10.2), (22.4, -10.0), (-27.8, 3.0), (-28.2, 0.4)):
        s = r.uniform(0.8, 1.25)
        put("shrub", x, LAWN_TOP, z, r.uniform(0, 360), (s, s, s))
    for side, x, yaw in (("w", 37.1 + BAY_D / 2, 90), ("e", 54.9 - BAY_D / 2, 270)):
        for k in range(13):
            if r.random() < 0.66:
                put("car", x + r.uniform(-0.25, 0.25), ROAD_TOP, -8.0 + 0.3 + (k + 0.5) * BAY_W, yaw + (180 if r.random() < 0.3 else 0) + r.uniform(-1.5, 1.5))
    for x in (-58, -31, 17, 24, 66):
        put("car", x, ROAD_TOP, -45.2, 90 + r.uniform(-1, 1))
    for x, z, yaw in ((-30, -42.6, 180), (-12, -42.6, 180), (12, -42.6, 180), (32, -42.6, 180), (60, -42.6, 180), (46, 28.4, 180), (36.0, 9.0, 90), (56.2, 9.0, 270)):
        put("street_lamp", x, PAVE_TOP, z, yaw)
    for m, x, z, yaw in (("person_standing_a", -2.0, -7.6, 120), ("person_standing_d", -1.0, -8.2, 300), ("person_standing_c", 5.3, 3.1, 80),
                         ("person_walking_a", 0.7, -33.0, 5), ("person_walking_a", -0.6, 16.0, 185), ("person_standing_b", -6.0, 4.4, 200), ("person_standing_a", -5.2, 3.7, 20)):
        put(m, x, PAVE_TOP + 0.005, z, yaw)
    for m, x, z, yaw, s in NEIGHBOURS:
        put(m, x, -0.4, z, yaw, s)
    return out


def campus_layout():
    zs = zones()
    for z in zs:
        z["furniture"], z["seats"] = zone_furniture(z)
    return dict(
        note="Generated by ArtSource/layout.py; do not edit. Unity metres, X east, Y up, Z north.",
        floorHeight=FLOOR_H,
        buildings=[dict(id=b["name"], model=b["name"], position=list(b["pos"]), floors=b["floors"],
                        roofY=roof_y(b), halfX=b["hx"], halfZ=b["hz"]) for b in BUILDINGS.values()],
        zones=[dict(id=z["id"], node=z["node"], anchor=z["anchor"], building=z["building"], floor=z["floor"],
                    floorY=floor_y(z["floor"]), capacity=z["capacity"], centre=[z["cx"], z["cz"]],
                    furniture=z["furniture"], seats=z["seats"]) for z in zs],
        rooftopUnits=[dict(id=a["id"], model="ahu", building=a["building"], mount="Mount_" + a["id"],
                           position=[a["x"] + BUILDINGS[a["building"]]["pos"][0],
                                     roof_y(BUILDINGS[a["building"]]),
                                     a["z"] + BUILDINGS[a["building"]]["pos"][2]],
                           yaw=a["yaw"], fanNode="Fan") for a in AHUS],
        chillers=[dict(id=c["id"], model="chiller", position=[c["x"], 0.0, c["z"]], yaw=c["yaw"],
                       fanNodes=["Fan_1", "Fan_2", "Fan_3", "Fan_4"], lampNode="StatusLamp") for c in CHILLERS],
        ground=dict(model="campus_ground", position=[0, 0, 0]),
        scenery=scenery(),
    )


if __name__ == "__main__":
    import sys
    path = sys.argv[1] if len(sys.argv) > 1 else None
    text = json.dumps(campus_layout(), indent=1) + "\n"
    if path:
        with open(path, "w", encoding="utf8", newline="\n") as f:
            f.write(text)
    else:
        sys.stdout.write(text)
