// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// "Unlike its own past" (Preview): how far a reading is from the device's own recent average, as an
// ordinary calculated metric. The formula is `math.abs(reading - window.avg(metric, length))`, so
// a reading far above and one far below count alike; a threshold rule on it then raises the alarm.
// The server judges and computes the formula; these functions only spell it and recognise it.
// The compiler test in core/calcfield compiles exactly the spellings of testdata/distance-presets.txt,
// which unusual-reading.test.ts compares with the ones written here.

/**
 * The formula for one measured number. The keys are read through `m[...]`, which works for every
 * key; a whole number is converted, since the average is a double.
 */
export function distanceExpression(key: string, dataType: string, length: string): string {
  const metric = `m[${JSON.stringify(key)}]`;
  const reading = dataType === 'INTEGER' ? `double(int(${metric}))` : `double(${metric})`;
  return `math.abs(${reading} - window.avg(${metric}, "${length}"))`;
}

const NAME = '[A-Za-z_][A-Za-z0-9_]*';
const QUOTED = '"(?:[^"\\\\]|\\\\.)*"';
// A key as a formula names it: `temp` or `m["flow-rate"]`.
const REF = `(?:${NAME}|m\\[${QUOTED}\\])`;
const DISTANCE = new RegExp(
  `^\\s*math\\.abs\\(\\s*(${REF}|double\\(\\s*(?:int\\(\\s*${REF}\\s*\\)|${REF})\\s*\\))\\s*-\\s*` +
    `window\\.avg\\(\\s*(${REF})\\s*,\\s*"(\\d+[mh])"\\s*\\)\\s*\\)\\s*$`,
);

const keyOf = (ref: string): string => {
  const inner = ref.replace(/^double\(\s*/, '').replace(/^int\(\s*/, '').replace(/\s*\)+$/, '');
  return inner.startsWith('m[') ? (JSON.parse(inner.slice(2, -1)) as string) : inner;
};

/** The measured key and the window of a formula of the shape above, or null for any other one. */
export function readDistanceFormula(expression: string | null | undefined): { source: string; length: string } | null {
  const match = DISTANCE.exec(expression ?? '');
  if (!match) return null;
  try {
    const source = keyOf(match[2]);
    return keyOf(match[1]) === source ? { source, length: match[3] } : null;
  } catch {
    return null; // a quoted key this console cannot read
  }
}

/** A key for a new distance metric that no metric of the profile has: `temp_gap`, `temp_gap_2`. */
export function distanceMetricKey(source: string, taken: readonly string[]): string {
  let key = `${source}_gap`;
  for (let n = 2; taken.includes(key); n++) key = `${source}_gap_${n}`;
  return key;
}

/** The rule's own alarm key, one for each measured metric. */
export function unusualAlarmKey(source: string): string {
  const slug = source.toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^-+|-+$/g, '');
  return slug ? `unusual-${slug}` : 'unusual-reading';
}

/** A distance the rule can use: a finite number above zero. */
export function readDistance(text: string): number | null {
  const value = Number(text);
  return text.trim() !== '' && Number.isFinite(value) && value > 0 ? value : null;
}
