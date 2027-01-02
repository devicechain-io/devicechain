// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ByLanguage } from '../in-language';

const en = {
  off: 'Fleet history is unavailable for this viewer or data source.',
  choose: 'Choose a group, a numeric measurement, its exact unit, a statistic and an interval.',
  range: 'Choose a range in the last 24 hours with 1 to 120 closed intervals.',
  empty: 'This group has no devices.',
  members: 'Current members throughout · Results may change on refresh · Calculated',
  partial: '◆ Partial coverage',
  stale: 'Refresh failed. Showing the previous calculation.',
};

export const HISTORY_WORDS: ByLanguage<typeof en> = {
  en,
  es: {
    off: 'El historial de flota no está disponible para este usuario o esta fuente de datos.',
    choose: 'Elige un grupo, una medición numérica, su unidad exacta, una estadística y un intervalo.',
    range: 'Elige un período de las últimas 24 horas con entre 1 y 120 intervalos cerrados.',
    empty: 'Este grupo no tiene dispositivos.',
    members: 'Miembros actuales en todo el período · Los resultados pueden cambiar al actualizar · Cálculo',
    partial: '◆ Cobertura parcial',
    stale: 'No se pudo actualizar. Se muestra el cálculo anterior.',
  },
  de: {
    off: 'Der Flottenverlauf ist für diesen Benutzer oder diese Datenquelle nicht verfügbar.',
    choose: 'Wählen Sie eine Gruppe, eine numerische Messgröße, die genaue Einheit, eine Statistik und ein Intervall.',
    range: 'Wählen Sie einen Zeitraum der letzten 24 Stunden mit 1 bis 120 abgeschlossenen Intervallen.',
    empty: 'Diese Gruppe hat keine Geräte.',
    members: 'Aktuelle Mitglieder im gesamten Zeitraum · Ergebnisse können sich beim Aktualisieren ändern · Berechnet',
    partial: '◆ Teilweise Abdeckung',
    stale: 'Aktualisierung fehlgeschlagen. Sie sehen die vorherige Berechnung.',
  },
  'zh-CN': {
    off: '当前查看者或数据源无法使用设备组历史。',
    choose: '请选择设备组、数值型测量项、准确单位、统计值和间隔。',
    range: '请选择最近 24 小时内包含 1 至 120 个已结束间隔的时段。',
    empty: '该组没有设备。',
    members: '整个时段均按当前成员计算 · 刷新后结果可能变化 · 计算时间',
    partial: '◆ 部分设备有读数',
    stale: '刷新失败，显示上次的计算结果。',
  },
};
