// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The telemetry table's column headers. The rows themselves are the tenant's own measurement
// names and values, which are never translated.

import { viewerLocale } from '@devicechain/widget-sdk';
import { inLanguage, type ByLanguage } from './in-language';

export interface TableStrings {
  measurement: string;
  value: string;
  time: string;
}

export const TABLE_STRINGS: ByLanguage<TableStrings> = {
  en: { measurement: 'Measurement', value: 'Value', time: 'Time' },
  es: { measurement: 'Medición', value: 'Valor', time: 'Hora' },
  de: { measurement: 'Messgröße', value: 'Wert', time: 'Zeit' },
  'zh-CN': { measurement: '测量项', value: '值', time: '时间' },
};

export function tableStrings(locale: string | undefined = viewerLocale()): TableStrings {
  return inLanguage(TABLE_STRINGS, locale);
}
