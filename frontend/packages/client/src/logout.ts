// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql, type TypedDocument } from './transport';

const LOGOUT_TIMEOUT_MS = 5_000;

/**
 * End the sessions named by the supplied tokens. The caller clears local state first
 * and supplies the logout document for its own return destination. Every token is
 * attempted within one five-second deadline. A provider URL is returned only if all
 * requests confirmed, and only for an absolute HTTP(S) address.
 */
export async function requestLogout(
  document: TypedDocument<{ logout: { providerSignOutUrl: string | null } | null }, { token: string }>,
  tokens: readonly string[],
): Promise<string | null> {
  if (tokens.length === 0) return null;

  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      reject(new Error('sign-out timed out'));
      controller.abort();
    }, LOGOUT_TIMEOUT_MS);
  });
  try {
    const requests = tokens.map(async (token) => {
      const data = await gql('user-management', document, { token }, { anonymous: true, signal: controller.signal });
      if (!data.logout) throw new Error('The server did not confirm the sign-out');
      return providerSignOutTarget(data.logout.providerSignOutUrl);
    });
    const results = await Promise.race([Promise.allSettled(requests), timeout]);
    const failed = results.find((r): r is PromiseRejectedResult => r.status === 'rejected');
    if (failed) throw failed.reason;
    // The two console tokens usually name one sign-in, so one call may supply the URL.
    for (const result of results) {
      if (result.status === 'fulfilled' && result.value) return result.value;
    }
    return null;
  } finally {
    clearTimeout(timer);
  }
}

function providerSignOutTarget(raw: string | null): string | null {
  if (!raw) return null;
  try {
    const url = new URL(raw);
    return url.protocol === 'https:' || url.protocol === 'http:' ? url.toString() : null;
  } catch {
    return null;
  }
}
