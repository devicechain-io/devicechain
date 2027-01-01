// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Kiosk mode, the URL deep link, the theme, and the access-token refresh, driven through the
// real App. Only the transport (gql), the board renderer and the published-dashboard fetch are
// faked: the renderer because a chart library has no business in these assertions, the fetch
// because it needs a server.

import { getAuthSessionGeneration, GraphQLRequestError } from '@devicechain/client';
import { DashboardHub, FLEET_REFRESH_MS, type BoardTarget, type SlotBinding, type TimeRangeState, type WidgetInstance } from '@devicechain/dashboards';
import { createBuiltinWidgetRegistry, preloadWidgets } from '@devicechain/widgets';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
  gql: vi.fn(),
  load: vi.fn(),
  getter: null as null | (() => Promise<string | null>),
  // The props the board renderer was last mounted with.
  rendered: null as null | {
    timeRange?: TimeRangeState;
    openBoard?: (target: BoardTarget, range: TimeRangeState) => void;
    bindings?: Record<string, SlotBinding>;
  },
  // What the hub says of its socket.
  connection: 'live' as 'live' | 'reconnecting' | 'offline',
  fleetHub: null as DashboardHub | null,
}));

vi.mock('@devicechain/client', async (orig) => {
  const actual = await orig<typeof import('@devicechain/client')>();
  return {
    ...actual,
    gql: (...a: unknown[]) => h.gql(...a),
    setAuthTokenGetter: (g: null | (() => Promise<string | null>)) => {
      h.getter = g;
      actual.setAuthTokenGetter(g);
    },
  };
});
vi.mock('@devicechain/widget-sdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/widget-sdk')>()),
  useDashboardHub: () => h.fleetHub ?? {},
  useHubConnectionState: () => h.connection,
  useSlotCandidates: () => undefined,
}));
vi.mock('@devicechain/widgets', async (orig) => {
  const React = await import('react');
  const actual = await orig<typeof import('@devicechain/widgets')>();
  return {
    ...actual,
    DashboardRenderer: (props: NonNullable<typeof h.rendered>) => {
      h.rendered = props;
      if (h.fleetHub) return React.createElement(actual.ConnectedWidget, { hub: h.fleetHub, widget: fleetWidget });
      return React.createElement('div', { 'data-testid': 'board' });
    },
  };
});
vi.mock('@devicechain/dashboards', async (orig) => ({
  ...(await orig<Record<string, unknown>>()),
  createDeviceResolver: () => ({ deviceExists: async () => true }),
  createEntityLister: () => ({}),
}));
vi.mock('./load', async (orig) => ({
  ...(await orig<typeof import('./load')>()),
  loadPublishedDashboard: (...a: unknown[]) => h.load(...a),
}));

import App from './App';
import i18n from './i18n/config';
import { LOGIN, REFRESH, SELECT_TENANT, TENANT_BASEMAP } from './queries';
import { leaveSsoReturn, resetSsoStateForTests, startSso } from './sso';

const t = (key: string) => i18n.t(key);
const HANDOFF = 'dc-dash-sso-session';
const NOW = Date.UTC(2026, 9, 14, 12, 0, 0);
const fleetWidget: WidgetInstance = {
  id: 'fleet', type: 'fleet-total',
  layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
  datasource: { kind: 'fleet', target: { kind: 'group', token: 'tanks' }, measurements: ['fuel'] },
  options: { stat: 'sum' },
};

function jwt(expSecondsFromNow: number, scp?: string[]): string {
  return `h.${btoa(JSON.stringify({
    exp: Math.floor(Date.now() / 1000) + expSecondsFromNow, scp,
  })).replace(/=+$/, '')}.s`;
}

function landOn(search: string) {
  window.history.replaceState(null, '', '/dash/' + search);
}

const board = {
  loaded: {
    definition: { schemaVersion: 1, title: 'Wall board', canvas: {}, slots: {}, widgets: [] },
    manifest: {},
    registry: {},
  },
};

// One mock serves the whole flow, routed by document.
function serve(over: { select?: () => unknown; refresh?: (vars: { refreshToken: string }) => unknown } = {}) {
  h.gql.mockImplementation(async (_area: string, doc: unknown, vars: any) => {
    if (doc === LOGIN) {
      return { login: { identityToken: 'id', memberships: [{ tenant: 'acme', roles: [], ssoRequired: false }] } };
    }
    if (doc === SELECT_TENANT) {
      return over.select ? over.select() : { selectTenant: { accessToken: jwt(3600), refreshToken: jwt(86400) } };
    }
    if (doc === REFRESH) {
      if (!over.refresh) throw new Error('unexpected refresh');
      return over.refresh(vars);
    }
    throw new Error('unexpected document');
  });
}

async function signIn() {
  fireEvent.change(screen.getByLabelText(t('signIn:emailLabel')), { target: { value: 'a@b.co' } });
  fireEvent.change(screen.getByLabelText(t('signIn:passwordLabel')), { target: { value: 'pw' } });
  fireEvent.click(screen.getByRole('button', { name: t('signIn:submit') }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
}

beforeEach(async () => {
  vi.useFakeTimers();
  h.connection = 'live';
  vi.setSystemTime(NOW);
  h.gql.mockReset();
  h.load.mockReset();
  h.load.mockResolvedValue(board);
  h.getter = null;
  h.fleetHub = null;
  resetSsoStateForTests();
  window.sessionStorage.clear();
  window.localStorage.clear();
  document.documentElement.classList.remove('dark');
  await i18n.changeLanguage('en');
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  landOn('');
});

it('loads the published board opened by a widget, binds the device, and returns to the source', async () => {
  landOn('?dashboard=fleet');
  serve();
  h.load.mockResolvedValueOnce(board).mockResolvedValueOnce({
    loaded: { ...board.loaded, definition: { ...board.loaded.definition, title: 'Device detail', slots: { device: { type: 'device' } } } },
  });
  render(<App />);
  await signIn();
  expect(screen.getByText('Wall board')).toBeTruthy();
  expect(h.rendered?.openBoard).toBeDefined();
  await act(async () => {
    h.rendered?.openBoard?.({ boardToken: 'detail', slot: 'device', deviceToken: 'pump-2' }, { spanSeconds: 21600, paused: false });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(h.load).toHaveBeenLastCalledWith('detail', '');
  expect(screen.getByText('Device detail')).toBeTruthy();
  expect(h.rendered?.bindings).toEqual({ device: { kind: 'device', deviceToken: 'pump-2' } });
  expect(h.rendered?.timeRange?.spanSeconds).toBe(21600);

  vi.useRealTimers();
  fireEvent.click(screen.getByRole('button', { name: t('view:boardBack') }));
  await waitFor(() => expect(screen.getByText('Wall board')).toBeTruthy());
});

it('opens the dashboard at the current URL after sign-in', async () => {
  landOn('?dashboard=fleet');
  serve();
  render(<App />);
  landOn('?dashboard=detail');
  await signIn();
  expect(h.load).toHaveBeenCalledExactlyOnceWith('detail', '');
});

describe('kiosk mode', () => {
  it('keeps the original board render and chrome until its author enables a show', async () => {
    landOn('?dashboard=wall&kiosk=1&chrome=0');
    serve();
    const { container } = render(<App />);
    await signIn();
    const view = container.querySelector('[data-shot="dash-view"]');
    expect(view?.firstElementChild?.tagName).toBe('DIV');
    expect(view?.querySelector('main')?.innerHTML).toBe('<div data-testid="board"></div>');
    expect(container.querySelector('.broadcast')).toBeNull();
    expect(h.rendered).toMatchObject({ definition: board.loaded.definition });
  });

  it('opens the authored show in kiosk mode and keeps the standard viewer outside kiosk', async () => {
    const show = { scenes: [{ title: 'Intake pressure', durationSeconds: 10, transition: 'pan' }] };
    h.load.mockResolvedValue({ loaded: { ...board.loaded, definition: { ...board.loaded.definition, broadcast: show } } });
    serve();
    landOn('?dashboard=wall');
    const standard = render(<App />);
    await signIn();
    expect(screen.getByTestId('board')).toBeTruthy();
    expect(screen.queryByText('Intake pressure')).toBeNull();
    standard.unmount();
    window.sessionStorage.clear();
    landOn('?dashboard=wall&kiosk=1&chrome=0');
    render(<App />);
    await signIn();
    vi.useRealTimers();
    expect(await screen.findByRole('heading', { name: 'Intake pressure' })).toBeTruthy();
    expect(document.querySelector('[data-shot="dash-view"]')).toBeNull();
  });
  it('hides the chrome and keeps only the fullscreen control', async () => {
    landOn('?dashboard=wall&kiosk=1');
    Object.defineProperty(document, 'fullscreenEnabled', { configurable: true, value: true });
    serve();
    render(<App />);
    await signIn();

    expect(screen.getByTestId('board')).toBeTruthy();
    expect(screen.queryByRole('button', { name: t('common:signOut') })).toBeNull();
    expect(screen.queryByRole('button', { name: t('view:change') })).toBeNull();
    expect(screen.queryByText('Wall board')).toBeNull();
    expect(screen.queryByRole('group', { name: t('common:languagePicker') })).toBeNull();
    expect(screen.getByRole('button', { name: t('view:enterFullscreen') })).toBeTruthy();
    // The chrome goes, the connection state stays: a frozen wall board must not look live.
    expect(screen.getByRole('status')).toBeTruthy();
    Object.defineProperty(document, 'fullscreenEnabled', { configurable: true, value: undefined });
  });

  it('requests fullscreen on the document when the button is pressed', async () => {
    landOn('?dashboard=wall&kiosk=1');
    Object.defineProperty(document, 'fullscreenEnabled', { configurable: true, value: true });
    const request = vi.fn().mockResolvedValue(undefined);
    document.documentElement.requestFullscreen = request;
    serve();
    render(<App />);
    await signIn();
    fireEvent.click(screen.getByRole('button', { name: t('view:enterFullscreen') }));
    expect(request).toHaveBeenCalledTimes(1);
    Object.defineProperty(document, 'fullscreenEnabled', { configurable: true, value: undefined });
  });

  it('chrome=0 also hides the floating connection badge and fullscreen button, for a capture', async () => {
    landOn('?dashboard=wall&kiosk=1&chrome=0');
    Object.defineProperty(document, 'fullscreenEnabled', { configurable: true, value: true });
    serve();
    render(<App />);
    await signIn();
    expect(screen.getByTestId('board')).toBeTruthy();
    expect(screen.queryByRole('button', { name: t('view:enterFullscreen') })).toBeNull();
    expect(screen.queryByRole('status')).toBeNull();
    Object.defineProperty(document, 'fullscreenEnabled', { configurable: true, value: undefined });
  });

  it('chrome=0 never hides that the board has lost its connection', async () => {
    for (const state of ['reconnecting', 'offline'] as const) {
      h.connection = state;
      landOn('?dashboard=wall&kiosk=1&chrome=0');
      serve();
      const { unmount } = render(<App />);
      await signIn();
      expect(screen.getByTestId('board')).toBeTruthy();
      expect(screen.getByRole('status').textContent).toContain(t(state === 'offline' ? 'view:connectionOffline' : 'view:connectionReconnecting'));
      unmount();
    }
  });

  it('chrome=0 never hides that a board is paused', async () => {
    landOn('?dashboard=wall&kiosk=1&chrome=0&paused=1');
    serve();
    render(<App />);
    await signIn();
    expect(screen.getByTestId('board')).toBeTruthy();
    expect(document.body.textContent).toContain(t('view:paused'));
  });

  it('without kiosk=1 the chrome is there', async () => {
    landOn('?dashboard=wall');
    serve();
    render(<App />);
    await signIn();
    expect(screen.getByRole('button', { name: t('common:signOut') })).toBeTruthy();
    expect(screen.getByRole('button', { name: t('view:change') })).toBeTruthy();
    expect(screen.getByText('Wall board')).toBeTruthy();
  });
});

describe('the deep link', () => {
  it('loads the named dashboard straight after sign-in, with the parameters intact', async () => {
    landOn('?dashboard=wall&kiosk=1&theme=dark&density=wall');
    serve();
    render(<App />);
    expect(h.load).not.toHaveBeenCalled(); // not before sign-in
    await signIn();

    expect(h.load).toHaveBeenCalledTimes(1);
    expect(h.load.mock.calls[0][0]).toBe('wall');
    expect(screen.getByTestId('board')).toBeTruthy();
    expect(window.location.search).toBe('?dashboard=wall&kiosk=1&theme=dark&density=wall');
  });

  it('lets Change leave the deep-linked board instead of reloading it', async () => {
    landOn('?dashboard=wall');
    serve();
    render(<App />);
    await signIn();
    fireEvent.click(screen.getByRole('button', { name: t('view:change') }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.queryByTestId('board')).toBeNull();
    expect(screen.getByPlaceholderText(t('load:tokenPlaceholder'))).toBeTruthy();
    expect(h.load).toHaveBeenCalledTimes(1);
  });

  it('falls back to the load form, token filled in, when the deep-linked board fails', async () => {
    landOn('?dashboard=missing');
    h.load.mockResolvedValue({ error: { code: 'dashboardNotFound' } });
    serve();
    render(<App />);
    await signIn();
    const field = screen.getByPlaceholderText(t('load:tokenPlaceholder')) as HTMLInputElement;
    expect(field.value).toBe('missing');
  });

  it('loads the linked board with the session that single sign-on handed over', async () => {
    const accessToken = jwt(3600);
    window.sessionStorage.setItem(HANDOFF, JSON.stringify({ accessToken, refreshToken: jwt(86400) }));
    landOn('?dashboard=wall');
    serve();
    // What a request made at this moment would send. The load starts on mount.
    const sent: (string | null | undefined)[] = [];
    h.load.mockImplementation(async () => {
      sent.push(await h.getter?.());
      return board;
    });
    render(<App />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(sent).toEqual([accessToken]);
    expect(screen.getByTestId('board')).toBeTruthy();
  });

  it('survives a single sign-on round trip: the query is put back where the return page leaves', async () => {
    const realLocation = window.location;
    const replace = vi.fn();
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { origin: realLocation.origin, pathname: '/dash/', search: '?dashboard=wall&kiosk=1', replace },
    });
    try {
      h.gql.mockResolvedValue({ beginSso: { authorizationUrl: 'https://idp.example.com/a' } });
      await startSso('a@b.co');
      leaveSsoReturn();
      expect(replace).toHaveBeenCalledWith('/dash/?dashboard=wall&kiosk=1');
      // Taken once: a later plain visit does not inherit it.
      leaveSsoReturn();
      expect(replace).toHaveBeenLastCalledWith('/dash/');
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: realLocation });
    }
  });
});

describe('theme', () => {
  it('?theme=dark puts .dark on <html>, and ?theme=light leaves it off', async () => {
    landOn('?theme=dark');
    serve();
    const { unmount } = render(<App />);
    expect(document.documentElement.classList.contains('dark')).toBe(true);
    unmount();

    landOn('?theme=light');
    render(<App />);
    expect(document.documentElement.classList.contains('dark')).toBe(false);
  });

  it('the toggle flips .dark outside kiosk and remembers the choice, but a param is not saved', async () => {
    landOn('?dashboard=wall&theme=dark');
    serve();
    render(<App />);
    expect(window.localStorage.getItem('dc-dash-theme')).toBeNull();
    await signIn();

    fireEvent.click(screen.getByRole('button', { name: t('view:themeToLight') }));
    expect(document.documentElement.classList.contains('dark')).toBe(false);
    expect(window.localStorage.getItem('dc-dash-theme')).toBe('light');
    fireEvent.click(screen.getByRole('button', { name: t('view:themeToDark') }));
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });

  it('has no toggle in kiosk mode', async () => {
    landOn('?dashboard=wall&kiosk=1&theme=dark');
    serve();
    render(<App />);
    await signIn();
    expect(screen.queryByRole('button', { name: t('view:themeToLight') })).toBeNull();
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });
});

describe('invalid parameters', () => {
  it('are ignored with a console warning, never a crash', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=bad%20token&kiosk=maybe&theme=neon&density=huge');
    serve();
    render(<App />);
    expect(screen.getByLabelText(t('signIn:emailLabel'))).toBeTruthy();
    expect(warn).toHaveBeenCalledTimes(4);

    await signIn();
    // No dashboard token survived, so it lands on the load form with the chrome on and no .dark.
    expect(screen.getByPlaceholderText(t('load:tokenPlaceholder'))).toBeTruthy();
    expect(document.documentElement.classList.contains('dark')).toBe(false);
    expect(h.load).not.toHaveBeenCalled();
  });
});

describe('access-token refresh', () => {
  // Signed in as a single sign-on return would leave it: the pair is handed over in session storage.
  function signedInWith(accessIn: number, refreshIn = 86400) {
    window.sessionStorage.setItem(
      HANDOFF,
      JSON.stringify({ accessToken: jwt(accessIn), refreshToken: jwt(refreshIn) }),
    );
  }

  it('clears a fleet total on a scope refresh during its read, then shows the fresh total', async () => {
    landOn('?dashboard=wall');
    await preloadWidgets(createBuiltinWidgetRegistry(), ['fleet-total']);
    window.sessionStorage.setItem(HANDOFF, JSON.stringify({
      accessToken: jwt(181, ['customer:old']), refreshToken: jwt(86400),
    }));
    h.fleetHub = new DashboardHub({ resolver: { devicesForAnchor: async () => [], deviceExists: async () => true } });
    const total = (sum: number) => ({ fleetLatestMeasurement: {
      sum, average: sum, min: sum, max: sum, count: 1, unit: 'L', asOf: new Date(NOW).toISOString(),
      coverage: { visibleMembers: 1, contributing: 1, stale: 0, missing: 0 },
    } });
    let resolveOld!: (value: ReturnType<typeof total>) => void;
    let resolveNew!: (value: ReturnType<typeof total>) => void;
    const oldRead = new Promise<ReturnType<typeof total>>((resolve) => { resolveOld = resolve; });
    const newRead = new Promise<ReturnType<typeof total>>((resolve) => { resolveNew = resolve; });
    const fleet = vi.fn().mockResolvedValueOnce(total(480))
      .mockReturnValueOnce(oldRead).mockReturnValueOnce(newRead);
    const refresh = vi.fn(() => ({ refresh: { accessToken: jwt(900, ['customer:new']), refreshToken: jwt(86400) } }));
    h.gql.mockImplementation(async (_area, doc) => {
      if (doc === REFRESH) return refresh();
      if (String(doc).includes('DashboardFleetLatestMeasurement')) return fleet();
      if (doc === TENANT_BASEMAP) return { tenant: { basemap: null } };
      throw new Error('unexpected document');
    });
    render(<App />);
    const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await advance(0);
    const readout = () => document.querySelector('[data-level-readout]')?.textContent;
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(readout()).toBe('480L');
    await advance(FLEET_REFRESH_MS);
    expect(fleet).toHaveBeenCalledTimes(2);

    await advance(1_001);
    expect(refresh).toHaveBeenCalledTimes(1);
    await act(async () => { resolveOld(total(999)); });
    expect(readout()).toBeUndefined();
    expect(fleet).toHaveBeenCalledTimes(3);
    await act(async () => { resolveNew(total(7)); });
    expect(readout()).toBe('7L');
  });

  it('refreshes before the access token expires and hands the new one to the transport', async () => {
    landOn('?dashboard=wall&kiosk=1');
    signedInWith(300);
    const next = { accessToken: jwt(900), refreshToken: jwt(86400) };
    const refresh = vi.fn().mockReturnValue({ refresh: next });
    serve({ refresh });
    render(<App />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByTestId('board')).toBeTruthy();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(170_000);
    });
    expect(refresh).not.toHaveBeenCalled(); // 130 s of life left: outside the 120 s skew
    const generation = getAuthSessionGeneration();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000); // 115 s of life left: refreshed ahead of expiry
    });
    expect(refresh).toHaveBeenCalledTimes(1);
    // The websocket path resolves its token through this getter on every (re)connect.
    expect(await h.getter!()).toBe(next.accessToken);
    expect(getAuthSessionGeneration()).toBe(generation);
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByTestId('board')).toBeTruthy();
  });

  it('keeps refreshing, so a display outlives many access tokens', async () => {
    landOn('?dashboard=wall&kiosk=1');
    signedInWith(300);
    let n = 0;
    const refresh = vi.fn().mockImplementation(() => ({
      refresh: { accessToken: jwt(300), refreshToken: jwt(86400 + ++n) },
    }));
    serve({ refresh });
    render(<App />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30 * 60_000);
    });
    // One refresh every 180 s (300 s tokens, 120 s skew): about ten in half an hour.
    expect(refresh.mock.calls.length).toBeGreaterThanOrEqual(8);
    expect(refresh.mock.calls.length).toBeLessThanOrEqual(11);
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByTestId('board')).toBeTruthy();
  });

  it('a failed refresh replaces the board with a visible session-ended overlay', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&kiosk=1');
    signedInWith(300);
    serve({
      refresh: () => {
        throw new GraphQLRequestError('invalid refresh token', 200, [{ message: 'invalid refresh token' }]);
      },
    });
    render(<App />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.queryByRole('alertdialog')).toBeNull();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(185_000); // the first refresh is refused: no retry
    });
    const overlay = screen.getByRole('alertdialog');
    expect(overlay.textContent).toContain(t('common:sessionEndedTitle'));
    expect(screen.queryByTestId('board')).toBeNull(); // not left frozen behind it
    expect(await h.getter!()).toBeNull();

    // Signing in again returns to the sign-in form, and the deep link is still on the address.
    fireEvent.click(screen.getByRole('button', { name: t('common:sessionEndedAction') }));
    expect(screen.getByLabelText(t('signIn:emailLabel'))).toBeTruthy();
    expect(window.location.search).toBe('?dashboard=wall&kiosk=1');
  });

  it('a network blip during the refresh does not end the session: it is retried', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&kiosk=1');
    signedInWith(300);
    const next = { accessToken: jwt(900), refreshToken: jwt(86400) };
    let calls = 0;
    const refresh = vi.fn().mockImplementation(() => {
      calls++;
      if (calls <= 3) throw new GraphQLRequestError('Failed to fetch', 0);
      return { refresh: next };
    });
    serve({ refresh });
    render(<App />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(180_200); // due at +180 s; the first attempt fails
    });
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByTestId('board')).toBeTruthy();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000); // backoff 1 s, 2 s, 4 s (each 50-100 %)
    });
    expect(refresh).toHaveBeenCalledTimes(4);
    expect(await h.getter!()).toBe(next.accessToken);
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByTestId('board')).toBeTruthy();
  });

  it('an outage that outlasts the access token keeps the session, and it recovers when the server returns', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&kiosk=1');
    signedInWith(300); // the refresh token has a day left
    let down = true;
    const next = { accessToken: jwt(900), refreshToken: jwt(86400) };
    serve({
      refresh: () => {
        if (down) throw new GraphQLRequestError('Request failed (503)', 503);
        return { refresh: next };
      },
    });
    render(<App />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    // Twenty minutes down: four lifetimes of the access token.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_200_000);
    });
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByTestId('board')).toBeTruthy();

    down = false;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000); // the capped backoff
    });
    expect(await h.getter!()).toBe(next.accessToken);
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByTestId('board')).toBeTruthy();
  });

  it('an outage ends the session only when the refresh token lapses, not before', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&kiosk=1');
    signedInWith(300, 900);
    serve({
      refresh: () => {
        throw new GraphQLRequestError('Request failed (503)', 503);
      },
    });
    render(<App />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(899_000); // the access token is long gone
    });
    expect(screen.queryByRole('alertdialog')).toBeNull();
    expect(screen.getByTestId('board')).toBeTruthy();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(screen.getByRole('alertdialog')).toBeTruthy();
    expect(screen.queryByTestId('board')).toBeNull();
  });
});

describe('the time range', () => {
  const rangeButton = (id: string) => document.querySelector(`[data-range="${id}"]`) as HTMLButtonElement;
  const pauseButton = () => document.querySelector('[data-time-range-pause]') as HTMLButtonElement;

  it('opens at the board default span, live, with the control in the header', async () => {
    landOn('?dashboard=wall');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 3600, paused: false });
    expect(rangeButton('1h').getAttribute('aria-pressed')).toBe('true');
    expect(screen.queryByText(t('view:paused'))).toBeNull();
  });

  it('?range= and ?paused=1 open the board at that span, frozen at the load instant', async () => {
    landOn('?dashboard=wall&range=6h&paused=1');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 21600, paused: true, pausedAt: NOW });
    expect(rangeButton('6h').getAttribute('aria-pressed')).toBe('true');
    expect(document.querySelector('[data-time-range-paused]')).not.toBeNull();
    expect(pauseButton().textContent).toBe(t('view:resume'));
  });

  it('an unusable link opens the default, live, and does not crash', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&range=banana&paused=maybe');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 3600, paused: false });
    expect(warn).toHaveBeenCalledTimes(2);
  });

  it('?from=&to= opens a fixed window: the live tail is off, the zone is shown, a preset returns to live', async () => {
    landOn('?dashboard=wall&range=6h&from=2026-10-14T02:00:00Z&to=2026-10-14T04:00:00Z');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange).toMatchObject({
      spanSeconds: 7200,
      paused: true,
      pausedAt: Date.UTC(2026, 9, 14, 4, 0, 0),
      absolute: { fromMs: Date.UTC(2026, 9, 14, 2, 0, 0), toMs: Date.UTC(2026, 9, 14, 4, 0, 0) },
    });
    const pill = document.querySelector('[data-time-range-absolute]') as HTMLElement;
    expect(pill.textContent).toContain(t('view:absFixed'));
    expect(pill.getAttribute('aria-description')).toContain('(UTC)');
    expect(document.querySelector('[data-time-range-paused]')).toBeNull();
    expect(document.querySelector('[data-time-range-notice]')).toBeNull();

    fireEvent.click(rangeButton('24h'));
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 86400, paused: false });
    expect(document.querySelector('[data-time-range-absolute]')).toBeNull();
  });

  it('an unusable ?from=&to= is ignored with a visible note, and the board opens live', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&from=2026-10-14T04:00:00Z&to=2026-10-14T02:00:00Z');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 3600, paused: false });
    const note = document.querySelector('[data-time-range-notice]') as HTMLElement;
    expect(note.textContent).toContain(t('view:absProblemOrder'));
    expect(note.textContent).toContain('from=2026-10-14T04:00:00Z');
    expect(warn).toHaveBeenCalledTimes(1);
  });

  it('a zoneless ?from=&to= is refused (whose 02:00?) rather than read in the viewer zone', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&from=2026-10-14T02:00:00&to=2026-10-14T04:00:00');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 3600, paused: false });
    expect(document.querySelector('[data-time-range-notice]')?.textContent).toContain(t('view:absUnzoned'));
  });

  it('kiosk says a fixed window is showing', async () => {
    landOn('?dashboard=wall&kiosk=1&from=2026-10-14T02:00:00Z&to=2026-10-14T04:00:00Z');
    serve();
    render(<App />);
    await signIn();
    expect(document.querySelector('[data-time-range-bar]')).toBeNull();
    expect(document.querySelector('[data-time-range-absolute]')).not.toBeNull();
  });

  it('picking a preset changes the span; pause freezes at the clock, resume lets go', async () => {
    landOn('?dashboard=wall');
    serve();
    render(<App />);
    await signIn();

    fireEvent.click(rangeButton('24h'));
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 86400, paused: false });

    fireEvent.click(pauseButton());
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 86400, paused: true, pausedAt: NOW });
    expect(screen.getByText(t('view:paused'))).toBeTruthy();

    fireEvent.click(pauseButton());
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 86400, paused: false });
    expect(screen.queryByText(t('view:paused'))).toBeNull();
  });

  it('kiosk has no controls but still announces a frozen board', async () => {
    landOn('?dashboard=wall&kiosk=1&paused=1');
    serve();
    render(<App />);
    await signIn();
    expect(document.querySelector('[data-time-range-bar]')).toBeNull();
    expect(document.querySelector('[data-time-range-paused]')).not.toBeNull();
    expect(h.rendered?.timeRange?.paused).toBe(true);
    // A wall can still carry command forms: the pill says they are not frozen with the readings.
    expect(document.querySelector('[data-time-range-actions-live]')?.textContent).toContain(t('view:actionsLive'));
  });

  it('kiosk, live: no indicator at all', async () => {
    landOn('?dashboard=wall&kiosk=1');
    serve();
    render(<App />);
    await signIn();
    expect(document.querySelector('[data-time-range-paused]')).toBeNull();
  });
});

describe('the playlist link (?rotate=&every=)', () => {
  const boardTitled = (title: string) => ({ loaded: { ...board.loaded, definition: { ...board.loaded.definition, title } } });
  const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
  const progress = () => document.querySelector('[data-rotate-progress]');

  it('opens the first board in kiosk, then the next after the interval, each read by its own token', async () => {
    landOn('?rotate=wall-a,wall-b&every=20');
    h.load.mockImplementation(async (token: string) => boardTitled(token === 'wall-a' ? 'Board A' : 'Board B'));
    serve();
    render(<App />);
    await signIn();
    expect(h.load).toHaveBeenCalledWith('wall-a', '');
    expect(screen.getByTestId('board')).toBeTruthy();
    // Kiosk: no header, no Change button; the playlist's own bar is there.
    expect(screen.queryByRole('button', { name: t('view:change') })).toBeNull();
    expect(progress()).not.toBeNull();
    expect(document.querySelector('[data-rotate-position]')?.textContent).toContain('Board A');
    await advance(20_000);
    expect(h.load).toHaveBeenCalledWith('wall-b', '');
    expect(document.querySelector('[data-rotate-position]')?.textContent).toContain('Board B');
  });

  it('keeps the link\'s time range on every board', async () => {
    landOn('?rotate=wall-a,wall-b&every=10&range=24h');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 86400, paused: false });
    await advance(10_000);
    expect(h.rendered?.timeRange).toEqual({ spanSeconds: 86400, paused: false });
  });

  it('keeps the fixed window on every board', async () => {
    landOn('?rotate=wall-a,wall-b&every=10&from=2026-10-14T02:00:00Z&to=2026-10-14T04:00:00Z');
    serve();
    render(<App />);
    await signIn();
    expect(h.rendered?.timeRange?.paused).toBe(true);
    expect(document.querySelector('[data-time-range-absolute]')).not.toBeNull();
    await advance(10_000);
    expect(document.querySelector('[data-time-range-absolute]')).not.toBeNull();
  });

  it('says on the page what it ignored, and still plays the rest', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?rotate=wall-a,%20bad%20token,wall-b&every=3');
    serve();
    render(<App />);
    await signIn();
    expect(screen.getByTestId('board')).toBeTruthy();
    const notes = [...document.querySelectorAll('[data-rotate-note]')].map((n) => n.textContent);
    expect(notes).toHaveLength(2);
    expect(notes.join(' ')).toContain('bad token');
    expect(notes.join(' ')).toContain('3');
    // The invalid interval falls back to a minute.
    await advance(30_000);
    expect(document.querySelector('[data-rotate-position]')?.textContent).toContain(i18n.t('view:rotateProgress', { n: 1, total: 2 }));
    await advance(30_000);
    expect(document.querySelector('[data-rotate-position]')?.textContent).toContain(i18n.t('view:rotateProgress', { n: 2, total: 2 }));
  });

  it('a single board opens as a plain deep link, with a note', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?rotate=wall-a');
    serve();
    render(<App />);
    await signIn();
    expect(h.load).toHaveBeenCalledWith('wall-a', '');
    expect(progress()).toBeNull();
    expect(document.querySelector('[data-rotate-note]')?.textContent).toContain('2');
  });

  it('chrome=0 hides the controls but keeps the bar', async () => {
    landOn('?rotate=wall-a,wall-b&chrome=0');
    serve();
    render(<App />);
    await signIn();
    expect(progress()).not.toBeNull();
    expect(document.querySelector('[data-rotate-toggle]')).toBeNull();
  });

  it('every on its own is noted and does nothing else', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    landOn('?dashboard=wall&every=30');
    serve();
    render(<App />);
    await signIn();
    expect(progress()).toBeNull();
    expect(document.querySelector('[data-rotate-note]')?.textContent).toContain('rotate');
  });
});
