// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A closed popover hands focus back to its trigger in a timer, after its content is gone. A click the
// browser handles before that timer may already have opened the next popover: the late hand-back
// must not take focus from it, which would close it.
import '@/i18n/config';
import { useState } from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Combobox } from './combobox';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from './dialog';

beforeEach(() => {
  vi.useFakeTimers();
  // jsdom lays nothing out, so it has no scrollIntoView for the highlighted option.
  Element.prototype.scrollIntoView = vi.fn();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const settle = () => act(() => vi.runAllTimers());
const trigger = (name: string) => screen.getByRole('button', { name: new RegExp(`^${name}`) });

function Picker({ name }: { name: string }) {
  const [value, setValue] = useState('');
  return <Combobox ariaLabel={name} value={value} onChange={setValue} options={[{ value: `${name} one` }]} />;
}

async function chooseInFirst() {
  fireEvent.click(trigger('First'));
  await settle();
  fireEvent.click(screen.getByText('First one'));
}

describe('focus after a popover closes', () => {
  it('leaves the next popover open when it was opened before the focus came back', async () => {
    render(<><Picker name="First" /><Picker name="Second" /></>);
    await chooseInFirst();
    // No timer has run: the first popover's hand-back is still waiting.
    fireEvent.click(trigger('Second'));
    await settle();
    expect(screen.getByText('Second one')).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByRole('textbox'));
  });

  it('returns focus to the trigger when nothing else took it', async () => {
    render(<Picker name="First" />);
    await chooseInFirst();
    await settle();
    expect(document.activeElement).toBe(trigger('First'));
  });

  it('returns focus to the trigger inside a dialog, whose focus trap holds it meanwhile', async () => {
    render(
      <Dialog open>
        <DialogContent>
          <DialogTitle>Title</DialogTitle>
          <DialogDescription>Description</DialogDescription>
          <Picker name="First" />
        </DialogContent>
      </Dialog>,
    );
    await settle();
    await chooseInFirst();
    await settle();
    expect(document.activeElement).toBe(trigger('First'));
  });
});
