// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';

import { CommandAttempt } from './command-attempt';

function minter() {
  let n = 0;
  return () => `t${++n}`;
}

describe('unanswered command submissions', () => {
  it('holds a token within one widget store until answered', () => {
    const mint = minter();
    const store = new CommandAttempt(mint);
    const first = store.begin('d1', 'reboot', undefined);
    const retry = store.begin('d1', 'reboot', undefined);
    expect(retry.token).toBe(first.token);
    expect(new CommandAttempt(mint).begin('d1', 'reboot', undefined).token).not.toBe(first.token);
    expect(store.begin('d2', 'reboot', undefined).token).not.toBe(first.token);
    retry.answered();
    expect(store.begin('d1', 'reboot', undefined).token).not.toBe(first.token);
  });

  it('does not let a late answer clear a replacement after expiry', () => {
    let now = 1_000;
    const store = new CommandAttempt(minter(), () => now);
    const old = store.begin('d1', 'reboot', undefined);
    now += 15 * 60 * 1000;
    const current = store.begin('d1', 'reboot', undefined);
    expect(current.token).not.toBe(old.token);
    old.answered();
    expect(store.begin('d1', 'reboot', undefined).token).toBe(current.token);
  });

  it('expire with age', () => {
    let now = 1_000;
    const mint = minter();
    const attempt = new CommandAttempt(mint, () => now);
    const first = attempt.begin('d1', 'reboot', '{"a":1}').token;
    now += 14 * 60 * 1000;
    expect(attempt.begin('d1', 'reboot', '{"a":1}').token).toBe(first);
    now += 2 * 60 * 1000;
    expect(attempt.begin('d1', 'reboot', '{"a":1}').token).not.toBe(first);
  });

  it('are bounded in number, dropping the oldest first', () => {
    const mint = minter();
    const attempt = new CommandAttempt(mint);
    const oldest = attempt.begin('d0', 'reboot', undefined).token;
    for (let i = 1; i <= 200; i++) attempt.begin(`d${i}`, 'reboot', undefined);
    expect(attempt.begin('d0', 'reboot', undefined).token).not.toBe(oldest);
    const newest = attempt.begin('d200', 'reboot', undefined).token;
    expect(attempt.begin('d200', 'reboot', undefined).token).toBe(newest);
  });
});
