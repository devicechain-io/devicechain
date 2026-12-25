# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
The two buildings: tower.glb (5 floors, 4 zones a floor round a lift-and-stair core) and annex.glb
(2 floors, 2 labs a floor, a stair tower on its north face).

Origin: on the ground at the centre of the footprint; the building is placed unrotated at its
`layout.BUILDINGS[..]["pos"]`. Floor level of floor n is y = (n - 1) * 3.8 (floor to floor 3.8 m).

NODE TREE (the names are the contract with Unity; see ArtSource/README.md)

  Root
    Floor_F<n>                 pivot at the floor level, footprint centre        n = 1..floors
      Slab_F<n>                the floor slab (its top face is the floor)
      Zone_F<n>-<Wing|LabX>    the zone's room volume: an alpha-blended box, one material (M_ZoneTint)
                               that Unity tints per zone. Pivot at the room's floor centre.
      Anchor_F<n>-<Wing|LabX>  empty 2.6 m above the room's floor centre, for a card or a label
    Roof                       pivot at the roof level: slab, membrane, parapet
      Mount_<device id>        empty where a rooftop unit stands (an `ahu` instance goes here)
    Facade_North/East/South/West   the curtain wall, one node a side. THE CUTAWAY: disable the
                               GameObjects of the sides that face the camera and the interiors show.
    Core, CoreLifts, CoreStairs    (the annex has Core only: its stair tower is outside the footprint)
    Ceiling_F<n>               tiles and light panels over the rooms (the meeting room has none: its duct shows)
    Partitions_F<n>            the walls between a tower floor's wings: glazed on 2 and 4, low storage elsewhere
    Services                   the meeting room's exposed supply duct, its control box and four diffusers
      Supply_1..4              empty at each diffuser's mouth, where the air comes out
    Entrance                   canopy, posts and door frame; does not belong to a facade, so it stays
                               when the facade it stands on is cut away

Zone volumes sit 0.04 m inside their room and 0.03..3.45 m above the floor, so neighbours never
share a face and the slab edges stay visible. Furniture and people are not in these files: the
campus layout (campus_layout.json) lists where they go.
"""
import math

import towerpulse_kit as K
import layout as L

H = L.FLOOR_H
T = L.SLAB_T
SIDES = ("North", "East", "South", "West")


def side_box(b, side, u0, u1, y0, y1, t0, t1):
    """A box on a facade plane: u runs along the wall, t outward from the slab edge."""
    hx, hz = b["hx"], b["hz"]
    if side == "North":
        return (u0, y0, hz + t0), (u1, y1, hz + t1)
    if side == "South":
        return (u0, y0, -hz - t1), (u1, y1, -hz - t0)
    if side == "East":
        return (hx + t0, y0, u0), (hx + t1, y1, u1)
    return (-hx - t1, y0, u0), (-hx - t0, y1, u1)


def _piece():
    return K.Piece(bevel=0.0)


def facade(b, side):
    """Curtain wall for one side: spandrel band over every slab edge, one glass pane a floor, and
    a mullion at every bay line the full height."""
    p = _piece()
    fl = b["floors"]
    brick = b["name"] == "annex"                 # the annex is brick with punched bays, the tower a curtain wall with bronze fins
    band = "brick" if brick else "spandrel"
    length = 2 * (b["hx"] if side in ("North", "South") else b["hz"])
    ext = 0.16 if side in ("North", "South") else 0.0      # north and south wrap the corners
    lo, hi = -length / 2 - ext, length / 2 + ext
    roof = L.roof_y(b)
    p.box(*side_box(b, side, lo, hi, -0.15, 0.45, 0.0, 0.10), "concrete_d")        # ground plinth
    for f in range(1, fl + 1):
        F = L.floor_y(f)
        g0 = 0.45 if f == 1 else F + 0.6
        p.box(*side_box(b, side, -length / 2, length / 2, g0, F + H - T, 0.03, 0.07), "glass")
        if f > 1:
            p.box(*side_box(b, side, lo, hi, F - T - (0.45 if brick else 0), F + 0.6, 0.0, 0.10), band)
    p.box(*side_box(b, side, lo, hi, roof - T - (0.45 if brick else 0), roof, 0.0, 0.10), band)       # roof-slab edge
    n = max(1, round(length / 1.9))
    bay = length / n
    if brick:
        for k in range(0, n + 1, 2):
            u = -length / 2 + k * bay
            p.box(*side_box(b, side, max(lo, u - 0.32), min(hi, u + 0.32), 0.45, roof, 0.0, 0.11), "brick", 0.0)
    with p.detail():
        for k in range(n + 1):
            u = -length / 2 + k * bay
            p.box(*side_box(b, side, u - 0.045, u + 0.045, 0.0, roof, 0.0, 0.13), "frame", 0.0)
            if not brick:
                p.box(*side_box(b, side, u - 0.03, u + 0.03, L.FLOOR_H - T, roof, 0.13, 0.42), "bronze", 0.0)
        for f in range(1, fl + 1):                                                          # a transom at head height
            y = L.floor_y(f) + 2.55
            p.box(*side_box(b, side, -length / 2, length / 2, y - 0.03, y + 0.03, 0.0, 0.10), "frame", 0.0)
    name = "Facade_" + side
    centre = {"North": (0, 0, b["hz"]), "South": (0, 0, -b["hz"]), "East": (b["hx"], 0, 0), "West": (-b["hx"], 0, 0)}[side]
    K.node(name, "Root", centre)
    K.attach(name, p)


def slab(b, f):
    F = L.floor_y(f)
    p = _piece()
    depth = 0.6 if f == 1 else T
    p.box((-b["hx"], F - depth, -b["hz"]), (b["hx"], F, b["hz"]), "concrete")
    p.box((-b["hx"] + 0.02, F, -b["hz"] + 0.02), (b["hx"] - 0.02, F + 0.02, b["hz"] - 0.02), "vinyl" if b["name"] == "annex" else "carpet")   # floor finish
    for z in L.zones():
        if z["building"] == b["name"] and z["floor"] == f and z["id"] == L.HOT_ZONE:
            p.box((z["x0"] + 0.1, F + 0.02, z["z0"] + 0.1), (z["x1"] - 0.1, F + 0.026, z["z1"] - 0.1), "floor_wood")
    # a metal edge trim all round: the line of the floor where the facade is cut away
    lo, hi = (F - 0.42 if f > 1 else F - 0.20), F + 0.05
    for side in SIDES:
        ln = b["hx"] if side in ("North", "South") else b["hz"]
        e = 0.05 if side in ("North", "South") else 0.0
        p.box(*side_box(b, side, -ln - e, ln + e, lo, hi, 0.0, 0.05), "fascia")
    cols = COLUMNS[b["name"]]
    for x, zz in cols:
        p.cyl((x, F, zz), (x, F + H - T, zz), 0.13, "plaster", 14)
    return p


COLUMNS = {
    "tower": [(sx * 9.1, sz * 9.1) for sx in (-1, 1) for sz in (-1, 1)] + [(sx * 9.1, sz * 3.05) for sx in (-1, 1) for sz in (-1, 1)]
    + [(sx * 3.05, sz * 9.1) for sx in (-1, 1) for sz in (-1, 1)],
    "annex": [(x, sz * 4.6) for x in (-8.6, -3.0, 3.0, 8.6) for sz in (-1, 1)],
}


def ceiling(b, f):
    """Tiles at 3.14 m with lit panels let into them; the meeting room is left open to its duct."""
    F = L.floor_y(f)
    p = _piece()
    for z in L.zones():
        if z["building"] != b["name"] or z["floor"] != f or z["id"] == L.HOT_ZONE:
            continue
        p.box((z["x0"] + 0.02, F + 3.14, z["z0"] + 0.02), (z["x1"] - 0.02, F + 3.18, z["z1"] - 0.02), "ceiling")
        long_x = z["w"] >= z["d"]
        for i in range(4):
            for j in range(2):
                u, v = (i - 1.5) * max(z["w"], z["d"]) / 4, (j - 0.5) * min(z["w"], z["d"]) / 2
                x, zz = (z["cx"] + u, z["cz"] + v) if long_x else (z["cx"] + v, z["cz"] + u)
                hx, hz = (0.75, 0.12) if long_x else (0.12, 0.75)
                p.box((x - hx, F + 3.125, zz - hz), (x + hx, F + 3.14, zz + hz), "panel")
    return p


def _wall_run(p, f, axis, at, a0, a1, glazed):
    """One partition from a0 to a1 along an axis, with a door's width left at the a0 end."""
    F = L.floor_y(f)

    def bx(u0, u1, y0, y1, t, key):
        if axis == "z":
            p.box((at - t, F + y0, u0), (at + t, F + y1, u1), key, 0.0)
        else:
            p.box((u0, F + y0, at - t), (u1, F + y1, at + t), key, 0.0)
    if not glazed:
        bx(a0 + 1.3, a1 - 0.35, 0.02, 1.05, 0.19, "white")
        bx(a0 + 1.28, a1 - 0.33, 1.05, 1.08, 0.21, "wood")
        with p.detail():
            n = int((a1 - a0 - 1.65) / 0.8)
            for k in range(1, n + 1):
                u = a0 + 1.3 + k * (a1 - a0 - 1.65) / (n + 1)
                bx(u - 0.006, u + 0.006, 0.08, 1.0, 0.196, "steel_d")
        return
    bx(a0 + 1.1, a1, 0.02, 0.10, 0.03, "frame")
    bx(a0, a1, 2.62, 2.70, 0.03, "frame")
    bx(a0 + 1.1, a1, 0.10, 2.62, 0.008, "glass_clear")
    with p.detail():
        n = max(2, round((a1 - a0 - 1.1) / 1.5))
        for k in range(n + 1):
            u = a0 + 1.1 + k * (a1 - a0 - 1.1) / n
            bx(u - 0.022, u + 0.022, 0.02, 2.70, 0.028, "frame")


def partitions(f):
    """Between the four wings of a tower floor (they pinwheel, so each wall runs from the core's corner to a facade)."""
    p = _piece()
    h, c, g = L.TOWER["hx"], L.TOWER["core"]["x1"], f in (2, 4)
    _wall_run(p, f, "z", c, c + 0.05, h - 0.1, g)              # north | east
    _wall_run(p, f, "x", -c, c + 0.05, h - 0.1, g)             # east | south
    _wall_run(p, f, "z", -c, -h + 0.1, -c - 0.05, g)           # south | west
    _wall_run(p, f, "x", c, -h + 0.1, -c - 0.05, g)            # west | north
    return p


def services():
    """The meeting room's air: a round duct down the room from the core, a control box on it, four drops with round diffusers."""
    z = next(z for z in L.zones() if z["id"] == L.HOT_ZONE)
    F = L.floor_y(z["floor"])
    y, x = F + 3.18, z["cx"]
    K.node("Services", "Root", (x, y, z["cz"]))
    p = _piece()
    p.box((L.TOWER["core"]["x1"], y - 0.16, -1.9), (x - 0.55, y + 0.16, -1.4), "duct")                  # from the riser
    p.box((x - 0.55, y - 0.24, -2.1), (x + 0.45, y + 0.24, -1.2), "duct", 0.01)                         # the control box
    p.cyl((x, y, -1.2), (x, y, z["z1"] - 1.4), 0.20, "duct", 18)
    p.cyl((x, y, z["z1"] - 1.4), (x, y, z["z1"] - 1.36), 0.23, "steel", 18)
    spots = [(x + (0.95 if i % 2 else -0.95), zz) for i, zz in enumerate((0.6, 2.7, 4.8, 6.9))]
    for i, (sx, zz) in enumerate(spots, 1):
        p.cyl((x, y, zz), (sx, y, zz), 0.10, "duct", 12)
        p.cyl((sx, y + 0.1, zz), (sx, y - 0.22, zz), 0.11, "duct", 12)
        p.cyl((sx, y - 0.28, zz), (sx, y - 0.22, zz), 0.26, "white", 18, r2=0.12)
        K.node("Supply_%d" % i, "Services", (sx, y - 0.30, zz), size=0.2)
    with p.detail():
        p.box((x + 0.45, y - 0.14, -1.95), (x + 0.60, y + 0.14, -1.55), "unit_blue")                      # damper actuator
        p.limb([(x + 0.55, y + 0.1, -1.75), (x + 0.7, y + 0.2, -1.75), (x + 0.75, y + 0.3, -1.4)], [0.012] * 3, "steel_d", 5)
        for zz in (0.0, 1.65, 3.75, 5.85, 7.6):
            p.cyl((x, y, zz - 0.02), (x, y, zz + 0.02), 0.215, "steel", 18)
            for sx in (-0.17, 0.17):
                p.cyl((x + sx, y, zz), (x + sx, F + H - T, zz), 0.006, "steel_d", 5)
        for zz in (2.3, 3.5, 4.7):                                                                       # lamps over the table
            p.cyl((x, y - 0.75, zz), (x, y - 0.2, zz), 0.005, "steel_d", 5)
            p.cyl((x, y - 0.95, zz), (x, y - 0.75, zz), 0.20, "steel_d", 16, r2=0.06)
            p.cyl((x, y - 0.955, zz), (x, y - 0.95, zz), 0.17, "panel", 16)
    K.attach("Services", p)


def zone_volume(z):
    x0, x1, z0, z1 = L.volume_rect(z)
    F = L.floor_y(z["floor"])
    p = _piece()
    p.box((x0, F + L.ZONE_Y0, z0), (x1, F + L.ZONE_Y1, z1), "zone")
    return p


def roof(b, mounts):
    Hh = L.roof_y(b)
    K.node("Roof", "Root", (0, Hh, 0))
    p = _piece()
    hx, hz = b["hx"], b["hz"]
    p.box((-hx, Hh - T, -hz), (hx, Hh, hz), "concrete")
    p.box((-hx + 0.2, Hh, -hz + 0.2), (hx - 0.2, Hh + 0.03, hz - 0.2), "roofing")
    pw, ph = 0.2, 0.9
    p.box((-hx, Hh, hz - pw), (hx, Hh + ph, hz), "concrete_d")
    p.box((-hx, Hh, -hz), (hx, Hh + ph, -hz + pw), "concrete_d")
    p.box((hx - pw, Hh, -hz + pw), (hx, Hh + ph, hz - pw), "concrete_d")
    p.box((-hx, Hh, -hz + pw), (-hx + pw, Hh + ph, hz - pw), "concrete_d")
    for q0, q1 in (((-hx - 0.06, hz - pw - 0.04), (hx + 0.06, hz + 0.06)), ((-hx - 0.06, -hz - 0.06), (hx + 0.06, -hz + pw + 0.04)),
                   ((hx - pw - 0.04, -hz + pw + 0.04), (hx + 0.06, hz - pw - 0.04)), ((-hx - 0.06, -hz + pw + 0.04), (-hx + pw + 0.04, hz - pw - 0.04))):
        p.box((q0[0], Hh + ph, q0[1]), (q1[0], Hh + ph + 0.06, q1[1]), "fascia")                    # coping
    y = Hh + 0.03
    if b["name"] == "tower":
        p.box((-5.5 + 1.2, y + 0.35, 5.6), (-2.6, y + 0.85, 6.4), "duct", 0.0)
        p.box((-3.1, y + 0.35, 2.2), (-2.6, y + 0.85, 5.6), "duct", 0.0)
        p.box((-8.6, y, -8.2), (-5.2, y + 0.32, -5.6), "concrete", 0.0)                              # a rooflight
        p.box((-8.45, y + 0.32, -8.05), (-5.35, y + 0.40, -5.75), "glass", 0.0)
        with p.detail():
            for zz in (-3.4, -3.75):                                                              # pipes on blocks, to the plant
                p.limb([(8.2, y + 0.22, 8.4), (8.2, y + 0.22, zz), (2.6, y + 0.22, zz)], [0.075] * 3, "pipe", 8)
            for zz in (-1.0, 1.5, 4.0, 6.5):
                p.box((7.95, y, zz - 0.08), (8.45, y + 0.14, zz + 0.08), "steel_d", 0.0)
            for x, zz in ((4.5, 5.0), (6.2, 6.6), (3.6, 7.4), (-7.0, -1.0), (-6.0, 1.2)):
                p.cyl((x, y, zz), (x, y + 0.55, zz), 0.11, "steel", 10)
                p.cyl((x, y + 0.55, zz), (x, y + 0.62, zz), 0.19, "steel", 10)
            for k in range(7):                                                                    # walkway slabs
                p.box((-7.9 + 1.1 * k, y, 3.2), (-6.9 + 1.1 * k, y + 0.04, 3.9), "concrete_d", 0.0)
            p.cyl((1.6, Hh + 3.1, 1.6), (1.6, Hh + 6.4, 1.6), 0.03, "steel", 6)                      # mast
            for h in (4.6, 5.3, 6.0):
                p.box((1.25, Hh + h, 1.585), (1.95, Hh + h + 0.03, 1.615), "steel", 0.0)
    else:
        with p.detail():
            for r0 in range(3):                                                                   # solar panels on the free half
                for k in range(4):
                    c = (1.6 + 1.75 * k, y + 0.42, -3.0 + 2.1 * r0)
                    p.obox(c, (1, 0, 0), (0, math.sin(0.35), math.cos(0.35)), 1.68, 1.02, 0.035, "solar")
                    p.obox((c[0], c[1] - 0.02, c[2]), (1, 0, 0), (0, math.sin(0.35), math.cos(0.35)), 1.72, 1.06, 0.03, "steel")
                    p.box((c[0] - 0.6, y, c[2] + 0.25), (c[0] - 0.56, y + 0.52, c[2] + 0.29), "steel_d", 0.0)
                    p.box((c[0] + 0.56, y, c[2] + 0.25), (c[0] + 0.6, y + 0.52, c[2] + 0.29), "steel_d", 0.0)
            for x, zz in ((-7.6, 2.6), (-6.4, 3.4), (-7.4, -3.4)):
                p.cyl((x, y, zz), (x, y + 0.9, zz), 0.16, "duct", 12)
                p.cyl((x, y + 0.9, zz), (x, y + 1.0, zz), 0.26, "steel", 12)
    K.attach("Roof", p)
    for m in mounts:
        K.node("Mount_" + m["id"], "Roof", (m["x"], Hh, m["z"]), size=0.5)


def entrance(b):
    e = b["entrance"]
    side, at, w = e["side"], e["at"], e["width"]
    p = _piece()
    p.box(*side_box(b, side, at - w / 2, at + w / 2, 3.05, 3.25, 0.0, 2.6), "frame")                 # canopy
    for du in (-w / 2 + 0.1, w / 2 - 0.1):
        p.box(*side_box(b, side, at + du - 0.08, at + du + 0.08, 0.0, 3.05, 2.45, 2.61), "steel")      # posts
    d = 0.9
    p.box(*side_box(b, side, at - d - 0.08, at - d, 0.0, 2.5, 0.0, 0.18), "frame")                    # door frame
    p.box(*side_box(b, side, at + d, at + d + 0.08, 0.0, 2.5, 0.0, 0.18), "frame")
    p.box(*side_box(b, side, at - d, at + d, 2.42, 2.5, 0.0, 0.18), "frame")
    p.box(*side_box(b, side, at - 0.02, at + 0.02, 0.0, 2.42, 0.07, 0.15), "frame")                  # leaf split
    pos = {"north": (at, 0, b["hz"]), "south": (at, 0, -b["hz"]), "east": (b["hx"], 0, at), "west": (-b["hx"], 0, at)}[side.lower()]
    K.node("Entrance", "Root", pos)
    K.attach("Entrance", p)


# ---- the tower's core -----------------------------------------------------------------------------
def tower_core(b):
    c = b["core"]
    x0, x1, z0, z1 = c["x0"], c["x1"], c["z0"], c["z1"]
    roof_h = L.roof_y(b)
    wall = 0.25
    K.node("Core", "Root", ((x0 + x1) / 2, 0, (z0 + z1) / 2))
    p = _piece()
    top = roof_h
    p.box((x0, -0.3, z0), (x0 + wall, top, z1), "plaster")                  # west
    p.box((x1 - wall, -0.3, z0), (x1, top, z1), "plaster")                  # east
    p.box((x0 + wall, -0.3, z0), (x1 - wall, top, z0 + wall), "wood_d")     # south (the lift wall)
    # north: a glazed stair wall -- a pane, a post at each end and a transom at every floor
    p.box((x0 + wall, 0.0, z1 - 0.12), (x1 - wall, top, z1 - 0.08), "glass")
    with p.detail():
        for f in range(0, b["floors"] + 1):
            y = L.floor_y(f + 1)
            p.box((x0 + wall, y - 0.04, z1 - 0.16), (x1 - wall, y + 0.04, z1 - 0.04), "frame", 0.0)
        for u in (x0 + wall, 0.0, x1 - wall - 0.08):
            p.box((u, 0.0, z1 - 0.16), (u + 0.08, top, z1 - 0.04), "frame", 0.0)
    p.box((x0, top, z0), (x1, top + 3.0, z1), "concrete")                   # lift overrun
    p.box((x0 - 0.1, top + 3.0, z0 - 0.1), (x1 + 0.1, top + 3.1, z1 + 0.1), "concrete_d")
    K.attach("Core", p)

    # lift doors on the south wall, every floor, two lifts
    K.node("CoreLifts", "Root", (0, 0, z0))
    p = _piece()
    for f in range(1, b["floors"] + 1):
        F = L.floor_y(f)
        for xc in (-0.95, 0.95):
            p.box((xc - 0.75, F, z0 - 0.02), (xc + 0.75, F + 2.3, z0), "frame")
            p.box((xc - 0.56, F, z0 - 0.05), (xc - 0.02, F + 2.15, z0 - 0.02), "steel")
            p.box((xc + 0.02, F, z0 - 0.05), (xc + 0.56, F + 2.15, z0 - 0.02), "steel")
    K.attach("CoreLifts", p)

    # a dog-leg stair behind the glazed wall: two flights and a landing a floor
    K.node("CoreStairs", "Root", (0, 0, (z0 + z1) / 2 + 1.0))
    p = _piece()
    xa, xb = x0 + wall, x1 - wall
    for f in range(1, b["floors"] + 1):
        F = L.floor_y(f)
        _flight(p, F, xa, 0.45, 0.2, 1.15, F + 0.0, 10, 0.19)               # up along +x
        p.box((0.45, F + 1.78, 0.2), (xb, F + 1.9, z1 - 0.2), "concrete")  # landing
        _flight(p, F, 0.45, xa, 1.3, z1 - 0.2, F + 1.9, 10, 0.19)           # back along -x
    K.attach("CoreStairs", p)


def _flight(p, floor_f, x_from, x_to, za, zb, y_from, steps, rise):
    """A solid stepped flight climbing from x_from to x_to. Its underside is flat at y_from - 1.0
    (never below the floor), so it reads as a concrete stair rather than a floating ramp."""
    s = 1.0 if x_to > x_from else -1.0
    run = abs(x_to - x_from) / steps
    base = max(floor_f, y_from - 1.0)
    pts = [(x_from, base), (x_to, base), (x_to, y_from + steps * rise)]
    for i in range(steps - 1, -1, -1):
        pts.append((x_from + s * i * run, y_from + (i + 1) * rise))
        if i > 0:
            pts.append((x_from + s * i * run, y_from + i * rise))
    p.prism(pts, "z", za, zb, "concrete", 0.0)


def annex_core(b):
    c = b["core"]
    x0, x1, z0, z1 = c["x0"], c["x1"], c["z0"], c["z1"]
    top = L.roof_y(b) + 0.9
    K.node("Core", "Root", ((x0 + x1) / 2, 0, (z0 + z1) / 2))
    p = _piece()
    p.box((x0, -0.3, z0), (x1, top, z1), "brick")
    p.box((x0 - 0.1, top, z0 - 0.1), (x1 + 0.1, top + 0.12, z1 + 0.1), "roofing")
    p.box((-0.55, 0.5, z1), (0.55, top - 0.4, z1 + 0.04), "glass")          # tall stair window on the north face
    p.box((-0.9, 0.0, z1), (0.9, 2.4, z1 + 0.03), "frame")                   # door surround, ground floor
    with p.detail():
        for y in (L.floor_y(2),):
            p.box((-0.6, y - 0.05, z1), (0.6, y + 0.05, z1 + 0.08), "frame", 0.0)
        for u in (-0.6, 0.55):
            p.box((u, 0.5, z1), (u + 0.05, top - 0.4, z1 + 0.08), "frame", 0.0)
    K.attach("Core", p)


# ---- assemble ---------------------------------------------------------------------------------------
def build_building(b, mounts):
    name = b["name"]
    zs = [z for z in L.zones() if z["building"] == name]
    K.node("Root", None, (0, 0, 0))
    for f in range(1, b["floors"] + 1):
        F = L.floor_y(f)
        K.node("Floor_F%d" % f, "Root", (0, F, 0), size=0.6)
        K.node("Slab_F%d" % f, "Floor_F%d" % f, (0, F, 0))
        K.attach("Slab_F%d" % f, slab(b, f))
        for z in (z for z in zs if z["floor"] == f):
            K.node(z["node"], "Floor_F%d" % f, (z["cx"], F, z["cz"]), size=0.4)
            K.attach(z["node"], zone_volume(z))
            K.node(z["anchor"], "Floor_F%d" % f, (z["cx"], F + 2.6, z["cz"]), size=0.3)
        K.node("Ceiling_F%d" % f, "Floor_F%d" % f, (0, F, 0))
        K.attach("Ceiling_F%d" % f, ceiling(b, f))
        if name == "tower":
            K.node("Partitions_F%d" % f, "Floor_F%d" % f, (0, F, 0))
            K.attach("Partitions_F%d" % f, partitions(f))
    if name == "tower":
        services()
    roof(b, mounts)
    for side in SIDES:
        facade(b, side)
    if b["core"]["kind"] == "interior":
        tower_core(b)
    else:
        annex_core(b)
    entrance(b)
    return dict(zones=[z["node"] for z in zs],
                expect_nodes=["Root", "Roof", "Entrance", "Core"] + ["Facade_" + s for s in SIDES]
                + [z["node"] for z in zs] + [z["anchor"] for z in zs]
                + ["Floor_F%d" % f for f in range(1, b["floors"] + 1)] + ["Slab_F%d" % f for f in range(1, b["floors"] + 1)]
                + ["Mount_" + m["id"] for m in mounts] + ["Ceiling_F%d" % f for f in range(1, b["floors"] + 1)]
                + (["Services"] + ["Supply_%d" % i for i in (1, 2, 3, 4)] + ["Partitions_F%d" % f for f in range(1, 6)] if name == "tower" else [])
                + (["CoreLifts", "CoreStairs"] if b["core"]["kind"] == "interior" else []))


def tower(_K=None):
    return build_building(L.TOWER, [a for a in L.AHUS if a["building"] == "tower"])


def annex(_K=None):
    return build_building(L.ANNEX, [a for a in L.AHUS if a["building"] == "annex"])


def checks(info, building):
    """Geometry facts the generic checks cannot know: zone rectangles tile the footprint without
    overlap, a floor is 3.8 m, and the zone volumes stay inside the slab."""
    b = L.BUILDINGS[building]
    zs = [z for z in L.zones() if z["building"] == building]
    out = {}
    per_floor = {}
    for z in zs:
        per_floor.setdefault(z["floor"], []).append(z)
    overlap = []
    for f, row in per_floor.items():
        for i, a in enumerate(row):
            ra = L.volume_rect(a)
            for c in row[i + 1:]:
                rc = L.volume_rect(c)
                if ra[0] < rc[1] and rc[0] < ra[1] and ra[2] < rc[3] and rc[2] < ra[3]:
                    overlap.append((a["id"], c["id"]))
    out["zones_disjoint"] = dict(ok=not overlap, overlapping=overlap)
    out["zones_inside_slab"] = dict(ok=all(L.volume_rect(z)[0] >= -b["hx"] and L.volume_rect(z)[1] <= b["hx"]
                                           and L.volume_rect(z)[2] >= -b["hz"] and L.volume_rect(z)[3] <= b["hz"] for z in zs))
    area = {z["id"]: round(z["w"] * z["d"], 1) for z in zs}
    out["zone_areas_plausible"] = dict(ok=all(70 <= a <= 100 for a in area.values()), areas=area)
    ys = [K.NODES["Floor_F%d" % f].matrix_world.translation.z for f in range(1, b["floors"] + 1)]
    gaps = [round(ys[i + 1] - ys[i], 4) for i in range(len(ys) - 1)]
    out["floor_to_floor_3p8"] = dict(ok=all(abs(g - 3.8) < 1e-3 for g in gaps), gaps=gaps)
    expect = len(zs)
    found = [n for n in K.NODES if n.startswith("Zone_")]
    out["one_node_per_zone"] = dict(ok=len(found) == expect and len(set(found)) == expect
                                    and sorted(found) == sorted(z["node"] for z in zs), expected=expect, found=len(found))
    return out
