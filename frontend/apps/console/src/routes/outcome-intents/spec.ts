// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n from 'i18next';

// An outcome rule's numbers are 64-bit integers, which JSON.parse would round. They are kept as the digits
// the server sent, and only ever calculated with as BigInt.

export interface SettingMeasurement { name: string; unit: string; scale: string }
/** The equipment part of a rule, declared on the device profile. Every number is its exact digits. */
export interface Equipment {
  profileVersion?: string;
  measurement: string; unit: string; scale: string; plausibleMin: string; plausibleMax: string;
  configKey: string; settingUnit: string; settingType: string; direction: string;
  minSetting: string; maxSetting: string; step: string;
  maxAgeSeconds: string; minIntervalSeconds: string; settleSeconds: string; maxPosts: string; maxMovement: string;
  settingMeasurement: SettingMeasurement; minProgress: string; responseDeadlineSeconds: string;
}
export interface OutcomeRule extends Equipment {
  groupToken: string; groupVersion: string; deviceToken: string; low: string; high: string;
}

const EQUIPMENT = ['measurement', 'unit', 'scale', 'plausibleMin', 'plausibleMax', 'configKey', 'settingUnit', 'settingType',
  'direction', 'minSetting', 'maxSetting', 'step', 'maxAgeSeconds', 'minIntervalSeconds', 'settleSeconds', 'maxPosts',
  'maxMovement', 'minProgress', 'responseDeadlineSeconds'];

/** Reads JSON with every number left as its own digits. Null for anything but an object. */
function parseExact(raw: string | null | undefined): Record<string, unknown> | null {
  if (!raw) return null;
  try {
    const quoted = raw.replace(/"(?:[^"\\]|\\.)*"|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/g, part => part[0] === '"' ? part : `"${part}"`);
    const value: unknown = JSON.parse(quoted);
    return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null;
  } catch { return null; }
}
const text = (fields: Record<string, unknown>, names: string[]) => names.every(name => typeof fields[name] === 'string');

/** The equipment a profile declares, or null when there is none this Console can read. */
export function readEquipment(raw: string | null | undefined): Equipment | null {
  const fields = parseExact(raw);
  const setting = fields?.settingMeasurement as Record<string, unknown> | undefined;
  return fields && setting && text(fields, EQUIPMENT) && text(setting, ['name', 'unit', 'scale']) && /^[1-9]\d*$/.test(fields.scale as string)
    ? fields as unknown as Equipment : null;
}
/** A published rule, or null when this Console cannot read it: it then shows the document itself. */
export function readRule(raw: string | null | undefined): OutcomeRule | null {
  const equipment = readEquipment(raw);
  return equipment && text(equipment as unknown as Record<string, unknown>, ['groupToken', 'groupVersion', 'deviceToken', 'low', 'high'])
    ? equipment as OutcomeRule : null;
}

const PLACES = 18;
/** value / scale as decimal digits: exact whenever 18 decimals suffice. */
export function fromScaled(value: string, scale: string): string {
  const [v, s] = [BigInt(value), BigInt(scale)];
  const abs = v < 0n ? -v : v;
  const digits = (abs * 10n ** BigInt(PLACES) / s).toString().padStart(PLACES + 1, '0');
  const fraction = digits.slice(-PLACES).replace(/0+$/, '');
  return `${v < 0n ? '-' : ''}${digits.slice(0, -PLACES)}${fraction && `.${fraction}`}`;
}
/** Decimal digits times scale, or null when that is not a whole number: such a value cannot be asked for. */
export function toScaled(decimal: string, scale: string): string | null {
  const match = /^([+-]?)(\d*)\.?(\d*)$/.exec(decimal.trim());
  if (!match || !(match[2] + match[3])) return null;
  const [, sign, whole, fraction] = match;
  const scaled = BigInt(whole + fraction) * BigInt(scale);
  const unit = 10n ** BigInt(fraction.length);
  if (scaled % unit !== 0n) return null;
  const value = scaled / unit;
  return (sign === '-' ? -value : value).toString();
}

/** Decimal digits in the console language, none of them rounded away. */
export function formatDecimal(digits: string): string {
  // Intl reads a string exactly; the DOM types do not say so yet.
  return new Intl.NumberFormat(i18n.resolvedLanguage ?? 'en', { maximumFractionDigits: PLACES }).format(digits as unknown as number);
}
/** value / scale in the console language: as a decimal, or as a fraction when no 18 decimals give it exactly. */
export function formatScaled(value: string, scale: string): string {
  const [v, s] = [BigInt(value), BigInt(scale)];
  if (v * 10n ** BigInt(PLACES) % s === 0n) return formatDecimal(fromScaled(value, scale));
  let [divisor, rest] = [s, v < 0n ? -v : v];
  while (rest) [divisor, rest] = [rest, divisor % rest];
  return `${formatDecimal((v / divisor).toString())}/${formatDecimal((s / divisor).toString())}`;
}

/**
 * The document to check: what the person chose, beside the profile's declaration exactly as it was published.
 * The declaration is not written out again from what was read, so no field or digit of it can change.
 */
export function buildSpec(declaration: string, chosen: { groupToken: string; groupVersion: number; deviceToken: string; low: string; high: string }): string {
  const { groupToken, groupVersion, deviceToken, low, high } = chosen;
  const own = `"groupToken":${JSON.stringify(groupToken)},"groupVersion":${groupVersion},"deviceToken":${JSON.stringify(deviceToken)},"low":${low},"high":${high}`;
  return `{${own},${declaration.trim().slice(1)}`;
}
