// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Ending the viewer's sign-in on the server.
//
// Clearing React state only forgets the tokens HERE; the refresh token the server issued
// stays valid until it expires, so anyone who copied it (a shared machine, a screen
// recording of the network tab) could keep minting access tokens. The logout mutation ends
// the sign-in server-side.
//
// A failure must not trap the viewer in a session they asked to leave, so the caller
// clears its local state first. If the server never confirmed that the session ended,
// the viewer should know to try again.

import { requestLogout } from '@devicechain/client';

import { LOGOUT } from './queries';

/** What signing out on the server came to. */
export interface SignOutOutcome {
  /** True when the server confirmed (or there was nothing to end). */
  ended: boolean;
  /**
   * The identity provider's sign-out address, when the server answered one: the sign-in
   * came through a connection set to sign people out at the provider too. Null otherwise.
   */
  providerSignOut: string | null;
}

/**
 * Asks the server to end the sign-in `refreshToken` belongs to. `ended` is true when the
 * server confirmed (or there was nothing to end). If confirmation fails or times out,
 * logs the cause and returns false.
 */
export async function endServerSession(refreshToken: string | null): Promise<SignOutOutcome> {
  try {
    return { ended: true, providerSignOut: await requestLogout(LOGOUT, refreshToken ? [refreshToken] : []) };
  } catch (err) {
    console.error('Sign-out: the server did not confirm the session ended', err);
    return { ended: false, providerSignOut: null };
  }
}

/**
 * Ends the sign-in on the server and reports whether that failed; then, ONLY once the
 * server confirmed, sends the browser to the identity provider's sign-out address when the
 * server answered one. The caller has already cleared its local state, so a failure here
 * leaves the viewer signed out locally and told so, and never sends them to the provider.
 */
export async function finishSignOut(
  refreshToken: string | null,
  reportFailed: (failed: boolean) => void,
  leave: (url: string) => void = (url) => window.location.assign(url),
): Promise<void> {
  const { ended, providerSignOut } = await endServerSession(refreshToken);
  reportFailed(!ended);
  if (ended && providerSignOut) leave(providerSignOut);
}
