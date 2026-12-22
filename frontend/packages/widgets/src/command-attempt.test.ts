// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it } from 'vitest';

import { CommandAttempt, clearUnansweredCommands } from './command-attempt';

beforeEach(clearUnansweredCommands);

function minter() {
  let n = 0;
  return () => `t${++n}`;
}

describe('unanswered command submissions', () => {
  it('survive a new attempt object and are cleared by an answer', () => {
    const mint = minter();
    const first = new CommandAttempt(mint).token('d1', 'reboot', undefined);
    expect(new CommandAttempt(mint).token('d1', 'reboot', undefined)).toBe(first);
    expect(new CommandAttempt(mint).token('d2', 'reboot', undefined)).not.toBe(first);
    new CommandAttempt(mint).answered(first);
    expect(new CommandAttempt(mint).token('d1', 'reboot', undefined)).not.toBe(first);
  });

  it('expire with age', () => {
    let now = 1_000;
    const mint = minter();
    const attempt = new CommandAttempt(mint, () => now);
    const first = attempt.token('d1', 'reboot', '{"a":1}');
    now += 14 * 60 * 1000;
    expect(attempt.token('d1', 'reboot', '{"a":1}')).toBe(first);
    now += 2 * 60 * 1000;
    expect(attempt.token('d1', 'reboot', '{"a":1}')).not.toBe(first);
  });

  it('are bounded in number, dropping the oldest first', () => {
    const mint = minter();
    const attempt = new CommandAttempt(mint);
    const oldest = attempt.token('d0', 'reboot', undefined);
    for (let i = 1; i <= 200; i++) attempt.token(`d${i}`, 'reboot', undefined);
    expect(attempt.token('d0', 'reboot', undefined)).not.toBe(oldest);
    const newest = attempt.token('d200', 'reboot', undefined);
    expect(attempt.token('d200', 'reboot', undefined)).toBe(newest);
  });
});
