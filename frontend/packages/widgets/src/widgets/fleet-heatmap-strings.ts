// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

const en = {
  chooseSource: 'Choose an anchor, a device group or a device type for this widget.',
  noDevices: 'The chosen source has no devices.',
  unsupported: 'This data source cannot list the devices or read the history needed for this chart.',
  shown: (shown: string, total: string) => `Showing ${shown} of ${total} devices.`,
  rowFailed: 'Could not be read',
  rowsFailed: (n: string) => `Devices that could not be read: ${n}.`,
  stale: (time: string) => `The last refresh failed. Values are from ${time}.`,
  hint: 'Point at a cell, or use the arrow keys, to read it.',
  device: 'Device',
  partial: 'partial bucket',
  noReading: 'No reading',
};

const strings: Record<string, typeof en> = {
  en,
  es: {
    chooseSource: 'Elija un ancla, un grupo de dispositivos o un tipo de dispositivo para este widget.',
    noDevices: 'El origen elegido no tiene dispositivos.',
    unsupported: 'Esta fuente de datos no puede listar los dispositivos ni leer el historial necesario para este gráfico.',
    shown: (shown, total) => `Se muestran ${shown} de ${total} dispositivos.`,
    rowFailed: 'No se pudo leer',
    rowsFailed: (n) => `Dispositivos que no se pudieron leer: ${n}.`,
    stale: (time) => `La última actualización falló. Los valores son de ${time}.`,
    hint: 'Señale una celda o use las teclas de flecha para leerla.',
    device: 'Dispositivo',
    partial: 'intervalo parcial',
    noReading: 'Sin lectura',
  },
  zh: {
    chooseSource: '请为此组件选择锚点、设备组或设备类型。',
    noDevices: '所选来源没有设备。',
    unsupported: '此数据源无法列出设备，或无法读取此图表所需的历史记录。',
    shown: (shown, total) => `显示 ${total} 台设备中的 ${shown} 台。`,
    rowFailed: '无法读取',
    rowsFailed: (n) => `无法读取的设备数：${n}。`,
    stale: (time) => `上次刷新失败。显示的是 ${time} 的数值。`,
    hint: '指向单元格或使用方向键即可查看其数值。',
    device: '设备',
    partial: '不完整时间桶',
    noReading: '无读数',
  },
  de: {
    chooseSource: 'Wählen Sie für dieses Widget einen Anker, eine Gerätegruppe oder einen Gerätetyp aus.',
    noDevices: 'Die gewählte Quelle enthält keine Geräte.',
    unsupported: 'Diese Datenquelle kann die Geräte nicht auflisten oder den für dieses Diagramm benötigten Verlauf nicht lesen.',
    shown: (shown, total) => `${shown} von ${total} Geräten angezeigt.`,
    rowFailed: 'Nicht lesbar',
    rowsFailed: (n) => `Nicht lesbare Geräte: ${n}.`,
    stale: (time) => `Die letzte Aktualisierung ist fehlgeschlagen. Die Werte stammen von ${time}.`,
    hint: 'Zeigen Sie auf eine Zelle oder verwenden Sie die Pfeiltasten, um sie abzulesen.',
    device: 'Gerät',
    partial: 'unvollständiges Intervall',
    noReading: 'Kein Messwert',
  },
};

export function fleetHeatmapStrings(locale?: string) {
  const language = locale?.toLowerCase().split('-')[0] ?? 'en';
  return Object.prototype.hasOwnProperty.call(strings, language) ? strings[language] : en;
}
