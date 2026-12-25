// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as T from 'three';
import { RoundedBoxGeometry } from 'three/addons/geometries/RoundedBoxGeometry.js';

// Model space is Y-up, with the open face towards +Z. Each instrument owns
// its pickable meshes, one material driven by telemetry and a label anchor.
export function build(world, scene, dark) {
  const material = (color, shininess = 35, specular = 0x34404a) => new T.MeshPhongMaterial({ color, shininess, specular });
  const ivory = material(0xe0e7e9);
  const steel = material(0x899fae, 42, 0x889eaa);
  const edge = material(0x526777, 48, 0x435763);
  const slate = material(0x233542);
  const rubber = material(0x0c1921, 16);
  const blue = material(0x126a82, 46);
  const copper = material(0xe78339);
  const glass = new T.MeshPhongMaterial({
    color: 0x95def4,
    transparent: true,
    opacity: 0.16,
    depthWrite: false,
    shininess: 82,
    specular: 0xffffff,
  });
  const water = material(0x04a4c3, 70, 0xd2ffff);
  const pi = Math.PI;
  const mesh = (parent, geo, mat, x, y, z) => {
    const m = new T.Mesh(geo, mat);
    m.position.set(x, y, z);
    parent.add(m);
    return m;
  };
  const cube = new T.BoxGeometry();
  function box(p, m, x, y, z, w, h, d, r = 0) {
    const o = mesh(p, r ? new RoundedBoxGeometry(w, h, d, 2, r) : cube, m, x, y, z);
    if (!r) o.scale.set(w, h, d);
    return o;
  }
  const cylinder = new T.CylinderGeometry(1, 1, 1, 48);
  function cyl(p, m, x, y, z, r, length, axis = 'y') {
    const o = mesh(p, cylinder, m, x, y, z);
    o.scale.set(r, length, r);
    if (axis === 'x') o.rotation.z = pi / 2;
    if (axis === 'z') o.rotation.x = pi / 2;
    return o;
  }
  const ball = new T.SphereGeometry(1, 40, 20);
  function dome(p, m, x, y, z, r, h) {
    const o = mesh(p, ball, m, x, y, z);
    o.scale.set(r, h, r);
    return o;
  }
  const group = (p, x, y, z) => {
    const g = new T.Group();
    g.position.set(x, y, z);
    p.add(g);
    return g;
  };
  // Baked radial occlusion under each contact. No shadow-map render pass.
  const paper = document.createElement('canvas');
  paper.width = paper.height = 128;
  const ctx = paper.getContext('2d');
  const gradient = ctx.createRadialGradient(64, 64, 0, 64, 64, 64);
  gradient.addColorStop(0, '#06131eff');
  gradient.addColorStop(0.5, '#07152391');
  gradient.addColorStop(1, '#07152300');
  ctx.fillStyle = gradient;
  ctx.fillRect(0, 0, 128, 128);
  const map = new T.CanvasTexture(paper);
  map.colorSpace = T.SRGBColorSpace;
  const plane = new T.PlaneGeometry();
  function shade(p, x, y, z, w, d, opacity = 0.55) {
    const o = mesh(p, plane, new T.MeshBasicMaterial({ map, transparent: true, opacity, depthWrite: false }), x, y, z);
    o.rotation.x = -pi / 2;
    o.scale.set(w, d, 1);
    o.raycast = () => {};
  }
  const tower = scene.parts[0].shape === 'room';
  shade(world, 0, -0.07, 0, 15, 6, dark ? 0.85 : 0.46);
  for (const x of [-3.5, 3.5]) shade(world, x, -0.05, 0.06, 6.6, 5.9, 0.67);
  shade(world, 0, -0.06, 0, 12, 4, 0.65);
  if (tower) {
    for (const floor of new Set(scene.parts.map((p) => p.floor))) {
      const y = (floor - 1) * 2.45;
      box(world, slate, 0, y + 0.06, 0, 9.98, 0.16, 3.38, 0.06);
      box(world, ivory, 0, y + 0.18, 0, 10, 0.16, 3.4, 0.05);
      for (const x of [-4.86, 4.86]) {
        box(world, edge, x, y + 0.88, -1.53, 0.15, 1.53, 0.15);
        box(world, glass, x, y + 0.87, 0, 0.04, 1.23, 3);
        box(world, steel, x, y + 1.5, 0, 0.12, 0.08, 3.3);
      }
    }
  } else {
    box(world, slate, 0, 0.23, 0, 10, 0.37, 3.7, 0.09);
    box(world, steel, 0, 0.45, 0, 10.06, 0.12, 3.76, 0.045);
    box(world, slate, 0, 0.53, 0, 9.8, 0.06, 3.54);
    for (const z of [-1.9, 1.9]) {
      box(world, rubber, 0, 0.24, z, 9.7, 0.16, 0.025);
      for (const x of [-4.7, -2.6, 0, 2.6, 4.7]) {
        cyl(world, steel, x, 0.24, z, 0.056, 0.065, 'z');
        cyl(world, steel, x, 0.58, z * 0.85, 0.066, 0.06);
      }
    }
  }
  function room(g, tint, id) {
    box(g, tint, 0, 0.02, 0, 3.14, 0.08, 3.04);
    box(g, tint, 0, 0.72, -1.48, 3.16, 1.46, 0.08);
    box(g, ivory, 0, 1.48, -1.48, 3.21, 0.09, 0.14);
    box(g, ivory, -1.58, 0.76, 0, 0.08, 1.53, 3.15);
    box(g, tint, 0, 0.14, 1.53, 3.12, 0.22, 0.055);
    box(g, glass, 0, 0.39, 1.54, 3.12, 0.48, 0.03);
    box(g, steel, 0, 0.64, 1.54, 3.12, 0.035, 0.048);
    for (const x of [-1.48, 1.48]) box(g, steel, x, 0.36, 1.54, 0.036, 0.57, 0.04);
    shade(g, 0, 0.067, 0, 3.4, 2.5, 0.53);
    if (id !== 'server' && id !== 'store') for (const x of [-0.56, 0.56]) shade(g, x, 0.068, 0.59, 1.08, 0.83, 0.46);
    if (id === 'server' || id === 'store') {
      for (const x of [-0.94, 0, 0.94]) {
        box(g, id === 'server' ? slate : ivory, x, 0.7, -0.38, 0.78, 1.26, 0.83, 0.04);
        shade(g, x, 0.068, -0.3, 1.47, 1.49, 0.56);
        for (let j = 0; j < 6; j++) {
          box(g, edge, x, 0.23 + j * 0.17, 0.047, 0.65, 0.085, 0.03);
          box(g, steel, x + 0.23, 0.23 + j * 0.17, 0.07, 0.083, 0.035, 0.018);
        }
      }
    } else {
      const meeting = id === 'meeting' || id === 'lobby';
      box(g, ivory, 0, 0.55, -0.14, 2.15, 0.1, meeting ? 1.04 : 0.68, 0.045);
      for (const x of [-0.88, 0.88]) box(g, edge, x, 0.28, -0.14, 0.08, 0.52, 0.56);
      for (const x of [-0.56, 0.56]) {
        if (!meeting) {
          box(g, slate, x, 0.91, -0.32, 0.76, 0.42, 0.06, 0.028);
          box(g, steel, x, 0.66, -0.32, 0.12, 0.21, 0.07);
          box(g, edge, x, 0.614, 0.05, 0.54, 0.03, 0.16);
        }
        for (const z of meeting ? [-0.95, 0.65] : [0.59]) {
          cyl(g, slate, x, 0.22, z, 0.054, 0.33);
          cyl(g, edge, x, 0.1, z, 0.21, 0.057);
          box(g, slate, x, 0.39, z, 0.42, 0.09, 0.42, 0.04);
          box(g, slate, x, 0.62, z + Math.sign(z) * 0.18, 0.43, 0.42, 0.09, 0.04);
        }
      }
      cyl(g, ivory, 1.22, 0.27, -1, 0.2, 0.42);
      for (let k = 0; k < 5; k++)
        dome(g, blue, 1.22 + 0.11 * Math.sin(k * 2), 0.62, -1 + 0.11 * Math.cos(k * 2), 0.092, 0.32).rotation.z =
          0.5 * Math.sin(k * 2);
    }
  }
  function motor(g, tint) {
    shade(g, 0, -0.99, 0, 3.9, 2.66);
    box(g, slate, 0, -0.87, 0, 2.67, 0.25, 1.88, 0.05);
    cyl(g, blue, 0, 0, 0, 0.81, 2.45, 'x');
    for (let i = 0; i < 30; i++) {
      const a = (i * 2 * pi) / 30;
      box(g, blue, 0, 0.85 * Math.cos(a), 0.85 * Math.sin(a), 1.75, 0.14, 0.059).rotation.x = a;
    }
    for (const x of [-1.04, 1.04]) {
      cyl(g, edge, x, 0, 0, 0.92, 0.24, 'x');
      cyl(g, steel, x, 0, 0, 0.928, 0.052, 'x');
      box(g, edge, x, -0.69, 0, 0.26, 0.32, 1.63, 0.04);
      for (let i = 0; i < 8; i++) {
        const a = (i * pi) / 4;
        cyl(g, steel, x * 1.19, 0.68 * Math.cos(a), 0.68 * Math.sin(a), 0.059, 0.07, 'x');
      }
    }
    cyl(g, blue, -1.32, 0, 0, 0.76, 0.19, 'x');
    cyl(g, rubber, -1.424, 0, 0, 0.62, 0.02, 'x');
    for (let i = -5; i <= 5; i++) box(g, edge, -1.45, i * 0.1, 0, 0.03, 0.035, 2 * Math.sqrt(0.36 - i * i * 0.01));
    box(g, blue, 0, 0.97, 0, 1.01, 0.42, 0.91, 0.065);
    box(g, steel, 0, 1.19, 0, 1.06, 0.066, 0.94, 0.03);
    box(g, tint, 0, 0.97, 0.46, 0.71, 0.22, 0.025);
    for (const x of [-0.42, 0.42]) for (const z of [-0.36, 0.36]) cyl(g, edge, x, 1.24, z, 0.042, 0.044);
  }
  function shaft(g, tint) {
    const rotor = group(g, 0, 0, 0);
    cyl(rotor, steel, 0, 0, 0, 0.19, 1.72, 'x');
    cyl(rotor, tint, -0.19, 0, 0, 0.34, 0.58, 'x');
    for (const x of [-0.51, 0.13]) cyl(rotor, slate, x, 0, 0, 0.38, 0.1, 'x');
    box(rotor, ivory, -0.19, 0.338, 0, 0.58, 0.015, 0.09);
    return rotor;
  }
  function bearing(g, tint) {
    shade(g, 0, -0.99, 0, 1.9, 2);
    box(g, edge, 0, -0.62, 0, 0.52, 0.71, 0.93, 0.065);
    box(g, steel, 0, -0.93, 0, 0.7, 0.15, 1.44, 0.05);
    cyl(g, tint, 0, 0, 0, 0.54, 0.49, 'x');
    for (const x of [-0.27, 0.27]) cyl(g, steel, x, 0, 0, 0.48, 0.066, 'x');
    cyl(g, slate, 0, 0.54, 0, 0.086, 0.1);
    for (const z of [-0.58, 0.58]) cyl(g, slate, 0, -0.82, z, 0.075, 0.1);
  }
  function pipe(g, tint) {
    shade(g, 0, -0.99, 0, 2.4, 2.94);
    box(g, blue, 0, -0.75, 0, 0.78, 0.45, 1.41, 0.06);
    cyl(g, blue, 0, 0, 0, 0.78, 0.82, 'x');
    for (const x of [-0.36, 0.36]) cyl(g, steel, x, 0, 0, 0.81, 0.07, 'x');
    cyl(g, edge, 0.96, 0, 0, 0.24, 1.14, 'x');
    for (const x of [0.63, 0.77, 1.38]) cyl(g, steel, x, 0, 0, 0.37, 0.112, 'x');
    const path = new T.CurvePath();
    const v = (...a) => new T.Vector3(...a);
    const line = (a, b) => path.add(new T.LineCurve3(v(...a), v(...b)));
    line([0, 0.52, 0], [0, 1.71, 0]);
    path.add(new T.QuadraticBezierCurve3(v(0, 1.71, 0), v(0, 2.19, 0), v(-0.48, 2.19, 0)));
    line([-0.48, 2.19, 0], [-4.45, 2.19, 0]);
    path.add(new T.QuadraticBezierCurve3(v(-4.45, 2.19, 0), v(-4.95, 2.19, 0), v(-4.95, 2.19, -0.5)));
    line([-4.95, 2.19, -0.5], [-4.95, 2.19, -1.15]);
    path.add(new T.QuadraticBezierCurve3(v(-4.95, 2.19, -1.15), v(-4.95, 2.19, -1.65), v(-4.95, 1.69, -1.65)));
    line([-4.95, 1.69, -1.65], [-4.95, -1, -1.65]);
    mesh(g, new T.TubeGeometry(path, 110, 0.185, 24, false), steel, 0, 0, 0);
    // Local 0–10 bar dial faces the open side of the skid.
    cyl(g, edge, 0, 0, 0.86, 0.316, 0.32, 'z');
    cyl(g, steel, 0, 0, 1.027, 0.35, 0.075, 'z');
    cyl(g, ivory, 0, 0, 1.069, 0.302, 0.025, 'z');
    for (let i = 0; i <= 10; i++) {
      const a = (i - 5) * Math.PI * 0.15;
      box(g, slate, 0.251 * Math.sin(a), 0.251 * Math.cos(a), 1.085, 0.018, 0.049, 0.012).rotation.z = -a;
    }
    const needle = group(g, 0, 0, 1.11);
    box(needle, rubber, 0, 0.1, 0, 0.025, 0.24, 0.023);
    cyl(g, copper, 0, 0, 1.12, 0.044, 0.038, 'z');
    for (const y of [0.94, 1.08]) cyl(g, edge, 0, y, 0, 0.32, 0.115);
    for (const x of [-3.9, -3.74, -1.97, -1.25, -0.66]) cyl(g, edge, x, 2.19, 0, 0.28, 0.105, 'x');
    cyl(g, tint, -1.61, 2.19, 0, 0.275, 0.6, 'x');
    cyl(g, edge, -1.61, 2.52, 0, 0.095, 0.51);
    mesh(g, new T.TorusGeometry(0.36, 0.048, 10, 40), copper, -1.61, 2.78, 0).rotation.x = pi / 2;
    for (let i = 0; i < 3; i++) box(g, copper, -1.61, 2.78, 0, 0.72, 0.046, 0.043).rotation.y = (i * pi) / 3;
    return needle;
  }
  function tank(g, tint) {
    shade(g, 0, 0.01, 0, 4.2, 3.85);
    cyl(g, slate, 0, 0.18, 0, 1.3, 0.35);
    dome(g, steel, 0, 0.62, 0, 1.22, 0.37);
    dome(g, steel, 0, 3.83, 0, 1.22, 0.48);
    cyl(g, glass, 0, 2.22, 0, 1.19, 3.21);
    const liquid = group(g, 0, 0.69, 0);
    cyl(liquid, water, 0, 0.5, 0, 1.16, 1);
    cyl(liquid, tint, 0, 1, 0, 1.166, 0.009);
    for (const y of [0.63, 3.82]) {
      cyl(g, edge, 0, y, 0, 1.26, 0.21);
      cyl(g, steel, 0, y, 0, 1.276, 0.12);
      for (let i = 0; i < 14; i++)
        cyl(g, slate, 1.211 * Math.sin(i * 0.449), y + 0.117, 1.211 * Math.cos(i * 0.449), 0.042, 0.08);
    }
    for (const x of [-1.2, 1.2]) box(g, steel, x, 2.21, 0, 0.048, 3.2, 0.12);
    cyl(g, edge, 0, 4.32, 0, 0.34, 0.29);
    cyl(g, steel, 0, 4.49, 0, 0.44, 0.085);
    for (let i = 0; i <= 20; i++) box(g, slate, 0, 0.8 + i * 0.142, 1.195, i % 5 ? 0.13 : 0.31, 0.024, 0.035);
    return liquid;
  }
  const instruments = scene.parts.map((part) => {
    const y = part.floor ? (part.floor - 1) * 2.45 + 0.26 : part.shape === 'tank' ? 0.56 : 1.56;
    const g = group(world, part.x, y, part.z);
    g.userData.part = part.id;
    const tint = material(0xa4b1bb);
    const lamp = part.effect === 'glow' ? new T.PointLight(0xff8d34, 0, 1.85) : null;
    if (lamp) {
      lamp.position.set(0, 0.29, 0.63);
      g.add(lamp);
    }
    let rotor, liquid, needle;
    const anchor = new T.Vector3(part.x, y, part.z);
    switch (part.shape) {
      case 'room':
        room(g, tint, part.id);
        anchor.y += 0.94;
        break;
      case 'motor':
        motor(g, tint);
        anchor.y += 0.97;
        anchor.z += 0.5;
        break;
      case 'shaft':
        rotor = shaft(g, tint);
        anchor.z += 0.28;
        break;
      case 'bearing':
        bearing(g, tint);
        anchor.y += 0.49;
        break;
      case 'pipe':
        needle = pipe(g, tint);
        anchor.y += 2.19;
        anchor.x -= 1.61;
        break;
      case 'tank':
        liquid = tank(g, tint);
        anchor.y += 2;
        anchor.z += 0.82;
        break;
    }
    return { g, tint, rotor, liquid, anchor, lamp, needle };
  });
  return { instruments, map, tower };
}
