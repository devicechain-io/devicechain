// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

const en = {
  chooseSource: 'Choose a device, an anchor, a device group or a device type for this widget.',
  chooseMeasurements: 'Choose a measurement for each axis.',
  noPairs: 'No readings of both measurements in this time range.',
  unsupported: 'This data source cannot read what this chart needs.',
  buckets: (width: string) => `Each point is one ${width} bucket: the averages of both measurements in it.`,
  bucketsLeftOut: (n: string) => `Buckets with only one of the two, left out: ${n}.`,
  latest: 'Each point is one device: its latest reading of each measurement.',
  apart: (span: string) => `The two readings of a device are up to ${span} apart.`,
  devicesLeftOut: (n: string) => `Devices without both readings in this time range, left out: ${n}.`,
  hint: 'Point at a dot, or use the arrow keys, to read it.',
  time: 'Time',
  showTable: 'Show as table',
  showChart: 'Show as chart',
};

const strings: Record<string, typeof en> = {
  en,
  es: {
    chooseSource: 'Elija un dispositivo, un ancla, un grupo de dispositivos o un tipo de dispositivo para este widget.',
    chooseMeasurements: 'Elija una medición para cada eje.',
    noPairs: 'No hay lecturas de ambas mediciones en este intervalo de tiempo.',
    unsupported: 'Esta fuente de datos no puede leer lo que necesita este gráfico.',
    buckets: (width) => `Cada punto es un intervalo de ${width}: los promedios de ambas mediciones en él.`,
    bucketsLeftOut: (n) => `Intervalos con solo una de las dos, omitidos: ${n}.`,
    latest: 'Cada punto es un dispositivo: su última lectura de cada medición.',
    apart: (span) => `Las dos lecturas de un dispositivo distan hasta ${span}.`,
    devicesLeftOut: (n) => `Dispositivos sin ambas lecturas en este intervalo de tiempo, omitidos: ${n}.`,
    hint: 'Señale un punto o use las teclas de flecha para leerlo.',
    time: 'Hora',
    showTable: 'Mostrar como tabla',
    showChart: 'Mostrar como gráfico',
  },
  zh: {
    chooseSource: '请为此组件选择设备、锚点、设备组或设备类型。',
    chooseMeasurements: '请为每个坐标轴选择一个测量项。',
    noPairs: '此时间范围内没有两个测量项同时存在的读数。',
    unsupported: '此数据源无法读取此图表所需的数据。',
    buckets: (width) => `每个点代表一个 ${width} 时间桶：两个测量项在其中的平均值。`,
    bucketsLeftOut: (n) => `只有其中一项读数而未显示的时间桶：${n}。`,
    latest: '每个点代表一台设备：其每个测量项的最新读数。',
    apart: (span) => `同一设备的两个读数最多相隔 ${span}。`,
    devicesLeftOut: (n) => `此时间范围内缺少任一读数而未显示的设备：${n}。`,
    hint: '指向一个点或使用方向键即可查看其数值。',
    time: '时间',
    showTable: '以表格显示',
    showChart: '以图表显示',
  },
  de: {
    chooseSource: 'Wählen Sie für dieses Widget ein Gerät, einen Anker, eine Gerätegruppe oder einen Gerätetyp aus.',
    chooseMeasurements: 'Wählen Sie für jede Achse einen Messwert aus.',
    noPairs: 'Keine Messwerte beider Größen in diesem Zeitraum.',
    unsupported: 'Diese Datenquelle kann die für dieses Diagramm benötigten Daten nicht lesen.',
    buckets: (width) => `Jeder Punkt ist ein Intervall von ${width}: die Durchschnitte beider Größen darin.`,
    bucketsLeftOut: (n) => `Ausgelassene Intervalle mit nur einer der beiden Größen: ${n}.`,
    latest: 'Jeder Punkt ist ein Gerät: der jeweils letzte Messwert beider Größen.',
    apart: (span) => `Die beiden Messwerte eines Geräts liegen bis zu ${span} auseinander.`,
    devicesLeftOut: (n) => `Ausgelassene Geräte ohne beide Messwerte in diesem Zeitraum: ${n}.`,
    hint: 'Zeigen Sie auf einen Punkt oder verwenden Sie die Pfeiltasten, um ihn abzulesen.',
    time: 'Zeit',
    showTable: 'Als Tabelle anzeigen',
    showChart: 'Als Diagramm anzeigen',
  },
};

export function correlationChartStrings(locale?: string) {
  const language = locale?.toLowerCase().split('-')[0] ?? 'en';
  return Object.prototype.hasOwnProperty.call(strings, language) ? strings[language] : en;
}
