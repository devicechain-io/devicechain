// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The system-settings screen and its per-key editors.
//
// What is faked is the SEAM — the settings API and the toast — and nothing else.
// Every editor, its codec and its validation run for real, because those are the
// thing under test: the page's whole reason to exist is that a textarea could not
// tell an operator they were about to store something broken.
//
// 🔴 The assertions are about the properties the old page LACKED — a blocked save
// on an invalid value, a fallback that keeps an unreadable or unknown value
// visible, a draft that survives a glance at another tab. A test that only
// asserted "the fields render" would have passed against the textarea too.

import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { listSettingsMock, setSettingMock, clearSettingMock, toastMock, confirmMock } = vi.hoisted(
  () => ({
    listSettingsMock: vi.fn(),
    setSettingMock: vi.fn(),
    clearSettingMock: vi.fn(),
    toastMock: vi.fn(),
    confirmMock: vi.fn(),
  }),
);

vi.mock('@/lib/api/settings', () => ({
  listSettings: (...a: unknown[]) => listSettingsMock(...a),
  setSetting: (...a: unknown[]) => setSettingMock(...a),
  clearSetting: (...a: unknown[]) => clearSettingMock(...a),
}));

vi.mock('@/lib/buildings-here', () => ({ useBuildingsHere: () => 'on' }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: toastMock }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => confirmMock }));

import SettingsPage from './SettingsPage';

interface Row {
  key: string;
  value: string;
  description?: string;
  overridden?: boolean;
  updatedBy?: string | null;
  updatedAt?: string | null;
}

function setting(key: string, value: string, extra: Partial<Row> = {}): Row {
  return { key, value, description: `about ${key}`, overridden: false, ...extra };
}

const MASKS = 'entity.token_masks';
const BASEMAP = 'basemap.default';
const BRANDING = 'branding.default';
const LOCALE = 'locale.default';

async function renderWith(rows: Row[]) {
  listSettingsMock.mockResolvedValue(rows);
  render(<SettingsPage />);
  await screen.findByRole('tablist');
}

/** The Save button for the visible panel. */
function saveButton() {
  return screen.getByRole('button', { name: /save override/i }) as HTMLButtonElement;
}

/** The Reset button for the visible panel. */
function resetButton() {
  return screen.getByRole('button', { name: /reset to default/i }) as HTMLButtonElement;
}

/** Radix Tabs switches on mousedown, so a bare fireEvent.click does nothing. */
function selectTab(name: string | RegExp) {
  fireEvent.mouseDown(screen.getByRole('tab', { name }));
}

function rawJson() {
  return screen.getByRole('textbox', { name: /raw json/i }) as HTMLTextAreaElement;
}

beforeEach(() => {
  vi.clearAllMocks();
  setSettingMock.mockResolvedValue(undefined);
  clearSettingMock.mockResolvedValue(undefined);
  confirmMock.mockResolvedValue(true);
});

afterEach(cleanup);

describe('token masks editor', () => {
  it('keeps the selected settings tab mounted while a save refetches', async () => {
    await renderWith([setting('first.raw', '{}'), setting('second.raw', '{}')]);
    selectTab('second.raw');
    fireEvent.change(rawJson(), { target: { value: '{"updated":true}' } });
    let finish!: (rows: Row[]) => void;
    listSettingsMock.mockReturnValueOnce(new Promise<Row[]>((resolve) => { finish = resolve; }));
    fireEvent.click(saveButton());
    await waitFor(() => expect(listSettingsMock).toHaveBeenCalledTimes(2));
    expect(screen.getByRole('tab', { name: 'second.raw' }).getAttribute('aria-selected')).toBe('true');
    finish([setting('first.raw', '{}'), setting('second.raw', '{"updated":true}')]);
    await waitFor(() => expect(rawJson().value).toContain('updated'));
    expect(screen.getByRole('tab', { name: 'second.raw' }).getAttribute('aria-selected')).toBe('true');
  });

  it('renders a row per stored mask, with the sample each one would mint', async () => {
    await renderWith([setting(MASKS, '{"default":"{slug}","device":"device-{numeric-3}"}')]);

    // The sample is the thing the JSON could not show. "{numeric-3}" is three
    // digits, so the operator sees the shape without saving and going to look.
    expect(screen.getByDisplayValue('device-{numeric-3}')).toBeTruthy();
    expect(screen.getByText('device-000')).toBeTruthy();
  });

  it('blocks the save on a mask that would silently mint nothing, and says which', async () => {
    await renderWith([setting(MASKS, '{"device":"device-{alphanumeric-4}"}')]);

    const mask = screen.getByDisplayValue('device-{alphanumeric-4}');
    fireEvent.change(mask, { target: { value: 'dev-{sulg}' } });

    // The defect: an unknown placeholder contributes NOTHING, so this mints "dev-".
    expect(await screen.findByText(/\{sulg\}/)).toBeTruthy();
    expect(saveButton().disabled).toBe(true);
    expect(setSettingMock).not.toHaveBeenCalled();
  });

  it('blocks a mask with no placeholder, which would collide on every entity', async () => {
    await renderWith([setting(MASKS, '{"device":"device-{alphanumeric-4}"}')]);

    fireEvent.change(screen.getByDisplayValue('device-{alphanumeric-4}'), {
      target: { value: 'device' },
    });

    expect(await screen.findByText(/identical ID/i)).toBeTruthy();
    expect(saveButton().disabled).toBe(true);
  });

  // The counterweight: without it, an editor that blocked EVERYTHING would pass
  // every test above.
  it('saves a valid edit, compacted, under the same key', async () => {
    await renderWith([setting(MASKS, '{"device":"device-{alphanumeric-4}"}')]);

    fireEvent.change(screen.getByDisplayValue('device-{alphanumeric-4}'), {
      target: { value: 'dev-{slug}' },
    });
    await waitFor(() => expect(saveButton().disabled).toBe(false));
    fireEvent.click(saveButton());

    await waitFor(() =>
      expect(setSettingMock).toHaveBeenCalledWith(MASKS, '{"device":"dev-{slug}"}'),
    );
  });

  it('keeps a mask stored for an entity type this build does not know', async () => {
    await renderWith([setting(MASKS, '{"some-future-type":"{slug}"}')]);

    // Visible, editable, and flagged — not dropped, which is what a picker over a
    // closed vocabulary would otherwise do to it. The picker's accessible name is
    // its label AND its current value, which is why both appear here.
    expect(screen.getByText(/unrecognized entity type/i)).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Entity type some-future-type' })).toBeTruthy();
  });
});

describe('the raw JSON fallback', () => {
  it('shows a key the server knows and this console has no editor for', async () => {
    await renderWith([setting('some.future.key', '{"a":1}')]);

    // The tab is labelled with the key itself, and the value is editable.
    expect(screen.getByRole('tab', { name: 'some.future.key' })).toBeTruthy();
    expect(rawJson()).toBeTruthy();
  });

  it('falls back when a stored value is beyond its own editor, and says so', async () => {
    // A token-masks value whose entries are not strings: legal JSON, wrong shape.
    await renderWith([setting(MASKS, '{"device":42}')]);

    expect(screen.getByText(/not in the shape this editor understands/i)).toBeTruthy();
    expect(rawJson().value).toBe(JSON.stringify({ device: 42 }, null, 2));
  });

  it('blocks the save on raw JSON that does not parse', async () => {
    await renderWith([setting('some.future.key', '{"a":1}')]);

    fireEvent.change(rawJson(), { target: { value: '{ not json' } });

    expect(await screen.findByText(/must be valid json/i)).toBeTruthy();
    expect(saveButton().disabled).toBe(true);
  });
});

describe('the shared frame', () => {
  it('keeps a draft when another tab is visited', async () => {
    // 🔴 Radix unmounts the inactive panel, so a draft held inside a panel would
    // be discarded by a glance at another tab. This is why drafts live in the page.
    await renderWith([
      setting(MASKS, '{"device":"device-{alphanumeric-4}"}'),
      setting('some.future.key', '{"a":1}'),
    ]);

    fireEvent.change(screen.getByDisplayValue('device-{alphanumeric-4}'), {
      target: { value: 'dev-{slug}' },
    });
    // Radix Tabs activates on mousedown (and on focus), not on a bare click event.
    selectTab('some.future.key');
    await waitFor(() => expect(rawJson()).toBeTruthy());
    selectTab(/token masks/i);

    expect(await screen.findByDisplayValue('dev-{slug}')).toBeTruthy();
  });

  it('offers Reset only for an overridden setting', async () => {
    await renderWith([setting(MASKS, '{"default":"{slug}"}', { overridden: false })]);
    expect(resetButton().disabled).toBe(true);

    cleanup();
    await renderWith([
      setting(MASKS, '{"default":"{slug}"}', { overridden: true, updatedBy: 'op@example.invalid' }),
    ]);
    expect(resetButton().disabled).toBe(false);
    expect(screen.getByText(/op@example.invalid/)).toBeTruthy();

    fireEvent.click(resetButton());
    await waitFor(() => expect(clearSettingMock).toHaveBeenCalledWith(MASKS));
  });

  it('does not treat re-formatting as an edit', async () => {
    // The stored value arrives compact and is shown pretty-printed; that is
    // formatting, not a change, and Save must stay disabled until something real
    // happens. Otherwise every tab opens dirty and Save means nothing.
    await renderWith([setting(MASKS, '{"default":"{slug}"}')]);
    expect(saveButton().disabled).toBe(true);
  });
});

describe('instance defaults reuse the tenant editors', () => {
  it('edits basemap.default through the same fields the tenant editor uses', async () => {
    await renderWith([setting(BASEMAP, '{"tileUrl":"https://a.invalid/{z}/{x}/{y}.png","attribution":"© A"}')]);

    // The provider picker and the raw fields are the tenant editor's, mounted here.
    expect(screen.getByDisplayValue('https://a.invalid/{z}/{x}/{y}.png')).toBeTruthy();
    expect(screen.getByDisplayValue('© A')).toBeTruthy();
  });

  it('blocks a tile URL with no credit line at the instance tier too', async () => {
    await renderWith([setting(BASEMAP, '{"tileUrl":"https://a.invalid/{z}/{x}/{y}.png","attribution":"© A"}')]);

    fireEvent.change(screen.getByDisplayValue('© A'), { target: { value: '' } });

    expect(saveButton().disabled).toBe(true);
  });

  // 🔴 #704's field-loss shape: Number('12x') is NaN and JSON.stringify writes NaN
  // as null, so a stray character in a camera field must BLOCK rather than reach
  // the wire as a cleared value.
  it('never writes a non-numeric camera field to the wire as null', async () => {
    await renderWith([
      setting(BASEMAP, '{"tileUrl":"https://a.invalid/{z}/{x}/{y}.png","attribution":"© A","zoom":9}'),
    ]);

    fireEvent.change(screen.getByDisplayValue('9'), { target: { value: '9x' } });

    expect(saveButton().disabled).toBe(true);
    expect(setSettingMock).not.toHaveBeenCalled();
  });

  it('omits an empty branding field rather than storing null', async () => {
    await renderWith([setting(BRANDING, '{"title":"Acme","primary":"#1f9fb7"}')]);

    fireEvent.change(screen.getByDisplayValue('Acme'), { target: { value: '' } });
    await waitFor(() => expect(saveButton().disabled).toBe(false));
    fireEvent.click(saveButton());

    await waitFor(() => expect(setSettingMock).toHaveBeenCalled());
    const [, value] = setSettingMock.mock.calls[0] as [string, string];
    expect(JSON.parse(value)).toEqual({ primary: '#1f9fb7' });
  });

  it('describes the instance logo as a URL saved with Save override, not an upload', async () => {
    await renderWith([setting(BRANDING, '{}')]);

    expect(screen.getByText(/Saved with Save override/i)).toBeTruthy();
    expect(screen.queryByText(/object store/i)).toBeNull();
    expect(screen.queryByText(/not part of Save/i)).toBeNull();
  });

  it('blocks a non-hex branding colour', async () => {
    await renderWith([setting(BRANDING, '{"primary":"#1f9fb7"}')]);

    fireEvent.change(screen.getByDisplayValue('#1f9fb7'), { target: { value: 'blue' } });

    expect(saveButton().disabled).toBe(true);
  });

  it('blocks saving instance branding with a reason while the logo height is unreadable', async () => {
    await renderWith([setting(BRANDING, '{"title":"Original","logoMaxHeight":28}'), setting(BASEMAP, '{}')]);
    fireEvent.change(screen.getByDisplayValue('Original'), { target: { value: 'Updated' } });
    expect(saveButton().disabled).toBe(false);

    const height = screen.getByRole('spinbutton', { name: /logo max height/i });
    fireEvent.change(height, { target: { value: '28x' } });
    expect(saveButton().disabled).toBe(true);
    expect(screen.getByRole('button', {
      name: /save override/i,
      description: 'Fix the highlighted number first.',
    })).toBe(saveButton());
    fireEvent.click(saveButton());
    expect(setSettingMock).not.toHaveBeenCalled();

    // Leaving the tab discards the field's unreadable text. It must keep the last valid height.
    selectTab('Map');
    selectTab('Branding');
    expect(screen.getByRole('spinbutton', { name: /logo max height/i })).toHaveProperty('value', '28');
    expect(saveButton().disabled).toBe(false);
  });
});

describe('the tab bar', () => {
  it('names each known setting and falls back to the key for the rest', async () => {
    await renderWith([
      setting(MASKS, '{"default":"{slug}"}'),
      setting(BRANDING, '{}'),
      setting(BASEMAP, '{}'),
      setting('some.future.key', '{}'),
    ]);

    const tabs = within(screen.getByRole('tablist')).getAllByRole('tab');
    expect(tabs.map((t) => t.textContent)).toEqual([
      'Token masks',
      'Branding',
      'Map',
      'some.future.key',
      'Functional areas',
    ]);
  });
});

// ── The defects an adversarial review found, each with the symptom it produced ──
//
// 🔴 Every one of these passed the suite above before it was fixed. They are here
// because "the editors render and the save gate works" was never the hard part.

describe('a draft is form state, not re-derived from JSON', () => {
  // 🔴 The host used to hold serialized JSON and rebuild the form from it on every
  // keystroke, which required each editor's serializer to round-trip losslessly
  // through half-typed states. It did not: Number("33.") is 33, so the decimal
  // point was dropped and fed back into the input as the operator typed it.
  // Latitude and longitude are inherently decimal — this made them unenterable by
  // typing at all, only by pasting a complete value.
  it('lets a decimal coordinate be typed one character at a time', async () => {
    await renderWith([
      setting(BASEMAP, '{"tileUrl":"https://a.invalid/{z}/{x}/{y}.png","attribution":"© A"}'),
    ]);
    const lat = document.getElementById('bm-center-lat') as HTMLInputElement;

    fireEvent.change(lat, { target: { value: '33' } });
    fireEvent.change(lat, { target: { value: '33.' } });
    expect(lat.value).toBe('33.');

    fireEvent.change(lat, { target: { value: '33.7' } });
    expect(lat.value).toBe('33.7');
  });

  it('keeps a leading zero and a trailing zero while they are being typed', async () => {
    await renderWith([setting(BASEMAP, '{}')]);
    const zoom = document.getElementById('bm-zoom') as HTMLInputElement;
    fireEvent.change(zoom, { target: { value: '1.50' } });
    expect(zoom.value).toBe('1.50');
  });

  // Same root cause, string fields: the serializer trimmed, so a trailing space
  // was stripped from under the cursor and could never be typed.
  it('lets a trailing space be typed into the attribution', async () => {
    await renderWith([setting(BASEMAP, '{}')]);
    const credit = document.getElementById('bm-attribution') as HTMLInputElement;
    fireEvent.change(credit, { target: { value: '© A ' } });
    expect(credit.value).toBe('© A ');
  });

  // The counterweight: the wire value is still trimmed and coerced. Only the
  // DRAFT is preserved verbatim — otherwise this would just move the bug.
  it('still trims and coerces on the way to the server', async () => {
    await renderWith([setting(BASEMAP, '{}')]);
    fireEvent.change(document.getElementById('bm-tile-url') as HTMLInputElement, {
      target: { value: '  https://a.invalid/{z}/{x}/{y}.png  ' },
    });
    fireEvent.change(document.getElementById('bm-attribution') as HTMLInputElement, {
      target: { value: '© A ' },
    });
    fireEvent.change(document.getElementById('bm-zoom') as HTMLInputElement, {
      target: { value: '9' },
    });
    await waitFor(() => expect(saveButton().disabled).toBe(false));
    fireEvent.click(saveButton());

    await waitFor(() => expect(setSettingMock).toHaveBeenCalled());
    const [, value] = setSettingMock.mock.calls[0] as [string, string];
    expect(JSON.parse(value)).toEqual({
      tileUrl: 'https://a.invalid/{z}/{x}/{y}.png',
      attribution: '© A',
      zoom: 9,
    });
  });
});

describe('a value the editor cannot fully model', () => {
  // 🔴 The server decodes these values CASE-INSENSITIVELY, so `tileURL` binds to
  // the TileURL field and is stored, valid, and serving tiles to every
  // non-overriding tenant. The console read `v.tileUrl` exactly, saw nothing, and
  // mounted the typed editor over it — empty fields above real data. Editing the
  // zoom then saved `{"zoom":10}` and wiped the tile source instance-wide, with no
  // error at any layer. Pinned server-side by
  // TestKeyCasingIsAcceptedBecauseTheJsonDecoderIsCaseInsensitive.
  it('does not load a case-variant key into the typed form', async () => {
    await renderWith([
      setting(BASEMAP, '{"tileURL":"https://a.invalid/{z}/{x}/{y}.png","attribution":"© A"}'),
    ]);

    expect(screen.getByText(/not in the shape this editor understands/i)).toBeTruthy();
    // The real value is visible and editable, rather than absent from a form that
    // would then overwrite it.
    expect(rawJson().value).toContain('tileURL');
    expect(document.getElementById('bm-tile-url')).toBeNull();
  });

  // The version-skew case: a field a newer server grew that this console predates.
  // Loading it into the typed form would drop it on the next save.
  it('does not load a value carrying a field this build does not know', async () => {
    await renderWith([setting(BASEMAP, '{"tileUrl":"https://a.invalid/{z}/{x}/{y}.png","attribution":"© A","bearing":45}')]);

    expect(rawJson().value).toContain('bearing');
    expect(document.getElementById('bm-tile-url')).toBeNull();
  });

  it('applies the same rule to branding', async () => {
    await renderWith([setting(BRANDING, '{"Title":"Acme"}')]);
    expect(rawJson().value).toContain('Title');
  });

  // The counterweight: a value the editor DOES fully model still gets the form.
  // Without this, a guard that rejected everything would pass all three above.
  it('still loads a value it models completely', async () => {
    await renderWith([
      setting(BASEMAP, '{"tileUrl":"https://a.invalid/{z}/{x}/{y}.png","attribution":"© A"}'),
    ]);
    expect(document.getElementById('bm-tile-url')).toBeTruthy();
    expect(screen.queryByText(/not in the shape this editor understands/i)).toBeNull();
  });
});

describe('the raw JSON editor', () => {
  // 🔴 The fallback section was built inside the host's render body, so it was a
  // NEW component type on every render — React remounted the textarea and dropped
  // focus after each keystroke. The one screen whose purpose is repairing a broken
  // value needed a mouse click per character. The existing typing test missed it
  // because it used the unknown-key path, whose section came from a useMemo.
  it('keeps focus and identity across a keystroke', async () => {
    await renderWith([setting(MASKS, '{"device":42}')]);

    const before = rawJson();
    before.focus();
    expect(document.activeElement).toBe(before);

    fireEvent.change(before, { target: { value: '{"device":"{slug}"}' } });

    const after = rawJson();
    expect(after).toBe(before);
    expect(document.activeElement).toBe(after);
  });

  // It must also not flip out from under the operator the moment their JSON
  // becomes loadable — the editor is chosen once, when the draft is seeded.
  it('does not switch to the typed editor mid-edit', async () => {
    await renderWith([setting(MASKS, '{"device":42}')]);
    fireEvent.change(rawJson(), { target: { value: '{"device":"{slug}"}' } });

    expect(rawJson()).toBeTruthy();
  });
});

describe('what is validated is what would be sent', () => {
  // 🔴 The editors used to validate the DRAFT while toJson independently decided
  // what to emit — two descriptions of "acceptable", agreeing only because the
  // same predicate was written twice. When they disagree the failure is silent:
  // validate passes a draft, toJson quietly omits the field it could not make
  // sense of, and the save succeeds having discarded it.
  //
  // Validating the produced JSON removes the second description. The obligation
  // that replaces it is that toJson be TOTAL — everything typed must appear —
  // which is what this asserts.
  it('carries a half-typed number into the JSON so it can be refused there', async () => {
    await renderWith([setting(BASEMAP, '{}')]);
    fireEvent.change(document.getElementById('bm-zoom') as HTMLInputElement, {
      target: { value: '9x' },
    });

    // Refused — and refused because the value REACHED the JSON, not because a
    // separate check on the form happened to agree with what was emitted.
    expect(saveButton().disabled).toBe(true);
    expect(screen.getByText(/not a number|no es un número/i)).toBeTruthy();
  });
});

// 🔴 locale.default is the only setting whose stored value is a BARE JSON STRING
// rather than an object, so it exercises a codec path none of the other three do:
// `onlyKnownKeys` never runs, and "is this the shape my editor models?" is a
// typeof check. Both directions are pinned here — a string loads into the field, a
// non-string falls back to raw JSON — because the failure mode of getting it wrong
// is the full-replace field loss the registry exists to prevent.
describe('locale default editor', () => {
  const tagField = () => screen.getByLabelText(/language tag/i) as HTMLInputElement;

  it('loads the stored tag into the field', async () => {
    await renderWith([setting(LOCALE, '"es"')]);
    expect(tagField().value).toBe('es');
  });

  it('saves the tag as a bare JSON string, not as an object', async () => {
    await renderWith([setting(LOCALE, '"en"')]);
    fireEvent.change(tagField(), { target: { value: 'pt-BR' } });
    fireEvent.click(saveButton());

    await waitFor(() => expect(setSettingMock).toHaveBeenCalledTimes(1));
    expect(setSettingMock.mock.calls[0]).toEqual([LOCALE, '"pt-BR"']);
  });

  it('offers the shipped locales as one-click shortcuts', async () => {
    await renderWith([setting(LOCALE, '"en"')]);
    fireEvent.click(screen.getByRole('button', { name: /es\s*Español/i }));
    expect(tagField().value).toBe('es');
  });

  it('blocks a value that is not a language tag, and says so', async () => {
    await renderWith([setting(LOCALE, '"en"')]);
    fireEvent.change(tagField(), { target: { value: 'en_US' } });

    expect(await screen.findByText(/is not a language tag/i)).toBeTruthy();
    expect(saveButton().disabled).toBe(true);
    expect(setSettingMock).not.toHaveBeenCalled();
  });

  // 🔴 AN EMPTY FIELD IS A CHOICE, NOT AN UNFINISHED FORM — it stores JSON `null`,
  // meaning "no instance-wide default; each viewer's browser decides". This is the
  // state the setting SHIPS in, and the first version of this editor could not express
  // it at all: the field refused to be emptied and the shipped default was a concrete
  // "en", which every unconfigured instance then applied over every viewer's browser
  // language. The screen says what the empty state does, so it does not read as a form
  // waiting to be filled.
  it('saves an emptied field as null, and says what that means', async () => {
    await renderWith([setting(LOCALE, '"es"')]);
    fireEvent.change(tagField(), { target: { value: '' } });

    expect(await screen.findByText(/no instance-wide default/i)).toBeTruthy();
    expect(saveButton().disabled).toBe(false);

    fireEvent.click(saveButton());
    await waitFor(() => expect(setSettingMock).toHaveBeenCalledWith(LOCALE, 'null'));
  });

  // The other direction: a stored null loads AS the empty field rather than dropping to
  // the raw editor, so the operator can see and change the state the setting ships in.
  it('loads a stored null as the empty field rather than as raw JSON', async () => {
    await renderWith([setting(LOCALE, 'null')]);

    expect(tagField().value).toBe('');
    expect(screen.queryByRole('textbox', { name: /raw json/i })).toBeNull();
  });

  // 🔴 The editor emits the CANONICAL form, because the server refuses anything else —
  // it holds a validator and no normalizer, so whatever it accepts is stored verbatim,
  // and a stored "  ES-mx " would make this setting read as dirty on load with Save
  // enabled before anyone typed.
  it('sends the canonical form of what was typed', async () => {
    await renderWith([setting(LOCALE, '"en"')]);
    fireEvent.change(tagField(), { target: { value: '  ES-mx ' } });
    fireEvent.click(saveButton());

    await waitFor(() => expect(setSettingMock).toHaveBeenCalledWith(LOCALE, '"es-MX"'));
  });

  // 🔴 The counterweight to every block above: a well-formed tag with no catalog in
  // this build must still SAVE. The server accepts it — the shipped set lives with
  // the catalogs, not in the backend — so refusing it here would be stricter than
  // the platform and would leave the operator no way through. It gets a warning, not
  // an error.
  it('warns about a tag this build ships no catalog for, but still allows the save', async () => {
    await renderWith([setting(LOCALE, '"en"')]);
    fireEvent.change(tagField(), { target: { value: 'fr' } });

    expect(await screen.findByText(/no catalog for/i)).toBeTruthy();
    expect(saveButton().disabled).toBe(false);

    fireEvent.click(saveButton());
    await waitFor(() => expect(setSettingMock).toHaveBeenCalledWith(LOCALE, '"fr"'));
  });

  // A value that is neither a string NOR null cannot be modelled by this editor, so it
  // must fall back to raw JSON rather than load as blank and then be saved over — the
  // full-replace field loss the registry exists to prevent. (`null` is excluded from
  // this rule on purpose: it is a state this editor models, see above.)
  it('falls back to the raw editor for an object-shaped value', async () => {
    await renderWith([setting(LOCALE, '{"locale":"es"}')]);

    expect(rawJson().value).toContain('locale');
    expect(screen.queryByLabelText(/language tag/i)).toBeNull();
  });

  it('falls back to the raw editor for a number', async () => {
    await renderWith([setting(LOCALE, '5')]);

    expect(rawJson().value).toContain('5');
    expect(screen.queryByLabelText(/language tag/i)).toBeNull();
  });
});

describe('an edit made while a save re-reads the list', () => {
  // 🔴 The panels stay mounted while the list re-read a save triggers is in
  // flight, and the list is the sticky display value: until the re-read answers
  // it still holds the value from BEFORE the save. A draft re-seeded from it
  // shows the old value, so an edit made in that window is built on the old
  // value and the second save reverts the first. Each re-read here is a deferred
  // promise, so the window is held open for exactly as long as the test needs.
  const KEY = 'some.raw.key';

  function deferred<T>() {
    let resolve!: (v: T) => void;
    let reject!: (e: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  }

  async function saveWhileReloadHangs(stored: Row) {
    const reload = deferred<Row[]>();
    listSettingsMock.mockReturnValueOnce(reload.promise);
    setSettingMock.mockResolvedValueOnce(stored);
    fireEvent.change(rawJson(), { target: { value: stored.value } });
    fireEvent.click(saveButton());
    await waitFor(() => expect(listSettingsMock).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(toastMock).toHaveBeenCalled());
    return reload;
  }

  it('shows what was saved, and a second edit builds on it, not on the old value', async () => {
    await renderWith([setting(KEY, '{"a":0}')]);
    const reload = await saveWhileReloadHangs(setting(KEY, '{"a":1}', { overridden: true }));

    // The re-read has not answered. The panel shows the saved value anyway…
    await waitFor(() => expect(rawJson().value).toBe(JSON.stringify({ a: 1 }, null, 2)));
    // …is not dirty against it, and knows it is now an override.
    expect(saveButton().disabled).toBe(true);
    expect(resetButton().disabled).toBe(false);

    // The operator's next edit starts from what they see, and Save sends a value
    // that still carries the first save.
    const edited = rawJson().value.replace('"a": 1', '"a": 1, "b": 2');
    fireEvent.change(rawJson(), { target: { value: edited } });
    setSettingMock.mockResolvedValueOnce(setting(KEY, '{"a":1,"b":2}', { overridden: true }));
    listSettingsMock.mockReturnValueOnce(deferred<Row[]>().promise);
    await waitFor(() => expect(saveButton().disabled).toBe(false));
    fireEvent.click(saveButton());
    await waitFor(() => expect(setSettingMock).toHaveBeenLastCalledWith(KEY, '{"a":1,"b":2}'));
    reload.resolve([setting(KEY, '{"a":1}', { overridden: true })]);
  });

  it('applies to Reset too: the default the server answered with is the baseline', async () => {
    await renderWith([setting(KEY, '{"a":1}', { overridden: true, updatedBy: 'op@example.invalid' })]);
    const reload = deferred<Row[]>();
    listSettingsMock.mockReturnValueOnce(reload.promise);
    clearSettingMock.mockResolvedValueOnce(setting(KEY, '{"a":0}'));
    fireEvent.click(resetButton());
    await waitFor(() => expect(listSettingsMock).toHaveBeenCalledTimes(2));

    await waitFor(() => expect(rawJson().value).toBe(JSON.stringify({ a: 0 }, null, 2)));
    expect(resetButton().disabled).toBe(true);
    reload.resolve([setting(KEY, '{"a":0}')]);
  });

  it('keeps the saved value when the re-read fails', async () => {
    await renderWith([setting(KEY, '{"a":0}')]);
    const reload = await saveWhileReloadHangs(setting(KEY, '{"a":1}', { overridden: true }));
    reload.reject(new Error('network'));

    // The list still holds the pre-save value; the write's own answer is newer.
    await waitFor(() => expect(listSettingsMock).toHaveBeenCalledTimes(2));
    await new Promise((r) => setTimeout(r, 0));
    expect(rawJson().value).toBe(JSON.stringify({ a: 1 }, null, 2));
  });

  // The counterweight: the saved value must not outlive the re-read. Once the list
  // answers, IT is the baseline — here it carries a later write by someone else,
  // which a held-over save answer would hide.
  it('hands back to the list once the re-read answers', async () => {
    await renderWith([setting(KEY, '{"a":0}')]);
    const reload = await saveWhileReloadHangs(setting(KEY, '{"a":1}', { overridden: true }));
    await waitFor(() => expect(rawJson().value).toBe(JSON.stringify({ a: 1 }, null, 2)));

    reload.resolve([setting(KEY, '{"a":7}', { overridden: true })]);
    await waitFor(() => expect(rawJson().value).toBe(JSON.stringify({ a: 7 }, null, 2)));
  });
});

it('explains the known settings in the reader’s language, and keeps the server’s text for any other', async () => {
  await i18n.changeLanguage('es');
  try {
    await renderWith([setting(MASKS, '{"default":"{slug}"}'), setting('future.setting', '{}')]);
    expect(screen.getByText(/^Las plantillas que usa la consola/)).toBeTruthy();
    expect(screen.queryByText(`about ${MASKS}`)).toBeNull();
    selectTab('future.setting');
    expect(await screen.findByText('about future.setting')).toBeTruthy();
  } finally {
    await i18n.changeLanguage('en');
  }
});
