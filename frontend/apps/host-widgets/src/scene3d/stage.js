// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as T from 'three';
import { build } from './geometry.js';

const palette = [0x50aedd, 0x32bca7, 0xedbc69, 0xf18852];

export function mount(canvas, scene, dark, pins, hover, choose) {
  const gl = canvas.getContext('webgl2', { alpha: true, antialias: true, powerPreference: 'low-power' });
  if (!gl) throw new Error('WebGL2');
  const renderer = new T.WebGLRenderer({ canvas, context: gl, alpha: true, antialias: true });
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 1.5));
  const world = new T.Scene();
  world.add(new T.HemisphereLight(0xeff9ff, 0x8ba2b5, dark ? 1.02 : 1.38));
  function light(color, power, x, y, z) {
    const sun = new T.DirectionalLight(color, power);
    sun.position.set(x, y, z);
    world.add(sun);
    return sun;
  }
  const keyLight = light(0xfff5e8, 2.2, -4, 8, 4);
  light(0xc2eaff, dark ? 1.9 : 1.6, 3, 4, -6);
  light(0xccefff, 0.6, 5, 1, 4);
  const { instruments, map, tower } = build(world, scene, dark);
  // The rigid shell casts once. Liquid, shaft and dial can move without
  // leaving a frozen silhouette or requiring a second scene pass per frame.
  renderer.shadowMap.enabled = true;
  renderer.shadowMap.type = T.PCFShadowMap;
  renderer.shadowMap.autoUpdate = false;
  renderer.shadowMap.needsUpdate = true;
  keyLight.castShadow = true;
  keyLight.shadow.mapSize.set(1024, 1024);
  Object.assign(keyLight.shadow.camera, { left: -7, right: 7, bottom: -6, top: 8, near: 0.1, far: 21 });
  keyLight.shadow.camera.updateProjectionMatrix();
  keyLight.shadow.normalBias = 0.035;
  keyLight.shadow.radius = 4;
  keyLight.shadow.intensity = 0.49;
  world.traverse((o) => {
    if (o.isMesh && !o.material.transparent) o.castShadow = o.receiveShadow = true;
  });
  for (const { rotor, needle, liquid } of instruments) {
    for (const object of [rotor, needle, liquid])
      object?.traverse((o) => {
        o.castShadow = false;
      });
  }
  const camera = new T.OrthographicCamera(-1, 1, 1, -1, 0.1, 100);
  const centre = new T.Vector3(0, tower ? 3.43 : 2.23, 0);
  const aim = centre.clone(),
    goal = centre.clone(),
    pos = new T.Vector3();
  const ray = new T.Raycaster(),
    pointer = new T.Vector2();
  let width = 0,
    height = 0,
    frame = 0,
    visible = true,
    disposed = false;
  let moving = false,
    focus = null,
    zoom = 1,
    rpm = 0,
    phase = 0,
    previous = 0,
    drift = 0;
  const ready = () => visible && !document.hidden && width > 0 && height > 0 && !disposed;
  function invalidate() {
    if (ready() && !frame) frame = requestAnimationFrame(draw);
  }
  function visibility() {
    previous = 0;
    if (!ready()) {
      cancelAnimationFrame(frame);
      frame = 0;
    } else invalidate();
    canvas.parentElement?.toggleAttribute('data-hidden', !ready());
  }
  const intersection = new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    visibility();
  });
  intersection.observe(canvas);
  document.addEventListener('visibilitychange', visibility);
  const resize = new ResizeObserver(() => {
    width = canvas.clientWidth;
    height = canvas.clientHeight;
    if (width && height) renderer.setSize(width, height, false);
    visibility();
  });
  resize.observe(canvas);

  function draw(time) {
    frame = 0;
    if (!ready()) return;
    const dt = previous ? (time - previous) / 1000 : 0;
    previous = time;
    const targetZoom = focus ? (tower ? 1.74 : 1.58) : 1;
    const k = moving ? 1 - Math.exp(-dt * 6) : 1;
    aim.lerp(goal, k);
    zoom += (targetZoom - zoom) * k;
    const flying = aim.distanceToSquared(goal) > 0.000001 || Math.abs(targetZoom - zoom) > 0.0001;
    if (!flying) {
      aim.copy(goal);
      zoom = targetZoom;
    }
    // A single gentle establishing move settles to a still frame.
    if (moving && !focus) drift = Math.min(1, drift + dt / 16);
    const angle = (tower ? 0.38 : -0.45) + 0.104 * Math.sin((drift * Math.PI) / 2);
    const h = Math.max(tower ? 9.85 : 7.75, ((tower ? 11.75 : 12.85) * height) / width) / zoom;
    camera.top = h / 2;
    camera.bottom = -h / 2;
    camera.right = (h * 0.5 * width) / height;
    camera.left = -camera.right;
    camera.position.set(20 * Math.sin(angle), tower ? 6.7 : 7.6, 20 * Math.cos(angle)).add(aim);
    camera.lookAt(aim);
    camera.updateProjectionMatrix();
    if (moving && rpm) {
      phase = (phase + (rpm * dt * Math.PI) / 30) % (2 * Math.PI);
      for (const { rotor } of instruments) if (rotor) rotor.rotation.x = phase;
    }
    renderer.render(world, camera);
    instruments.forEach(({ anchor }, i) => {
      pos.copy(anchor).project(camera);
      const x = ((1 + pos.x) * width) / 2,
        y = ((1 - pos.y) * height) / 2;
      const pin = pins[i];
      pin.style.transform = 'translate(' + x + 'px,' + y + 'px)';
      const span = pin.firstElementChild;
      if (span) {
        const w = span.offsetWidth;
        span.style.left = Math.max(5 - x, Math.min(-w / 2, width - x - w - 5)) + 'px';
        span.style.top = (y < 50 || (!tower && width < 500 && pin.dataset.alarm === 'true') ? 17 : -47) + 'px';
      }
    });
    if (moving && (rpm || flying || (!focus && drift < 1))) invalidate();
    else previous = 0;
  }
  function hit(e) {
    const rect = canvas.getBoundingClientRect();
    pointer.set(((e.clientX - rect.left) / rect.width) * 2 - 1, 1 - ((e.clientY - rect.top) / rect.height) * 2);
    ray.setFromCamera(pointer, camera);
    let obj = ray.intersectObjects(world.children)[0]?.object;
    while (obj && !obj.userData.part) obj = obj.parent;
    return obj?.userData.part ?? null;
  }
  function pointed(e) {
    const id = hit(e);
    canvas.style.cursor = id ? 'pointer' : '';
    hover(id);
  }
  function clicked(e) {
    const id = hit(e);
    if (id) choose(id);
  }
  function left() {
    hover(null);
  }
  canvas.addEventListener('pointermove', pointed);
  canvas.addEventListener('pointerleave', left);
  canvas.addEventListener('click', clicked);

  let lastVisual;
  return {
    update(rows, id, motion) {
      // Timestamps can refresh without changing a single pixel. CSS handles
      // the alarm pulse. Wake for mesh changes or new label bounds only.
      const visual = JSON.stringify([id, motion, rows.map((r, i) => [r.value, pins[i].textContent])]);
      if (visual === lastVisual) return;
      lastVisual = visual;
      focus = id;
      moving = motion;
      goal.copy(centre);
      rpm = 0;
      rows.forEach(({ value, band, effect, id }, i) => {
        const { tint, liquid, rotor, anchor, lamp, needle } = instruments[i];
        if (focus === id) goal.copy(anchor);
        const unknown = value === null;
        const color = unknown
          ? 0x828a99
          : effect === 'spin' || effect === 'pressure'
            ? 0x1189aa
            : effect === 'fill'
              ? 0x75f4f9
              : palette[band];
        tint.color.setHex(color);
        if (effect === 'glow') {
          lamp.intensity = unknown ? 0 : Math.max(0, Math.min(2, (value - 45) / 24));
          tint.emissive.copy(tint.color);
          tint.emissiveIntensity = unknown ? 0 : Math.min(2, Math.max(0, value / 60));
        }
        if (needle) {
          needle.visible = !unknown && value >= 0 && value <= 10;
          needle.rotation.z = (5 - value) * Math.PI * 0.15;
        }
        if (rotor) rpm = value ?? 0;
        if (liquid) {
          liquid.visible = !unknown && value > 0;
          liquid.scale.y = unknown ? 0 : Math.max(0, Math.min(100, value)) * 0.0303;
        }
      });
      invalidate();
    },
    dispose() {
      disposed = true;
      cancelAnimationFrame(frame);
      document.removeEventListener('visibilitychange', visibility);
      intersection.disconnect();
      resize.disconnect();
      canvas.removeEventListener('pointermove', pointed);
      canvas.removeEventListener('pointerleave', left);
      canvas.removeEventListener('click', clicked);
      const resources = new Set([map]);
      world.traverse((o) => {
        if (o.isMesh) {
          resources.add(o.geometry);
          resources.add(o.material);
        }
      });
      resources.forEach((r) => r.dispose());
      keyLight.shadow.dispose();
      world.clear();
      renderer.dispose();
      if (!gl.isContextLost()) renderer.forceContextLoss();
    },
  };
}
