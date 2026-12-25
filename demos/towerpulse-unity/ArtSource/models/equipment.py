# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
Plant on the roofs and on the ground: the rooftop air-handling unit (ahu.glb, instanced three times)
and the air-cooled chiller (chiller.glb, instanced twice).

Both stand with their origin on the ground (or the roof) at the centre of their pad and face +Z.

  ahu.glb      Root / Body, Fan, Anchor
               Fan: pivot at the hub of the exhaust fan on top. Spin it about its local Y axis. Its blades
               are pitched, so a turning fan reads as one; the shroud and guard under it do not move.
  chiller.glb  Root / Body, Fan_1..Fan_4, StatusLamp, Anchor
               Fan_1..4: the four condenser fans along the top, hubs on the unit's centre line from -X
               to +X; spin each about its local Y. StatusLamp: a small emissive lamp on a post, for the
               running / tripped indication (swap its emission colour in Unity).
"""
import math

import towerpulse_kit as K


def _piece():
    return K.Piece(bevel=0.0)


def fan_blades(p, hub, r_blade, n, key="blade", pitch_deg=22, chord=0.2):
    """A hub and n blades about the Y axis through `hub` (Unity coordinates), each in three swept, twisted pieces."""
    hx, hy, hz = hub
    p.cyl((hx, hy - 0.05, hz), (hx, hy + 0.07, hz), 0.12, "steel_d", 12)
    for k in range(n):
        a0 = 2 * math.pi * k / n
        for i in range(3):
            a = a0 + 0.10 * i
            pitch = math.radians(pitch_deg * (1.35 - 0.3 * i))
            d = (math.cos(a), 0.0, math.sin(a))                 # radial
            t = (-math.sin(a), 0.0, math.cos(a))                # tangent
            v = (t[0] * math.cos(pitch), -math.sin(pitch), t[2] * math.cos(pitch))      # tilted tangent
            m = 0.1 + r_blade * (i + 0.5) / 3
            p.obox((hx + d[0] * m, hy, hz + d[2] * m), d, v, r_blade / 3 * 1.06, chord * (0.85 + 0.2 * i), 0.014, key)


def shroud(p, c, r_out, r_in, h, seg):
    """Fan shroud (ring) with a dark opening and a wire guard: rings and spokes."""
    x, y, z = c
    p.ring((x, y, z), r_out, r_in, h, "steel", seg)
    p.cyl((x, y, z), (x, y + 0.03, z), r_in, "louvre", seg)
    with p.detail():
        for q in (0.35, 0.68):
            p.ring((x, y + h - 0.005, z), r_in * q + 0.008, r_in * q - 0.008, 0.012, "steel_d", seg)
        for k in range(4):
            a = math.pi * k / 4
            p.obox((x, y + h + 0.004, z), (math.cos(a), 0, math.sin(a)), (0, 1, 0), 2 * r_in, 0.012, 0.012, "steel_d")


def _bolts(p, pts, axis, r=0.014):
    d = {"x": (0.012, 0, 0), "z": (0, 0, 0.012)}[axis]
    for q in pts:
        p.cyl(tuple(a - b for a, b in zip(q, d)), tuple(a + b for a, b in zip(q, d)), r, "steel_d", 6)


def ahu():
    K.node("Root", None, (0, 0, 0))
    K.node("Body", "Root", (0, 0, 0))
    p = K.Piece(bevel=0.0)
    p.box((-2.45, 0.0, -1.15), (2.45, 0.22, 1.15), "pad")                                 # kerb
    p.box((-2.3, 0.22, -1.0), (2.3, 0.34, 1.0), "steel_d")                                # base frame
    p.box((-2.3, 0.34, -1.0), (0.25, 2.15, 1.0), "unit", 0.02)                             # two sections, a flexible joint between
    p.box((0.25, 0.42, -0.94), (0.33, 2.07, 0.94), "louvre")
    p.box((0.33, 0.34, -1.0), (2.3, 2.15, 1.0), "unit", 0.02)
    p.box((2.3, 0.65, -0.75), (2.33, 1.85, 0.75), "louvre")                               # intake, +X end, under a rain hood
    p.prism([(2.3, 1.95), (2.78, 1.62), (2.78, 1.58), (2.3, 1.88)], "z", -0.82, 0.82, "unit")
    p.box((-2.95, 0.80, -0.55), (-2.3, 1.75, 0.55), "duct", 0.02)                          # supply duct: out, then down through the roof
    p.box((-3.55, 0.0, -0.55), (-2.95, 1.75, 0.55), "duct", 0.02)
    for zs in (-1, 1):
        z0, z1 = sorted((zs * 1.0, zs * 1.015))
        p.box((-2.2, 1.90, z0), (0.2, 2.02, z1), "unit_blue")
        p.box((0.4, 1.90, z0), (2.2, 2.02, z1), "unit_blue")
    with p.detail():
        for i in range(8):                                                                 # intake blades
            y = 0.72 + 0.145 * i
            p.obox((2.345, y, 0), (0, 0, 1), (0.6, -0.8, 0), 1.46, 0.09, 0.012, "steel")
        for zs in (-1, 1):                                                                 # doors: a raised panel, a handle, hinges
            for x0, x1 in ((-2.2, -1.42), (-1.36, -0.58), (-0.52, 0.18), (0.42, 1.28), (1.34, 2.2)):
                z0, z1 = sorted((zs * 1.0, zs * 1.022))
                p.box((x0, 0.42, z0), (x1, 1.82, z1), "unit")
                h0, h1 = sorted((zs * 1.022, zs * 1.06))
                p.box((x1 - 0.11, 1.02, h0), (x1 - 0.07, 1.22, h1), "handle")
                for y in (0.60, 1.62):
                    p.box((x0 + 0.02, y, h0), (x0 + 0.05, y + 0.10, h1), "steel_d")
        p.box((-1.9, 0.75, -1.16), (-1.5, 1.25, -1.022), "white", 0.01)                     # controller, its conduit, a warning plate
        p.limb([(-1.7, 0.75, -1.09), (-1.7, 0.14, -1.09), (-1.7, 0.10, -1.5)], [0.02] * 3, "steel", 6)
        p.box((-1.78, 1.02, -1.166), (-1.62, 1.16, -1.16), "warn")
        for x in (-2.62, -2.95):
            p.box((x - 0.02, 0.76, -0.59), (x + 0.02, 1.79, 0.59), "steel")                  # duct flanges
        _bolts(p, [(x, 0.28, zs * 1.0) for x in (-2.0, -1.0, 0.0, 1.0, 2.0) for zs in (-1, 1)], "z")
    shroud(p, (1.3, 2.15, 0.0), 0.78, 0.70, 0.28, 28)
    K.attach("Body", p)
    K.node("Fan", "Root", (1.3, 2.3, 0.0), size=0.3)
    q = _piece()
    fan_blades(q, (1.3, 2.3, 0.0), 0.56, 5)
    K.attach("Fan", q)
    K.node("Anchor", "Root", (0, 2.9, 0), size=0.2)
    return dict(expect_nodes=["Root", "Body", "Fan", "Anchor"], fans=["Fan"])


def chiller():
    K.node("Root", None, (0, 0, 0))
    K.node("Body", "Root", (0, 0, 0))
    p = K.Piece(bevel=0.0)
    p.box((-3.2, 0.0, -1.5), (3.2, 0.15, 1.5), "pad", 0.02)
    for x in (-2.6, -0.9, 0.9, 2.6):                                                      # spring mounts under a channel frame
        for z in (-0.95, 0.95):
            p.cyl((x, 0.15, z), (x, 0.25, z), 0.07, "steel_d", 8)
    for z in (-0.95, 0.95):
        p.box((-2.9, 0.25, z - 0.10), (2.9, 0.40, z + 0.10), "steel_d")
    p.box((-2.9, 0.34, -1.0), (2.9, 0.40, 1.0), "steel_d")
    # the condenser: coils leaning in from the top rail to the frame (a V in section), posts at the module joints
    for zs in (-1, 1):
        p.prism([(zs * 1.08, 1.90), (zs * 0.98, 1.90), (zs * 0.42, 0.78), (zs * 0.52, 0.78)], "x", -2.82, 2.82, "coil")
        for x in (-2.86, -1.43, 0.0, 1.43, 2.20):
            p.box((x - 0.045, 0.40, zs * 1.04 - 0.05), (x + 0.045, 2.0, zs * 1.04 + 0.05), "unit")
    p.box((-2.9, 1.88, -1.12), (2.9, 2.0, 1.12), "unit", 0.015)                             # fan deck
    p.box((2.24, 0.40, -1.1), (2.9, 1.88, 1.1), "unit", 0.015)                              # electrical section
    # machinery under the coils: two barrels, two compressors, an oil separator
    p.cyl((-2.5, 0.62, -0.62), (0.2, 0.62, -0.62), 0.20, "steel_d", 16)
    p.cyl((-2.6, 0.62, 0.62), (0.9, 0.62, 0.62), 0.22, "pipe", 16)
    for x in (0.75, 1.55):
        p.cyl((x, 0.40, -0.62), (x, 0.98, -0.62), 0.19, "unit_blue", 14)
        p.ellipsoid((x, 0.98, -0.62), (0.19, 0.10, 0.19), "unit_blue", 2)
    # chilled water out and back, lagged, down into the ground at the building side
    for z in (0.15, 0.62):
        p.limb([(-2.5, 0.78, z), (-3.0, 0.78, z), (-3.32, 0.74, z), (-3.42, 0.55, z), (-3.42, -0.1, z)], [0.10] * 5, "pipe", 12)
    with p.detail():
        for z in (0.15, 0.62):
            p.cyl((-2.98, 0.78, z), (-2.93, 0.78, z), 0.17, "steel", 14)                     # flange pair and a valve wheel
            p.cyl((-2.91, 0.78, z), (-2.86, 0.78, z), 0.17, "steel", 14)
            p.cyl((-3.12, 0.86, z), (-3.12, 1.08, z), 0.018, "steel_d", 6)
            p.ring((-3.12, 1.07, z), 0.11, 0.085, 0.02, "handle", 14)
            p.box((-3.22, 1.075, z - 0.008), (-3.02, 1.087, z + 0.008), "handle")
        p.cyl((-2.78, 0.88, 0.62), (-2.78, 1.02, 0.62), 0.012, "steel_d", 6)                 # gauge
        p.cyl((-2.80, 1.07, 0.62), (-2.76, 1.07, 0.62), 0.055, "paper", 12)
        for x in (0.75, 1.55):                                                             # refrigerant lines
            p.limb([(x, 1.04, -0.62), (x, 1.22, -0.62), (x - 0.12, 1.30, -0.45), (x - 0.3, 1.30, -0.15)], [0.03] * 4, "plaster_a", 6)
            p.limb([(x - 0.18, 0.62, -0.62), (x - 0.45, 0.62, -0.55), (x - 0.5, 0.75, 0.3)], [0.035] * 3, "pipe", 6)
        for y in (0.75, 1.10, 1.45, 1.75):                                                 # coil guard wires
            for zs in (-1, 1):
                p.box((-2.82, y - 0.005, zs * 1.10 - 0.005), (2.2, y + 0.005, zs * 1.10 + 0.005), "steel")
        for z0, z1 in ((-1.02, -0.03), (0.03, 1.02)):                                       # cabinet doors, +X end
            p.box((2.9, 0.50, z0), (2.925, 1.80, z1), "unit")
            p.box((2.925, 1.05, (z0 + z1) / 2 - 0.02 + (0.36 if z0 < 0 else -0.36)), (2.965, 1.28, (z0 + z1) / 2 + 0.02 + (0.36 if z0 < 0 else -0.36)), "handle")
            for y in (0.62, 1.12, 1.62):
                zz = z0 + 0.03 if z0 < 0 else z1 - 0.03
                p.box((2.925, y, zz - 0.015), (2.95, y + 0.09, zz + 0.015), "steel_d")
        p.box((2.925, 1.42, 0.40), (2.93, 1.62, 0.66), "screen_on")                          # operator panel
        p.prism([(2.52, 1.30), (2.70, 1.30), (2.61, 1.46)], "z", -1.108, -1.10, "warn")        # warning triangle on the long side
        p.box((2.40, 0.85, -1.108), (2.80, 1.12, -1.10), "paper")                             # rating plate
        for i in range(6):                                                                  # cabinet vents
            p.box((2.36, 0.52 + 0.045 * i, -1.112), (2.80, 0.54 + 0.045 * i, -1.10), "louvre")
        _bolts(p, [(x, 1.94, zs * 1.12) for x in (-2.7, -2.1, -1.5, -0.9, -0.3, 0.3, 0.9, 1.5, 2.1, 2.7) for zs in (-1, 1)], "z")
        p.limb([(2.9, 0.62, 0.8), (3.05, 0.60, 0.8), (3.08, 0.45, 0.8), (3.08, 0.0, 0.8)], [0.035] * 4, "steel_d", 8)      # supply cable
    p.box((2.45, 2.0, 0.7), (2.65, 2.2, 0.9), "steel_d")                                      # lamp post
    fan_x = (-2.1, -0.7, 0.7, 2.1)
    for x in fan_x:
        shroud(p, (x, 2.0, 0.0), 0.62, 0.55, 0.24, 24)
    K.attach("Body", p)
    for i, x in enumerate(fan_x, 1):
        K.node("Fan_%d" % i, "Root", (x, 2.18, 0.0), size=0.3)
        q = _piece()
        fan_blades(q, (x, 2.14, 0.0), 0.42, 5, chord=0.15)
        K.attach("Fan_%d" % i, q)
    K.node("StatusLamp", "Root", (2.55, 2.28, 0.8), size=0.2)
    q = _piece()
    q.cyl((2.55, 2.2, 0.8), (2.55, 2.34, 0.8), 0.07, "lamp", 14)
    q.ellipsoid((2.55, 2.34, 0.8), (0.07, 0.06, 0.07), "lamp", 2)
    K.attach("StatusLamp", q)
    K.node("Anchor", "Root", (0, 3.0, 0), size=0.2)
    return dict(expect_nodes=["Root", "Body", "Fan_1", "Fan_2", "Fan_3", "Fan_4", "StatusLamp", "Anchor"],
                fans=["Fan_1", "Fan_2", "Fan_3", "Fan_4"])
