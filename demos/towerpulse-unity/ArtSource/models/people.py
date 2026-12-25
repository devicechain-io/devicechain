# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
Office workers: smooth simplified figures of our own design, built as a skeleton of joints with tapered limbs over it. No faces.

  person_standing_a .. _d   1.70 to 1.80 m, origin on the floor between the feet: at ease, arms folded, holding a tablet, talking with a hand
  person_seated_a .. _c     origin on the floor under the pelvis, so it drops onto a chair placed at the same X, Z (seat top 0.50 m):
                            typing, leaning back, leaning in on an elbow
  person_walking_a          mid-stride, for a still background

All face +Z. Every figure uses the same material slots (M_Shirt_Teal, M_Trousers_Navy, M_Skin_A, M_Hair_Dark, M_Shoe); the scene builder dresses
each placed person from a wardrobe, so no two neighbours match. Each is Root / Body.
"""
import towerpulse_kit as K

SKIN, HAIR, SHIRT, TROUSERS, SHOE = "skin_a", "hair_a", "shirt_a", "trousers_a", "shoe"


def _add(a, b):
    return tuple(x + y for x, y in zip(a, b))


def _figure(j, long_hair=False, stout=1.0, height=1.0, sleeves=True, extra=None):
    """j: pelvis, chest, neck, head, and l/r shoulder, elbow, hand, hip, knee, ankle, plus toe directions."""
    p = K.Piece(bevel=0.0)
    s = stout
    px, py, pz = j["pelvis"]
    cx, cy, cz = j["chest"]
    nx, ny, nz = j["neck"]

    def mid(t):
        return (px + (cx - px) * t, py + (cy - py) * t, pz + (cz - pz) * t)
    x, y, z = mid(0.0)
    p.loft([(x, y - 0.10, z, 0.130 * s, 0.095 * s), (x, y - 0.04, z, 0.165 * s, 0.118 * s), (x, y + 0.05, z, 0.160 * s, 0.112 * s), (x, y + 0.09, z, 0.150 * s, 0.105 * s)], TROUSERS, 12)
    rows = [(*mid(0.16), 0.158 * s, 0.112 * s), (*mid(0.42), 0.146 * s, 0.104 * s), (*mid(0.72), 0.165 * s, 0.116 * s), (*mid(1.0), 0.180, 0.118),
            (cx + (nx - cx) * 0.45, cy + (ny - cy) * 0.45, cz + (nz - cz) * 0.45, 0.170, 0.098), (cx + (nx - cx) * 0.8, cy + (ny - cy) * 0.8, cz + (nz - cz) * 0.8, 0.105, 0.075),
            (nx, ny, nz, 0.058, 0.056)]
    p.loft(rows, SHIRT, 12)
    hx, hy, hz = j["head"]
    p.limb([(nx, ny - 0.03, nz), (hx, hy - 0.06, hz - 0.01)], [0.048, 0.046], SKIN, 8)
    p.ellipsoid((hx, hy, hz), (0.076, 0.112, 0.094), SKIN, 3)
    p.ellipsoid((hx, hy + 0.030, hz - 0.018), (0.084, 0.098, 0.096), HAIR, 3)
    with p.detail():
        p.ellipsoid((hx, hy - 0.012, hz + 0.093), (0.013, 0.020, 0.016), SKIN, 1)
        for sx in (-1, 1):
            p.ellipsoid((hx + sx * 0.078, hy - 0.012, hz), (0.010, 0.026, 0.017), SKIN, 1)
    if long_hair:
        p.limb([(hx, hy + 0.04, hz - 0.06), (hx, hy - 0.08, hz - 0.085), (hx, hy - 0.19, hz - 0.085)], [0.075, 0.070, 0.040], HAIR, 8)
    for side in ("l", "r"):
        a, b, c = j[side + "shoulder"], j[side + "elbow"], j[side + "hand"]
        w = tuple(b[i] + (c[i] - b[i]) * 0.86 for i in range(3))
        p.ellipsoid(a, (0.060, 0.058, 0.060), SHIRT, 1)
        p.limb([a, tuple((a[i] + b[i]) / 2 for i in range(3)), b], [0.054, 0.050, 0.043], SHIRT, 8)
        p.ellipsoid(b, (0.043, 0.043, 0.043), SHIRT, 1)
        p.limb([b, w], [0.042, 0.031], SHIRT if sleeves else SKIN, 8)
        p.ellipsoid(c, (0.036, 0.044, 0.044), SKIN, 1)
        h, k, an = j[side + "hip"], j[side + "knee"], j[side + "ankle"]
        p.limb([h, tuple((h[i] + k[i]) / 2 for i in range(3)), k], [0.086 * s, 0.076 * s, 0.058], TROUSERS, 8)
        p.ellipsoid(k, (0.059, 0.059, 0.059), TROUSERS, 1)
        p.limb([k, an], [0.057, 0.046], TROUSERS, 8)
        tx, tz = j.get(side + "toe", (0.0, 1.0))
        f = (an[0] + tx * 0.055, an[1] - 0.045, an[2] + tz * 0.055)
        p.obox(f, (tx, 0, tz), (0, 1, 0), 0.26, 0.07, 0.092, SHOE)
        p.ellipsoid((f[0] + tx * 0.10, f[1] - 0.004, f[2] + tz * 0.10), (0.047, 0.034, 0.055), SHOE, 1)
    if extra:
        extra(p)
    if height != 1.0:
        for v in p.bm.verts:
            v.co *= height
    K.node("Root", None, (0, 0, 0))
    K.node("Body", "Root", (0, 0, 0))
    K.attach("Body", p, smooth_angle=70)
    return dict(expect_nodes=["Root", "Body"])


def _stand(**over):
    j = dict(pelvis=(0, 0.93, 0), chest=(0, 1.32, 0.01), neck=(0, 1.50, 0.0), head=(0, 1.635, 0.02),
             lshoulder=(-0.195, 1.41, 0.0), rshoulder=(0.195, 1.41, 0.0),
             lelbow=(-0.255, 1.13, -0.03), relbow=(0.255, 1.13, -0.03), lhand=(-0.245, 0.88, 0.06), rhand=(0.245, 0.88, 0.06),
             lhip=(-0.085, 0.90, 0), rhip=(0.085, 0.90, 0), lknee=(-0.105, 0.50, 0.015), rknee=(0.105, 0.50, 0.015),
             lankle=(-0.115, 0.08, -0.03), rankle=(0.125, 0.08, -0.03), ltoe=(-0.22, 0.975), rtoe=(0.22, 0.975))
    j.update(over)
    return j


def standing(variant):
    if variant == "a":        # at ease, weight on one leg, a hand in a pocket
        return _figure(_stand(pelvis=(0.03, 0.93, 0), rhip=(0.115, 0.90, 0), lhip=(-0.055, 0.90, 0), lknee=(-0.12, 0.50, 0.06), lankle=(-0.17, 0.08, 0.05),
                              ltoe=(-0.45, 0.89), rhand=(0.19, 0.92, 0.07), relbow=(0.29, 1.14, -0.07)))
    if variant == "b":        # arms folded, listening
        return _figure(_stand(lelbow=(-0.265, 1.14, 0.05), relbow=(0.265, 1.14, 0.05), lhand=(0.09, 1.20, 0.17), rhand=(-0.09, 1.16, 0.16), head=(0.01, 1.63, 0.035)),
                       long_hair=True, stout=0.94, height=0.96)
    if variant == "c":        # reading from a tablet
        def tablet(p):
            p.obox((0.02, 1.13, 0.31), (1, 0, 0), (0, 0.75, 0.66), 0.25, 0.19, 0.012, "steel_d")
            p.obox((0.02, 1.137, 0.302), (1, 0, 0), (0, 0.75, 0.66), 0.23, 0.17, 0.004, "screen_on")
        return _figure(_stand(head=(0, 1.62, 0.05), lelbow=(-0.24, 1.13, 0.04), relbow=(0.24, 1.13, 0.04), lhand=(-0.11, 1.10, 0.28), rhand=(0.14, 1.12, 0.28)),
                       stout=1.08, height=1.02, extra=tablet)
    # d: talking with an open hand
    return _figure(_stand(lelbow=(-0.27, 1.15, 0.06), lhand=(-0.27, 1.24, 0.30), relbow=(0.25, 1.13, -0.02), rhand=(0.23, 0.92, 0.12), head=(-0.015, 1.64, 0.02),
                          rknee=(0.11, 0.50, 0.05), rankle=(0.16, 0.08, 0.06)), sleeves=False)


def walking():
    return _figure(_stand(lknee=(-0.09, 0.52, 0.16), lankle=(-0.09, 0.10, 0.27), rknee=(0.09, 0.50, -0.03), rankle=(0.09, 0.13, -0.33), ltoe=(0, 1), rtoe=(0, 1),
                          lelbow=(-0.25, 1.14, -0.13), lhand=(-0.24, 0.92, -0.10), relbow=(0.25, 1.14, 0.06), rhand=(0.23, 0.95, 0.22)))


def _sit(**over):
    j = dict(pelvis=(0, 0.61, -0.03), chest=(0, 0.98, -0.02), neck=(0, 1.16, -0.01), head=(0, 1.295, 0.03),
             lshoulder=(-0.195, 1.07, -0.02), rshoulder=(0.195, 1.07, -0.02), lelbow=(-0.25, 0.83, 0.07), relbow=(0.25, 0.83, 0.07),
             lhand=(-0.13, 0.80, 0.36), rhand=(0.14, 0.80, 0.36), lhip=(-0.09, 0.585, 0), rhip=(0.09, 0.585, 0),
             lknee=(-0.12, 0.555, 0.42), rknee=(0.12, 0.555, 0.42), lankle=(-0.12, 0.08, 0.36), rankle=(0.13, 0.08, 0.42), ltoe=(0, 1), rtoe=(0.1, 0.995))
    j.update(over)
    return j


def seated(variant):
    if variant == "a":        # typing
        return _figure(_sit())
    if variant == "b":        # leaning back, hands in the lap, one leg forward
        return _figure(_sit(chest=(0, 0.97, -0.09), neck=(0, 1.15, -0.11), head=(0.01, 1.285, -0.08), lshoulder=(-0.195, 1.06, -0.09), rshoulder=(0.195, 1.06, -0.09),
                            lelbow=(-0.27, 0.81, -0.05), relbow=(0.27, 0.81, -0.05), lhand=(-0.06, 0.72, 0.15), rhand=(0.07, 0.74, 0.16), lankle=(-0.13, 0.08, 0.55)),
                       long_hair=True, stout=0.94)
    # c: leaning in, one forearm on the table, the other hand at the chin
    return _figure(_sit(chest=(0, 0.96, 0.05), neck=(0, 1.13, 0.09), head=(0.02, 1.255, 0.15), lshoulder=(-0.195, 1.04, 0.05), rshoulder=(0.195, 1.04, 0.05),
                        lelbow=(-0.27, 0.80, 0.18), lhand=(-0.02, 0.80, 0.38), relbow=(0.24, 0.81, 0.27), rhand=(0.07, 1.13, 0.24)), stout=1.06, sleeves=False)
