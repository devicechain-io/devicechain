# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
campus_ground.glb: the lawn, the plaza between the two buildings, the paths, the street and the car park, planters
and the bollard lamps. Trees, cars, lamp posts and the neighbours are models of their own (scenery.py), placed by the layout. Origin at the campus origin (world 0, 0, 0): the file is placed unmoved.

  Root
    Lawn            the ground, top at y = -0.15 (so the buildings' floor level 0 stands proud of it)
    Plaza           paving, top at y = -0.03, with an inlay grid
    Paths           the spine out to the street, the entrance links and the service paths to the plant
    Road            the street, the drive and the car park, with kerbs; RoadMarkings lies on it
    Margins         gravel round the buildings and the chiller pads, and the clipped hedges
    Planters
    Bollards        the posts
    BollardLamps    the emissive caps of the bollards, a node of their own so Unity can dim them at day

Everything is in `layout.py` (PLAZA, PATHS, ROADS ...); the positions of the buildings, rooftop units and
chillers there are what this ground is drawn around.
"""
import towerpulse_kit as K
import layout as L

OVER = 0.004          # the plaza inlay, and each path, stand a hair proud of what they lie on


def _node(name, piece):
    K.node(name, "Root", (0, 0, 0))
    K.attach(name, piece)


def _kerbed(p, r):
    """A strip of asphalt with a kerb down both long sides."""
    x0, x1, z0, z1 = r
    p.box((x0, -0.6, z0), (x1, L.ROAD_TOP, z1), "asphalt")


def ground():
    K.node("Root", None, (0, 0, 0))
    x0, x1, z0, z1 = L.LAWN
    p = K.Piece(bevel=0.0)
    p.box((x0, -0.6, z0), (x1, L.LAWN_TOP, z1), "lawn")
    _node("Lawn", p)

    p = K.Piece(bevel=0.0)
    x0, x1, z0, z1 = L.PLAZA
    p.box((x0, -0.6, z0), (x1, L.PAVE_TOP, z1), "paving")
    with p.detail():
        for x in (x0 + 0.5, x1 - 0.7):                               # a darker band down each side, and two across
            p.box((x, L.PAVE_TOP, z0 + 0.3), (x + 0.2, L.PAVE_TOP + OVER, z1 - 0.3), "paving_d", 0.0)
        for z in (-6.2, 6.0):
            p.box((x0 + 0.7, L.PAVE_TOP, z), (x1 - 0.7, L.PAVE_TOP + OVER, z + 0.2), "paving_d", 0.0)
    _node("Plaza", p)

    p = K.Piece(bevel=0.0)
    for i, (a0, a1, b0, b1) in enumerate(L.PATHS):
        p.box((a0, -0.6, b0), (a1, L.PAVE_TOP + OVER * (i % 3), b1), "paving_d")
    _node("Paths", p)

    p = K.Piece(bevel=0.0)
    for r in L.ROADS:
        _kerbed(p, r)
    for a0, a1, b0, b1 in L.KERBS:
        p.box((a0, -0.6, b0), (a1, L.PAVE_TOP + 0.01, b1), "kerb")
    _node("Road", p)

    p = K.Piece(bevel=0.0)
    y = L.ROAD_TOP
    for a0, a1, b0, b1 in L.markings():
        p.box((a0, y, b0), (a1, y + OVER, b1), "marking")
    _node("RoadMarkings", p)

    p = K.Piece(bevel=0.0)
    for a0, a1, b0, b1 in L.GRAVEL:
        p.box((a0, -0.6, b0), (a1, L.LAWN_TOP + 0.03, b1), "gravel")
    for a0, a1, b0, b1 in L.HEDGES:
        p.box((a0, L.LAWN_TOP, b0), (a1, L.LAWN_TOP + 0.95, b1), "hedge", 0.08)
    _node("Margins", p)

    p = K.Piece(bevel=0.0)
    for x, z in L.PLANTERS:
        p.box((x - 0.9, L.PAVE_TOP, z - 0.9), (x + 0.9, 0.46, z + 0.9), "concrete", 0.02)
        p.box((x - 0.78, 0.46, z - 0.78), (x + 0.78, 0.48, z + 0.78), "trunk", 0.0)
        for sz in (-1, 1):                                          # a timber seat along two sides
            for k in range(4):
                p.box((x - 0.9, 0.42, z + sz * (0.98 + 0.11 * k) - 0.045), (x + 0.9, 0.46, z + sz * (0.98 + 0.11 * k) + 0.045), "wood", 0.0)
            for sx in (-0.7, 0.7):
                p.box((x + sx - 0.04, L.PAVE_TOP, z + sz * 1.15 - 0.2), (x + sx + 0.04, 0.42, z + sz * 1.15 + 0.2), "steel_d", 0.0)
    _node("Planters", p)

    p = K.Piece(bevel=0.0)
    q = K.Piece(bevel=0.0)
    for x, z in L.BOLLARDS:
        p.cyl((x, L.PAVE_TOP, z), (x, 0.86, z), 0.075, "steel_d", 12)
        p.cyl((x, 0.94, z), (x, 0.97, z), 0.085, "steel_d", 12)
        q.cyl((x, 0.86, z), (x, 0.94, z), 0.066, "lamp", 12)
    _node("Bollards", p)
    _node("BollardLamps", q)
    return dict(expect_nodes=["Root", "Lawn", "Plaza", "Paths", "Road", "RoadMarkings", "Margins", "Planters", "Bollards", "BollardLamps"])
