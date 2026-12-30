// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { invalidateTenantSession } from '@/auth/tenantSession';
import { fakeService } from './fake-service.testutil';
import PackageExportAction, { packageFileName } from './PackageExportAction';

let service: ReturnType<typeof fakeService>;
const verdicts = [
  { ruleToken: 'too-warm', name: 'Too warm', exportable: true, reason: null },
  { ruleToken: 'too-cold', name: 'Too cold', exportable: true, reason: null },
  { ruleToken: 'dock', name: 'Dock only', exportable: false, reason: 'GROUP_SCOPED' },
];
beforeEach(() => {
  service = fakeService();
  service.on.ExportAutomationPackage = ({ ruleTokens }) => ({
    exportAutomationPackage: { rules: verdicts, fileJson: ruleTokens.length ? `{"rules":"${ruleTokens.join()}"}` : null, refusal: null },
  });
});
afterEach(() => { cleanup(); service.stop(); });

async function open() {
  render(<PackageExportAction profileToken="cold" version={3} />);
  fireEvent.click(screen.getByRole('button', { name: 'Export alarm rules of version 3' }));
  await screen.findByLabelText(/Too warm/);
}
const name = (value: string) => fireEvent.change(screen.getByLabelText(/Name of the file/), { target: { value } });

it('offers only what can be exported, says why the rest cannot, and downloads exactly the text shown', async () => {
  await open();
  expect((screen.getByLabelText(/Dock only/) as HTMLInputElement).disabled || screen.getByLabelText(/Dock only/).getAttribute('aria-disabled') === 'true').toBe(true);
  expect(screen.getByText(/applies to one group only/)).toBeTruthy();
  fireEvent.click(screen.getByLabelText(/Too warm/));
  name('Cold rooms');
  fireEvent.click(screen.getByRole('button', { name: 'Show the file' }));
  expect((await screen.findByTestId('package-text')).textContent).toBe('{"rules":"too-warm"}');
  // What leaves is said before it does: the rules' names are part of the file.
  expect(screen.getByText(/Rule names, alarm keys and reading keys are included/)).toBeTruthy();
  expect(service.sent[service.sent.length - 1].variables).toEqual({ profileToken: 'cold', version: 3, ruleTokens: ['too-warm'], label: 'Cold rooms', revision: 1 });

  const blobs: Blob[] = [];
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: (b: Blob) => { blobs.push(b); return 'blob:x'; }, revokeObjectURL: () => {} }));
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
  fireEvent.click(screen.getByRole('button', { name: 'Download' }));
  expect(click).toHaveBeenCalledTimes(1);
  expect(await blobs[0].text()).toBe('{"rules":"too-warm"}');
  click.mockRestore();
});

it('takes the text away when a choice changes, also when its answer is still on the way', async () => {
  await open();
  fireEvent.click(screen.getByLabelText(/Too warm/));
  name('Cold rooms');
  let answer = (_: unknown) => {};
  service.on.ExportAutomationPackage = () => new Promise((resolve) => { answer = resolve; });
  fireEvent.click(screen.getByRole('button', { name: 'Show the file' }));
  await waitFor(() => expect(service.sent).toHaveLength(2));
  fireEvent.click(screen.getByLabelText(/Too cold/));
  await act(async () => answer({ exportAutomationPackage: { rules: verdicts, fileJson: '{"old":1}', refusal: null } }));
  expect(screen.queryByTestId('package-text')).toBeNull();
  expect(screen.queryByRole('button', { name: 'Download' })).toBeNull();
});

it('starts again when the session changes', async () => {
  await open();
  name('Cold rooms');
  act(() => invalidateTenantSession());
  await waitFor(() => expect((screen.getByLabelText(/Name of the file/) as HTMLInputElement).value).toBe(''));
});

it('names the file after what the person typed', () => {
  expect(packageFileName('Cold rooms', 2)).toBe('cold-rooms-r2.json');
  expect(packageFileName('冷库', 1)).toMatch(/-r1\.json$/);
});
