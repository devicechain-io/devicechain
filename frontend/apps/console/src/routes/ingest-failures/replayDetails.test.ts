// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Every detail code the backend can give a replayed event has a text. Without one the panel shows
// the bare code. i18n/parity.test.ts holds the other locales to the English keys.

import { describe, expect, it } from 'vitest';

import en from '@/i18n/locales/en/ingestFailures.json';

const SOURCES = import.meta.glob(
  [
    '../../../../../../backend/core/resolvedevent/replay.go',
    '../../../../../../backend/services/*/processor/*replay*.go',
    '../../../../../../backend/services/event-management/model/failed_replay.go',
    '!**/*_test.go',
  ],
  { query: '?raw', import: 'default', eager: true },
) as Record<string, string>;

// Upper-case strings in those files that are not codes: the row lock strengths.
const LOCKS = ['SHARE', 'UPDATE'];

const texts = en as Record<string, string>;
const codes = [
  ...new Set(Object.values(SOURCES).flatMap((src) => [...src.matchAll(/"([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*)"/g)].map((m) => m[1]!))),
].filter((c) => !LOCKS.includes(c) && !(`replayStatus_${c}` in texts));

describe('replay detail codes', () => {
  it('reads the codes of all three backend parts', () => {
    expect(codes).toEqual(expect.arrayContaining(['TARGET_MISMATCH', 'DECODER_IGNORED', 'PARTLY_STORED', 'IN_PROGRESS']));
  });

  it('has a text for every code', () => {
    expect(codes.filter((c) => !texts[`replayDetail_${c}`])).toEqual([]);
  });

  it('has no text for a code the backend does not give', () => {
    const named = Object.keys(texts).flatMap((k) => (k.startsWith('replayDetail_') ? [k.slice('replayDetail_'.length)] : []));
    expect(named.filter((c) => !codes.includes(c))).toEqual([]);
  });
});
