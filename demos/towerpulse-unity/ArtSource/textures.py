# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
The Towerpulse surface maps, the leaf cluster and the sky, drawn by code (numpy and Pillow; no photographs, nothing downloaded).

  python textures.py [--out ../Assets/Towerpulse/Art/Textures]

A surface map tiles and holds two things for `Towerpulse/Campus Surface`: R, where the surface lies between its two colours, and
G, its height. Colours and the size of a pattern in metres live in `CampusMaterials.cs`. The same seed gives the same files.
"""
import math
import os
import sys

import numpy as np
from PIL import Image

N = 512


def rng(k):
    return np.random.default_rng(7000 + k)


def noise(k, power, n=N, stretch=(1.0, 1.0)):
    """Tileable noise with a 1/f^power spectrum, 0..1. `stretch` lengthens the grain along (v, u)."""
    f = np.fft.fft2(rng(k).standard_normal((n, n)))
    fy, fx = np.meshgrid(np.fft.fftfreq(n) * n * stretch[0], np.fft.fftfreq(n) * n * stretch[1], indexing="ij")
    r = np.sqrt(fx * fx + fy * fy)
    r[0, 0] = 1
    f *= r ** -power
    f[0, 0] = 0
    a = np.real(np.fft.ifft2(f))
    return np.clip(0.5 + a / (a.std() * 5.0), 0, 1)


def grid(n=N):
    return np.meshgrid((np.arange(n) + 0.5) / n, (np.arange(n) + 0.5) / n, indexing="ij")      # v, u


def save(out, name, tone, height):
    z = np.zeros_like(tone)
    a = (np.clip(np.stack([tone, height, z], -1), 0, 1) * 255).astype(np.uint8)
    Image.fromarray(a[::-1]).save(os.path.join(out, name + ".png"), optimize=True)


def courses(rows, cols, joint_v, joint_u, k, shift=0.5):
    """Running-bond courses: a random tone per unit, and the height (0 in the joints, soft edges)."""
    v, u = grid()
    r = np.floor(v * rows).astype(int)
    uu = u * cols + (r % 2) * shift
    c = np.floor(uu).astype(int) % cols
    tone = rng(k).random((rows, cols))[r, c]
    dv = np.minimum(v * rows % 1, 1 - v * rows % 1) / joint_v
    du = np.minimum(uu % 1, 1 - uu % 1) / joint_u
    return tone, np.clip(np.minimum(dv, du), 0, 1)


def surfaces(out):
    g = noise(1, 0.35)
    save(out, "grass", 0.55 * noise(2, 1.5) + 0.45 * g, g)
    tone, h = courses(8, 4, 0.035, 0.018, 3)
    save(out, "paving", h * (0.35 + 0.45 * tone + 0.35 * (noise(4, 0.9) - 0.5)), 0.85 * h + 0.15 * noise(5, 0.4))
    a = noise(6, 0.15)
    save(out, "asphalt", 0.5 * noise(7, 1.6) + 0.5 * a, a)
    tone, h = courses(12, 4, 0.13, 0.045, 8)
    save(out, "brick", h * (0.25 + 0.6 * tone + 0.35 * (noise(9, 0.7) - 0.3)), 0.8 * h + 0.2 * noise(10, 0.5))
    tone, h = courses(8, 1, 0.02, 0.004, 11, shift=0.37)
    grain = noise(12, 0.75, stretch=(1.0, 14.0))
    save(out, "wood", h * (0.2 + 0.4 * tone + 0.5 * grain), 0.8 * h + 0.2 * grain)
    v, u = grid()
    tile = (np.floor(v * 2) + np.floor(u * 2)) % 2
    weave = 0.5 + 0.25 * np.sin(2 * np.pi * 128 * np.where(tile > 0, u, v))
    save(out, "carpet", 0.35 + 0.18 * tile + 0.4 * (noise(13, 0.3) - 0.5) + 0.2 * (weave - 0.5), weave)
    p = noise(14, 0.2)
    save(out, "concrete", 0.75 * noise(15, 1.4) + 0.25 * p, 1 - np.clip((0.18 - p) * 6, 0, 1))
    fins = 0.5 + 0.5 * np.sin(2 * np.pi * 64 * u)
    tubes = np.clip(np.abs((v * 8) % 1 - 0.5) * 6, 0, 1)
    save(out, "coil", 0.7 * fins * tubes + 0.3 * noise(16, 1.2), 0.5 * fins + 0.5 * tubes)
    dv, du = np.minimum(v * 2 % 1, 1 - v * 2 % 1), np.minimum(u * 2 % 1, 1 - u * 2 % 1)
    h = np.clip(np.minimum(dv, du) / 0.02, 0, 1)
    save(out, "ceiling", h * 0.8 + 0.2 * noise(17, 0.1), h)
    # a neighbour's elevation: four storeys and eight bays, each window with its own blind and reflection
    r, c = np.floor(v * 4).astype(int), np.floor(u * 8).astype(int)
    lit = rng(18).random((4, 8))[r, c]
    fv, fu = v * 4 % 1, u * 8 % 1
    win = (fv > 0.28) & (fv < 0.86) & (fu > 0.1) & (fu < 0.9)
    blind = win & (fv > 0.86 - 0.5 * rng(19).random((4, 8))[r, c] ** 2)
    tone = np.where(win, np.where(blind, 0.55, 0.05 + 0.22 * lit * fv), 0.86 + 0.14 * noise(20, 1.0))
    save(out, "elevation", tone, np.where(win, 0.0, 1.0))


def leaves(out):
    """A cluster of leaves on a transparent ground, darker inside than at the rim."""
    n = 512
    a = np.zeros((n, n, 4))
    a[..., :3] = (0.20, 0.30, 0.10)
    v, u = np.meshgrid(np.arange(n), np.arange(n), indexing="ij")
    r = rng(40)
    for i in range(260):
        far = i / 260
        d, th = 0.40 * n * math.sqrt(r.random()) * (0.55 + 0.45 * (1 - far)) + 4, r.random() * 2 * math.pi
        cx, cy = n / 2 + d * math.cos(th), n / 2 + d * math.sin(th)
        ang, ln = th + (r.random() - 0.5) * 1.6, n * (0.035 + 0.02 * r.random())
        x, y = (u - cx) * math.cos(ang) + (v - cy) * math.sin(ang), -(u - cx) * math.sin(ang) + (v - cy) * math.cos(ang)
        w = 0.42 * ln * np.clip(1 - (x / ln) ** 2, 0, 1)
        inside = (np.abs(x) < ln) & (np.abs(y) < w)
        shade = (0.62 + 0.5 * far + 0.16 * (r.random() - 0.5)) * np.where(np.abs(y) < 0.05 * ln, 0.86, 1.0)
        col = np.array([0.42, 0.55, 0.20]) * (1 + 0.16 * (r.random(3) - 0.5))
        a[inside, :3] = (shade[..., None] * col)[inside]
        a[inside, 3] = 1
    Image.fromarray((np.clip(a, 0, 1) * 255).astype(np.uint8)).save(os.path.join(out, "leaves.png"), optimize=True)


def sky(out, w=2048, h=1024):
    """The afternoon sky for Skybox/Panoramic: fair-weather cloud on a flat layer seen in perspective, haze at the horizon."""
    v, u = np.meshgrid((np.arange(h) + 0.5) / h, (np.arange(w) + 0.5) / w, indexing="ij")
    lat, lon = (1 - v) * math.pi, (0.5 - u) * 2 * math.pi
    y, x, z = np.cos(lat), np.sin(lat) * np.cos(lon), np.sin(lat) * np.sin(lon)
    up = np.clip(y, 0, 1)
    haze, zenith = np.array([0.74, 0.80, 0.87]), np.array([0.25, 0.43, 0.74])
    c = haze + (zenith - haze) * (up ** 0.5)[..., None]
    sun = np.array([-0.549, 0.454, -0.702])
    s = np.clip(x * sun[0] + y * sun[1] + z * sun[2], 0, 1)
    c = c + np.array([1.0, 0.86, 0.66]) * (0.28 * s ** 8 + 0.35 * s ** 60)[..., None]
    tex = noise(50, 1.75, 1024)
    def layer(scale, off):
        q = 1.0 / (up + 0.10)
        a, b = ((z * q * scale + off) % 1 * 1024).astype(int) % 1024, ((x * q * scale + off) % 1 * 1024).astype(int) % 1024
        return tex[a, b]
    d = 0.7 * layer(0.11, 0.0) + 0.3 * layer(0.43, 0.31)
    cover = np.clip((d - 0.50) / 0.16, 0, 1) * np.clip((up - 0.02) / 0.16, 0, 1)
    lit = np.clip(1.06 - 0.9 * np.clip(d - 0.58, 0, 1) - 0.1 * (1 - s), 0, 1.1)
    c = c + (np.array([1.0, 0.975, 0.94]) * lit[..., None] - c) * (0.82 * cover)[..., None]
    c = np.where((y < 0)[..., None], haze, c)
    c += (rng(51).random((h, w, 1)) - 0.5) / 255                                     # dither: a smooth sky bands in 8 bits
    Image.fromarray((np.clip(c, 0, 1)[::-1] * 255 + 0.5).clip(0, 255).astype(np.uint8)).save(os.path.join(out, "sky_afternoon.png"), optimize=True)


if __name__ == "__main__":
    here = os.path.dirname(os.path.abspath(__file__))
    dst = sys.argv[sys.argv.index("--out") + 1] if "--out" in sys.argv else os.path.join(here, "..", "Assets", "Towerpulse", "Art", "Textures")
    os.makedirs(dst, exist_ok=True)
    surfaces(dst)
    leaves(dst)
    sky(dst)
    print("wrote", sorted(os.listdir(dst)))
