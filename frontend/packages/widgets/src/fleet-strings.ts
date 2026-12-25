// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fixed words the fleet table and the per-device bar chart render themselves: the device
// column, the reason a cell holds no number, the truncation and paging captions. The widget
// packages carry no i18n runtime, so this is the one small per-language table (modelled on
// aggregate-strings.ts); option labels are translated in the console's catalogs, not here.

import { viewerLocale } from '@devicechain/widget-sdk';
import { ACCESS_STRINGS } from './access-strings';
import { inLanguage, type ByLanguage } from './in-language';

export interface FleetStrings {
  device: string;
  loading: string;
  // The reason a cell holds no number (D-5): each is a different fact about the device.
  notReported: string;
  // It reported this, but its newest reading was not loaded: there IS data.
  unread: string;
  noData: string;
  failed: string;
  // Whole-widget states.
  unbound: string;
  forbidden: string;
  unsupported: string;
  noMembers: string;
  noMeasurement: string;
  // A widget that shows one device, bound to a group: refused, with where the group can be shown.
  oneDevice: string;
  useFleetTable: string;
  usePerDevice: string;
  useLinePerDevice: string;
  stale: string;
  // The fleet count card.
  noMeasurementCount: string;
  noBands: string;
  countOf: (total: number) => string;
  needAttention: string;
  devices: string;
  notReporting: (n: number) => string;
  // Devices whose profile does not declare the measurement: outside the count, said apart.
  notMeasured: (n: number) => string;
  // No device of the group has a profile that declares the measurement.
  noneMeasured: string;
  // The same over a truncated group: only the devices read were asked, so it must not speak for the rest.
  noneMeasuredShown: (shown: number, total: number) => string;
  notRead: (n: number) => string;
  // "Showing 500 of 812 devices": a fleet past what is read must say so.
  truncated: (shown: number, total: number) => string;
  range: (from: number, to: number, of: number) => string;
  previous: string;
  next: string;
  sortBy: (column: string) => string;
  drill: (device: string) => string;
}

export const FLEET_STRINGS: ByLanguage<FleetStrings> = {
  en: {
    device: 'Device',
    loading: 'Loading',
    notReported: 'does not report this',
    unread: 'not loaded',
    noData: 'no data in range',
    failed: 'could not be read',
    unbound: 'Choose a device group for this widget',
    forbidden: ACCESS_STRINGS.en.forbidden,
    unsupported: 'This data source cannot list a fleet',
    noMembers: 'No devices in this group',
    noMeasurement: 'Choose the measurement to compare',
    oneDevice: 'This widget shows one device, and it is bound to a group of devices whose readings it would mix together.',
    useFleetTable: 'Bind it to one device, or show the group in a fleet table.',
    usePerDevice: 'Set it to one bar per device to compare them, or bind it to one device.',
    useLinePerDevice: 'Set it to one line per device to compare them, or bind it to one device.',
    stale: 'stale',
    noMeasurementCount: 'Choose the measurement to watch',
    noBands: 'Add thresholds to say what needs attention',
    countOf: (total) => `of ${total}`,
    needAttention: 'need attention',
    devices: 'devices',
    notReporting: (n) => `${n} not reporting`,
    notMeasured: (n) => (n === 1 ? '1 does not report this' : `${n} do not report this`),
    noneMeasured: 'No device in this group reports this',
    noneMeasuredShown: (shown, total) => `None of the ${shown} of ${total} devices read reports this`,
    notRead: (n) => `${n} could not be read`,
    truncated: (shown, total) => `Showing ${shown} of ${total} devices`,
    range: (from, to, of) => `${from}–${to} of ${of}`,
    previous: 'Previous page',
    next: 'Next page',
    sortBy: (column) => `Sort by ${column}`,
    drill: (device) => `Show ${device} in the linked widgets`,
  },
  es: {
    device: 'Dispositivo',
    loading: 'Cargando',
    notReported: 'no informa esta medición',
    unread: 'no cargado',
    noData: 'sin datos en el rango',
    failed: 'no se pudo leer',
    unbound: 'Elija un grupo de dispositivos para este widget',
    forbidden: ACCESS_STRINGS.es.forbidden,
    unsupported: 'Esta fuente de datos no puede listar una flota',
    noMembers: 'No hay dispositivos en este grupo',
    noMeasurement: 'Elija la medición que comparar',
    oneDevice: 'Este widget muestra un solo dispositivo y está vinculado a un grupo de dispositivos cuyas lecturas mezclaría.',
    useFleetTable: 'Vincúlelo a un dispositivo o muestre el grupo en una tabla de flota.',
    usePerDevice: 'Configúrelo con una barra por dispositivo para compararlos, o vincúlelo a un dispositivo.',
    useLinePerDevice: 'Configúrelo con una línea por dispositivo para compararlos, o vincúlelo a un dispositivo.',
    stale: 'obsoleto',
    noMeasurementCount: 'Elija la medición que vigilar',
    noBands: 'Añada umbrales para indicar qué requiere atención',
    countOf: (total) => `de ${total}`,
    needAttention: 'requieren atención',
    devices: 'dispositivos',
    notReporting: (n) => `${n} sin informar`,
    notMeasured: (n) => (n === 1 ? '1 no informa esta medición' : `${n} no informan esta medición`),
    noneMeasured: 'Ningún dispositivo de este grupo informa esta medición',
    noneMeasuredShown: (shown, total) => `Ninguno de los ${shown} de ${total} dispositivos leídos informa esta medición`,
    notRead: (n) => `${n} sin leer`,
    truncated: (shown, total) => `Mostrando ${shown} de ${total} dispositivos`,
    range: (from, to, of) => `${from}–${to} de ${of}`,
    previous: 'Página anterior',
    next: 'Página siguiente',
    sortBy: (column) => `Ordenar por ${column}`,
    drill: (device) => `Mostrar ${device} en los widgets enlazados`,
  },
  de: {
    device: 'Gerät',
    loading: 'Wird geladen',
    notReported: 'meldet dies nicht',
    unread: 'nicht geladen',
    noData: 'keine Daten im Zeitraum',
    failed: 'konnte nicht gelesen werden',
    unbound: 'Wählen Sie eine Gerätegruppe für dieses Widget',
    forbidden: ACCESS_STRINGS.de.forbidden,
    unsupported: 'Diese Datenquelle kann keine Geräteliste liefern',
    noMembers: 'Keine Geräte in dieser Gruppe',
    noMeasurement: 'Wählen Sie die zu vergleichende Messgröße',
    oneDevice: 'Dieses Widget zeigt ein einzelnes Gerät, ist aber an eine Gerätegruppe gebunden, deren Messwerte es vermischen würde.',
    useFleetTable: 'Binden Sie es an ein Gerät, oder zeigen Sie die Gruppe in einer Flottentabelle.',
    usePerDevice: 'Stellen Sie es auf einen Balken je Gerät, um sie zu vergleichen, oder binden Sie es an ein Gerät.',
    useLinePerDevice: 'Stellen Sie es auf eine Linie je Gerät, um sie zu vergleichen, oder binden Sie es an ein Gerät.',
    stale: 'veraltet',
    noMeasurementCount: 'Wählen Sie die zu überwachende Messgröße',
    noBands: 'Fügen Sie Schwellenwerte hinzu, um festzulegen, was Aufmerksamkeit braucht',
    countOf: (total) => `von ${total}`,
    needAttention: 'brauchen Aufmerksamkeit',
    devices: 'Geräte',
    notReporting: (n) => `${n} ohne Meldung`,
    notMeasured: (n) => (n === 1 ? '1 meldet dies nicht' : `${n} melden dies nicht`),
    noneMeasured: 'Kein Gerät in dieser Gruppe meldet dies',
    noneMeasuredShown: (shown, total) => `Keines der ${shown} gelesenen von ${total} Geräten meldet dies`,
    notRead: (n) => `${n} konnten nicht gelesen werden`,
    truncated: (shown, total) => `${shown} von ${total} Geräten angezeigt`,
    range: (from, to, of) => `${from}–${to} von ${of}`,
    previous: 'Vorherige Seite',
    next: 'Nächste Seite',
    sortBy: (column) => `Nach ${column} sortieren`,
    drill: (device) => `${device} in den verknüpften Widgets anzeigen`,
  },
  'zh-CN': {
    device: '设备', loading: '正在加载', notReported: '不报告此测量项', unread: '尚未加载',
    noData: '此范围内暂无数据', failed: '无法读取', unbound: '请为此组件选择设备组',
    forbidden: ACCESS_STRINGS['zh-CN'].forbidden, unsupported: '此数据源无法列出设备群',
    noMembers: '此组中没有设备', noMeasurement: '请选择要比较的测量项',
    oneDevice: '此组件显示单台设备，但当前绑定的是设备组，会将组内设备的读数混在一起。',
    useFleetTable: '请将其绑定到单台设备，或使用设备群表格显示此组。',
    usePerDevice: '请设置为每台设备一条柱形以进行比较，或将其绑定到单台设备。',
    useLinePerDevice: '请设置为每台设备一条曲线以进行比较，或将其绑定到单台设备。',
    stale: '已过期', noMeasurementCount: '请选择要监测的测量项', noBands: '请添加阈值以标明需要关注的情况',
    countOf: (total) => `共 ${total} 台`, needAttention: '需要关注', devices: '台设备',
    notReporting: (n) => `${n} 台未报告数据`, notMeasured: (n) => `${n} 台不报告此测量项`,
    noneMeasured: '此组中没有设备报告此测量项',
    noneMeasuredShown: (shown, total) => `已读取 ${total} 台设备中的 ${shown} 台，均不报告此测量项`,
    notRead: (n) => `${n} 台无法读取`, truncated: (shown, total) => `显示 ${total} 台设备中的 ${shown} 台`,
    range: (from, to, of) => `第 ${from}–${to} 项，共 ${of} 项`, previous: '上一页', next: '下一页',
    sortBy: (column) => `按${column}排序`, drill: (device) => `在关联组件中显示 ${device}`,
  },
};

export function fleetStrings(locale: string | undefined = viewerLocale()): FleetStrings {
  return inLanguage(FLEET_STRINGS, locale);
}
