// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// An EXPLAINED empty state: the body a widget shows when it has nothing to draw, saying which of the
// few reasons it is. A bare dash or a blank card cannot tell "nobody picked a device" from "this
// device never reports that" from "the device is quiet right now", and a board that does not say
// looks broken. The kinds are:
//
//   unbound       no device (or slot binding) is chosen: the author's job
//   not-reported  the device's active profile does not declare this measurement: it will never report it
//   no-data       declared, but nothing arrived in the window; `hint` can say what the last value was
//   forbidden     the platform refused the read for this viewer
//   error         the source failed to answer
//
// Styling is deliberately NEUTRAL (ISA-101): the muted foreground, a quiet glyph, no severity hue and no
// warning symbol. Alarm colour means an alarm on a board, so a state that is not one never borrows it.
// It sizes by the frame's content column: a small widget keeps the title, a roomy one adds the
// explanation and the hint.

import type { CSSProperties } from 'react';

import { useWidgetBodySize } from './context';
import { useDepthBoard } from './depth';
import { viewerLocale } from './freshness';
import { css } from './theme';
import { fontVar, spaceVar } from './tokens';

export type WidgetEmptyKind = 'unbound' | 'not-reported' | 'no-data' | 'forbidden' | 'error';

export interface WidgetEmptyStrings {
  unbound: { title: string; detail: string };
  notReported: { title: string; detail: (measurement: string | undefined) => string };
  noData: { title: string; detail: (measurement: string | undefined) => string };
  forbidden: { title: string; detail: string };
  error: { title: string; detail: string };
}

export const WIDGET_EMPTY_STRINGS: Record<'en' | 'es', WidgetEmptyStrings> = {
  en: {
    unbound: { title: 'No device chosen', detail: 'Choose a device for this widget to show its data.' },
    notReported: {
      title: 'Not reported by this device',
      detail: (m) => `This device's profile does not include ${m ? `"${m}"` : 'this measurement'}, so it will not report it.`,
    },
    noData: {
      title: 'No data in this range',
      detail: (m) => `Nothing was reported${m ? ` for "${m}"` : ''} in the selected time range.`,
    },
    forbidden: { title: 'No access', detail: 'You do not have access to this data.' },
    error: { title: 'Data unavailable', detail: 'The data source did not answer.' },
  },
  es: {
    unbound: { title: 'Sin dispositivo elegido', detail: 'Elige un dispositivo para que este widget muestre sus datos.' },
    notReported: {
      title: 'Este dispositivo no lo informa',
      detail: (m) => `El perfil de este dispositivo no incluye ${m ? `"${m}"` : 'esta medición'}, por lo que no la informará.`,
    },
    noData: {
      title: 'Sin datos en este rango',
      detail: (m) => `No se informó nada${m ? ` de "${m}"` : ''} en el rango de tiempo elegido.`,
    },
    forbidden: { title: 'Sin acceso', detail: 'No tienes acceso a estos datos.' },
    error: { title: 'Datos no disponibles', detail: 'El origen de datos no respondió.' },
  },
};

// Additional catalogs stay internal so the published record keeps its original key type.
const ZH_EMPTY_STRINGS: WidgetEmptyStrings = {
  unbound: { title: '尚未选择设备', detail: '请选择设备以在此组件中显示其数据。' },
  notReported: {
    title: '此设备不报告该测量项',
    detail: (m) => `此设备的配置文件未包含${m ? `“${m}”` : '此测量项'}，因此不会报告其数据。`,
  },
  noData: {
    title: '此范围内暂无数据',
    detail: (m) => `所选时间范围内未收到${m ? `“${m}”的` : ''}数据。`,
  },
  forbidden: { title: '无访问权限', detail: '您无权访问这些数据。' },
  error: { title: '数据不可用', detail: '数据源未响应。' },
};

const DE_EMPTY_STRINGS: WidgetEmptyStrings = {
  unbound: { title: 'Kein Gerät gewählt', detail: 'Wählen Sie ein Gerät, damit dieses Widget dessen Daten zeigt.' },
  notReported: {
    title: 'Dieses Gerät meldet dies nicht',
    detail: (m) => `Das Profil dieses Geräts enthält ${m ? `„${m}“` : 'diese Messgröße'} nicht, daher wird sie nicht gemeldet.`,
  },
  noData: {
    title: 'Keine Daten in diesem Zeitraum',
    detail: (m) => `Im gewählten Zeitraum wurde nichts${m ? ` für „${m}“` : ''} gemeldet.`,
  },
  forbidden: { title: 'Kein Zugriff', detail: 'Sie haben keinen Zugriff auf diese Daten.' },
  error: { title: 'Daten nicht verfügbar', detail: 'Die Datenquelle hat nicht geantwortet.' },
};

export function widgetEmptyStrings(locale: string | undefined = viewerLocale()): WidgetEmptyStrings {
  const language = locale?.toLowerCase().split('-')[0];
  return language === 'es' ? WIDGET_EMPTY_STRINGS.es : language === 'zh' ? ZH_EMPTY_STRINGS : language === 'de' ? DE_EMPTY_STRINGS : WIDGET_EMPTY_STRINGS.en;
}

// The glyph per kind. Quiet and non-alarming; the access refusal keeps the circle-slash the board's
// other settled panes use.
const GLYPH: Record<WidgetEmptyKind, string> = {
  unbound: '○',
  'not-reported': '∅',
  'no-data': '∅',
  forbidden: '⊘',
  error: '…',
};

// The sizes (px of the content column) at which the explanation and the hint make room for the title.
const DETAIL_MIN = { width: 150, height: 84 };
const HINT_MIN = { width: 150, height: 100 };
// A wrapped title (a wide face wraps it onto a second line at a width where Inter does not) needs the
// room the glyph would take, so the glyph asks for a taller card; a short card also tightens its padding.
const GLYPH_MIN_HEIGHT = 76;
const COMPACT_MAX_HEIGHT = 64;

export interface WidgetEmptyStateProps {
  kind: WidgetEmptyKind;
  // The measurement the widget was asked for, named in the explanation.
  measurement?: string;
  // One line after the explanation: for no-data, the last value known and when ("Last value 21.4 °C · 3 hr. ago").
  hint?: string;
  // Replaces the stock explanation (an error's own message, say).
  detail?: string;
  locale?: string;
}

export function WidgetEmptyState({ kind, measurement, hint, detail, locale }: WidgetEmptyStateProps) {
  const size = useWidgetBodySize();
  const depth = useDepthBoard();
  const words = widgetEmptyStrings(locale);
  const copy =
    kind === 'unbound'
      ? { title: words.unbound.title, detail: words.unbound.detail }
      : kind === 'not-reported'
        ? { title: words.notReported.title, detail: words.notReported.detail(measurement) }
        : kind === 'no-data'
          ? { title: words.noData.title, detail: words.noData.detail(measurement) }
          : kind === 'forbidden'
            ? words.forbidden
            : words.error;
  // Unmeasured (first frame, jsdom) shows everything.
  const measured = size.width > 0 && size.height > 0;
  const room = (min: { width: number; height: number }) => !measured || (size.width >= min.width && size.height >= min.height);
  const text = detail ?? copy.detail;
  const lines: CSSProperties = { overflowWrap: 'anywhere' };
  return (
    <div
      role="status"
      data-empty-state={kind}
      style={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'center',
        gap: spaceVar(1),
        width: '100%',
        height: '100%',
        boxSizing: 'border-box',
        padding: measured && size.height < COMPACT_MAX_HEIGHT ? spaceVar(1) : spaceVar(2),
        textAlign: 'center',
        overflow: 'hidden',
        color: css('muted-foreground'),
      }}
    >
      {!measured || size.height >= GLYPH_MIN_HEIGHT ? (
        <div aria-hidden="true" style={{ fontSize: fontVar('lg'), lineHeight: 1 }}>
          {GLYPH[kind]}
        </div>
      ) : null}
      <div data-empty-title="" style={{ ...lines, fontSize: fontVar('sm'), fontWeight: 600 }}>
        {copy.title}
      </div>
      {room(DETAIL_MIN) ? (
        <div data-empty-detail="" style={{ ...lines, fontSize: fontVar('xs'), opacity: depth ? 'var(--dc-depth-subtitle-opacity, .85)' : 0.85 }}>
          {text}
        </div>
      ) : null}
      {hint && room(HINT_MIN) ? (
        <div data-empty-hint="" style={{ ...lines, fontSize: fontVar('xs'), fontVariantNumeric: 'tabular-nums' }}>
          {hint}
        </div>
      ) : null}
    </div>
  );
}

// The words of the hint, in the widget packages' languages.
export interface LastValueStrings {
  lastValue: (value: string, age: string) => string;
}

export const LAST_VALUE_STRINGS: Record<'en' | 'es', LastValueStrings> = {
  en: { lastValue: (value, age) => `Last value ${value} · ${age}` },
  es: { lastValue: (value, age) => `Último valor ${value} · ${age}` },
};

const ZH_LAST_VALUE_STRINGS: LastValueStrings = { lastValue: (value, age) => `上次读数 ${value} · ${age}` };

const DE_LAST_VALUE_STRINGS: LastValueStrings = { lastValue: (value, age) => `Letzter Wert ${value} · ${age}` };

export function lastValueHint(value: string, age: string, locale: string | undefined = viewerLocale()): string {
  const language = locale?.toLowerCase().split('-')[0];
  return (language === 'es' ? LAST_VALUE_STRINGS.es : language === 'zh' ? ZH_LAST_VALUE_STRINGS : language === 'de' ? DE_LAST_VALUE_STRINGS : LAST_VALUE_STRINGS.en).lastValue(value, age);
}
