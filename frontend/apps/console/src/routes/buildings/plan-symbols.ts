// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/** How wide a text is about. Chinese characters are as wide as they are high. */
export const labelWidth = (text: string) => Math.min(168, [...text].reduce((width, sign) => width + (sign > '\u2e7f' ? 12.5 : 7.5), 26));
