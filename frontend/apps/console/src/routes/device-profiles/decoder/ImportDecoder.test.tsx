// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The Decoder tab's import: a pasted or chosen document fills the editor and is saved only by
// the person's own Save.
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const { gqlMock, authState } = vi.hoisted(() => ({ gqlMock: vi.fn(), authState: { authorities: [] as string[] } }));

vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { authorities: authState.authorities } }) }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => gqlMock(...args),
}));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));

import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { DecoderPanel } from './DecoderPanel';

const DOCUMENT = {
  kind: 'CEL', envVersion: 1, input: 'FRAME',
  sections: [{ name: 'readings', outputs: [{ key: 'temperature', expr: 'u8(frame, 0)' }, { key: 'co2', expr: 'u8(frame, 1)' }] }],
  vectors: [{ name: 'warm room', input: { frameHex: '0102', fPort: 2 }, expect: { temperature: 1, co2: 2 } }],
};

let calls: { op: string; vars: any }[];
let draft: string | null;

beforeEach(() => {
  authState.authorities = ['device:read', 'device:write'];
  calls = [];
  draft = null;
  gqlMock.mockReset().mockImplementation(async (_area: string, doc: unknown, vars: any) => {
    const op = /(?:query|mutation) (\w+)/.exec(String(doc))![1];
    calls.push({ op, vars });
    const stored = (document: string) => ({ kind: 'CEL', envVersion: 1, input: 'FRAME', document, maxReadings: 1, estimatedCost: 1 });
    switch (op) {
      case 'ProfileDecoder':
        return { deviceProfilesByToken: [{ token: 'p', decoder: draft ? stored(draft) : null, activeProfileVersion: null }] };
      case 'MetricDefinitions':
        return { metricDefinitions: { results: [{ token: 't', metricKey: 'temperature', dataType: 'DOUBLE', calculated: false }], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } } };
      case 'SetDeviceProfileDecoder':
        return { setDeviceProfileDecoder: { token: 'p', decoder: stored(vars.document) } };
      case 'TestPayloadDecoder':
        return { testPayloadDecoder: { ok: true, ignored: false, section: null, readings: [], skipped: [], error: null, cost: 1, vectors: [], uplinks: null } };
      case 'PayloadDecoderHealth':
        return { payloadDecoderHealth: { decoded: 0, ignored: 0, failed: 0, suppressed: 0 } };
      case 'PayloadDecoderSamples':
        return { payloadDecoderSamples: [] };
      default:
        return { payloadDecoderFunctions: [] };
    }
  });
});
afterEach(cleanup);

const show = () => render(<MemoryRouter><ConfirmProvider><DecoderPanel profileToken="p" activeVersion={null} /></ConfirmProvider></MemoryRouter>);
const openImport = async () => {
  fireEvent.click(await screen.findByRole('button', { name: 'Import decoder' }));
  return within(await screen.findByRole('dialog'));
};
const paste = (dialog: Awaited<ReturnType<typeof openImport>>, doc: unknown) =>
  fireEvent.change(dialog.getByLabelText('Decoder document'), { target: { value: JSON.stringify(doc) } });
const importButton = (dialog: Awaited<ReturnType<typeof openImport>>) => dialog.getByRole('button', { name: 'Import' }) as HTMLButtonElement;
const saves = () => calls.filter((c) => c.op === 'SetDeviceProfileDecoder');

it('fills the rows and test vectors, and saves nothing until Save', async () => {
  show();
  const dialog = await openImport();
  expect(dialog.queryByText(/will be replaced/)).toBeNull();
  expect(importButton(dialog).disabled).toBe(true);
  paste(dialog, DOCUMENT);
  expect(dialog.getByTestId('import-missing').textContent).toContain('the decoder writes: co2.');
  fireEvent.click(importButton(dialog));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect((screen.getByLabelText('Section name') as HTMLInputElement).value).toBe('readings');
  expect(screen.getByDisplayValue('warm room')).toBeTruthy();
  expect(screen.getByTestId('missing-metrics').textContent).toContain('co2');
  expect(screen.getByText('Unsaved changes')).toBeTruthy();
  expect(saves()).toHaveLength(0);

  fireEvent.click(screen.getByRole('button', { name: 'Save decoder' }));
  await waitFor(() => expect(saves()).toHaveLength(1));
  const { table: _, ...saved } = JSON.parse(saves()[0].vars.document);
  expect(saved).toEqual(DOCUMENT);
});

it('refuses a document with a member the editor cannot show, by name', async () => {
  show();
  const dialog = await openImport();
  paste(dialog, { ...DOCUMENT, unit: 'V' });
  expect(dialog.getByRole('alert').textContent).toBe('The editor cannot show unit, so the document cannot be imported.');
  expect(importButton(dialog).disabled).toBe(true);
});

it('reads a chosen file, and says the rows in the tab will be replaced', async () => {
  draft = JSON.stringify(DOCUMENT);
  show();
  const dialog = await openImport();
  expect(dialog.getByText('The rows and test vectors in this tab will be replaced.')).toBeTruthy();
  const file = new File([JSON.stringify({ ...DOCUMENT, vectors: [] })], 'decoder.json', { type: 'application/json' });
  fireEvent.change(document.querySelector('input[type="file"]')!, { target: { files: [file] } });
  await waitFor(() => expect(importButton(dialog).disabled).toBe(false));
  fireEvent.click(importButton(dialog));
  await waitFor(() => expect(screen.queryByDisplayValue('warm room')).toBeNull());
  expect(saves()).toHaveLength(0);
});

it('offers a reader no import', async () => {
  authState.authorities = ['device:read'];
  show();
  await screen.findByText('Decoder input');
  expect(screen.queryByRole('button', { name: 'Import decoder' })).toBeNull();
});
