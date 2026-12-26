// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Not in routes/common.tsx: that file is in the first download, and this text is not.
import '@/i18n/lazy/devices';
import type { TFunction } from 'i18next';

// typeCountLabel renders a device-type adoption count (ADR-045): "unused" at zero,
// else a pluralized "N type(s)". Shared by the profiles list column and the
// type-picker options so the two stay in lockstep.
export function typeCountLabel(count: number, t: TFunction): string {
  return count === 0 ? t('devices:typeCountUnused') : t('devices:typeCount', { count });
}
