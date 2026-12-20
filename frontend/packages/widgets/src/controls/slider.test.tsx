// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { act, cleanup, render } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { Slider } from './slider';

afterEach(cleanup);

// The track is 100 px wide at x 10..110 and 32 px tall at y 0..32 (jsdom has no layout).
function rig() {
  const change = vi.fn();
  const commit = vi.fn();
  const discard = vi.fn();
  const view = render(<Slider aria-label="Level" min={0} max={10} value={5}
    onValueChange={change} onCommit={commit} onDiscard={discard} />);
  const slider = view.getByRole('slider');
  const box = { left: 10, right: 110, top: 0, bottom: 32, width: 100, height: 32, x: 10, y: 0, toJSON: () => ({}) };
  slider.getBoundingClientRect = () => box as DOMRect;
  slider.firstElementChild!.getBoundingClientRect = () => box as DOMRect;
  function fire(type: string, pointerType: string, x: number, y: number) {
    const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: x, clientY: y, button: 0 });
    Object.defineProperties(event, { pointerId: { value: 1 }, pointerType: { value: pointerType } });
    act(() => { slider.dispatchEvent(event); });
  }
  return { change, commit, discard, fire };
}

describe('releasing a drag past the end of the slider', () => {
  for (const [side, x, expected] of [['right', 160, 10], ['left', -40, 0]] as const) {
    it(`commits the clamped value for a touch released beyond the ${side} edge`, () => {
      const { change, commit, discard, fire } = rig();
      fire('pointerdown', 'touch', 60, 16);
      fire('pointermove', 'touch', x, 16);
      fire('pointerup', 'touch', x, 16);
      expect(change).toHaveBeenLastCalledWith(expected);
      expect(commit).toHaveBeenCalledOnce();
      expect(discard).not.toHaveBeenCalled();
    });
    it(`still discards a mouse released beyond the ${side} edge`, () => {
      const { commit, discard, fire } = rig();
      fire('pointerdown', 'mouse', 60, 16);
      fire('pointermove', 'mouse', x, 16);
      fire('pointerup', 'mouse', x, 16);
      expect(commit).not.toHaveBeenCalled();
      expect(discard).toHaveBeenCalledOnce();
    });
  }
  for (const y of [-20, 60]) {
    it(`discards a touch released ${y < 0 ? 'above' : 'below'} the control`, () => {
      const { commit, discard, fire } = rig();
      fire('pointerdown', 'touch', 60, 16);
      fire('pointerup', 'touch', 160, y);
      expect(commit).not.toHaveBeenCalled();
      expect(discard).toHaveBeenCalledOnce();
    });
  }
  it('commits a touch released inside the control', () => {
    const { change, commit, fire } = rig();
    fire('pointerdown', 'touch', 60, 16);
    fire('pointerup', 'touch', 85, 16);
    expect(change).toHaveBeenLastCalledWith(8);
    expect(commit).toHaveBeenCalledOnce();
  });
});
