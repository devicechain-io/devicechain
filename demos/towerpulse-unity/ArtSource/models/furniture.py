# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
Office and laboratory furniture. Each file is Root / Body with its origin on the floor at the centre of its footprint.

Facing. A chair faces +Z (its back is at -Z). A desk's or lab bench's user sits at -Z and faces +Z; its screens face -Z. Things that
stand against a wall (shelf, credenza, wall screen, sofa, fume cupboard) have the wall at -Z and face +Z. The rest are symmetric.
`layout.zone_furniture` turns these into placements.
"""
import math
import random

import towerpulse_kit as K


def _single(piece, smooth_angle=35):
    K.node("Root", None, (0, 0, 0))
    K.node("Body", "Root", (0, 0, 0))
    K.attach("Body", piece, smooth_angle=smooth_angle)
    return dict(expect_nodes=["Root", "Body"])


def _monitor(p, x, z, w=0.56, yaw=0.0, key="screen_on"):
    p.cyl((x, 0.74, z + 0.03), (x, 0.752, z + 0.03), 0.10, "steel_d", 10)
    p.box((x - 0.02, 0.75, z + 0.03), (x + 0.02, 1.0, z + 0.05), "steel_d", 0.0)
    c, s = math.cos(yaw), math.sin(yaw)
    p.obox((x, 1.08, z), (c, 0, s), (0, 1, 0), w, 0.34, 0.025, "steel_d")
    p.obox((x + s * 0.014, 1.085, z - c * 0.014), (c, 0, s), (0, 1, 0), w - 0.03, 0.30, 0.004, key)


def _mug(p, x, z, y=0.74, key="paper"):
    p.cyl((x, y, z), (x, y + 0.09, z), 0.035, key, 8)


def _laptop(p, x, z, flip=1, y=0.76):
    """Open towards -Z (flip 1) or +Z (flip -1)."""
    p.box((x - 0.16, y, z - 0.11), (x + 0.16, y + 0.015, z + 0.11), "steel", 0.0)
    p.obox((x, y + 0.11, z + flip * 0.145), (1, 0, 0), (0, math.cos(0.3), flip * math.sin(0.3)), 0.32, 0.22, 0.01, "steel_d")
    p.obox((x, y + 0.112, z + flip * 0.137), (1, 0, 0), (0, math.cos(0.3), flip * math.sin(0.3)), 0.29, 0.19, 0.004, "screen_on")


def _desk_frame(p):
    p.box((-0.8, 0.70, -0.4), (0.8, 0.74, 0.4), "wood", 0.008)
    for sx in (-1, 1):
        for sz in (-1, 1):
            p.box((sx * 0.74 - 0.025, 0.0, sz * 0.33 - 0.025), (sx * 0.74 + 0.025, 0.70, sz * 0.33 + 0.025), "white", 0.0)
        p.box((sx * 0.74 - 0.02, 0.64, -0.33), (sx * 0.74 + 0.02, 0.70, 0.33), "white", 0.0)
    p.box((-0.72, 0.60, 0.31), (0.72, 0.70, 0.34), "white", 0.0)


def desk():
    p = K.Piece(bevel=0.0)
    _desk_frame(p)
    _monitor(p, 0.0, 0.2, 0.62)
    with p.detail():
        p.box((-0.24, 0.74, -0.2), (0.16, 0.755, -0.07), "steel_d", 0.0)                    # keyboard
        p.box((0.24, 0.74, -0.17), (0.30, 0.765, -0.07), "steel_d", 0.0)                    # mouse
        _mug(p, 0.52, 0.08, key="sofa")
        p.obox((-0.55, 0.745, -0.08), (0.96, 0, 0.28), (-0.28, 0, 0.96), 0.21, 0.30, 0.012, "paper")
        p.box((0.36, 0.0, -0.18), (0.70, 0.56, 0.28), "white", 0.01)                         # drawers
        p.box((0.45, 0.42, -0.19), (0.61, 0.44, -0.18), "steel_d", 0.0)
    return _single(p)


def desk_b():
    """Two screens, a laptop pushed aside, a lamp and a stack of folders."""
    p = K.Piece(bevel=0.0)
    _desk_frame(p)
    _monitor(p, -0.32, 0.2, 0.56, -0.22)
    _monitor(p, 0.28, 0.2, 0.56, 0.22)
    with p.detail():
        p.box((-0.22, 0.74, -0.2), (0.18, 0.755, -0.07), "steel_d", 0.0)
        for i, k in enumerate(("book_b", "paper", "book_a")):
            p.box((-0.76, 0.74 + i * 0.035, -0.02), (-0.54, 0.775 + i * 0.035, 0.28), k, 0.0)
        p.limb([(0.70, 0.74, 0.26), (0.70, 1.08, 0.30), (0.62, 1.16, 0.08)], [0.012, 0.012, 0.012], "steel_d", 6)
        p.cyl((0.62, 1.12, 0.06), (0.61, 1.18, 0.09), 0.055, "steel_d", 8, r2=0.02)
        _mug(p, 0.50, -0.05)
    return _single(p)


def meeting_table():
    """Six to eight places: a boat-shaped top on two plinths, laptops, papers and cups where people sit."""
    p = K.Piece(bevel=0.0)
    n = 9
    prof = [(-1.65 + 3.3 * i / (n - 1), -(0.50 + 0.12 * math.sin(math.pi * i / (n - 1)))) for i in range(n)]
    p.prism(prof + [(x, -z) for x, z in reversed(prof)], "y", 0.71, 0.76, "wood", 0.008)
    for sx in (-1, 1):
        p.box((sx * 0.95 - 0.28, 0.0, -0.2), (sx * 0.95 + 0.28, 0.71, 0.2), "wood_d", 0.02)
    p.box((-0.22, 0.76, -0.07), (0.22, 0.765, 0.07), "steel_d", 0.0)                          # cable plate
    with p.detail():
        _laptop(p, -0.9, -0.30)
        _laptop(p, 0.9, 0.30, -1)
        _laptop(p, 0.0, -0.30)
        for x, z, a in ((0.85, -0.32, 0.2), (-0.05, 0.34, -0.15), (-0.95, 0.33, 0.1)):
            p.obox((x, 0.764, z), (math.cos(a), 0, math.sin(a)), (-math.sin(a), 0, math.cos(a)), 0.21, 0.30, 0.008, "paper")
        for x, z in ((-0.58, -0.36), (0.42, 0.36), (1.22, -0.2), (-1.25, 0.18), (0.35, -0.38)):
            _mug(p, x, z, 0.76)
        p.cyl((0.0, 0.76, 0.1), (0.0, 0.98, 0.1), 0.05, "glass_clear", 10)                      # water jug
    return _single(p)


def chair():
    p = K.Piece(bevel=0.0)
    p.box((-0.24, 0.43, -0.23), (0.24, 0.50, 0.24), "fabric", 0.03)
    p.prism([(-0.22, 0.56), (-0.17, 0.56), (-0.24, 1.0), (-0.28, 1.0)], "x", -0.21, 0.21, "fabric", 0.015)
    p.box((-0.03, 0.44, -0.27), (0.03, 0.70, -0.24), "steel_d", 0.0)
    p.cyl((0, 0.08, 0), (0, 0.43, 0), 0.028, "steel_d", 6)
    for k in range(5):
        a = 2 * math.pi * k / 5 + 0.3
        c, s = math.cos(a), math.sin(a)
        p.obox((0.15 * c, 0.085, 0.15 * s), (c, 0, s), (0, 1, 0), 0.30, 0.03, 0.04, "steel_d")
        with p.detail():
            p.box((0.29 * c - 0.025, 0.0, 0.29 * s - 0.025), (0.29 * c + 0.025, 0.07, 0.29 * s + 0.025), "tyre", 0.0)
    with p.detail():
        for sx in (-1, 1):                                                                       # arms
            p.box((sx * 0.27 - 0.02, 0.45, -0.05), (sx * 0.27 + 0.02, 0.66, 0.0), "steel_d", 0.0)
            p.box((sx * 0.27 - 0.03, 0.66, -0.14), (sx * 0.27 + 0.03, 0.685, 0.12), "steel_d", 0.0)
    return _single(p)


def shelf():
    """A low open bookcase, 1.8 m long, the kind used to divide a floor."""
    r = random.Random(5)
    p = K.Piece(bevel=0.0)
    for y in (0.0, 0.40, 0.80, 1.18):
        p.box((-0.9, y, -0.17), (0.9, y + 0.03, 0.17), "wood", 0.0)
    for x in (-0.9, -0.3, 0.3, 0.87):
        p.box((x, 0.0, -0.17), (x + 0.03, 1.2, 0.17), "wood", 0.0)
    with p.detail():
        for y in (0.03, 0.43, 0.83):
            for x0 in (-0.86, -0.26, 0.34):
                x = x0
                while x < x0 + 0.34 + 0.14 * r.random():
                    w = 0.03 + 0.03 * r.random()
                    p.box((x, y, -0.12), (x + w * 0.92, y + 0.22 + 0.09 * r.random(), 0.12), r.choice(("book_a", "book_b", "paper", "white", "steel_d")), 0.0)
                    x += w
    return _single(p)


def credenza():
    """A sideboard with a coffee machine, cups and a tray."""
    p = K.Piece(bevel=0.0)
    p.box((-0.9, 0.08, -0.22), (0.9, 0.82, 0.22), "wood_d", 0.01)
    p.box((-0.92, 0.82, -0.24), (0.92, 0.85, 0.24), "white", 0.0)
    p.box((-0.8, 0.0, -0.18), (0.8, 0.08, 0.18), "steel_d", 0.0)
    p.box((-0.72, 0.85, -0.18), (-0.40, 1.24, 0.14), "steel_d", 0.02)
    with p.detail():
        p.box((-0.66, 0.95, 0.14), (-0.46, 1.10, 0.145), "steel", 0.0)
        for x in (-0.3, 0.3):
            p.box((x - 0.004, 0.14, 0.215), (x + 0.004, 0.78, 0.225), "steel_d", 0.0)
        for i in range(6):
            _mug(p, 0.05 + 0.1 * (i % 3), -0.02 + 0.1 * (i // 3), 0.85)
        p.ellipsoid((0.62, 0.94, 0), (0.16, 0.09, 0.16), "plaster_a", 1)
    return _single(p)


def wall_screen():
    """A presentation screen on a stand, 1.9 m across: a plain chart, no words."""
    p = K.Piece(bevel=0.0)
    p.box((-0.95, 0.95, -0.03), (0.95, 2.05, 0.03), "steel_d", 0.01)
    p.box((-0.92, 0.98, 0.03), (0.92, 2.02, 0.036), "screen_on", 0.0)
    for sx in (-1, 1):
        p.box((sx * 0.6 - 0.03, 0.05, -0.05), (sx * 0.6 + 0.03, 1.0, 0.0), "steel_d", 0.0)
        p.box((sx * 0.6 - 0.04, 0.0, -0.35), (sx * 0.6 + 0.04, 0.05, 0.35), "steel_d", 0.0)
    with p.detail():
        for i, h in enumerate((0.22, 0.34, 0.30, 0.48, 0.62, 0.55)):
            p.box((-0.72 + 0.17 * i, 1.12, 0.036), (-0.60 + 0.17 * i, 1.12 + h, 0.040), "paper", 0.0)
        for i in range(4):
            p.box((0.42, 1.78 - 0.13 * i, 0.036), (0.82 - 0.08 * (i % 2), 1.82 - 0.13 * i, 0.040), "paper", 0.0)
    return _single(p)


def sofa():
    p = K.Piece(bevel=0.0)
    p.box((-0.95, 0.12, -0.40), (0.95, 0.42, 0.40), "sofa", 0.05)
    p.box((-0.95, 0.36, -0.42), (0.95, 0.80, -0.20), "sofa", 0.06)
    for sx in (-1, 1):
        p.box((sx * 0.87 - 0.10, 0.12, -0.40), (sx * 0.87 + 0.10, 0.58, 0.38), "sofa", 0.05)
        with p.detail():
            p.box((sx * 0.80 - 0.03, 0.0, -0.3), (sx * 0.80 + 0.03, 0.12, 0.3), "steel_d", 0.0)
    with p.detail():
        p.box((-0.01, 0.42, -0.2), (0.01, 0.425, 0.38), "fabric", 0.0)
        p.obox((0.52, 0.58, -0.12), (1, 0, 0.1), (0, 0.95, -0.3), 0.38, 0.36, 0.10, "plaster_a")
    return _single(p)


def round_table():
    p = K.Piece(bevel=0.0)
    p.cyl((0, 0.70, 0), (0, 0.73, 0), 0.55, "white", 24)
    p.cyl((0, 0.03, 0), (0, 0.70, 0), 0.04, "steel_d", 8)
    p.cyl((0, 0.0, 0), (0, 0.03, 0), 0.30, "steel_d", 16)
    with p.detail():
        _mug(p, 0.2, 0.15, 0.73, "sofa")
        p.obox((-0.15, 0.735, -0.1), (0.9, 0, 0.4), (-0.4, 0, 0.9), 0.21, 0.30, 0.008, "paper")
    return _single(p)


def plant():
    """A floor plant: long arching leaves out of a pot. The leaves are solid, thin and few."""
    r = random.Random(11)
    p = K.Piece(bevel=0.0)
    p.cyl((0, 0, 0), (0, 0.42, 0), 0.15, "white", 12, r2=0.20)
    p.cyl((0, 0.42, 0), (0, 0.43, 0), 0.17, "trunk", 12)
    for i in range(15):
        a = 2.399 * i
        lean = 0.10 + 0.40 * (i / 15)
        h = 1.55 - 0.65 * (i / 15) + 0.1 * r.random()
        c, s = math.cos(a), math.sin(a)
        prev = Vector3(0.05 * c, 0.40, 0.05 * s)
        for k in range(1, 4):
            t = k / 3
            q = Vector3(c * (0.05 + lean * t * t), 0.40 + (h - 0.40) * math.sin(t * 1.45) / math.sin(1.45), s * (0.05 + lean * t * t))
            d = (q[0] - prev[0], q[1] - prev[1], q[2] - prev[2])
            ln = math.sqrt(sum(v * v for v in d))
            p.obox(tuple((q[j] + prev[j]) / 2 for j in range(3)), d, (-s, 0, c), ln * 1.02, (0.05, 0.10, 0.07)[k - 1], 0.008, "plant")
            prev = q
    return _single(p)


def Vector3(x, y, z):
    return (x, y, z)


def lab_bench():
    """A laboratory bench at desk height: a reagent shelf down the back, a microscope, bottles, an instrument."""
    p = K.Piece(bevel=0.0)
    p.box((-1.2, 0.70, -0.4), (1.2, 0.75, 0.4), "white", 0.008)
    for x0, x1 in ((-1.15, -0.55), (0.55, 1.15)):
        p.box((x0, 0.05, -0.28), (x1, 0.70, 0.36), "steel", 0.0)
    for sx in (-1, 1):
        p.box((sx * 1.12 - 0.02, 0.75, 0.22), (sx * 1.12 + 0.02, 1.32, 0.26), "steel", 0.0)
    for y in (1.02, 1.30):
        p.box((-1.15, y, 0.12), (1.15, y + 0.02, 0.36), "glass_clear", 0.0)
    p.box((-1.02, 0.75, -0.12), (-0.52, 1.0, 0.24), "unit", 0.02)                                # instrument
    p.box((-0.96, 0.84, -0.125), (-0.74, 0.96, -0.12), "screen_on", 0.0)
    with p.detail():
        r = random.Random(3)
        for i in range(12):                                          # bottles in loose groups, mostly clear and white
            x = -1.05 + 0.13 * (i % 6) + (0.55 if i % 6 > 2 else 0.0) + 0.25 * (i // 6) + r.uniform(-0.03, 0.03)
            y, z = (1.04, 1.32)[i // 6], 0.24 + r.uniform(-0.05, 0.05)
            p.cyl((x, y, z), (x, y + 0.07 + 0.07 * r.random(), z), r.uniform(0.022, 0.036), ("glass_clear", "white", "wood_d", "glass_clear", "white", "book_b")[r.randrange(6)], 8)
        p.box((0.52, 0.75, -0.10), (0.74, 0.78, 0.14), "steel_d", 0.0)                             # microscope
        p.box((0.60, 0.78, 0.06), (0.66, 1.06, 0.12), "white", 0.0)
        p.cyl((0.63, 0.88, -0.02), (0.63, 1.12, -0.12), 0.026, "steel_d", 8)
        for x0 in (-1.15, 0.55):
            for y in (0.25, 0.45, 0.62):
                p.box((x0 + 0.22, y, -0.30), (x0 + 0.38, y + 0.015, -0.28), "steel_d", 0.0)
    return _single(p)


def fume_cupboard():
    p = K.Piece(bevel=0.0)
    p.box((-0.75, 0.0, -0.38), (0.75, 0.85, 0.38), "white", 0.01)
    p.box((-0.75, 0.85, -0.38), (0.75, 0.90, 0.40), "steel_d", 0.0)
    for sx in (-1, 1):
        p.box((sx * 0.72 - 0.03, 0.90, -0.38), (sx * 0.72 + 0.03, 2.2, 0.34), "white", 0.0)
    p.box((-0.75, 0.90, -0.38), (0.75, 2.2, -0.34), "white", 0.0)
    p.box((-0.75, 2.0, -0.38), (0.75, 2.35, 0.34), "white", 0.01)
    p.box((-0.69, 1.35, 0.27), (0.69, 2.0, 0.29), "glass_clear", 0.0)
    p.cyl((0, 2.35, 0), (0, 3.1, 0), 0.14, "duct", 12)
    with p.detail():
        p.box((-0.69, 1.33, 0.26), (0.69, 1.36, 0.31), "steel", 0.0)
        for x in (-0.4, -0.1, 0.25):
            p.cyl((x, 0.90, 0), (x, 1.10, 0), 0.05, "glass_clear", 8)
    return _single(p)
