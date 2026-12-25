// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

type Decimal = { coefficient: bigint; scale: number };
const ZERO: Decimal = { coefficient: 0n, scale: 0 };
const ONE: Decimal = { coefficient: 1n, scale: 0 };

export function parseNumber(text: string): Decimal | undefined {
  const match = /^(-?)(\d*)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(text);
  if (!match || !(match[2] || match[3]) || !Number.isFinite(Number(text))) return undefined;
  const [, sign, whole, fraction = '', exponent = '0'] = match;
  const digits = (whole + fraction).replace(/^0+/, '');
  const scale = fraction.length - Number(exponent);
  // Exponents beyond the finite range of a number input underflow to zero.
  // Keep the original text in the field for those too.
  if (!digits || scale > digits.length + 324) return ZERO;
  return { coefficient: BigInt(sign + digits), scale };
}

function atScale(decimal: Decimal, scale: number) {
  return decimal.coefficient * 10n ** BigInt(scale - decimal.scale);
}

export function numberConstraints(
  min: string | number | undefined, max: string | number | undefined,
  step: string | number | undefined, fallbackBase: string,
) {
  const lower = parseNumber(String(min));
  const upper = parseNumber(String(max));
  const parsedStep = parseNumber(String(step));
  const increment = parsedStep && parsedStep.coefficient > 0n ? parsedStep : ONE;
  const base = lower ?? parseNumber(fallbackBase) ?? ZERO;
  const any = step === 'any';
  return {
    lower, upper, increment, base, any,
    min: lower ? Number(min) : undefined,
    max: upper ? Number(max) : undefined,
    wholeStep: !any && (increment.scale <= 0 || increment.coefficient % 10n ** BigInt(increment.scale) === 0n)
      && (!lower || Number.isInteger(Number(min))) && (!upper || Number.isInteger(Number(max))),
    problem(value: Decimal) {
      const scale = Math.max(value.scale, lower?.scale ?? 0, upper?.scale ?? 0, base.scale, increment.scale);
      const current = atScale(value, scale);
      if ((lower && current < atScale(lower, scale)) || (upper && current > atScale(upper, scale))) {
        return 'numberFieldOutOfRange';
      }
      if (!any && (current - atScale(base, scale)) % atScale(increment, scale) !== 0n) {
        return 'numberFieldStepMismatch';
      }
    },
  };
}

export function stepNumber(value: Decimal | undefined, constraints: ReturnType<typeof numberConstraints>, direction: 1 | -1) {
  const { lower, upper, base, increment, any } = constraints;
  const current = value ?? ZERO;
  const scale = Math.max(current.scale, lower?.scale ?? 0, upper?.scale ?? 0, base.scale, increment.scale, 0);
  const from = atScale(current, scale);
  const delta = atScale(increment, scale);
  const origin = atScale(base, scale);
  const remainder = ((from - origin) % delta + delta) % delta;
  let next = from + (direction === 1 ? delta : -delta);
  if (!any && remainder !== 0n) next = from - remainder + (direction === 1 ? delta : 0n);
  if (lower && next < atScale(lower, scale)) {
    if (direction === -1) return;
    next = atScale(lower, scale);
  }
  if (upper && next > atScale(upper, scale)) {
    if (direction === 1) return;
    next = atScale(upper, scale);
    if (!any) next -= ((next - origin) % delta + delta) % delta;
  }
  if (lower && next < atScale(lower, scale)) return;

  const sign = next < 0n ? '-' : '';
  const digits = (next < 0n ? -next : next).toString().padStart(scale + 1, '0');
  const fraction = scale ? digits.slice(-scale).replace(/0+$/, '') : '';
  const result = sign + digits.slice(0, digits.length - scale) + (fraction ? '.' + fraction : '');
  if (Number.isFinite(Number(result))) return result;
}
