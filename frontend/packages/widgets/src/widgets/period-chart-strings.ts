// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

const STRINGS = {
  en: {
    current: 'Current period', earlier: 'Earlier period', periods: 'Chart periods',
    capped: 'Read limit exceeded. Choose a shorter range or a wider bucket.',
    failed: 'Could not read this period.', unsupported: 'This data source cannot read bucket history.',
    missing: 'No readings in this period.', partial: 'Some buckets have no readings. Values are shown only where readings exist.',
    noReading: 'No reading', values: 'Bucket values', bucket: 'Bucket',
    levels: { normal: 'Normal', warning: 'Warning', minor: 'Minor', major: 'Major', critical: 'Critical' },
    oneDevice: 'Choose one device and group by measurement to use bars, area or period comparison.',
    historyOnly: 'Alarm markers, command markers, the time brush and exact readings are unavailable in this chart mode.',
  },
  es: {
    current: 'Período actual', earlier: 'Período anterior', periods: 'Períodos del gráfico',
    capped: 'Se superó el límite de lectura. Elija un rango más corto o un intervalo más amplio.',
    failed: 'No se pudo leer este período.', unsupported: 'Esta fuente de datos no puede leer el historial agrupado.',
    missing: 'No hay lecturas en este período.', partial: 'Algunos intervalos no tienen lecturas. Solo se muestran valores donde hay lecturas.',
    noReading: 'Sin lectura', values: 'Valores por intervalo', bucket: 'Intervalo',
    levels: { normal: 'Normal', warning: 'Advertencia', minor: 'Menor', major: 'Mayor', critical: 'Crítica' },
    oneDevice: 'Elija un dispositivo y agrupe por medición para usar barras, áreas o la comparación de períodos.',
    historyOnly: 'Los marcadores de alarmas y comandos, la selección en el gráfico y las lecturas exactas no están disponibles en este modo.',
  },
  zh: {
    current: '当前时段', earlier: '较早时段', periods: '图表时段',
    capped: '已超过读取上限。请选择更短的范围或更长的分桶间隔。',
    failed: '无法读取此时段。', unsupported: '此数据源无法读取分桶历史记录。',
    missing: '此时段内没有读数。', partial: '部分时间桶没有读数。图中仅显示有读数的值。',
    noReading: '无读数', values: '时间桶数值', bucket: '时间桶',
    levels: { normal: '正常', warning: '警告', minor: '次要', major: '严重', critical: '危急' },
    oneDevice: '请选择一台设备并按测量项分组，以使用柱形图、面积图或时段对比。',
    historyOnly: '此图表模式不支持告警标记、命令标记、图内时间范围选择或精确读数。',
  },
  de: {
    current: 'Aktueller Zeitraum', earlier: 'Früherer Zeitraum', periods: 'Diagrammzeiträume',
    capped: 'Abfragelimit überschritten. Wählen Sie einen kürzeren Zeitraum oder ein längeres Intervall.',
    failed: 'Dieser Zeitraum konnte nicht gelesen werden.', unsupported: 'Diese Datenquelle unterstützt keinen gruppierten Verlauf.',
    missing: 'Keine Messwerte in diesem Zeitraum.', partial: 'Für einige Intervalle fehlen Messwerte. Werte werden nur für vorhandene Messungen angezeigt.',
    noReading: 'Kein Messwert', values: 'Intervallwerte', bucket: 'Intervall',
    levels: { normal: 'Normal', warning: 'Warnung', minor: 'Gering', major: 'Schwer', critical: 'Kritisch' },
    oneDevice: 'Wählen Sie ein Gerät und gruppieren Sie nach Messgröße, um Balken, Flächen oder Zeitraumvergleiche zu verwenden.',
    historyOnly: 'Alarm- und Befehlsmarkierungen, die Zeitauswahl im Diagramm und exakte Messwerte sind in diesem Modus nicht verfügbar.',
  },
};

export function periodChartStrings() {
  const language = viewerLocale()?.toLowerCase().split('-')[0];
  return language === 'es' || language === 'zh' || language === 'de' ? STRINGS[language] : STRINGS.en;
}
