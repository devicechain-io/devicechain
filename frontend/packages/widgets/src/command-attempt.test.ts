// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';

import { CommandAttempt } from './command-attempt';

function minter() {
  let n = 0;
  return () => `t${++n}`;
}

describe('the outstanding command attempt', () => {
  it('is held until answered and is private to its widget store', () => {
    const mint = minter();
    const store = new CommandAttempt(mint);
    const first = store.begin('d1', 'reboot', undefined);
    const retry = store.begin('d1', 'reboot', undefined);
    expect(retry.token).toBe(first.token);
    expect(new CommandAttempt(mint).begin('d1', 'reboot', undefined).token).not.toBe(first.token);
    retry.answered();
    expect(store.begin('d1', 'reboot', undefined).token).not.toBe(first.token);
  });

  it('is replaced by a send of a different device, command or payload', () => {
    const store = new CommandAttempt(minter());
    const first = store.begin('d1', 'set', '{"v":20}');
    const second = store.begin('d1', 'set', '{"v":25}');
    expect(second.token).not.toBe(first.token);
    // Going back to the first payload is a new send: the attempt for it was replaced.
    expect(store.begin('d1', 'set', '{"v":20}').token).not.toBe(first.token);
  });

  it('does not let a late answer clear the attempt that replaced it', () => {
    const store = new CommandAttempt(minter());
    const old = store.begin('d1', 'set', '{"v":20}');
    const current = store.begin('d1', 'set', '{"v":25}');
    old.answered();
    expect(store.begin('d1', 'set', '{"v":25}').token).toBe(current.token);
  });

  it('does not let an earlier call\'s answer end the attempt a retry still holds', () => {
    const store = new CommandAttempt(minter());
    const first = store.begin('d1', 'reboot', undefined);
    const retry = store.begin('d1', 'reboot', undefined);
    expect(retry.token).toBe(first.token);
    first.answered();
    // Still held: the first call's answer did not end it, so another retry reuses the token.
    const again = store.begin('d1', 'reboot', undefined);
    expect(again.token).toBe(first.token);
    again.answered();
    expect(store.begin('d1', 'reboot', undefined).token).not.toBe(first.token);
  });
});
