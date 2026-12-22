// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Signing out must end the sign-in on the SERVER, not only forget the tokens here: the
// refresh token a browser has stored is good for days, so clearing localStorage alone
// leaves anyone who copied it able to keep minting access tokens. These drive the real
// AuthProvider and press the real logout the menus call.

import { resolveAuthToken, setAuthTokenGetter } from '@devicechain/client';
import { createDetectionRule, updateDetectionRule } from '@/lib/api/device-management';
import { act, cleanup, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
  login: vi.fn(),
  refresh: vi.fn(),
  selectTenant: vi.fn(),
  logoutCalls: [] as string[],
  logoutImpl: (async (_tokens: readonly string[]) => null) as (tokens: readonly string[]) => Promise<string | null>,
  toasts: [] as Array<[string, string | undefined]>,
}));

vi.mock('@/lib/api/user-management', () => ({
  login: h.login,
  selectTenant: h.selectTenant,
  refresh: h.refresh,
  getIdentityMemberships: vi.fn(),
  logout: (tokens: readonly string[]) => {
    h.logoutCalls.push(...tokens);
    return h.logoutImpl(tokens);
  },
}));
vi.mock('@/components/ui/toast', () => ({
  useToast: () => ({ toast: (m: string, v?: string) => h.toasts.push([m, v]) }),
}));

import { AuthProvider, useAuth } from './AuthProvider';

// An unsigned JWT-shaped string: the provider only decodes it, and logout never verifies.
const jwt = (claims: Record<string, unknown>) =>
  `h.${btoa(JSON.stringify(claims)).replace(/=+$/, '')}.s`;
const future = Math.floor(Date.now() / 1000) + 3600;
const ACCESS = jwt({ tenant: 'acme', exp: future });
const REFRESH = jwt({ tenant: 'acme', exp: future, jti: 'r' });
const IDENTITY = jwt({ exp: future, jti: 'i' });

let auth: ReturnType<typeof useAuth>;
function Grab() {
  auth = useAuth();
  return null;
}

function mount() {
  render(
    <AuthProvider>
      <Grab />
    </AuthProvider>,
  );
}

beforeEach(() => {
  h.login.mockReset();
  h.refresh.mockReset();
  h.selectTenant.mockReset();
  h.logoutCalls = [];
  h.toasts = [];
  h.logoutImpl = async () => null;
  window.localStorage.clear();
  window.localStorage.setItem('dc-auth', JSON.stringify({ accessToken: ACCESS, refreshToken: REFRESH }));
  window.localStorage.setItem(
    'dc-identity',
    JSON.stringify({ identityToken: IDENTITY, superuser: false, memberships: [] }),
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const otherPair = {
  accessToken: jwt({ tenant: 'other', exp: future }),
  refreshToken: jwt({ tenant: 'other', exp: future, jti: 'other-r' }),
};

function pendingSelection(tenant: string) {
  let finish!: () => void;
  const pair = {
    accessToken: jwt({ tenant, exp: future }),
    refreshToken: jwt({ tenant, exp: future, jti: 'r' }),
  };
  h.selectTenant.mockReturnValueOnce(new Promise((resolve) => {
    finish = () => resolve(pair);
  }));
  return { finish, result: auth.selectTenant(IDENTITY, tenant) };
}

describe('AuthProvider.selectTenant', () => {
  it.each(['earlier', 'later'])('keeps the latest selection when the %s exchange finishes first', async (first) => {
    mount();
    const earlier = pendingSelection('b');
    const later = pendingSelection('c');
    const finishEarlier = () => act(async () => {
      earlier.finish();
      await expect(earlier.result).rejects.toThrow('session changed');
    });
    const finishLater = () => act(async () => {
      later.finish();
      await later.result;
    });

    if (first === 'earlier') {
      await finishEarlier();
      expect(await resolveAuthToken()).toBe(ACCESS);
      await finishLater();
    } else {
      await finishLater();
      await finishEarlier();
    }
    expect(auth.claims?.tenant).toBe('c');
  });

  it('rejects a replaced identity even when the tenant session is unchanged', async () => {
    mount();
    const pending = pendingSelection('b');
    const identityToken = jwt({ exp: future, jti: 'replacement' });
    h.login.mockResolvedValueOnce({ identityToken, superuser: false, memberships: [] });
    await act(async () => { await auth.login('user@example.com', 'password'); });
    expect(auth.identityToken).toBe(identityToken);
    pending.finish();
    await expect(pending.result).rejects.toThrow('session changed');
    expect(await resolveAuthToken()).toBe(ACCESS);
  });

  it('rejects an exchange after provider cleanup with the same identity and no later selection', async () => {
    mount();
    const pending = pendingSelection('b');
    cleanup();
    pending.finish();
    await expect(pending.result).rejects.toThrow('session changed');
    expect(JSON.parse(window.localStorage.getItem('dc-auth')!).accessToken).toBe(ACCESS);
  });
});

describe('a rule save refused by an older pod', () => {
  const rule = {
    deviceProfileToken: 'p', name: 'n', description: null, definition: '{}', enabled: true, authoredVia: 'FORM',
  } as const;
  const freshAccess = jwt({ tenant: 'acme', exp: future + 3600 });

  function holdRefresh() {
    let finish!: () => void;
    h.refresh.mockReturnValueOnce(new Promise((resolve) => {
      finish = () => resolve({ accessToken: freshAccess, refreshToken: REFRESH });
    }));
    return finish;
  }

  function refuseFirstSave(operation: string) {
    const type = operation === 'create' ? 'DetectionRuleCreateRequest' : 'DetectionRuleUpdateRequest';
    const send = vi.fn().mockImplementationOnce(async () => {
      // Only the fallback needs a refresh. Both original tokens are still valid.
      vi.spyOn(Date, 'now').mockReturnValue((future - 10) * 1000);
      return Response.json({
        errors: [{ message: `Field "authoredVia" is not defined by type "${type}".` }],
      });
    }).mockResolvedValueOnce(Response.json({ data: {} }));
    vi.stubGlobal('fetch', send);
    return send;
  }

  it('also stops the initial save if logout wins while resolving its token', async () => {
    mount();
    const send = vi.fn();
    vi.stubGlobal('fetch', send);
    const save = updateDetectionRule('r', rule);
    const stopped = expect(save).rejects.toThrow('session changed');
    await act(() => auth.logout());
    await stopped;
    expect(send).not.toHaveBeenCalled();
  });

  it.each(['create', 'update'])('cancels the %s retry if the tenant changes during refresh', async (operation) => {
    mount();
    const refresh = holdRefresh();
    const send = refuseFirstSave(operation);
    const save = operation === 'create'
      ? createDetectionRule({ token: 'r', ...rule })
      : updateDetectionRule('r', rule);
    await vi.waitFor(() => expect(h.refresh).toHaveBeenCalledWith(REFRESH));
    h.selectTenant.mockResolvedValueOnce(otherPair);
    await act(() => auth.selectTenant(IDENTITY, 'other'));
    refresh();
    await expect.soft(save).rejects.toThrow('session changed');
    expect(send).toHaveBeenCalledTimes(1);
    expect(auth.claims?.tenant).toBe('other');
  });

  it('retries with the refreshed bearer when the same tenant session continues', async () => {
    mount();
    const refresh = holdRefresh();
    const send = refuseFirstSave('update');
    const save = updateDetectionRule('r', rule);
    await vi.waitFor(() => expect(h.refresh).toHaveBeenCalledWith(REFRESH));
    await act(async () => {
      refresh();
      await save;
    });
    expect(send).toHaveBeenCalledTimes(2);
    expect(send.mock.calls[1][1].headers.Authorization).toBe(`Bearer ${freshAccess}`);
  });

  it.each(['tenant switch', 'logout', 'no change'])('checks the session before retrying (%s)', async (action) => {
    mount();
    let refuse!: () => void;
    const first = new Promise<Response>((resolve) => {
      refuse = () => resolve(Response.json({
        errors: [{ message: 'Field "authoredVia" is not defined by type "DetectionRuleUpdateRequest".' }],
      }));
    });
    const send = vi.fn().mockReturnValueOnce(first)
      .mockResolvedValueOnce(Response.json({ data: { updateDetectionRule: { id: '1', token: 'r' } } }));
    vi.stubGlobal('fetch', send);
    const request = { deviceProfileToken: 'p', name: 'n', description: null, definition: '{}', enabled: true };
    const save = updateDetectionRule('r', { ...request, authoredVia: 'FORM' });
    await vi.waitFor(() => expect(send).toHaveBeenCalledTimes(1));
    expect(send.mock.calls[0][1].headers.Authorization).toBe(`Bearer ${ACCESS}`);

    if (action === 'tenant switch') {
      h.selectTenant.mockResolvedValueOnce(otherPair);
      await act(() => auth.selectTenant(IDENTITY, 'other'));
      expect(await resolveAuthToken()).toBe(otherPair.accessToken);
    } else if (action === 'logout') {
      await act(() => auth.logout());
    }
    const replacementGetter = vi.fn(async () => null);
    if (action !== 'no change') setAuthTokenGetter(replacementGetter);
    refuse();
    if (action === 'no change') {
      await save;
      expect(send).toHaveBeenCalledTimes(2);
      const retry = send.mock.calls[1][1];
      expect(retry.headers.Authorization).toBe(`Bearer ${ACCESS}`);
      expect(JSON.parse(retry.body).variables).toEqual({ token: 'r', request });
    } else {
      await expect.soft(save).rejects.toThrow('session changed');
      expect(replacementGetter).not.toHaveBeenCalled();
      expect(send.mock.calls.map(([, init]) => init.headers.Authorization)).toEqual([`Bearer ${ACCESS}`]);
    }
  });
});

describe('AuthProvider.logout', () => {
  it.each(['selectTenant', 'adoptIdentity'])('stays signed out when a pending %s finishes', async (operation) => {
    mount();
    let finish!: () => void;
    h.selectTenant.mockReturnValueOnce(new Promise((resolve) => {
      finish = () => resolve(operation === 'selectTenant' ? otherPair : { accessToken: ACCESS, refreshToken: REFRESH });
    }));
    let pending!: Promise<void>;
    act(() => {
      pending = operation === 'selectTenant'
        ? auth.selectTenant(IDENTITY, 'other')
        : auth.adoptIdentity({
            identityToken: jwt({ exp: future, jti: 'new' }), expiresAt: '', superuser: false, memberships: [],
          });
    });
    expect(h.selectTenant).toHaveBeenCalledTimes(1);
    await act(() => auth.logout());
    await act(async () => {
      finish();
      // adoptIdentity treats a failed tenant renewal as best effort.
      if (operation === 'selectTenant') await expect.soft(pending).rejects.toThrow('session changed');
      else await pending;
    });

    expect(auth.isAuthenticated).toBe(false);
    expect(auth.isIdentityAuthenticated).toBe(false);
    expect(window.localStorage.getItem('dc-auth')).toBeNull();
    expect(window.localStorage.getItem('dc-identity')).toBeNull();
    expect(await resolveAuthToken()).toBeNull();
  });

  it('calls the logout mutation with the refresh token and the identity token, then clears local state', async () => {
    mount();
    expect(auth.isAuthenticated).toBe(true);

    await act(async () => {
      await auth.logout();
    });

    expect(h.logoutCalls.sort()).toEqual([IDENTITY, REFRESH].sort());
    expect(auth.isAuthenticated).toBe(false);
    expect(window.localStorage.getItem('dc-auth')).toBeNull();
    expect(window.localStorage.getItem('dc-identity')).toBeNull();
    expect(h.toasts).toEqual([]);
  });

  // A tab closed straight after the click must not leave the tokens behind: storage is
  // cleared before the server call starts, not after it settles.
  it('clears local state BEFORE it waits on the server', async () => {
    mount();
    let storedWhenCalled: Array<string | null> = ['unset'];
    let release!: () => void;
    h.logoutImpl = () => {
      storedWhenCalled = [
        window.localStorage.getItem('dc-auth'),
        window.localStorage.getItem('dc-identity'),
      ];
      return new Promise<string | null>((r) => { release = () => r(null); });
    };
    let done: Promise<void> = Promise.resolve();
    act(() => {
      done = auth.logout();
    });
    expect(storedWhenCalled).toEqual([null, null]);
    expect(h.logoutCalls.sort()).toEqual([IDENTITY, REFRESH].sort());
    await act(async () => {
      release();
      await done;
    });
    expect(auth.isAuthenticated).toBe(false);
  });

  it('still clears local state when the server cannot be reached, and says so', async () => {
    const log = vi.spyOn(console, 'error').mockImplementation(() => {});
    mount();
    h.logoutImpl = async () => {
      throw new Error('Failed to fetch');
    };

    await act(async () => {
      await auth.logout();
    });

    expect(auth.isAuthenticated).toBe(false);
    expect(window.localStorage.getItem('dc-auth')).toBeNull();
    expect(window.localStorage.getItem('dc-identity')).toBeNull();
    expect(log).toHaveBeenCalled();
    expect(h.toasts).toHaveLength(1);
    expect(h.toasts[0][1]).toBe('error');
  });

  it('reports a hung server sign-out after five seconds', async () => {
    const { logout } = await vi.importActual<typeof import('@/lib/api/user-management')>('@/lib/api/user-management');
    h.logoutImpl = logout;
    mount();
    vi.useFakeTimers();
    vi.spyOn(console, 'error').mockImplementation(() => {});
    vi.stubGlobal('fetch', () => new Promise(() => {}));
    try {
      let done!: Promise<void>;
      act(() => { done = auth.logout(); });
      expect(auth.isAuthenticated).toBe(false);
      await act(async () => { await vi.advanceTimersByTimeAsync(4_999); });
      expect(h.toasts).toEqual([]);
      await act(async () => { await vi.advanceTimersByTimeAsync(1); });
      expect(h.toasts).toHaveLength(1);
      expect(h.toasts[0][1]).toBe('error');
      await done;
    } finally {
      vi.useRealTimers();
    }
  });

  it('with nothing held it does not call the server', async () => {
    window.localStorage.clear();
    mount();
    await act(async () => {
      await auth.logout();
    });
    expect(h.logoutCalls).toEqual([]);
  });

  // Signing out at the identity provider: only after the server confirmed the sign-out
  // here, and only to the address the server answered.
  describe('at the identity provider', () => {
    const realLocation = window.location;
    const assign = vi.fn();
    beforeEach(() => {
      assign.mockReset();
      Object.defineProperty(window, 'location', {
        configurable: true,
        value: { ...realLocation, assign, origin: realLocation.origin },
      });
    });
    afterEach(() => {
      Object.defineProperty(window, 'location', { configurable: true, value: realLocation });
    });

    it('sends the browser to the provider address the server answered, after clearing local state', async () => {
      const at = 'https://idp.example.com/logout?client_id=dc&post_logout_redirect_uri=https%3A%2F%2Fdc.example.com%2Flogin';
      h.logoutImpl = async () => at;
      mount();
      await act(async () => {
        await auth.logout();
      });
      expect(window.localStorage.getItem('dc-auth')).toBeNull();
      expect(assign).toHaveBeenCalledTimes(1);
      expect(assign).toHaveBeenCalledWith(at);
    });

    it('stays here when the server answers no provider address', async () => {
      mount();
      await act(async () => {
        await auth.logout();
      });
      expect(assign).not.toHaveBeenCalled();
    });

    it('does not leave for the provider when the server did not confirm the sign-out', async () => {
      vi.spyOn(console, 'error').mockImplementation(() => {});
      h.logoutImpl = async () => {
        throw new Error('Failed to fetch');
      };
      mount();
      await act(async () => {
        await auth.logout();
      });
      expect(assign).not.toHaveBeenCalled();
      expect(h.toasts).toHaveLength(1);
    });
  });
});
