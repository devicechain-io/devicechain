// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Answers for tests and for the page of the browser check. Not part of the built Console.

import type { AssistantAnswer, AssistantPart, AssistantText } from '@/lib/api/assistant';

export const fromDevice = (value: string): AssistantText => ({ value, source: 'DEVICE' });
export const fromPerson = (value: string): AssistantText => ({ value, source: 'OPERATOR' });

export const part = (read: AssistantPart['read'], more: Partial<AssistantPart> = {}): AssistantPart => ({
  read, device: null, nameContains: null, deviceType: null, rule: null, profile: null,
  known: true, absent: false, status: null, devices: null, alarms: null, rules: null, ...more,
});
export const answered = (...parts: AssistantPart[]): AssistantAnswer => ({ outcome: 'ANSWERED', parts });

export const device = (token: string, name: string | null, description: string | null = null) => ({
  token, deviceType: 'pump', name: name === null ? null : fromDevice(name), description: description === null ? null : fromDevice(description), externalId: null,
});

export const alarm = (token: string, more: object = {}) => ({
  token, device: 'pump-1', state: 'ACTIVE', severity: 'MAJOR', acknowledged: false, raisedTime: '2026-12-30T09:12:00Z',
  key: fromPerson('Pressure above limit'), metric: fromPerson('pressure'), lastValue: 7.42, holdKnown: true, heldUntil: null, ...more,
});

export const rule = (token: string, more: object = {}) => ({
  token, profile: 'pump-station', name: fromPerson('High pressure'), description: fromPerson('Raises an alarm above 7 bar.'),
  definition: fromPerson('{"type":"threshold","when":"pressure > 7","forSeconds":60}'), enabledInDraft: true,
  publication: 'PUBLISHED_VERSION_MAY_DIFFER' as const, activeVersion: 3, updatedAt: '2026-12-29T15:00:00Z', group: null, groupVersion: null, ...more,
});

export const state = { active: true, presenceSource: 'ASSERTED', lastConnectTime: '2026-12-30T06:00:00Z', lastDisconnectTime: null, lastActivityTime: '2026-12-30T14:01:00Z' };
export const readings = {
  total: 2,
  rows: [
    { name: fromDevice('pressure'), unit: fromPerson('bar'), value: 7.42, textValue: null, occurredTime: '2026-12-30T14:01:00Z' },
    { name: fromDevice('mode'), unit: null, value: null, textValue: fromDevice('manual'), occurredTime: '2026-12-30T13:58:00Z' },
  ],
};
