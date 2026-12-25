// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

// Every table of widget words has these languages; the type makes a missing one a build error.
export type ByLanguage<T> = Record<'en' | 'es' | 'zh-CN' | 'de', T>;

// The words for the viewer's language, or English for a language without a translation.
export function inLanguage<T>(table: ByLanguage<T>, locale: string | undefined = viewerLocale()): T {
  const language = locale?.toLowerCase().split('-')[0];
  return language === 'es' || language === 'de' ? table[language] : language === 'zh' ? table['zh-CN'] : table.en;
}
