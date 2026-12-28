// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ChartNote, ChartNotesSource } from '@devicechain/dashboards';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { fromLocalInput, toLocalInput } from './absolute-range-picker';
import NoteDialog from './note-dialog';
import { NOTE_DIALOG_STRINGS } from './note-dialog-strings';

afterEach(cleanup);

const AT = Date.parse('2027-06-01T08:30:20.500Z');
const minute = (ms: number) => new Date(fromLocalInput(toLocalInput(ms))).toISOString();
const note = (over: Partial<ChartNote> = {}): ChartNote => ({
  id: 'n1', text: 'heat <b>wave</b>', startsAt: '2027-06-01T08:30:20.5Z', endsAt: '2027-06-01T10:15:40.25Z',
  deviceToken: null, author: 'op', canEdit: true, canDelete: true, ...over,
});

function open(existing?: ChartNote) {
  const source = {
    read: vi.fn<ChartNotesSource['read']>(),
    create: vi.fn<ChartNotesSource['create']>(async () => {}),
    update: vi.fn<ChartNotesSource['update']>(async () => {}),
    remove: vi.fn<ChartNotesSource['remove']>(async () => {}),
    subscribe: vi.fn<ChartNotesSource['subscribe']>(() => () => {}),
  };
  const onClose = vi.fn();
  render(<NoteDialog note={existing} deviceToken="pump-1" at={AT} source={source} onClose={onClose} />);
  return { source, onClose };
}
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }));
const ranged = () => screen.getByLabelText('It lasts for a time range');

it('writes a note about the whole dashboard at one moment', async () => {
  const { source, onClose } = open();
  expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true);
  type('Note', 'pump replaced');
  press('Save');
  await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
  expect(source.create.mock.calls).toEqual([[{ text: 'pump replaced', startsAt: minute(AT) }]]);
});

it('writes a note about this device for a time range', async () => {
  const { source, onClose } = open();
  type('Note', 'heat wave');
  fireEvent.click(screen.getByRole('combobox', { name: 'About' }));
  fireEvent.click(screen.getByRole('option', { name: 'Only pump-1' }));
  fireEvent.click(ranged());
  press('Save');
  await waitFor(() => expect(onClose).toHaveBeenCalled());
  expect(source.create.mock.calls).toEqual([[
    { text: 'heat wave', startsAt: minute(AT), endsAt: minute(AT + 3_600_000), deviceToken: 'pump-1' },
  ]]);
});

it('refuses a time that is not one, and an end that is not after the start, before anything is sent', () => {
  const { source } = open();
  type('Note', 'x');
  fireEvent.click(ranged());
  const end = (screen.getByLabelText('End') as HTMLInputElement).value;
  type('End', (screen.getByLabelText('Time') as HTMLInputElement).value);
  press('Save');
  expect(screen.getByRole('alert').textContent).toBe('The end must be later than the start.');
  type('End', end);
  type('Time', 'yesterday');
  press('Save');
  expect(screen.getByRole('alert').textContent).toContain('Enter a date and time');
  expect(source.create).not.toHaveBeenCalled();
});

it('keeps what was typed when the write fails, says so, and lets it be sent again', async () => {
  const { source, onClose } = open();
  source.create.mockRejectedValueOnce(new Error('this dashboard already has 1000 notes'));
  type('Note', 'pump replaced');
  press('Save');
  expect((await screen.findByRole('alert')).textContent).toBe('The change was not confirmed: this dashboard already has 1000 notes');
  expect(onClose).not.toHaveBeenCalled();
  expect((screen.getByLabelText('Note') as HTMLInputElement).value).toBe('pump replaced');
  press('Save');
  await waitFor(() => expect(onClose).toHaveBeenCalled());
  expect(source.create).toHaveBeenCalledTimes(2);
});

it('sends one write however often Save is pressed', () => {
  const { source } = open();
  source.create.mockReturnValue(new Promise(() => {}));
  type('Note', 'x');
  const form = screen.getByRole('dialog').querySelector('form')!;
  fireEvent.submit(form);
  fireEvent.submit(form);
  expect(source.create).toHaveBeenCalledTimes(1);
});

it('sends only what changed, and leaves an untouched time its seconds', async () => {
  const { source, onClose } = open(note());
  expect(screen.queryByRole('combobox', { name: 'About' })).toBeNull();
  type('Note', 'heat wave');
  press('Save');
  await waitFor(() => expect(onClose).toHaveBeenCalled());
  expect(source.update.mock.calls).toEqual([['n1', { text: 'heat wave' }]]);
});

it('turns a time range into a moment', async () => {
  const { source, onClose } = open(note());
  fireEvent.click(ranged());
  press('Save');
  await waitFor(() => expect(onClose).toHaveBeenCalled());
  expect(source.update.mock.calls).toEqual([['n1', { endsAt: null }]]);
});

it('sends nothing when nothing changed', () => {
  const { source, onClose } = open(note());
  press('Save');
  expect(onClose).toHaveBeenCalledTimes(1);
  expect(source.update).not.toHaveBeenCalled();
});

it('deletes only after a confirmation that shows the note as the text it is', async () => {
  const { source, onClose } = open(note());
  press('Delete note');
  expect(source.remove).not.toHaveBeenCalled();
  expect(screen.getByRole('dialog').querySelector('b')).toBeNull();
  expect(screen.getByText('heat <b>wave</b>')).toBeTruthy();
  press('Cancel');
  expect(screen.getByLabelText('Note')).toBeTruthy();
  press('Delete note');
  press('Delete note');
  await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
  expect(source.remove.mock.calls).toEqual([['n1']]);
});

it('offers only the delete of a note someone else wrote, and no delete of one that cannot be', () => {
  open(note({ canEdit: false }));
  expect(screen.queryByLabelText('Note')).toBeNull();
  expect(screen.getByRole('dialog', { name: 'Delete note' })).toBeTruthy();
  cleanup();
  open(note({ canDelete: false }));
  expect(screen.queryByRole('button', { name: 'Delete note' })).toBeNull();
});

it('has every string in every language', () => {
  const keys = Object.keys(NOTE_DIALOG_STRINGS.en);
  for (const table of Object.values(NOTE_DIALOG_STRINGS)) {
    expect(Object.keys(table)).toEqual(keys);
    expect(Object.values(table).every((v) => (typeof v === 'function' ? v('a', 'b') : v).trim() !== '')).toBe(true);
  }
  expect(NOTE_DIALOG_STRINGS.es.save).not.toBe(NOTE_DIALOG_STRINGS.en.save);
});

it('keeps the focus in the dialog when the question opens and when it is cancelled', () => {
  open(note());
  press('Delete note');
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Cancel' }));
  press('Cancel');
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Delete note' }));
});
