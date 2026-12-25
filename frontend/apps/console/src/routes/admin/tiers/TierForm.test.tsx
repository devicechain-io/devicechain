// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// 🔴 THE ONE SPELLING OF "LEAVE THE TIER'S SETTINGS ALONE" INVERTED WHEN updateTenantTier
// BECAME A PARTIAL UPDATE, AND ONLY THIS FILE WOULD NOTICE.
//
// buildTierConfigPatch returns UNDEFINED to mean "say nothing about settings" — the case
// where the dimensions query is in flight or failed, so the editor never rendered any
// fields and the form has no business claiming to know what the tier sells. That decision
// is unit-tested in tierConfig.test.ts.
//
// What was NOT tested is the hop from that decision to the wire, and it is where the
// meaning changed. Under the old API `config: null` decoded to the same nil pointer an
// omitted key did, so the form wrote `config: config ?? null` and the two spellings agreed.
// Under the three-state semantic they are opposites: null CLEARS the tier's settings, which
// drops every tenant at it to the platform default within a minute, with no error and no
// log — the exact silent re-pricing buildTierConfigPatch exists to prevent, arriving through
// the line that was written to prevent it.
//
// So the assertion is about the KEY, not the value: `config` must be ABSENT from the request
// when the editor never rendered. JSON.stringify drops an undefined property, so an omitted
// key is what actually leaves the browser — but only if the form leaves it undefined, and a
// `?? null` anywhere on the path silently converts it back.
//
// The transport is the only seam faked; the form and the request it builds run for real,
// which is the only reason asserting on what went out means anything.
import '@/i18n/config';
import { GraphQLRequestError } from '@devicechain/client';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql: (...args: unknown[]) => gqlMock(...args) };
});

vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ isAuthenticated: false, isIdentityAuthenticated: true }),
}));

import { TierForm } from './TierForm';
import type { AdminTenantTierDetail } from '@/lib/api/admin';

function tier(overrides: Partial<AdminTenantTierDetail> = {}): AdminTenantTierDetail {
  return {
    id: 'tier-1',
    revision: 'r1',
    token: 'gold',
    name: 'Gold',
    description: 'The gold packaging',
    // A real ceiling, so "the settings survived" is an observation rather than the
    // absence of one: a tier with no config could not demonstrate preservation at all.
    config: '{"ingestReadingsPerSecond":2000}',
    color: 'amber',
    displayOrder: 0,
    tenantCount: 3,
    createdAt: '2026-08-01T00:00:00Z',
    updatedAt: '2026-08-01T00:00:00Z',
    ...overrides,
  };
}

// requestFor pulls the variables of the first updateTenantTier call out of the mock.
// The document is matched by the mutation NAME rather than by call index, because the
// form also issues the dimension and palette queries and their order is not this test's
// business.
function updateRequest(): Record<string, unknown> | undefined {
  for (const call of gqlMock.mock.calls) {
    const doc = String(call[1]);
    if (doc.includes('mutation UpdateTenantTier')) {
      return (call[2] as { request: Record<string, unknown> }).request;
    }
  }
  return undefined;
}

describe('TierForm scalar settings', () => {
  beforeEach(() => {
    gqlMock.mockReset();
    gqlMock.mockImplementation(async (_area: unknown, document: unknown) => {
      const doc = String(document);
      if (doc.includes('GovernanceDimensions')) {
        return {
          governanceDimensions: [
            { name: 'ingest', label: 'Ingest', rateField: 'ingestReadingsPerSecond', burstField: 'ingestBurst', rateUnit: 'readings/sec' },
          ],
        };
      }
      if (doc.includes('TierColorPalette')) return { tierColorPalette: { colors: ['amber'] } };
      if (doc.includes('mutation UpdateTenantTier')) return { updateTenantTier: tier() };
      return {};
    });
  });
  afterEach(cleanup);

  // A limit holding text that is not a number is read as blank, which would clear the tier's
  // ceiling. The form is a validating one, so the browser refuses the submit until it is fixed.
  it('does not save while a limit holds text that is not a number', async () => {
    render(<TierForm tier={tier()} onDone={vi.fn()} />);
    const limit = await screen.findByDisplayValue('2000');
    fireEvent.change(limit, { target: { value: '1e' } });
    gqlMock.mockClear();
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    expect(updateRequest()).toBeUndefined();
    fireEvent.change(limit, { target: { value: '100' } });
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    expect(updateRequest()).toEqual({ expectedRevision: 'r1', config: '{"ingestReadingsPerSecond":100}' });
  });

  it('preserves a conflicting draft and retries with refreshed MFA and revision', async () => {
    const view = render(<TierForm tier={tier()} onDone={vi.fn()} />);
    fireEvent.change(await screen.findByDisplayValue('2000'), { target: { value: '100' } });
    gqlMock.mockRejectedValueOnce(new GraphQLRequestError('refused', 200, [{ message: 'changed', extensions: { code: 'CONFLICT' } }]));
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    await screen.findByText('This tier changed while you were editing. Review the latest settings and retry.');
    expect(updateRequest()).toEqual({ expectedRevision: 'r1', config: '{"ingestReadingsPerSecond":100}' });
    const fresh = tier({ revision: 'r2', config: '{"ingestReadingsPerSecond":2000,"mfaRequired":true}' });
    view.rerender(<TierForm tier={fresh} onDone={vi.fn()} />);
    expect(screen.getByDisplayValue('100')).toBeDefined();
    gqlMock.mockClear();
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    expect(updateRequest()).toEqual({ expectedRevision: 'r2', config: '{"ingestReadingsPerSecond":100,"mfaRequired":true}' });
  });

  it('reconciles blank flags, trimmed text and equivalent numbers during a save', async () => {
    const done = vi.fn();
    render(<TierForm tier={tier()} onDone={done} />);
    const limit = await screen.findByDisplayValue('2000');
    let finish!: (result: { updateTenantTier: AdminTenantTierDetail }) => void;
    gqlMock.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    fireEvent.change(limit, { target: { value: '2000.0' } });
    fireEvent.change(screen.getByDisplayValue('Gold'), { target: { value: ' Gold ' } });
    const flag = screen.getByRole('checkbox');
    fireEvent.click(flag);
    fireEvent.click(flag);
    finish({ updateTenantTier: tier({ name: 'New', config: '{"ingestReadingsPerSecond":99,"mfaRequired":true}' }) });
    await waitFor(() => expect(done).toHaveBeenCalledOnce());
    expect(screen.getByDisplayValue('99')).toBeDefined();
    expect(screen.getByDisplayValue('New')).toBeDefined();
    expect(flag.getAttribute('aria-checked')).toBe('true');
  });

  it('sends only the rename once dimensions have loaded, even after reverting a limit', async () => {
    render(<TierForm tier={tier()} onDone={() => {}} />);
    const limit = await screen.findByDisplayValue('2000');
    fireEvent.change(limit, { target: { value: '100' } });
    fireEvent.change(limit, { target: { value: '2000' } });
    fireEvent.change(screen.getByDisplayValue('Gold'), { target: { value: 'Gold Plus' } });
    fireEvent.click(screen.getByRole('button', { name: /save/i }));

    await waitFor(() => expect(updateRequest()).toEqual({ expectedRevision: 'r1', name: 'Gold Plus' }));
  });

  it('omits equivalent numbers and trimmed text while saving a color change', async () => {
    render(<TierForm tier={tier()} onDone={vi.fn()} />);
    fireEvent.change(await screen.findByDisplayValue('2000'), { target: { value: '2000.0' } });
    fireEvent.change(screen.getByDisplayValue('Gold'), { target: { value: ' Gold ' } });
    fireEvent.change(screen.getByDisplayValue('The gold packaging'), { target: { value: 'The gold packaging ' } });
    fireEvent.click(screen.getByRole('radio', { name: /no color/i }));
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    await waitFor(() => expect(updateRequest()).toStrictEqual({ expectedRevision: 'r1', color: '' }));
  });

  it('distinguishes an explicit zero from an inherited limit', async () => {
    render(<TierForm tier={tier()} onDone={vi.fn()} />);
    await screen.findByDisplayValue('2000');
    fireEvent.change(document.getElementById('tier-integrationsPerTenant')!, { target: { value: '0' } });
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    await waitFor(() => expect(updateRequest()?.config).toBeDefined());
    expect(JSON.parse(updateRequest()!.config as string).integrationsPerTenant).toBe(0);
  });

  it('merges returned and refreshed settings with a limit edited during the save', async () => {
    const onDone = vi.fn();
    const view = render(<TierForm tier={tier()} onDone={onDone} />);
    await screen.findByDisplayValue('2000');
    let finish!: (result: { updateTenantTier: AdminTenantTierDetail }) => void;
    const pending = new Promise<{ updateTenantTier: AdminTenantTierDetail }>((resolve) => { finish = resolve; });
    gqlMock.mockReturnValueOnce(pending);
    fireEvent.change(screen.getByDisplayValue('Gold'), { target: { value: 'Plus' } });
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    fireEvent.change(document.getElementById('tier-ingestBurst')!, { target: { value: '70' } });
    finish({ updateTenantTier: tier({ name: 'Plus', config: '{"ingestReadingsPerSecond":300}' }) });
    await waitFor(() => expect(onDone).toHaveBeenCalledOnce());
    expect(screen.getByDisplayValue('300')).toBeDefined();
    const refreshed = tier({ name: 'Plus', config: '{"ingestReadingsPerSecond":400,"shedPriority":40}' });
    view.rerender(<TierForm tier={refreshed} onDone={onDone} />);
    await screen.findByDisplayValue('400');
    gqlMock.mockClear();
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    await waitFor(() => expect(updateRequest()?.config).toBeDefined());
    expect(JSON.parse(updateRequest()!.config as string)).toEqual({
      ingestReadingsPerSecond: 400, ingestBurst: 70, shedPriority: 40,
    });
  });

  it('does not resend a saved limit on a later rename in the same form', async () => {
    const onDone = vi.fn();
    render(<TierForm tier={tier()} onDone={onDone} />);
    const rate = await screen.findByDisplayValue('2000');
    gqlMock.mockResolvedValueOnce({ updateTenantTier: tier({ config: '{"ingestReadingsPerSecond":100}' }) });
    fireEvent.change(rate, { target: { value: '100' } });
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    await waitFor(() => expect(onDone).toHaveBeenCalledOnce());
    expect(JSON.parse(updateRequest()!.config as string)).toEqual({ ingestReadingsPerSecond: 100 });

    gqlMock.mockClear();
    fireEvent.change(screen.getByDisplayValue('Gold'), { target: { value: 'Gold Plus' } });
    fireEvent.click(screen.getByRole('button', { name: /save/i }));
    await waitFor(() => expect(updateRequest()).toStrictEqual({ expectedRevision: 'r1', name: 'Gold Plus' }));
  });

  it('sends explicit clears for edited fields only', async () => {
    render(<TierForm tier={tier()} onDone={() => {}} />);
    fireEvent.change(await screen.findByDisplayValue('2000'), { target: { value: '' } });
    fireEvent.change(screen.getByDisplayValue('The gold packaging'), { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: /save/i }));

    await waitFor(() => expect(updateRequest()).toEqual({ expectedRevision: 'r1', description: null, config: '{}' }));
  });

  it('shows, edits and sends the held, shed and geofence settings', async () => {
    render(
      <TierForm
        tier={tier({ config: '{"ingestReadingsPerSecond":2000,"shedPriority":70}' })}
        onDone={() => {}}
        aiModelsPanel={<div />}
      />,
    );
    fireEvent.mouseDown(await screen.findByRole('tab', { name: /settings/i }));
    const shed = (await screen.findByLabelText('Shed priority')) as HTMLInputElement;
    expect(shed.value).toBe('70');
    fireEvent.change(shed, { target: { value: '90' } });
    fireEvent.change(screen.getByLabelText('Held command ceiling'), { target: { value: '5000' } });
    fireEvent.change(screen.getByLabelText('Geofence count'), { target: { value: '100' } });
    fireEvent.click(screen.getAllByRole('button', { name: /save/i })[0]);

    await waitFor(() => expect(updateRequest()).toBeDefined());
    expect(Object.keys(updateRequest()!)).toEqual(['expectedRevision', 'config']);
    expect(JSON.parse(updateRequest()!.config as string)).toEqual({
      ingestReadingsPerSecond: 2000,
      shedPriority: 90,
      heldCommandCeiling: 5000,
      geoFenceCeiling: 100,
    });
  });

  it('shows, toggles and sends the mfaRequired flag as a boolean', async () => {
    render(<TierForm tier={tier()} onDone={() => {}} aiModelsPanel={<div />} />);
    fireEvent.mouseDown(await screen.findByRole('tab', { name: /settings/i }));
    const box = await screen.findByRole('checkbox', { name: 'Require two-factor authentication' });
    expect(box.getAttribute('aria-checked')).toBe('false');
    fireEvent.click(box);
    expect(box.getAttribute('aria-checked')).toBe('true');
    fireEvent.click(screen.getAllByRole('button', { name: /save/i })[0]);
    await waitFor(() => expect(updateRequest()).toBeDefined());
    expect(JSON.parse(updateRequest()!.config as string)).toEqual({
      ingestReadingsPerSecond: 2000,
      mfaRequired: true,
    });
  });

  it('shows a stored mfaRequired as on and clears it when unchecked', async () => {
    render(
      <TierForm
        tier={tier({ config: '{"ingestReadingsPerSecond":2000,"mfaRequired":true}' })}
        onDone={() => {}}
        aiModelsPanel={<div />}
      />,
    );
    fireEvent.mouseDown(await screen.findByRole('tab', { name: /settings/i }));
    const box = await screen.findByRole('checkbox', { name: 'Require two-factor authentication' });
    expect(box.getAttribute('aria-checked')).toBe('true');
    fireEvent.click(box);
    fireEvent.click(screen.getAllByRole('button', { name: /save/i })[0]);
    await waitFor(() => expect(updateRequest()).toBeDefined());
    expect(JSON.parse(updateRequest()!.config as string)).toEqual({ ingestReadingsPerSecond: 2000 });
  });

  it('refuses an out-of-range value without sending anything', async () => {
    render(<TierForm tier={tier()} onDone={() => {}} aiModelsPanel={<div />} />);
    fireEvent.mouseDown(await screen.findByRole('tab', { name: /settings/i }));
    fireEvent.change(await screen.findByLabelText('Shed priority'), { target: { value: '101' } });
    fireEvent.click(screen.getAllByRole('button', { name: /save/i })[0]);

    expect(await screen.findByText(/Shed priority must be a whole number from 1 to 100/)).toBeTruthy();
    expect(updateRequest()).toBeUndefined();
  });
});

describe('TierForm', () => {
  beforeEach(() => {
    gqlMock.mockReset();
    gqlMock.mockImplementation(async (_area: unknown, document: unknown) => {
      const doc = String(document);
      // 🔴 THE DIMENSIONS QUERY ANSWERS EMPTY, WHICH IS THE WHOLE FIXTURE. It is what puts
      // the settings editor in the state buildTierConfigPatch refuses to speak for — the
      // in-flight-or-failed case a real operator hits when the admin plane is slow.
      if (doc.includes('GovernanceDimensions')) return { governanceDimensions: [] };
      if (doc.includes('TierColorPalette')) return { tierColorPalette: { colors: ['amber'] } };
      if (doc.includes('mutation UpdateTenantTier')) return { updateTenantTier: tier() };
      return {};
    });
  });
  afterEach(cleanup);

  it('omits config entirely when the settings editor never rendered', async () => {
    render(<TierForm tier={tier()} onDone={() => {}} />);

    fireEvent.change(screen.getByDisplayValue('Gold'), { target: { value: 'Renamed' } });
    const save = await screen.findByRole('button', { name: /save/i });
    fireEvent.click(save);

    await waitFor(() => expect(updateRequest()).toBeDefined());
    const request = updateRequest()!;

    // 🔴 ABSENT, not null. `toBeUndefined()` alone would pass for a key holding undefined
    // AND for one holding nothing, which is fine here — both serialize away — but a null
    // must fail, and asserting the key is not present is what says so unambiguously.
    expect('config' in request && request.config !== undefined).toBe(false);

    // The counterweight: the save still happened and still carried the fields the form
    // does own. Without it, a form that submitted nothing at all would satisfy the
    // assertion above — the most convincing kind of green there is.
    expect(request.name).toBe('Renamed');
  });
});
