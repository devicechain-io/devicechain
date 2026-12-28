// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// 🔴 What a create form SAYS when it could not read the instance's token masks.
//
// The masks are advisory — the backend enforces only the grammar — so falling back to
// the built-in pattern is the right action, and blocking the form would be worse. The
// defect was never the fallback. It was that the fallback was indistinguishable from
// success: the field went on showing "Pattern: {slug}" as though that were the
// operator's configuration, and the regenerate button went on minting tokens from it.
//
// So the contract here is narrow and specific: the same token is still generated, and
// the field stops claiming the pattern is authoritative.
import '@/i18n/config';
import { useState } from 'react';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { masks, auth } = vi.hoisted(() => ({
  masks: { value: null as Record<string, string> | null },
  auth: { isAuthenticated: true, isIdentityAuthenticated: false },
}));

vi.mock('@/lib/token-masks', () => ({ getTokenMasks: () => Promise.resolve(masks.value) }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => auth }));

import { TokenField } from './token-field';

afterEach(cleanup);
beforeEach(() => {
  masks.value = null;
});

function renderField(onChange = vi.fn()) {
  render(<TokenField entityType="device" value="" onChange={onChange} />);
  return onChange;
}

const UNAVAILABLE = /Could not read this instance's ID pattern/;

describe('when the masks could not be read', () => {
  it('says the pattern is the built-in one, not this instance’s', async () => {
    renderField();
    expect(await screen.findByText(UNAVAILABLE)).toBeTruthy();
  });

  it('does not show the pattern hint as though it were authoritative', async () => {
    renderField();
    await screen.findByText(UNAVAILABLE);
    expect(screen.queryByText(/^Pattern:/)).toBeNull();
  });

  // The whole point of not blocking. A degraded read must not cost the operator the
  // button — that would trade a silent wrong value for a broken form, which is worse.
  it('still generates a token from the built-in pattern', async () => {
    const onChange = renderField();
    await screen.findByText(UNAVAILABLE);

    fireEvent.click(screen.getByRole('button', { name: 'Generate an ID' }));
    await waitFor(() => expect(onChange).toHaveBeenCalled());
    expect(onChange.mock.calls[0][0]).toBeTruthy();
  });
});

// 🔴 The counterweight, and the distinction the whole slice turns on. An operator who
// configured NOTHING gets `{}` — and the built-in pattern genuinely IS this instance's
// pattern, so warning would be false. Without this test, a component that showed the
// warning unconditionally would pass every case above.
describe('when the operator configured no masks', () => {
  it('says where the ID comes from, without a raw pattern or a warning', async () => {
    masks.value = {};
    renderField();

    expect(await screen.findByText(/Filled in from the name/)).toBeTruthy();
    expect(screen.queryByText(/slug/)).toBeNull();
    expect(screen.queryByText(UNAVAILABLE)).toBeNull();
  });
});

describe('when the masks were read', () => {
  it('shows the operator’s configured pattern', async () => {
    masks.value = { device: 'dev-{alphanumeric-4}' };
    renderField();

    expect(await screen.findByText(/dev-\{alphanumeric-4\}/)).toBeTruthy();
    expect(screen.queryByText(UNAVAILABLE)).toBeNull();
  });
});

describe('following the name', () => {
  type Props = Partial<Parameters<typeof TokenField>[0]>;
  function Form({ name, initial = '', ...props }: Props & { name: string; initial?: string }) {
    const [id, setId] = useState(initial);
    return <TokenField id="id" entityType="device" value={id} onChange={setId} seed={name} {...props} />;
  }
  const field = () => screen.getByRole('textbox') as HTMLInputElement;
  const shows = (id: string | RegExp) => waitFor(() => expect(field().value).toMatch(id));

  beforeEach(() => {
    masks.value = {};
  });

  it('fills the ID in from the name and keeps up with it', async () => {
    const view = render(<Form name="" />);
    await screen.findByText(/Filled in from the name/);
    expect(field().value).toBe('');
    view.rerender(<Form name="Bürogebäude" />);
    await shows(/^burogebaude$/);
    view.rerender(<Form name="Bürogebäude 2" />);
    await shows(/^burogebaude-2$/);
    view.rerender(<Form name="" />);
    await shows(/^$/);
  });

  it('leaves an ID the user typed alone', async () => {
    const view = render(<Form name="Pump 4" />);
    await shows(/^pump-4$/);
    fireEvent.change(field(), { target: { value: 'mine' } });
    view.rerender(<Form name="Pump 5" />);
    expect(field().value).toBe('mine');
  });

  it('does not change the random part of a mask while the name is typed', async () => {
    masks.value = { device: '{slug}-{alphanumeric-4}' };
    const view = render(<Form name="Pump" />);
    await shows(/^pump-.{4}$/);
    const random = field().value.slice(-4);
    view.rerender(<Form name="Pump 4" />);
    await shows(new RegExp(`^pump-4-${random}$`));
  });

  it('gives a name with no Latin letters a random ID', async () => {
    render(<Form name="水泵" />);
    await shows(/^[a-z0-9]{6}$/);
  });

  it('offers the next free ID when the first is taken', async () => {
    render(<Form name="Pump 4" checkAvailability={taken} />);
    await waitFor(() => expect(field().value).toBe('pump-4-3'), { timeout: 8000 });
    expect(screen.queryByText('That ID is already in use.')).toBeNull();
  });
  const taken = async (id: string) => !['pump-4', 'pump-4-2'].includes(id);

  it('never replaces a typed ID, also when it equals the suggestion', async () => {
    const view = render(<Form name="Pump 4" checkAvailability={taken} />);
    await shows(/^pump-4$/);
    fireEvent.change(field(), { target: { value: 'mine' } });
    fireEvent.change(field(), { target: { value: 'pump-4' } });
    expect(await screen.findByText('That ID is already in use.', {}, { timeout: 3000 })).toBeTruthy();
    view.rerender(<Form name="Pump 5" checkAvailability={taken} />);
    expect(field().value).toBe('pump-4');
  });

  it('keeps the next free ID within the longest an ID may be', async () => {
    masks.value = { device: 'x'.repeat(128) };
    render(<Form name="Pump" checkAvailability={async (id) => id.endsWith('-2')} />);
    await waitFor(() => expect(field().value).toBe('x'.repeat(126) + '-2'), { timeout: 3000 });
    expect(await screen.findByText(/^Pattern/)).toBeTruthy();
  });

  it('does not offer or accept the address of the create page', async () => {
    render(<Form name="New" besideCreatePage />);
    await shows(/^new-2$/);
    fireEvent.change(field(), { target: { value: 'NEW' } });
    expect(screen.getByText(/address of the create page/)).toBeTruthy();
  });

  it('fills in without a name only when asked to', async () => {
    render(<Form name="" autoGenerate />);
    await shows(/^[a-z0-9]{6}$/);
  });
});
