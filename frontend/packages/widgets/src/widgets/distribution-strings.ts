// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

const en = {
  loading: 'Loading readings…',
  chooseDevice: 'Choose a single device for this widget.',
  chooseMeasurement: 'Choose one numeric measurement.',
  rangeTooLarge: 'The chart needs a time range of up to 31 days. Shorten the board time range.',
  unsupported: 'This data source cannot read the history needed for this chart.',
  forbidden: 'You do not have access to this data.',
  failed: 'The readings could not be loaded.',
  noReadings: 'No numeric readings',
  counts: 'Raw reading counts',
  interval: 'Value interval',
  truncated: (limit: string) => `Partial results. Only the newest ${limit} stored rows for this device were scanned. Shorten the board time range to include fewer rows.`,
  scanLimit: (limit: string) => `Scans up to ${limit} stored rows per device, across all measurements.`,
  daily: 'Daily average (UTC). Boundary days may be partial. Stored summaries can include the full minutes at the range edges.',
};

const strings: Record<string, typeof en> = {
  en,
  es: {
    loading: 'Cargando lecturas…',
    chooseDevice: 'Elige un solo dispositivo para este widget.',
    chooseMeasurement: 'Elige una medición numérica.',
    rangeTooLarge: 'El gráfico admite hasta 31 días. Acorta el intervalo de tiempo del panel.',
    unsupported: 'Esta fuente de datos no puede leer el historial necesario para este gráfico.',
    forbidden: 'No tienes acceso a estos datos.',
    failed: 'No se pudieron cargar las lecturas.',
    noReadings: 'Sin lecturas numéricas',
    counts: 'Recuento de lecturas individuales',
    interval: 'Intervalo de valores',
    truncated: (limit) => `Resultados parciales. Solo se examinaron las ${limit} filas más recientes del dispositivo. Acorta el intervalo de tiempo del panel para incluir menos filas.`,
    scanLimit: (limit) => `Examina hasta ${limit} filas almacenadas por dispositivo, de todas las mediciones.`,
    daily: 'Promedio diario (UTC). Los días de los extremos pueden ser parciales. Los resúmenes almacenados pueden incluir los minutos completos en los extremos del intervalo.',
  },
  zh: {
    loading: '正在加载读数…',
    chooseDevice: '请为此组件选择一台设备。',
    chooseMeasurement: '请选择一个数值型测量项。',
    rangeTooLarge: '图表最多支持 31 天。请缩短仪表板的时间范围。',
    unsupported: '此数据源无法读取此图表所需的历史记录。',
    forbidden: '您无权访问这些数据。',
    failed: '无法加载读数。',
    noReadings: '无数值读数',
    counts: '原始读数计数',
    interval: '数值区间',
    truncated: (limit) => `结果不完整。仅扫描了此设备最新的 ${limit} 条存储记录。请缩短仪表板的时间范围以减少记录数。`,
    scanLimit: (limit) => `每台设备最多扫描 ${limit} 条存储记录，涵盖所有测量项。`,
    daily: '日平均值（UTC）。起止日期可能只包含部分时段。存储的汇总可能包含时间范围边界所在的整分钟。',
  },
  de: {
    loading: 'Messwerte werden geladen…',
    chooseDevice: 'Wählen Sie ein einzelnes Gerät für dieses Widget aus.',
    chooseMeasurement: 'Wählen Sie eine numerische Messgröße aus.',
    rangeTooLarge: 'Das Diagramm unterstützt bis zu 31 Tage. Verkürzen Sie den Zeitraum des Dashboards.',
    unsupported: 'Diese Datenquelle kann den für dieses Diagramm benötigten Verlauf nicht lesen.',
    forbidden: 'Sie haben keinen Zugriff auf diese Daten.',
    failed: 'Die Messwerte konnten nicht geladen werden.',
    noReadings: 'Keine numerischen Messwerte',
    counts: 'Anzahl der Rohmesswerte',
    interval: 'Werteintervall',
    truncated: (limit) => `Teilergebnisse. Nur die neuesten ${limit} gespeicherten Zeilen dieses Geräts wurden durchsucht. Verkürzen Sie den Zeitraum des Dashboards, um weniger Zeilen einzubeziehen.`,
    scanLimit: (limit) => `Durchsucht bis zu ${limit} gespeicherte Zeilen pro Gerät über alle Messgrößen hinweg.`,
    daily: 'Tagesmittelwert (UTC). Die Randtage können unvollständig sein. Gespeicherte Zusammenfassungen können die vollen Minuten an den Zeitgrenzen enthalten.',
  },
};

export function distributionStrings(locale?: string) {
  const language = locale?.toLowerCase().split('-')[0] ?? 'en';
  return Object.prototype.hasOwnProperty.call(strings, language) ? strings[language] : en;
}
