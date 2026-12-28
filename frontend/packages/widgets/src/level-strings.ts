// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The few fixed words the level-and-indicator widgets render themselves (the reasons they give
// instead of a value, and the on/off captions). The widget packages carry no i18n runtime, so
// this is the one small per-language table, modelled on the SDK's freshness words: a host that
// adds a runtime later replaces exactly this file. Option labels are translated in the
// console's catalogs, not here.

import { viewerLocale, type SeverityLevel } from '@devicechain/widget-sdk';
import { inLanguage, type ByLanguage } from './in-language';

export interface LevelStrings {
  // No sample for the bound measurement yet.
  noData: string;
  // A scale widget with no min/max configured.
  setRange: string;
  // max is not above min.
  badRange: string;
  // signal-bars with fewer thresholds than it needs bars.
  setThresholds: string;
  aboveScale: string;
  belowScale: string;
  on: string;
  off: string;
  // The four points of the compass, in N, E, S, W order (West is "O" in Spanish).
  cardinals: readonly [string, string, string, string];
}

export const LEVEL_STRINGS: ByLanguage<LevelStrings> = {
  en: {
    noData: 'No data',
    setRange: 'Set min and max',
    badRange: 'Max must be above min',
    setThresholds: 'Set at least two thresholds',
    aboveScale: 'Above scale',
    belowScale: 'Below scale',
    on: 'On',
    off: 'Off',
    cardinals: ['N', 'E', 'S', 'W'],
  },
  es: {
    noData: 'Sin datos',
    setRange: 'Defina mín. y máx.',
    badRange: 'El máx. debe superar el mín.',
    setThresholds: 'Defina al menos dos umbrales',
    aboveScale: 'Sobre la escala',
    belowScale: 'Bajo la escala',
    on: 'Encendido',
    off: 'Apagado',
    cardinals: ['N', 'E', 'S', 'O'],
  },
  de: {
    noData: 'Keine Daten', setRange: 'Minimum und Maximum festlegen', badRange: 'Das Maximum muss über dem Minimum liegen',
    setThresholds: 'Mindestens zwei Schwellenwerte festlegen', aboveScale: 'Über der Skala', belowScale: 'Unter der Skala',
    on: 'Ein', off: 'Aus', cardinals: ['N', 'O', 'S', 'W'],
  },
  'zh-CN': {
    noData: '暂无数据', setRange: '请设置最小值和最大值', badRange: '最大值必须大于最小值',
    setThresholds: '请至少设置两个阈值', aboveScale: '超出量程上限', belowScale: '低于量程下限',
    on: '开', off: '关', cardinals: ['北', '东', '南', '西'],
  },
};

export function levelStrings(locale: string | undefined = viewerLocale()): LevelStrings {
  return inLanguage(LEVEL_STRINGS, locale);
}

const BAND_NAMES: Record<'en' | 'de' | 'es' | 'zh', Record<SeverityLevel, string>> = {
  en: { normal: 'Normal', warning: 'Warning', minor: 'Minor', major: 'Major', critical: 'Critical' },
  de: { normal: 'Normal', warning: 'Warnung', minor: 'Gering', major: 'Schwerwiegend', critical: 'Kritisch' },
  es: { normal: 'Normal', warning: 'Advertencia', minor: 'Menor', major: 'Mayor', critical: 'Crítica' },
  zh: { normal: '正常', warning: '警告', minor: '轻微', major: '严重', critical: '危急' },
};

export function hotspotBandName(level: SeverityLevel): string {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  return BAND_NAMES[language === 'de' || language === 'es' || language === 'zh' ? language : 'en'][level];
}
