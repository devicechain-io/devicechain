// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ComponentPropsWithRef, CSSProperties } from 'react';

export const colors = {
  foreground: 'hsl(var(--foreground, 212 44% 16%))',
  muted: 'hsl(var(--muted-foreground, 212 20% 38%))',
  background: 'hsl(var(--background, 0 0% 100%))',
  card: 'hsl(var(--card, 0 0% 100%))',
  border: 'hsl(var(--input, var(--border, 211 15% 55%)))',
  primary: 'hsl(var(--primary, 213 65% 39%))',
  primaryForeground: 'hsl(var(--primary-foreground, 0 0% 100%))',
};

export const fieldStyle: CSSProperties = {
  appearance: 'none', boxSizing: 'border-box', minWidth: 0, maxWidth: '100%', font: 'inherit',
  color: colors.foreground, background: colors.background, border: `1px solid ${colors.border}`,
  borderRadius: 5, padding: '4px 8px',
};

export function Button({ style, disabled, type = 'button', ...props }: ComponentPropsWithRef<'button'>) {
  return <button {...props} type={type} disabled={disabled} style={{
    ...fieldStyle, cursor: disabled ? 'default' : 'pointer', opacity: disabled ? 0.6 : undefined, ...style,
  }} />;
}

const linkButton: CSSProperties = {
  appearance: 'none', border: 0, padding: 0, background: 'transparent', color: 'inherit',
  font: 'inherit', textDecoration: 'underline', textUnderlineOffset: 2, cursor: 'pointer',
};

export function TableButton(props: ComponentPropsWithRef<'button'>) {
  return <button {...props} type="button" style={linkButton} />;
}

export function TextField({ style, ...props }: ComponentPropsWithRef<'input'>) {
  return <input {...props} style={{ ...fieldStyle, ...style }} />;
}

export function TextAreaField({ style, ...props }: ComponentPropsWithRef<'textarea'>) {
  return <textarea {...props} style={{ ...fieldStyle, resize: 'none', ...style }} />;
}

export function CheckField({ checked, style, ...props }: ComponentPropsWithRef<'input'>) {
  return <input {...props} type="checkbox" checked={checked} style={{
    ...fieldStyle, appearance: 'none', padding: 0, verticalAlign: 'middle', borderRadius: 3,
    background: checked ? colors.primary : colors.background,
    boxShadow: checked ? `inset 0 0 0 3px ${colors.background}` : undefined, ...style,
  }} />;
}

export function Meter({ label, min, max, value }: { label: string; min: number; max: number; value: number }) {
  const clamped = Math.min(max, Math.max(min, value));
  return <div role="meter" aria-label={label} aria-valuemin={min} aria-valuemax={max} aria-valuenow={clamped}
    style={{ borderRadius: 99, overflow: 'hidden', background: colors.border, height: 8 }}>
    <div style={{ height: '100%', width: `${100 * (clamped - min) / (max - min)}%`, background: colors.primary }} />
  </div>;
}
