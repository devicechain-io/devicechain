// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The equipment limits as a form: values in real units on screen, exact whole numbers in the document.
import { fromScaled, readEquipment, toScaled, type Equipment } from '@/routes/outcome-intents/spec';

export interface LimitsForm {
  measurement: string; scale: string; plausibleMin: string; plausibleMax: string;
  configKey: string; settingMeasurement: string; settingScale: string; direction: string;
  minSetting: string; maxSetting: string; step: string; maxMovement: string; maxPosts: string;
  minIntervalSeconds: string; settleSeconds: string; minProgress: string; responseDeadlineSeconds: string; maxAgeSeconds: string;
}
export type Field = keyof LimitsForm;
export type Problem = 'eqMissing' | 'eqWhole' | 'eqExact' | 'eqBelow' | 'eqRange' | 'eqSameMetric';
export interface Units { reading: string; setting: string }

export const EMPTY: LimitsForm = {
  measurement: '', scale: '', plausibleMin: '', plausibleMax: '', configKey: '', settingMeasurement: '', settingScale: '', direction: '',
  minSetting: '', maxSetting: '', step: '', maxMovement: '', maxPosts: '',
  minIntervalSeconds: '', settleSeconds: '', minProgress: '', responseDeadlineSeconds: '', maxAgeSeconds: '',
};
const SCALED: Field[] = ['plausibleMin', 'plausibleMax', 'minProgress'];
const WHOLE: Field[] = ['minSetting', 'maxSetting', 'step', 'maxMovement', 'maxPosts', 'minIntervalSeconds', 'settleSeconds', 'responseDeadlineSeconds', 'maxAgeSeconds'];

/** The document of a form, or what is wrong with it. The server checks all of it again. */
export function buildLimits(form: LimitsForm, units: Units): { document: string } | { problems: Partial<Record<Field, Problem>> } {
  const problems: Partial<Record<Field, Problem>> = {};
  const n = {} as Record<Field, bigint>;
  for (const field of Object.keys(EMPTY) as Field[]) if (!form[field].trim()) problems[field] = 'eqMissing';
  for (const [fields, scale, words] of [[WHOLE, '1', 'eqWhole'], [SCALED, form.scale, 'eqExact']] as const) {
    if (!scale) continue;
    for (const field of fields) {
      if (problems[field]) continue;
      const value = toScaled(form[field], scale);
      if (value === null) problems[field] = words; else n[field] = BigInt(value);
    }
  }
  const has = (...fields: Field[]) => fields.every(field => n[field] !== undefined);
  const range = (field: Field, needs: Field[], ok: () => boolean, problem: Problem = 'eqRange') => {
    if (![field, ...needs].some(name => problems[name]) && has(field, ...needs) && !ok()) problems[field] = problem;
  };
  if (form.settingMeasurement && form.settingMeasurement === form.measurement) problems.settingMeasurement = 'eqSameMetric';
  range('plausibleMax', ['plausibleMin'], () => n.plausibleMin < n.plausibleMax, 'eqBelow');
  range('maxSetting', ['minSetting'], () => n.minSetting < n.maxSetting, 'eqBelow');
  range('step', ['minSetting', 'maxSetting'], () => n.step > 0n && n.step <= n.maxSetting - n.minSetting);
  range('maxMovement', ['step'], () => n.maxMovement >= n.step && n.maxMovement <= 4n * n.step);
  range('maxPosts', [], () => n.maxPosts >= 1n && n.maxPosts <= 4n);
  range('minIntervalSeconds', [], () => n.minIntervalSeconds >= 1800n);
  range('settleSeconds', ['minIntervalSeconds'], () => n.settleSeconds >= 1n && n.settleSeconds <= n.minIntervalSeconds);
  range('responseDeadlineSeconds', ['settleSeconds'], () => n.responseDeadlineSeconds > n.settleSeconds);
  range('minProgress', ['plausibleMin', 'plausibleMax'], () => n.minProgress >= 1n && n.minProgress <= n.plausibleMax - n.plausibleMin);
  range('maxAgeSeconds', [], () => n.maxAgeSeconds >= 1n && n.maxAgeSeconds <= 300n);
  if (Object.keys(problems).length) return { problems };

  const { measurement, scale, configKey, direction } = form;
  const words = { measurement, unit: units.reading, configKey, settingUnit: units.setting, settingType: 'LONG', direction };
  const numbers = [`"scale":${scale}`, ...[...WHOLE, ...SCALED].map(field => `"${field}":${n[field]}`)];
  const report = `{"name":${JSON.stringify(form.settingMeasurement)},"unit":${JSON.stringify(units.setting)},"scale":${form.settingScale}}`;
  // Written out by hand because a 64-bit number does not survive JSON.stringify.
  return { document: `{${JSON.stringify(words).slice(1, -1)},${numbers.join(',')},"settingMeasurement":${report}}` };
}

const FIELDS = ['measurement', 'unit', 'scale', 'configKey', 'settingUnit', 'settingType', 'direction', ...WHOLE, ...SCALED] as (keyof Equipment)[];
/** The same limits, whatever the order of their fields and whether or not a version is stamped on them. */
export function sameLimits(a: string | null | undefined, b: string | null | undefined): boolean {
  const [x, y] = [readEquipment(a), readEquipment(b)];
  if (!x || !y) return (a ?? null) === (b ?? null);
  return FIELDS.every(field => x[field] === y[field]) &&
    (['name', 'unit', 'scale'] as const).every(field => x.settingMeasurement[field] === y.settingMeasurement[field]);
}

/** Stored limits as a form, or null when the form could not write exactly the same limits back. */
export function readLimits(document: string): LimitsForm | null {
  const e = readEquipment(document);
  if (!e) return null;
  const form = { ...EMPTY, measurement: e.measurement, scale: e.scale, configKey: e.configKey, direction: e.direction,
    settingMeasurement: e.settingMeasurement.name, settingScale: e.settingMeasurement.scale };
  try {
    for (const field of WHOLE) form[field] = e[field as keyof Equipment] as string;
    for (const field of SCALED) form[field] = fromScaled(e[field as keyof Equipment] as string, e.scale);
    const built = buildLimits(form, { reading: e.unit, setting: e.settingUnit });
    return 'document' in built && sameLimits(built.document, document) ? form : null;
  } catch { return null; }
}
