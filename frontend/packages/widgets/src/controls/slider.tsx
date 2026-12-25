// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, type ComponentPropsWithoutRef, type PointerEvent } from 'react';

import { colors } from './base';

export function Slider({
  min, max, step = 1, value, disabled, onValueChange, onCommit, onDiscard, style,
  onKeyDown, onBlur, ...props
}: Omit<ComponentPropsWithoutRef<'div'>, 'onChange'> & {
  min: number;
  max: number;
  step?: number;
  value: number;
  disabled?: boolean;
  onValueChange: (value: number) => void;
  onCommit?: () => void;
  onDiscard?: () => void;
}) {
  const pointer = useRef<number | null>(null);
  const stopWatching = useRef<(() => void) | null>(null);
  useEffect(() => () => stopWatching.current?.(), []);
  const track = useRef<HTMLSpanElement>(null);
  const busy = disabled || props['aria-disabled'] === true;
  const percent = max > min ? 100 * (value - min) / (max - min) : 0;
  const snap = (n: number) => {
    const last = Math.floor((max - min) / step + 1e-9);
    const index = Math.max(0, Math.min(last, Math.round((n - min) / step)));
    return Math.min(max, Math.max(min, Number((min + index * step).toPrecision(15))));
  };
  function move(event: PointerEvent<HTMLDivElement>) {
    const rect = track.current!.getBoundingClientRect();
    if (!rect.width) return;
    const next = snap(min + (max - min) * (event.clientX - rect.left) / rect.width);
    if (next !== value) onValueChange(next);
  }
  function cancel() {
    pointer.current = null;
    stopWatching.current?.();
    onDiscard?.();
  }
  return <div {...props} role="slider" tabIndex={disabled ? undefined : 0}
    aria-disabled={busy || undefined} aria-valuemin={min} aria-valuemax={max} aria-valuenow={value}
    style={{
      display: 'inline-flex', alignItems: 'center', boxSizing: 'border-box', height: 32,
      width: 'min(100%, 12rem)', minWidth: 24, paddingInline: 9, borderRadius: 5,
      touchAction: 'pan-y', cursor: busy ? 'not-allowed' : 'pointer', opacity: disabled ? 0.55 : undefined, ...style,
    }}
    onPointerDown={(event) => {
      if (busy || pointer.current !== null || event.button !== 0) return;
      pointer.current = event.pointerId;
      const slider = event.currentTarget;
      const discardOutside = (release: PointerEvent<HTMLDivElement>['nativeEvent']) => {
        if (release.pointerId === pointer.current && !release.composedPath().includes(slider)) cancel();
      };
      stopWatching.current?.();
      slider.ownerDocument.addEventListener('pointerup', discardOutside, true);
      stopWatching.current = () => {
        slider.ownerDocument.removeEventListener('pointerup', discardOutside, true);
        stopWatching.current = null;
      };
      slider.focus();
      event.currentTarget.setPointerCapture?.(event.pointerId);
      move(event);
    }}
    onPointerMove={(event) => {
      if (!busy && pointer.current === event.pointerId) move(event);
    }}
    onPointerUp={(event) => {
      if (pointer.current !== event.pointerId) return;
      pointer.current = null;
      stopWatching.current?.();
      const { left, right, top, bottom } = event.currentTarget.getBoundingClientRect();
      // A captured touch or pen drag that ends past either end of the control is the normal way to reach the
      // minimum or maximum, as it was for the native range input: it commits the clamped value. Only a release
      // above or below the control discards. A mouse keeps the stricter rule: leaving the box cancels.
      const captured = event.pointerType === 'touch' || event.pointerType === 'pen';
      const insideX = event.clientX >= left && event.clientX <= right;
      if (busy || event.clientY < top || event.clientY > bottom || (!captured && !insideX)) {
        onDiscard?.();
        return;
      }
      move(event);
      onCommit?.();
    }}
    onPointerCancel={(event) => { if (pointer.current === event.pointerId) cancel(); }}
    onLostPointerCapture={(event) => { if (pointer.current === event.pointerId) cancel(); }}
    onBlur={(event) => { cancel(); onBlur?.(event); }}
    onKeyDown={(event) => {
      onKeyDown?.(event);
      if (event.defaultPrevented || busy) return;
      const page = Math.max(step, Math.round((max - min) / step / 10) * step);
      let next: number;
      switch (event.key) {
        case 'ArrowRight': case 'ArrowUp': next = value + step; break;
        case 'ArrowLeft': case 'ArrowDown': next = value - step; break;
        case 'PageUp': next = value + page; break;
        case 'PageDown': next = value - page; break;
        case 'Home': next = min; break;
        case 'End': next = max; break;
        case 'Enter': if (onCommit) { event.preventDefault(); onCommit(); } return;
        case 'Escape': cancel(); return;
        default: return;
      }
      event.preventDefault();
      const staged = snap(next);
      if (staged !== value) onValueChange(staged);
    }}>
    <span ref={track} aria-hidden="true" style={{
      width: '100%', position: 'relative', height: 5, borderRadius: 99, background: colors.border, pointerEvents: 'none',
    }}>
      <span style={{ display: 'block', width: `${percent}%`, height: '100%', borderRadius: 99, background: colors.primary }} />
      <span style={{
        position: 'absolute', left: `${percent}%`, top: '50%', transform: 'translate(-50%,-50%)',
        width: 16, height: 16, boxSizing: 'border-box', borderRadius: '50%',
        border: `2px solid ${colors.primary}`, background: colors.background,
      }} />
    </span>
  </div>;
}
