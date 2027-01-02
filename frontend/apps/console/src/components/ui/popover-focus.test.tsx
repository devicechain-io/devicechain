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
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from './dropdown-menu';
import { Select, SelectItem } from './select';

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
  it.each(['menu', 'select'])('keeps the search field focused after choosing from a %s', async (kind) => {
    render(<>
      {kind === 'menu' ? (
        <DropdownMenu>
          <DropdownMenuTrigger>Export</DropdownMenuTrigger>
          <DropdownMenuContent><DropdownMenuItem>Copy JSON</DropdownMenuItem></DropdownMenuContent>
        </DropdownMenu>
      ) : (
        <Select ariaLabel="Width" value="wide" onChange={vi.fn()}>
          <SelectItem value="wide">Wide</SelectItem>
          <SelectItem value="narrow">Narrow</SelectItem>
        </Select>
      )}
      <Picker name="Next" />
    </>);
    const button = kind === 'menu' ? trigger('Export') : screen.getByRole('combobox');
    fireEvent.pointerDown(button, { button: 0, pointerType: 'mouse' });
    fireEvent.pointerUp(button, { pointerType: 'mouse' });
    await settle();
    if (kind === 'menu') {
      fireEvent.click(screen.getByRole('menuitem'));
    } else {
      const option = screen.getByRole('option', { name: 'Narrow' });
      fireEvent.pointerDown(option, { pointerType: 'mouse' });
      fireEvent.pointerUp(option, { pointerType: 'mouse' });
    }
    fireEvent.click(trigger('Next'));
    const search = screen.getByRole('textbox');
    expect(document.activeElement).toBe(search);
    await settle();
    expect(document.activeElement).toBe(search);
  });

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
