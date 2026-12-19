// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { TFunction } from 'i18next';

/** The value types the service accepts, as the form offers them. */
export const valueTypes = ['STRING', 'LONG', 'DOUBLE', 'BOOLEAN', 'JSON'] as const;

/** A value type in plain words; a type this console does not know is shown as the service names it. */
export function valueTypeLabel(t: TFunction, type: string): string {
  return t(`valueType_${type}`, { defaultValue: type });
}
