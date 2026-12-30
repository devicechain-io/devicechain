// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The stacked building in three.js. This module, and three.js with it, is loaded when someone opens the
// view and never before. It draws what geometry.ts says and decides nothing itself.
import * as T from 'three';
import { openViewport } from '@devicechain/host-widgets/viewport3d/viewport.js';
import { housingOf, partOf, partsOf, placeOf, squeezeOf } from './bodies';
import { STILL, aimAt, axesOf, detailsOf, distanceOf, levelsOf, pickAt, shapeOf, subjectOf, toWorld } from './geometry';
import { dashOf, middleOfTube, tubeParts } from './pipes';
import { wallsOf } from './walls';

/** How high the walls stand while the floors are pulled apart, as a part of the building's size. */
const KERB = 0.012;

/** Metres between the top of a wall and the floor above: at the same height the two would flicker. */
const GAP = 0.1;
/** The width of a small dot on the screen. */
const DOT = 9;
/** A small dot is hard to hit: this near on the screen is on it. */
const REACH = 10;

const triangulate = (ring) => {
  const points = ring.map(({ x, y }) => new T.Vector2(x, y));
  return T.ShapeUtils.triangulateShape(points, []);
};

const geometryOf = ({ position, shade }, coloured) => {
  const geometry = new T.BufferGeometry();
  geometry.setAttribute('position', new T.BufferAttribute(position, 3));
  const color = new Float32Array(position.length);
  if (!coloured) shade.forEach((s, i) => color.fill(s, i * 3, i * 3 + 3));
  geometry.setAttribute('color', new T.BufferAttribute(color, 3));
  return geometry;
};

const DOTS = {
  vertexShader: `attribute vec3 color; attribute float hollow; uniform float size; uniform float lead; varying vec3 tint; varying float ring;
    void main() { tint = color; ring = hollow; gl_PointSize = size; vec4 eye = modelViewMatrix * vec4(position, 1.0); gl_Position = projectionMatrix * eye;
      // A dot faces the viewer: half of it would sink into the floor it lies on.
      vec4 before = projectionMatrix * vec4(eye.xy, eye.z + lead, 1.0); gl_Position.z = before.z / before.w * gl_Position.w; }`,
  fragmentShader: `uniform vec3 edge; varying vec3 tint; varying float ring;
    void main() {
      float far = length(gl_PointCoord - 0.5) * 2.0;
      if (far > 1.0) discard;
      gl_FragColor = vec4(far > 0.74 || (ring > 0.5 && far < 0.42) ? edge : tint, 1.0);
      #include <colorspace_fragment>
    }`,
};

export function mount(canvas, onFrame) {
  const viewport = openViewport(canvas, draw);
  const world = new T.Scene();
  const camera = new T.PerspectiveCamera(30, 1, 1, 1000);
  const basic = (more) => new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, ...more });
  const ground = basic(), wall = basic(), glass = basic({ transparent: true, opacity: 0.4, depthWrite: false, forceSinglePass: true });
  const dotMaterial = new T.ShaderMaterial({ ...DOTS, uniforms: { size: { value: 9 }, lead: { value: 0 }, edge: { value: new T.Color() } } });
  const dots = new T.Points(new T.BufferGeometry(), dotMaterial);
  dots.frustumCulled = false;
  world.add(dots);
  // Equipment is the only thing here with light on it: it is turned every way, so its shade cannot be written down.
  const metal = new T.MeshLambertMaterial({ vertexColors: true, flatShading: true, side: T.DoubleSide });
  const plateMaterial = new T.MeshBasicMaterial();
  const plate = new T.Mesh(new T.BoxGeometry(1, 1, 1), plateMaterial);
  const sun = new T.DirectionalLight(0xffffff, 1.9);
  sun.position.set(-0.5, 1, 0.75);
  world.add(plate, new T.AmbientLight(0xffffff, 1.7), sun);
  const forms = new Map();
  /** One mesh for everything of the same form: { mesh, items: [{ body, from, to }] }. For a part of a pipe it is { pipe, ...part }. */
  let sets = [];
  /** The pipes that are drawn. */
  let runs = [];
  let stood = '';
  let places = new Map();

  let state = null;
  let floors = [];
  let drawn = [];
  let goal = null;
  let now = null;
  let hand = { ...STILL };
  let levels = [];
  let painted = '';
  let shown = '';
  let size = [0, 0];
  const point = new T.Vector3();
  // Used again for every part of every pipe: there are thousands while the floors move.
  const start = new T.Vector3(), along = new T.Vector3(), across = new T.Vector3(), turned = new T.Quaternion(), laid = new T.Matrix4(), UP = new T.Vector3(0, 1, 0);

  function build() {
    for (const { ground: g, walls } of drawn) {
      world.remove(g, walls);
      g.geometry.dispose();
      walls.geometry.dispose();
    }
    drawn = floors.map((floor) => {
      const shape = shapeOf(floor, wallsOf(floor.rooms), state.extent, triangulate);
      const item = { shape, ground: new T.Mesh(geometryOf(shape.ground, true), ground), walls: new T.Mesh(geometryOf(shape.walls, false), wall), level: null, rise: null };
      world.add(item.ground, item.walls);
      return item;
    });
  }

  function paint() {
    const { palette, chosen, rooms } = state;
    const colors = Object.fromEntries(Object.entries(palette).map(([name, rgb]) => [name, new T.Color().setRGB(...rgb, T.SRGBColorSpace)]));
    wall.color.copy(colors.wall);
    glass.color.copy(colors.wall);
    dotMaterial.uniforms.edge.value.copy(colors.card);
    drawn.forEach(({ shape, ground: mesh }, i) => {
      const color = mesh.geometry.getAttribute('color');
      const mine = floors[i].key === chosen.floor;
      const fill = (from, to, tint) => {
        for (let v = from; v < to; v++) color.setXYZ(v, tint.r * shape.ground.shade[v], tint.g * shape.ground.shade[v], tint.b * shape.ground.shade[v]);
      };
      for (const { key, start, count } of shape.rooms) {
        const alarm = rooms.get(key);
        fill(start, start + count, mine && key === chosen.room ? (alarm === 'alarm' ? colors.chosenAlarm : colors.chosen) : alarm ? colors[alarm] : mine ? colors.room : colors.other);
      }
      fill(shape.edge, color.count, mine ? colors.primary : colors.wall);
      color.needsUpdate = true;
    });
  }

  function scatter() {
    const { dots: list, extent, palette } = state;
    const tint = (rgb) => new T.Color().setRGB(...rgb, T.SRGBColorSpace);
    const colors = { reporting: tint(palette.primary), silent: tint(palette.quiet), warning: tint(palette.warningMark), alarm: tint(palette.alarmMark) };
    const of = (width, value) => new T.BufferAttribute(new Float32Array(list.flatMap(value)), width);
    dots.geometry.dispose();
    dots.geometry = new T.BufferGeometry();
    dots.geometry.setAttribute('position', of(3, ({ floor, point: { x, y, z } }) => {
      const i = floors.findIndex(({ key }) => key === floor);
      return toWorld([x, y], levels[i] + lift(z), extent);
    }));
    dots.geometry.setAttribute('color', of(3, (d) => colors[d.state].toArray()));
    dots.geometry.setAttribute('hollow', of(1, (d) => [Number(d.state === 'silent')]));
    dots.visible = list.length > 0;
  }

  const formOf = (name, make) => {
    if (!forms.has(name)) forms.set(name, geometryOf(make(name), false));
    return forms.get(name);
  };
  const LOOKS = { running: 'primary', stopped: 'ink', fault: 'alarmMark', unknown: 'card' };

  /** Puts the pieces that are seen into one mesh for each form. Answers how many triangles they take. */
  function equip() {
    for (const { mesh } of sets) { world.remove(mesh); mesh.dispose(); }
    const { bodies, pipes, kind, chosen, limits, palette } = state;
    // On the other floors of a whole building they are behind walls.
    const isSeen = ({ floorKey }) => (floorKey === chosen.floor || (kind !== 'full' && limits.everywhere)) && floors.some(({ key }) => key === floorKey);
    const groups = new Map();
    const add = (geometry, item) => { if (!groups.has(geometry)) groups.set(geometry, []); groups.get(geometry).push(item); };
    for (const body of bodies) {
      if (!isSeen(body)) continue;
      add(formOf(body.kind, housingOf), { body, from: 0, to: 1, tint: body.key === chosen.equipment ? 'chosenSteel' : 'steel' });
      for (const { part, from, to } of partsOf(body)) add(formOf(part, partOf), { body, from, to, tint: LOOKS[body.look] });
    }
    runs = pipes.filter(isSeen);
    const dash = dashOf(runs);
    for (const pipe of runs) {
      const chosenOne = pipe.key === chosen.equipment;
      for (const part of tubeParts(pipe, dash, chosenOne)) {
        const own = part.part !== 'tube' && part.part !== 'ball';
        add(formOf(part.part, partOf), { pipe, ...part, floor: floors.findIndex(({ key }) => key === pipe.floorKey), tint: own || pipe.look === 'fault' ? LOOKS[pipe.look] : chosenOne ? 'chosenSteel' : 'steel' });
      }
    }
    const tint = new T.Color();
    sets = [...groups].map(([geometry, items]) => {
      const mesh = new T.InstancedMesh(geometry, metal, items.length);
      mesh.frustumCulled = false;
      items.forEach((item, i) => mesh.setColorAt(i, tint.setRGB(...palette[item.tint], T.SRGBColorSpace)));
      world.add(mesh);
      return { mesh, items };
    });
    plateMaterial.color.setRGB(...palette.primary, T.SRGBColorSpace);
    stood = '';
    return sets.reduce((sum, { mesh, items }) => sum + (mesh.geometry.getAttribute('position').count / 3) * items.length, 0);
  }

  const squeezeAt = (heights, i) => (state.kind === 'full' ? 1 : squeezeOf(heights, i, floors[i].height));
  const spotOf = (body) => {
    const i = floors.findIndex(({ key }) => key === body.floorKey);
    const heights = drawn.map(({ level }) => level);
    return placeOf(body, heights[i], squeezeAt(heights, i), state.extent.centre);
  };
  /** Where a place of a pipe is in the world. */
  const spotOn = (target, [x, y, up], i, squeeze, lift) => target.set(x - state.extent.centre[0], drawn[i].level + up * squeeze + lift, state.extent.centre[1] - y);
  function lay({ from, to, lift: [low, high], wide, floor }, squeeze) {
    spotOn(start, from, floor, squeeze, low);
    spotOn(along, to, floor, squeeze, high).sub(start);
    const long = along.length();
    turned.setFromUnitVectors(UP, along.divideScalar(long || 1));
    return laid.compose(start, turned, across.set(wide, long, wide));
  }

  /** Stands them on their floors, where those are drawn now. */
  function stand() {
    const levelsNow = drawn.map(({ level }) => level);
    const heights = levelsNow.join();
    if (heights === stood) return;
    stood = heights;
    const squeezes = floors.map((_, i) => squeezeAt(levelsNow, i));
    const dummy = new T.Object3D();
    const put = ({ at: [x, y, z], turn, size: [w, h, d] }, from, to) => {
      dummy.position.set(x, y + from * h, z);
      dummy.rotation.y = turn;
      dummy.scale.set(w, (to - from) * h, d);
      dummy.updateMatrix();
      return dummy.matrix;
    };
    plate.visible = false;
    places = new Map();
    for (const { mesh, items } of sets) {
      items.forEach((item, i) => {
        const { body, pipe, from, to } = item;
        if (pipe) {
          mesh.setMatrixAt(i, lay(item, squeezes[item.floor]));
          return;
        }
        const place = places.get(body.key) ?? spotOf(body);
        places.set(body.key, place);
        mesh.setMatrixAt(i, put(place, from, to));
        if (body.key !== state.chosen.equipment) return;
        plate.visible = true;
        plate.position.set(place.at[0], place.at[1] + 0.03, place.at[2]);
        plate.rotation.y = place.turn;
        plate.scale.set(place.size[0] + 0.4, 0.04, place.size[2] + 0.4);
      });
      mesh.instanceMatrix.needsUpdate = true;
      mesh.boundingSphere = null;
    }
    for (const { key, floorKey, way } of runs) {
      const i = floors.findIndex((floor) => floor.key === floorKey);
      places.set(key, { at: spotOn(start, middleOfTube(way), i, squeezes[i], 0).toArray(), size: [0, 0, 0] });
    }
  }

  /** Pulled apart, a floor is flat: what hangs on it lies on it. */
  const lift = (z) => (state.kind === 'full' ? z : 0);

  /** Where in the picture a point of the world is, from the upper left. */
  const onScreen = (place) => {
    point.set(...place).project(camera);
    return [((1 + point.x) * size[0]) / 2, ((1 - point.y) * size[1]) / 2];
  };
  const sight = new T.Raycaster();
  /** Whether a floor or a wall that is drawn stands before a dot. Glass does not hide it. */
  const isHidden = (place, beside = () => false) => {
    const eye = camera.position;
    const way = new T.Vector3(...place).sub(eye);
    const distance = way.length();
    sight.set(eye, way.divideScalar(distance));
    // A dot is drawn this much nearer than it is, see DOTS.
    sight.far = distance - dotMaterial.uniforms.lead.value;
    return seenAlong().some((hit) => !beside(hit));
  };
  /** What the line of sight meets, the nearest first, through glass. */
  const seenAlong = () => {
    const solid = drawn.flatMap(({ ground: g, walls }) => [g, walls]).filter((mesh) => mesh.visible);
    return sight.intersectObjects([...solid, ...sets.map(({ mesh }) => mesh)], false).filter(({ object, face }) => [object.material].flat()[face.materialIndex] !== glass);
  };
  const itemOf = ({ object, instanceId }) => sets.find(({ mesh }) => mesh === object)?.items[instanceId];
  /** The piece of equipment or the pipe that is seen there, not one behind a wall or behind another. */
  function pieceAt(from, way) {
    sight.set(new T.Vector3(...from), new T.Vector3(...way).normalize());
    sight.far = Infinity;
    const [first] = seenAlong();
    const item = first && itemOf(first);
    return item?.body ?? item?.pipe;
  }
  /** A pipe is thin: the nearest one within reach that can be seen, also through other pipes. */
  function pipeBeside(left, top) {
    const levelsNow = drawn.map(({ level }) => level);
    return runs.map((pipe) => {
      const i = floors.findIndex(({ key }) => key === pipe.floorKey);
      const way = pipe.way.map((at) => spotOn(new T.Vector3(), at, i, squeezeAt(levelsNow, i), 0));
      const best = { pipe, far: Infinity, place: null };
      way.slice(1).forEach((to, n) => {
        const [[ax, ay], [bx, by]] = [onScreen(way[n]), onScreen(to)];
        const part = Math.max(0, Math.min(1, ((left - ax) * (bx - ax) + (top - ay) * (by - ay)) / ((bx - ax) ** 2 + (by - ay) ** 2 || 1)));
        const far = Math.hypot(ax + part * (bx - ax) - left, ay + part * (by - ay) - top);
        if (far < best.far) Object.assign(best, { far, place: way[n].clone().lerp(to, part) });
      });
      return best;
    }).filter(({ far }) => far < REACH).sort((a, b) => a.far - b.far).find(({ place }) => !isHidden(place, (hit) => itemOf(hit)?.pipe))?.pipe;
  }
  /** The nearest dot within reach that can be seen. */
  function dotAt(left, top) {
    if (!dotMaterial.visible) return null;
    return state.dots.map((d) => {
      const i = floors.findIndex(({ key }) => key === d.floor);
      const place = toWorld([d.point.x, d.point.y], drawn[i].level + lift(d.point.z), state.extent);
      const [x, y] = onScreen(place);
      return { d, place, far: Math.hypot(x - left, y - top) };
    }).filter(({ far }) => far < REACH).sort((a, b) => a.far - b.far).find(({ place }) => !isHidden(place))?.d ?? null;
  }

  const aim = () => {
    if (!state || !size[1]) return;
    goal = aimAt(subjectOf(floors, levels, state.kind, state.chosen, state.extent), state.kind, size[0] / size[1], hand);
  };

  function draw(seconds, width, height) {
    if (!state) return false;
    if (width !== size[0] || height !== size[1]) {
      size = [width, height];
      now = null;
      aim();
    }
    const k = now && state.motion ? 1 - Math.exp(-Math.min(0.1, seconds || 0.016) * 6) : 1;
    let moving = false, settling = false;
    const towards = (from, to, close) => {
      if (from === null || Math.abs(to - from) <= close) return to;
      if (k < 1) moving = true;
      return k < 1 ? from + (to - from) * k : to;
    };
    const near = goal.size / height;
    now ??= { ...goal };
    for (const key of Object.keys(goal)) now[key] = towards(now[key], goal[key], key === 'yaw' || key === 'pitch' ? 0.0005 : key === 'lens' ? 0.01 : near);
    drawn.forEach((item, i) => {
      item.level = towards(item.level, levels[i], near);
      settling ||= item.level !== levels[i];
      item.rise = towards(item.rise, state.kind === 'full' ? floors[i].height - GAP : Math.max(0.1, KERB * Math.sqrt(state.extent.width * state.extent.depth)), near);
      item.ground.position.y = item.level;
      item.walls.position.y = item.level;
      item.walls.scale.y = item.rise;
    });
    stand();
    // The dots stand on floors that are still on their way.
    dotMaterial.visible = !settling;

    const { towards: back } = axesOf(now);
    const distance = distanceOf(now);
    const reach = Math.hypot(state.extent.width, state.extent.depth) + Math.max(...levels) - Math.min(...levels) + Math.hypot(hand.right, hand.up) + 10;
    camera.fov = now.lens;
    camera.aspect = width / height;
    camera.near = Math.max(0.1, distance - reach);
    camera.far = distance + reach;
    camera.position.set(now.x + back[0] * distance, now.y + back[1] * distance, now.z + back[2] * distance);
    camera.lookAt(now.x, now.y, now.z);
    camera.updateProjectionMatrix();
    camera.updateMatrixWorld();
    dotMaterial.uniforms.size.value = DOT * viewport.renderer.getPixelRatio();
    dotMaterial.uniforms.lead.value = (DOT * now.size) / height / Math.tan(now.pitch) + 0.05;
    viewport.renderer.render(world, camera);
    const shapes = drawn;
    onFrame({
      floors, width, height,
      level: (i) => shapes[i].level,
      project(plan, up, i) {
        return onScreen(toWorld(plan, shapes[i].level + lift(up), state.extent));
      },
      towards: back,
      topOf(key) {
        const place = places.get(key);
        if (!place) return null;
        const { at: [x, y, z], size: [, high] } = place;
        return onScreen([x, y + high, z]);
      },
    });
    return moving;
  }

  return {
    update(next) {
      const look = JSON.stringify([next.kind, next.chosen, [...next.rooms], next.dots.map(({ floor, point, state: is }) => [floor, point, is]), next.bodies, next.pipes, next.palette, next.limits]);
      const before = state;
      state = next;
      if (look === shown && floors === next.floors) return;
      shown = look;
      const chosen = Math.max(0, next.floors.findIndex(({ key }) => key === next.chosen.floor));
      levels = levelsOf(next.floors, next.kind, chosen, next.extent);
      const rebuilt = floors !== next.floors;
      floors = next.floors;
      if (rebuilt) build();
      const colours = JSON.stringify([next.palette, next.chosen, [...next.rooms]]);
      if (rebuilt || colours !== painted) paint();
      painted = colours;
      const details = detailsOf(drawn.map(({ shape }) => shape), next.kind, chosen, { ...next.limits, triangles: next.limits.triangles - equip() });
      drawn.forEach(({ shape, ground: g, walls }, i) => {
        g.visible = details[i] !== 'hidden';
        g.geometry.setDrawRange(0, details[i] === 'rooms' ? shape.edge : shape.ground.shade.length);
        walls.visible = details[i] === 'all' || details[i] === 'outline';
        const { geometry } = walls;
        const all = shape.walls.shade.length;
        geometry.clearGroups();
        // The chosen floor is looked into from outside: its outer walls let you see through.
        const open = next.kind === 'full' && i === chosen;
        if (open) {
          geometry.addGroup(0, shape.outerWalls, 0);
          geometry.addGroup(shape.outerWalls, all - shape.outerWalls, 1);
        }
        walls.material = open ? [glass, wall] : wall;
        geometry.setDrawRange(0, details[i] === 'outline' ? shape.outerWalls : all);
      });
      scatter();
      if (rebuilt || !before || before.kind !== next.kind || (next.kind === 'full' && (before.chosen.floor !== next.chosen.floor || before.chosen.room !== next.chosen.room))) {
        hand = { ...hand, zoom: 1, right: 0, up: 0 };
        if (before?.kind !== next.kind) hand = { ...STILL };
      }
      aim();
      viewport.limitPixels(next.limits.maxPixelRatio);
      viewport.invalidate();
    },
    /** Turns and tilts by radians and moves by parts of the picture's height. */
    move({ yaw = 0, pitch = 0, zoom = 1, right = 0, up = 0, held = false }) {
      if (!goal) return;
      hand = {
        yaw: hand.yaw + yaw, pitch: hand.pitch + pitch, zoom: Math.min(30, Math.max(0.5, hand.zoom * zoom)),
        right: hand.right + right * 2 * goal.size, up: hand.up + up * 2 * goal.size,
      };
      aim();
      // A finger or mouse that holds the building is followed at once.
      if (held) now = { ...goal };
      viewport.invalidate();
    },
    reset() {
      hand = { ...STILL };
      aim();
      viewport.invalidate();
    },
    pick(left, top) {
      if (!now) return null;
      const dot = dotAt(left, top);
      if (dot) return { floor: dot.floor, room: dot.room, device: dot.token };
      const at = (depth) => new T.Vector3((left / size[0]) * 2 - 1, 1 - (top / size[1]) * 2, depth).unproject(camera);
      const from = at(-1), way = at(1).sub(from);
      const piece = pieceAt(from.toArray(), way.toArray()) ?? pipeBeside(left, top);
      if (piece) return { floor: piece.floorKey, room: piece.roomKey, equipment: piece.key };
      return pickAt(from.toArray(), way.toArray(), floors, drawn.map(({ level }, i) => level ?? levels[i]), state.kind, Math.max(0, floors.findIndex(({ key }) => key === state.chosen.floor)), state.extent);
    },
    dispose() {
      for (const { mesh } of sets) mesh.dispose();
      viewport.dispose(world, [ground, wall, glass, metal, ...forms.values()]);
    },
  };
}

