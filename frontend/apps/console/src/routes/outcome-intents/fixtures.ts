// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the two services answer about outcome intents, for the component tests and the page review.

/** The equipment part of a rule, as a profile version declares it. */
export const DECLARATION = JSON.stringify({
  profileVersion: 'air-handler@3', measurement: 'room-temperature', unit: '°C', scale: 10, plausibleMin: -100, plausibleMax: 500,
  configKey: 'supply-setpoint', settingUnit: '°C', settingType: 'LONG', direction: 'DIRECT', minSetting: 16, maxSetting: 26, step: 1,
  maxAgeSeconds: 300, minIntervalSeconds: 1800, settleSeconds: 900, maxPosts: 4, maxMovement: 3,
  settingMeasurement: { name: 'supply-setpoint-actual', unit: '°C', scale: 10 }, minProgress: 2, responseDeadlineSeconds: 3600,
});
export const SPEC = JSON.stringify({ groupToken: 'room-201-unit', groupVersion: 2, deviceToken: 'ahu-201', low: 205, high: 225, ...JSON.parse(DECLARATION) });
