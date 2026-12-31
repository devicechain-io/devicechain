// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The worker inside the sandboxed frame. It is sent ahead of web-ifc (web-ifc/) in one classic
// script, so it imports nothing; `WebIFC` is there by the time a message arrives.

// web-ifc's WebAssembly defines its own memory, up to 4 GiB, and grows it through this function.
// It is capped here, before the reader is loaded, at 256 MiB.
const MOST_PAGES = 4096;
const grow = WebAssembly.Memory.prototype.grow;
WebAssembly.Memory.prototype.grow = function (pages) {
  if (this.buffer.byteLength / 65536 + pages > MOST_PAGES) throw new RangeError('the reader is at its memory limit');
  return grow.call(this, pages);
};

const SCHEMAS = ['IFC2X3', 'IFC4'];
const MOST_STOREYS = 200;
const MOST_SPACES = 10_000;
const MOST_RELATIONS = 20_000;
const MOST_PLACEMENTS = 64; // one within another
const MOST_CHARACTERS = 128; // of a name
const MOST_CORNERS = 64; // of one room
const MOST_POINTS = 64_000; // of all outlines
const LONGEST_ANSWER = 4_194_304;
// web-ifc hands the FILE_SCHEMA line it takes, the first in the file, to JavaScript whole, outside the
// cap above. That line has to end within this many bytes.
const HEADER_BYTES = 65_536;

// An entity the reader looks into is handed to JavaScript whole as well, so it may be this long at most;
// a line or a list of points, which is long in real drawings, somewhat longer.
const LONGEST_READ = 131_072;
const LONGEST_LINE = 1_048_576;
const LINES = ['IFCPOLYLINE', 'IFCINDEXEDPOLYCURVE', 'IFCCARTESIANPOINTLIST2D'];
const READ = ['IFCPROJECT', 'IFCUNITASSIGNMENT', 'IFCSIUNIT', 'IFCCONVERSIONBASEDUNIT',
  'IFCCONVERSIONBASEDUNITWITHOFFSET', 'IFCCONTEXTDEPENDENTUNIT', 'IFCMEASUREWITHUNIT',
  'IFCBUILDINGSTOREY', 'IFCSPACE', 'IFCRELAGGREGATES', 'IFCLOCALPLACEMENT', 'IFCAXIS2PLACEMENT3D',
  'IFCAXIS2PLACEMENT2D', 'IFCCARTESIANPOINT', 'IFCDIRECTION', 'IFCBUILDING', 'IFCPRODUCTDEFINITIONSHAPE',
  'IFCSHAPEREPRESENTATION', 'IFCEXTRUDEDAREASOLID', 'IFCARBITRARYCLOSEDPROFILEDEF', 'IFCRECTANGLEPROFILEDEF'];

/** web-ifc knows an entity by the CRC-32 of its name. */
function code(name) {
  let crc = -1;
  for (let i = 0; i < name.length; i++) {
    crc ^= name.charCodeAt(i);
    for (let bit = 0; bit < 8; bit++) crc = (crc >>> 1) ^ (0xedb88320 & -(crc & 1));
  }
  return ~crc >>> 0;
}
// A name that codes to 0 leaves the entity to the next one.
const BOUNDS = new Map([[0, LONGEST_READ], ...READ.map((name) => [code(name), LONGEST_READ]), ...LINES.map((name) => [code(name), LONGEST_LINE])]);

/**
 * Whether the file is all there, with its schema named near the start and nothing read from it too long.
 * Strings, binary values, names between dots and comments are stepped over as web-ifc's tokenizer steps
 * over them. The schema name is put in capitals where it stands: web-ifc's C++ side matches it as written.
 */
function complete(bytes) {
  let text = ''; // the start of this statement, without spaces, comments and quoted values
  let last = '';
  let before = '';
  let keyword = ''; // the statement's first name, by which web-ifc files it
  let open = 0;
  let named = false;
  let start = 0;
  const is = (i, set) => i < bytes.length && set.test(String.fromCharCode(bytes[i]));
  for (let i = 0; i < bytes.length; i++) {
    let c = String.fromCharCode(bytes[i]);
    if (c === ' ' || c === '\n' || c === '\r' || c === '\t') continue;
    if (c === "'") {
      // A quote is doubled inside a string, or follows \S\ as the character it encodes.
      for (let from = i + 1; ; ) {
        const at = bytes.indexOf(39, from);
        if (at < 0) return false;
        const encoded = at - 3 > i && bytes[at - 3] === 92 && (bytes[at - 2] | 32) === 115 && bytes[at - 1] === 92;
        if (!encoded && bytes[at + 1] !== 39) {
          if (keyword === 'FILE_SCHEMA') {
            for (let j = i + 1; j < at; j++) {
              if (bytes[j] === 92) return false; // an escape, which the C++ side does not decode
              if (bytes[j] >= 97 && bytes[j] <= 122) bytes[j] -= 32;
            }
          }
          i = at;
          break;
        }
        from = at + (encoded ? 1 : 2);
      }
    } else if (c === '"' || c === '.') {
      i = bytes.indexOf(bytes[i], i + 1);
      if (i < 0) return false;
    } else if (c === '*' && bytes[i - 1] === 47) {
      do i = bytes.indexOf(47, i + 1); // "/*/" is a whole comment to web-ifc
      while (i >= 0 && bytes[i - 1] !== 42);
      if (i < 0) return false;
    } else if (c === ';') {
      if (open !== 0) return false;
      if (i < HEADER_BYTES && keyword === 'FILE_SCHEMA') named = true;
      if (i - start > LONGEST_READ && i - start > (BOUNDS.get(code(keyword)) ?? Infinity)) return false;
      start = i + 1;
      keyword = '';
      before = last;
      last = text;
      text = '';
    } else if (c !== '/') {
      // A number or a name is taken whole, so a dot in it opens nothing.
      const rest = /[0-9]/.test(c) ? /[0-9.eE+-]/ : /[A-Za-z_#]/.test(c) ? /[A-Za-z0-9_]/ : null;
      if (c === '(') open++;
      if (c === ')' && --open < 0) return false;
      while (rest && is(i + 1, rest)) {
        i++;
        c += String.fromCharCode(bytes[i]);
        if (c.length > 64) return false; // no name or number is so long
      }
      if (!keyword && /^[A-Za-z]/.test(c)) keyword = c;
      if (text.length < 20) text += c;
    }
  }
  return named && text === '' && before === 'ENDSEC' && last === 'END-ISO-10303-21';
}

// One building file's storeys and rooms, in metres, in the file's own frame: x, y and up.

/** Why a room has no outline. The reader does not fill a hole or guess at a line. */
class Unread extends Error {}

const PREFIXES = new Map([[null, 1], ['DECI', 0.1], ['CENTI', 0.01], ['MILLI', 0.001]]);

// Every kind of unit that can be the project's length, and the kinds of number that say what one is.
const NAMED_UNITS = ['IFCSIUNIT', 'IFCCONVERSIONBASEDUNIT', 'IFCCONVERSIONBASEDUNITWITHOFFSET', 'IFCCONTEXTDEPENDENTUNIT'];
const FACTORS = ['IFCLENGTHMEASURE', 'IFCPOSITIVELENGTHMEASURE', 'IFCRATIOMEASURE', 'IFCPOSITIVERATIOMEASURE', 'IFCREAL'];

function extract(api, model) {
  const ids = (type, most) => {
    const found = api.GetLineIDsWithType(model, type);
    if (found.size() > most) throw new Error('too much'); // before any of them is copied
    return Array.from({ length: found.size() }, (_, i) => found.get(i));
  };
  const is = (ref, type) => api.GetLineType(model, ref.value) === type;
  /** The entity referred to, which has to be of one of these types. */
  const line = (ref, ...types) => {
    if (!types.some((type) => is(ref, type))) throw new Error('not what was expected');
    return api.GetLine(model, ref.value);
  };

  const metres = (ref) => {
    const unit = line(ref, WebIFC.IFCSIUNIT);
    if (unit.UnitType?.value !== 'LENGTHUNIT' || unit.Name?.value !== 'METRE' || !PREFIXES.has(unit.Prefix?.value ?? null)) throw new Error('unknown unit');
    return PREFIXES.get(unit.Prefix?.value ?? null);
  };
  /** Metres in one of the project's length units. */
  function unitOfLength() {
    const projects = ids(WebIFC.IFCPROJECT, 1);
    if (projects.length !== 1) throw new Error('not one project');
    const project = api.GetLine(model, projects[0]);
    const lengths = line(project.UnitsInContext, WebIFC.IFCUNITASSIGNMENT).Units.filter((ref) =>
      NAMED_UNITS.some((name) => is(ref, WebIFC[name])) &&
      api.GetLine(model, ref.value).UnitType?.value === 'LENGTHUNIT');
    if (lengths.length !== 1) throw new Error('not one length unit');
    if (is(lengths[0], WebIFC.IFCSIUNIT)) return metres(lengths[0]);
    const measure = line(line(lengths[0], WebIFC.IFCCONVERSIONBASEDUNIT).ConversionFactor, WebIFC.IFCMEASUREWITHUNIT);
    if (!FACTORS.includes(measure.ValueComponent?.name)) throw new Error('unknown unit');
    const factor = measure.ValueComponent.value * metres(measure.UnitComponent);
    if (!(factor > 0 && Number.isFinite(factor))) throw new Error('unknown unit');
    return factor;
  }
  const scale = unitOfLength();

  // A frame is where its x, y and z axes and its origin are, in the frame around it.
  const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2];
  const unit = (v) => {
    const length = Math.hypot(...v);
    if (!(length > 0 && Number.isFinite(length))) throw new Error('no direction');
    return v.map((n) => n / length);
  };
  // web-ifc hands over a length as an object with a value, and a direction's ratio as a plain number.
  /** The `size` numbers of a point or a direction, with no height for two of them. Nothing is filled in. */
  function numbers(values, size) {
    const found = values?.length === size ? values.map((v) => v?.value ?? v) : [];
    if (found.length !== size || !found.every((n) => typeof n === 'number')) throw new Error('not all there');
    return size === 2 ? [...found, 0] : found;
  }
  const direction = (ref, size, otherwise) => (ref ? numbers(line(ref, WebIFC.IFCDIRECTION).DirectionRatios, size) : otherwise);
  function axes(ref) {
    const size = is(ref, WebIFC.IFCAXIS2PLACEMENT2D) ? 2 : 3;
    const place = line(ref, WebIFC.IFCAXIS2PLACEMENT3D, WebIFC.IFCAXIS2PLACEMENT2D);
    const z = unit(direction(place.Axis, 3, [0, 0, 1]));
    const towards = unit(direction(place.RefDirection, size, [1, 0, 0]));
    const across = towards.map((n, i) => n - dot(towards, z) * z[i]);
    if (!(Math.hypot(...across) > 1e-6)) throw new Error('no direction');
    const x = unit(across);
    const y = [z[1] * x[2] - z[2] * x[1], z[2] * x[0] - z[0] * x[2], z[0] * x[1] - z[1] * x[0]];
    return { x, y, z, at: numbers(line(place.Location, WebIFC.IFCCARTESIANPOINT).Coordinates, size) };
  }
  /** A direction said in a frame, as the frame around it says it. */
  const turned = (around, v) => [0, 1, 2].map((i) => around.x[i] * v[0] + around.y[i] * v[1] + around.z[i] * v[2]);
  const within = (around, { x, y, z, at }) => ({
    x: turned(around, x), y: turned(around, y), z: turned(around, z), at: turned(around, at).map((n, i) => n + around.at[i]),
  });
  const known = new Map();
  function placed(ref, depth = 1) {
    if (depth > MOST_PLACEMENTS) throw new Error('placed too deep');
    let frame = known.get(ref.value);
    if (!frame) {
      const placement = line(ref, WebIFC.IFCLOCALPLACEMENT);
      frame = { ...axes(placement.RelativePlacement), length: 1 };
      if (placement.PlacementRelTo) {
        const around = placed(placement.PlacementRelTo, depth + 1);
        frame = { ...within(around, frame), length: around.length + 1 };
      }
      known.set(ref.value, frame);
    }
    // The whole chain counts, also the part that was followed before.
    if (depth - 1 + frame.length > MOST_PLACEMENTS) throw new Error('placed too deep');
    return frame;
  }
  /** Where an object stands, or null when that cannot be told or it does not stand upright. */
  function where(ref) {
    try {
      const { x, z, at } = placed(ref);
      const [east, north, up] = at.map((n) => n * scale);
      if (![east, north, up].every(Number.isFinite) || Math.hypot(z[0], z[1]) > 1e-6 || z[2] < 0) return null;
      return { x: east, y: north, z: up, turn: Math.atan2(x[1], x[0]) };
    } catch {
      return null;
    }
  }

  const types = (names) => names.map((name) => WebIFC[name]);
  // Profiles and lines that are round by their nature.
  const ROUND = types(['IFCCIRCLEPROFILEDEF', 'IFCCIRCLEHOLLOWPROFILEDEF', 'IFCELLIPSEPROFILEDEF', 'IFCCOMPOSITECURVE', 'IFCCIRCLE',
    'IFCELLIPSE', 'IFCTRIMMEDCURVE', 'IFCBSPLINECURVEWITHKNOTS']);
  const must = (ok, why) => {
    if (!ok) throw new Unread(why);
  };
  const many = (points) => must(points.length <= MOST_CORNERS + 1, 'corners');
  const pair = (values) => numbers(values, 2).slice(0, 2);

  /** The points of a line made of straight pieces, in the profile's own x and y. */
  function along(ref) {
    if (is(ref, WebIFC.IFCPOLYLINE)) {
      const { Points } = line(ref, WebIFC.IFCPOLYLINE);
      many(Points);
      return Points.map((point) => pair(line(point, WebIFC.IFCCARTESIANPOINT).Coordinates));
    }
    must(is(ref, WebIFC.IFCINDEXEDPOLYCURVE), ROUND.some((type) => is(ref, type)) ? 'curves' : 'shape');
    const curve = line(ref, WebIFC.IFCINDEXEDPOLYCURVE);
    const { CoordList } = line(curve.Points, WebIFC.IFCCARTESIANPOINTLIST2D);
    if (!curve.Segments) {
      many(CoordList);
      return CoordList.map(pair);
    }
    must(curve.Segments.every((segment) => segment.constructor.name === 'IfcLineIndex'), 'curves');
    const passed = [];
    for (const segment of curve.Segments) {
      const piece = segment.value.map((at) => Number(at?.value ?? at));
      must(passed.length === 0 || piece[0] === passed.at(-1), 'shape'); // no wall across a gap
      for (const number of piece) {
        if (number !== passed.at(-1)) passed.push(number);
        many(passed);
      }
    }
    return passed.map((number) => {
      must(CoordList[number - 1], 'shape');
      return pair(CoordList[number - 1]);
    });
  }
  function profile(ref) {
    if (is(ref, WebIFC.IFCRECTANGLEPROFILEDEF)) {
      const rectangle = line(ref, WebIFC.IFCRECTANGLEPROFILEDEF);
      const width = rectangle.XDim?.value / 2;
      const depth = rectangle.YDim?.value / 2;
      must(width > 0 && depth > 0, 'shape');
      const { x, y, at } = rectangle.Position ? axes(rectangle.Position) : { x: [1, 0], y: [0, 1], at: [0, 0] };
      return [[-width, -depth], [width, -depth], [width, depth], [-width, depth], [-width, -depth]]
        .map(([a, b]) => [at[0] + x[0] * a + y[0] * b, at[1] + x[1] * a + y[1] * b]);
    }
    must(!is(ref, WebIFC.IFCARBITRARYPROFILEDEFWITHVOIDS), 'holes');
    must(is(ref, WebIFC.IFCARBITRARYCLOSEDPROFILEDEF), ROUND.some((type) => is(ref, type)) ? 'curves' : 'shape');
    return along(line(ref, WebIFC.IFCARBITRARYCLOSEDPROFILEDEF).OuterCurve);
  }
  // Rooms may share a shape, and a shape may list one representation any number of times: each is looked at
  // once, and only what is needed of it is kept.
  const bodies = new Map();
  const solids = new Map();
  /** The first item of a representation that is a body, and how many it has; else null. */
  function bodyOf(ref) {
    if (!is(ref, WebIFC.IFCSHAPEREPRESENTATION)) return null;
    const shape = api.GetLine(model, ref.value);
    if (shape.RepresentationIdentifier?.value !== 'Body') return null;
    return { count: shape.Items?.length ?? 0, first: shape.Items?.[0] };
  }
  function theSolid(representation) {
    let body = null;
    for (const ref of line(representation, WebIFC.IFCPRODUCTDEFINITIONSHAPE).Representations) {
      if (!bodies.has(ref.value)) bodies.set(ref.value, bodyOf(ref));
      const found = bodies.get(ref.value);
      if (!found) continue;
      must(!body, 'parts');
      body = found;
    }
    must(body?.count, 'missing');
    must(body.count === 1, 'parts');
    must(is(body.first, WebIFC.IFCEXTRUDEDAREASOLID), 'shape');
    return body.first;
  }
  /** The one solid of a room's body: what stands upright on its outline. */
  function solidOf(representation) {
    must(representation, 'missing');
    let found = solids.get(representation.value);
    if (found === undefined) {
      try {
        found = theSolid(representation);
      } catch (error) {
        found = error;
      }
      solids.set(representation.value, found);
    }
    if (found instanceof Error) throw found;
    return line(found, WebIFC.IFCEXTRUDEDAREASOLID);
  }
  let points = 0;
  /** A room's outline and height in metres, or why it has none. */
  function footprint(space) {
    try {
      must(where(space.ObjectPlacement), 'place');
      const solid = solidOf(space.Representation);
      let frame = placed(space.ObjectPlacement);
      if (solid.Position) frame = within(frame, axes(solid.Position));
      const up = turned(frame, unit(direction(solid.ExtrudedDirection, 3, [0, 0, 0])));
      const level = (v) => Math.hypot(v[0], v[1]) <= 1e-6;
      must(level(up) && level(frame.z), 'tilted');
      const height = solid.Depth?.value * scale;
      must(height > 0 && Number.isFinite(height), 'shape');
      const outline = profile(solid.SweptArea).map(([a, b]) => [0, 1].map((i) => (frame.at[i] + frame.x[i] * a + frame.y[i] * b) * scale));
      must(outline.every((point) => point.every(Number.isFinite)), 'shape');
      // A closed line says its first corner twice.
      const [first, last] = [outline[0], outline.at(-1)];
      must(outline.length > 1 && Math.hypot(first[0] - last[0], first[1] - last[1]) < 1e-6, 'shape');
      outline.pop();
      must(outline.length >= 3 && outline.length <= MOST_CORNERS, 'corners');
      points += outline.length;
      return { outline, height, problem: null };
    } catch (error) {
      return { outline: null, height: null, problem: error instanceof Unread ? error.message : 'shape' };
    }
  }

  const text = (value) => (typeof value?.value === 'string' ? [...value.value.slice(0, 2 * MOST_CHARACTERS)].slice(0, MOST_CHARACTERS).join('') : null);
  // 22 digits of 6 bits for 128 bits: the first is 3 at most.
  const global = (value) => (/^[0-3][0-9A-Za-z_$]{21}$/.test(value?.value) ? value.value : null);

  const storeyIds = ids(WebIFC.IFCBUILDINGSTOREY, MOST_STOREYS);
  const spaceIds = ids(WebIFC.IFCSPACE, MOST_SPACES);
  const relations = ids(WebIFC.IFCRELAGGREGATES, MOST_RELATIONS);
  const storeys = storeyIds.map((id) => {
    const storey = api.GetLine(model, id);
    // The height is where the storey is placed. Its Elevation says the same from another datum.
    return { id: global(storey.GlobalId), name: text(storey.Name), elevation: where(storey.ObjectPlacement)?.z ?? null, building: null };
  });
  // An ID that two buildings have says nothing about which of them is meant.
  const buildings = ids(WebIFC.IFCBUILDING, MOST_STOREYS).map((id) => [id, global(api.GetLine(model, id).GlobalId)]);
  const buildingOf = new Map(buildings.map(([id, name]) => [id, buildings.filter((other) => other[1] === name).length === 1 ? name : null]));
  /** By storey: the building it is said to be a part of. */
  const inBuilding = new Map();
  const storeyAt = new Map(storeyIds.map((id, i) => [id, i]));
  /** By room: the storeys and rooms it is said to be a part of. */
  const wholes = new Map(spaceIds.map((id) => [id, new Set()]));
  for (const id of relations) {
    const { RelatingObject: whole, RelatedObjects: parts } = api.GetLine(model, id);
    if (storeyAt.has(whole?.value) || wholes.has(whole?.value)) {
      for (const part of parts) wholes.get(part.value)?.add(whole.value);
    } else if (whole && is(whole, WebIFC.IFCBUILDING)) {
      for (const { value } of parts) {
        const under = storeys[storeyAt.get(value)];
        if (!under) continue;
        under.building = (inBuilding.get(value) ?? whole.value) === whole.value ? buildingOf.get(whole.value) ?? null : null;
        inBuilding.set(value, under.building ? whole.value : -1);
      }
    }
  }
  const followed = new Map();
  /** The storeys over a room, through the rooms it is part of; null for a circle or a chain without end. */
  function over(id, depth = 1) {
    if (depth > MOST_PLACEMENTS) return null;
    let found = followed.get(id);
    if (found !== undefined) return found && depth - 1 + found.length <= MOST_PLACEMENTS ? found : null;
    followed.set(id, null); // met again before it is done: a circle
    found = { storeys: new Set(), length: 1 };
    for (const whole of wholes.get(id)) {
      if (storeyAt.has(whole)) {
        found.storeys.add(storeyAt.get(whole));
        continue;
      }
      const above = over(whole, depth + 1);
      if (!above) return null;
      above.storeys.forEach((storey) => found.storeys.add(storey));
      found.length = Math.max(found.length, above.length + 1);
    }
    followed.set(id, found);
    return found;
  }
  const spaces = spaceIds.map((id) => {
    const space = api.GetLine(model, id);
    const [storey = null, another] = over(id)?.storeys ?? [];
    return {
      id: global(space.GlobalId),
      number: text(space.Name),
      name: text(space.LongName),
      storey: another === undefined ? storey : null,
      place: where(space.ObjectPlacement),
      ...footprint(space),
    };
  });
  if (points > MOST_POINTS) throw new Error('too much');
  return { storeys, spaces };
}

self.onmessage = async ({ data }) => {
  self.onmessage = null;
  try {
    const { wasm, file } = data;
    const bytes = new Uint8Array(file);
    if (!complete(bytes)) throw new Error('not read');
    // web-ifc asks for its WebAssembly by address. It gets the bytes it was handed; nothing is fetched.
    self.fetch = async () => new Response(wasm, { headers: { 'Content-Type': 'application/wasm' } });
    const api = new WebIFC.IfcAPI();
    await api.Init((name) => name, true); // one thread
    const model = api.OpenModel(bytes);
    const schema = api.GetModelSchema(model);
    if (!SCHEMAS.includes(schema)) throw new Error('not read');
    // As text, which the frame can bound without looking into it. The console checks what it says.
    const answer = JSON.stringify({ schema, ...extract(api, model) });
    if (answer.length > LONGEST_ANSWER) throw new Error('too much');
    self.postMessage(answer);
  } catch {
    self.postMessage(null);
  }
};
