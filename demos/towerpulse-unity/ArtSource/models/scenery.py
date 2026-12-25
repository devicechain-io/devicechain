# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
What stands round the campus: trees, a shrub, a car, a street lamp, and three plain masses for the town in the haze.

  tree_a / _b / _c   Root / Trunk, Leaves   a broad crown, a slim one and a low spreading one. The crown is flat cards of leaves (the
                                            texture is drawn by textures.py) whose normals all point out from the crown, so it lights
                                            as one soft volume. LOD1 keeps the few largest cards.
  shrub              Root / Trunk, Leaves
  car                Root / Body            faces +Z, 4.4 m, M_Car_Paint is repainted per car by the scene builder
  street_lamp        Root / Body            its arm reaches along +Z
  block_a / _b / _c  Root / Body            storeys are 3.6 m, to match the elevation pattern
"""
import math
import random

import towerpulse_kit as K


def _root(*nodes):
    K.node("Root", None, (0, 0, 0))
    for n in nodes:
        K.node(n, "Root", (0, 0, 0))
    return dict(expect_nodes=["Root", *nodes])


def _crown(q, r, centre, radii, count, size, clumps):
    """Cards spread over a crown made of a few overlapping clumps, so the outline is lumpy and not an egg."""
    cx, cy, cz = centre
    lumps = [(0.0, 0.0, 0.0, 0.72)] + [(0.62 * math.cos(2.4 * k + r.random()), 0.75 * (k / clumps) - 0.30, 0.62 * math.sin(2.4 * k + r.random()), r.uniform(0.40, 0.58)) for k in range(clumps)]
    for i in range(count):
        lx, ly, lz, lr = lumps[i % len(lumps)]
        t, h = r.random() * 2 * math.pi, r.uniform(-0.75, 1.0)
        w = math.sqrt(max(0.0, 1 - h * h))
        d = (w * math.cos(t), h, w * math.sin(t))
        k = lr * r.uniform(0.55, 0.85)                     # well inside the clump, so no card hangs loose in the air
        c = (cx + radii[0] * (lx + d[0] * k), cy + radii[1] * (ly + d[1] * k), cz + radii[2] * (lz + d[2] * k))
        n = (d[0] + r.uniform(-0.6, 0.6), d[1] + r.uniform(-0.2, 0.9), d[2] + r.uniform(-0.6, 0.6))
        q.card(c, n, r.random() * 6.28, size * r.uniform(0.8, 1.2), "leaves")


def tree(kind):
    h, trunk, radii, seed, size = {"a": (7.2, 0.17, (2.5, 2.3, 2.5), 1, 1.75), "b": (7.6, 0.10, (1.55, 2.9, 1.55), 2, 1.35), "c": (5.4, 0.15, (2.6, 1.6, 2.6), 3, 1.65)}[kind]
    r = random.Random(seed)
    info = _root("Trunk", "Leaves")
    cy = h - radii[1]
    p = K.Piece(bevel=0.0)
    top = (0.15, cy + radii[1] * 0.35, -0.1)
    p.limb([(0, -0.1, 0), (0.02, 0.25, 0), (0.05, cy * 0.5, 0.05), top], [trunk * 1.5, trunk, trunk * 0.8, trunk * 0.3], "trunk", 8)
    for k in range(6):
        a = 2.399 * k
        y0 = cy * 0.5 + 0.28 * k
        reach = 0.62
        with (p.detail() if k > 2 else _nothing()):
            p.limb([(0.04, y0, 0.03), (radii[0] * reach * 0.5 * math.cos(a), y0 + 0.75, radii[2] * reach * 0.5 * math.sin(a)), (radii[0] * reach * math.cos(a), y0 + 1.25, radii[2] * reach * math.sin(a))],
                   [trunk * 0.5, trunk * 0.32, trunk * 0.12], "trunk", 5)
    K.attach("Trunk", p, smooth_angle=60)
    q = K.Piece(bevel=0.0)
    q.normal_from = (0, cy - radii[1] * 0.5, 0)
    _crown(q, r, (0, cy, 0), radii, 40, size * 1.35, 6)
    with q.detail():
        _crown(q, r, (0, cy, 0), radii, 80, size, 6)
    K.attach("Leaves", q)
    return info


class _nothing:
    def __enter__(self):
        return self

    def __exit__(self, *a):
        return False


def shrub():
    r = random.Random(9)
    info = _root("Trunk", "Leaves")
    p = K.Piece(bevel=0.0)
    for k in range(3):
        p.limb([(0, 0, 0), (0.22 * math.cos(2.1 * k), 0.45, 0.22 * math.sin(2.1 * k))], [0.03, 0.012], "trunk", 5)
    K.attach("Trunk", p)
    q = K.Piece(bevel=0.0)
    q.normal_from = (0, 0.0, 0)
    _crown(q, r, (0, 0.52, 0), (0.72, 0.52, 0.72), 14, 0.85, 3)
    with q.detail():
        _crown(q, r, (0, 0.52, 0), (0.72, 0.52, 0.72), 26, 0.62, 3)
    K.attach("Leaves", q)
    return info


def car():
    info = _root("Body")
    p = K.Piece(bevel=0.0)
    body = [(-2.18, 0.38), (-2.22, 0.62), (-2.14, 0.92), (-1.55, 0.98), (0.95, 0.94), (1.85, 0.80), (2.16, 0.62), (2.18, 0.36), (1.75, 0.26), (-1.75, 0.26)]
    p.prism(body, "x", -0.88, 0.88, "paint", 0.07)
    # the glasshouse: a tapered block of dark glass with a painted roof on it
    b0, b1 = (-1.62, 0.96, 0.80), (1.02, 0.93, 0.80)
    t0, t1 = (-0.98, 1.42, 0.62), (0.22, 1.42, 0.62)
    before = p._op()
    vs = [p.bm.verts.new((sx * w, y, z)) for z, y, w in (b0, b1, t1, t0) for sx in (-1, 1)]
    fs = [p.bm.faces.new([vs[i] for i in q]) for q in ((0, 1, 3, 2), (2, 3, 5, 4), (4, 5, 7, 6), (6, 7, 1, 0), (0, 2, 4, 6), (1, 7, 5, 3))]
    p._finish(vs, fs, "car_glass", 0.02)
    p._tag(before)
    p.box((-0.63, 1.41, -1.0), (0.63, 1.46, 0.24), "paint", 0.02)
    with p.detail():
        for sx in (-1, 1):
            p.obox((sx * 0.725, 1.19, -0.32), (0, 0, 1), (-sx * 0.36, 0.93, 0), 0.07, 0.50, 0.03, "paint")         # door pillar
            p.box((sx * 0.93 - 0.07, 0.98, 0.66), (sx * 0.93 + 0.07, 1.09, 0.76), "paint", 0.02)                    # mirror
            p.box((sx * 0.62 - 0.17, 0.62, 2.10), (sx * 0.62 + 0.17, 0.74, 2.17), "paper", 0.01)                    # lamps
            p.box((sx * 0.66 - 0.14, 0.72, -2.21), (sx * 0.66 + 0.14, 0.86, -2.15), "tail", 0.01)
            p.box((sx * 0.885 - 0.004, 0.80, -0.30), (sx * 0.885 + 0.004, 0.83, -0.12), "steel", 0.0)
        p.box((-0.55, 0.40, 2.13), (0.55, 0.56, 2.19), "louvre", 0.0)
        p.box((-0.26, 0.50, -2.24), (0.26, 0.61, -2.20), "paper", 0.0)
    for sx in (-1, 1):
        for z in (-1.36, 1.36):
            p.cyl((sx * 0.66, 0.32, z), (sx * 0.90, 0.32, z), 0.32, "tyre", 18)
            p.cyl((sx * 0.89, 0.32, z), (sx * 0.915, 0.32, z), 0.20, "steel", 10)
    K.attach("Body", p, smooth_angle=40)
    return info


def street_lamp():
    info = _root("Body")
    p = K.Piece(bevel=0.0)
    p.cyl((0, 0, 0), (0, 0.8, 0), 0.09, "steel_d", 8)
    p.limb([(0, 0.8, 0), (0, 6.6, 0), (0, 7.0, 0.25), (0, 7.05, 1.3)], [0.055, 0.045, 0.04, 0.035], "steel_d", 8)
    p.box((-0.13, 6.99, 1.15), (0.13, 7.09, 1.85), "steel_d", 0.0)
    p.box((-0.10, 6.975, 1.25), (0.10, 6.99, 1.80), "paper", 0.0)
    K.attach("Body", p)
    return info


def block(kind):
    """A plain town building with a set-back top and plant on the roof: something for the haze to hang on."""
    info = _root("Body")
    r = random.Random(kind)
    p = K.Piece(bevel=0.0)
    w, d, n = {"a": (28.8, 14.4, 5), "b": (18.0, 18.0, 7), "c": (36.0, 14.4, 4)}[kind]
    top = 3.6 * n
    skin = {"a": "elevation", "b": "elevation_b", "c": "elevation_c"}[kind]
    p.box((-w / 2, 0, -d / 2), (w / 2, top, d / 2), skin)
    p.box((-w / 2 - 0.25, top, -d / 2 - 0.25), (w / 2 + 0.25, top + 0.9, d / 2 + 0.25), "concrete")
    if kind != "c":
        p.box((-w / 2 + 3.6, top + 0.9, -d / 2 + 2.4), (w / 2 - 3.6, top + 0.9 + 3.6, d / 2 - 2.4), skin)
        top += 3.6
        p.box((-w / 2 + 3.4, top + 0.9, -d / 2 + 2.2), (w / 2 - 3.4, top + 1.3, d / 2 - 2.2), "concrete")
        top += 0.4
    for _ in range(5):
        x, z, a, h = r.uniform(-w / 3.4, w / 3.4), r.uniform(-d / 5, d / 5), r.uniform(0.8, 2.2), r.uniform(1.0, 2.4)
        p.box((x - a, top + 0.9, z - a * 0.7), (x + a, top + 0.9 + h, z + a * 0.7), r.choice(("steel", "concrete_d", "unit")))
    K.attach("Body", p)
    return info
