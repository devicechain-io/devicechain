// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The words a fleet total (a measurement over a group, device type or customer) says itself: its
// statistics, how many devices stand behind the figure, and one plain sentence for every refusal
// the server can give instead of a total. The widget packages carry no i18n runtime, so this is the
// one small per-language table (modelled on aggregate-strings.ts). Option labels are translated in
// the console's catalogs, not here.

import { viewerLocale } from '@devicechain/widget-sdk';

import type { FleetRefusalCode } from '@devicechain/dashboards';

export const FLEET_STATS = ['sum', 'avg', 'min', 'max', 'count'] as const;
export type FleetStat = (typeof FLEET_STATS)[number];

export interface FleetTotalStrings {
  stats: Record<FleetStat, string>;
  loading: string;
  // The card is not set up: no target, no measurement.
  incomplete: string;
  // The card's statistic is the latest reading of one device, which a fleet has none of.
  statNotForFleet: string;
  // The data source cannot read a fleet (a replayed recording, the offline preview).
  unsupportedSource: string;
  // Nothing in the target reports a usable reading; never a zero.
  noData: string;
  noDevices: string;
  // "48 devices": said when every visible device contributes.
  devices: (n: number) => string;
  // "48 of 50 devices, 2 stale": said when some visible device does not contribute. The one place the
  // device count is said; the figure's caption never repeats it.
  coverage: (contributing: number, visible: number, stale: number, missing: number) => string;
  // The last total is still shown, and this says why it is not newer.
  keptTotal: string;
  refusal: Record<FleetRefusalCode, string>;
}

const EN: FleetTotalStrings = {
  stats: { sum: 'Sum', avg: 'Average', min: 'Minimum', max: 'Maximum', count: 'Devices reporting' },
  loading: 'Loading',
  incomplete: 'Choose a group, device type or customer and a measurement for this card',
  statNotForFleet: 'A fleet total needs a statistic: sum, average, minimum, maximum or devices reporting',
  unsupportedSource: 'This data source cannot total a fleet',
  noData: 'No data',
  noDevices: 'No devices you can see here',
  devices: (n) => (n === 1 ? '1 device' : `${n} devices`),
  coverage: (c, v, stale, missing) =>
    [`${c} of ${v} ${v === 1 ? 'device' : 'devices'}`, stale > 0 ? `${stale} stale` : '', missing > 0 ? `${missing} with no reading` : ''].filter(Boolean).join(', '),
  keptTotal: 'Showing the last total; it could not be refreshed',
  refusal: {
    INVALID_REQUEST: 'This card is not set up correctly: check its target, measurement and maximum age',
    FLEET_LIMIT_20000: 'More than 20,000 devices here are visible to you, too many to total. Choose a smaller group',
    FLEET_MEMBERSHIP_UNVERIFIED: 'The devices here could not be confirmed just now. This card will try again shortly',
    FLEET_UNKNOWN_UNIT: 'Some readings have no unit, so they cannot be added together. Set a unit on the measurement',
    FLEET_MIXED_UNITS: 'These devices report this measurement in different units, so a total would be wrong. Choose devices that share one unit',
    FLEET_INVALID_VALUE: 'The total is outside the range that can be shown',
    FLEET_BUSY: 'Another total is running for your organization. This card will try again shortly',
    FLEET_READ_UNAVAILABLE: 'The total took too long to work out. This card will try again shortly',
    FORBIDDEN: 'You do not have access to these devices’ readings',
    UNSUPPORTED_SERVER: 'This platform version cannot total a fleet yet',
    UNAVAILABLE: 'The total could not be read. This card will try again shortly',
    CANCELLED: 'The total was not read',
  },
};

const ES: FleetTotalStrings = {
  stats: { sum: 'Suma', avg: 'Promedio', min: 'Mínimo', max: 'Máximo', count: 'Dispositivos con lectura' },
  loading: 'Cargando',
  incomplete: 'Elija un grupo, un tipo de dispositivo o un cliente y una medición para esta tarjeta',
  statNotForFleet: 'Un total de flota necesita una estadística: suma, promedio, mínimo, máximo o dispositivos con lectura',
  unsupportedSource: 'Esta fuente de datos no puede totalizar una flota',
  noData: 'Sin datos',
  noDevices: 'No hay dispositivos que usted pueda ver aquí',
  devices: (n) => (n === 1 ? '1 dispositivo' : `${n} dispositivos`),
  coverage: (c, v, stale, missing) =>
    [`${c} de ${v} ${v === 1 ? 'dispositivo' : 'dispositivos'}`, stale > 0 ? `${stale} desactualizados` : '', missing > 0 ? `${missing} sin lectura` : ''].filter(Boolean).join(', '),
  keptTotal: 'Se muestra el último total; no se pudo actualizar',
  refusal: {
    INVALID_REQUEST: 'Esta tarjeta no está configurada correctamente: revise su destino, su medición y la antigüedad máxima',
    FLEET_LIMIT_20000: 'Usted ve más de 20 000 dispositivos aquí, demasiados para totalizar. Elija un grupo más pequeño',
    FLEET_MEMBERSHIP_UNVERIFIED: 'No se pudieron confirmar los dispositivos en este momento. Esta tarjeta lo intentará de nuevo en breve',
    FLEET_UNKNOWN_UNIT: 'Algunas lecturas no tienen unidad, así que no se pueden sumar. Defina una unidad en la medición',
    FLEET_MIXED_UNITS: 'Estos dispositivos informan esta medición en unidades distintas, así que un total sería incorrecto. Elija dispositivos que compartan una unidad',
    FLEET_INVALID_VALUE: 'El total está fuera del rango que se puede mostrar',
    FLEET_BUSY: 'Se está calculando otro total para su organización. Esta tarjeta lo intentará de nuevo en breve',
    FLEET_READ_UNAVAILABLE: 'El total tardó demasiado en calcularse. Esta tarjeta lo intentará de nuevo en breve',
    FORBIDDEN: 'No tiene acceso a las lecturas de estos dispositivos',
    UNSUPPORTED_SERVER: 'Esta versión de la plataforma aún no puede totalizar una flota',
    UNAVAILABLE: 'No se pudo leer el total. Esta tarjeta lo intentará de nuevo en breve',
    CANCELLED: 'No se leyó el total',
  },
};

const ZH: FleetTotalStrings = {
  stats: { sum: '总和', avg: '平均值', min: '最小值', max: '最大值', count: '有读数的设备' },
  loading: '正在加载',
  incomplete: '请为此卡片选择设备组、设备类型或客户，以及测量项',
  statNotForFleet: '设备群总计需要选择统计方式：总和、平均值、最小值、最大值或有读数的设备数',
  unsupportedSource: '此数据源无法汇总设备群',
  noData: '暂无数据',
  noDevices: '这里没有您可以查看的设备',
  devices: (n) => `${n} 台设备`,
  coverage: (c, v, stale, missing) => [`${c} / ${v} 台设备`, stale > 0 ? `${stale} 台已过期` : '', missing > 0 ? `${missing} 台无读数` : ''].filter(Boolean).join('，'),
  keptTotal: '显示的是上一次的总计，暂时无法刷新',
  refusal: {
    INVALID_REQUEST: '此卡片设置不正确，请检查其目标、测量项和最长读数时效',
    FLEET_LIMIT_20000: '您可查看的设备超过 20,000 台，数量过多，无法汇总。请选择更小的设备组',
    FLEET_MEMBERSHIP_UNVERIFIED: '暂时无法确认这里的设备。此卡片稍后会重试',
    FLEET_UNKNOWN_UNIT: '部分读数没有单位，无法相加。请为该测量项设置单位',
    FLEET_MIXED_UNITS: '这些设备以不同的单位上报该测量项，汇总结果会有误。请选择使用同一单位的设备',
    FLEET_INVALID_VALUE: '总计超出了可显示的范围',
    FLEET_BUSY: '您的组织正在计算另一项总计。此卡片稍后会重试',
    FLEET_READ_UNAVAILABLE: '计算总计耗时过长。此卡片稍后会重试',
    FORBIDDEN: '您无权查看这些设备的读数',
    UNSUPPORTED_SERVER: '此平台版本暂不支持汇总设备群',
    UNAVAILABLE: '无法读取总计。此卡片稍后会重试',
    CANCELLED: '未读取总计',
  },
};

// German is kept beside the others, as in aggregate-strings.ts.
const DE: FleetTotalStrings = {
  stats: { sum: 'Summe', avg: 'Durchschnitt', min: 'Minimum', max: 'Maximum', count: 'Meldende Geräte' },
  loading: 'Wird geladen',
  incomplete: 'Wählen Sie für diese Karte eine Gruppe, einen Gerätetyp oder einen Kunden und eine Messgröße',
  statNotForFleet: 'Eine Flottensumme braucht eine Statistik: Summe, Durchschnitt, Minimum, Maximum oder meldende Geräte',
  unsupportedSource: 'Diese Datenquelle kann keine Flotte zusammenfassen',
  noData: 'Keine Daten',
  noDevices: 'Hier gibt es keine Geräte, die Sie sehen dürfen',
  devices: (n) => (n === 1 ? '1 Gerät' : `${n} Geräte`),
  coverage: (c, v, stale, missing) =>
    [`${c} von ${v} ${v === 1 ? 'Gerät' : 'Geräten'}`, stale > 0 ? `${stale} veraltet` : '', missing > 0 ? `${missing} ohne Messwert` : ''].filter(Boolean).join(', '),
  keptTotal: 'Die letzte Summe wird angezeigt; sie konnte nicht aktualisiert werden',
  refusal: {
    INVALID_REQUEST: 'Diese Karte ist nicht richtig eingerichtet: Prüfen Sie Ziel, Messgröße und maximales Alter',
    FLEET_LIMIT_20000: 'Sie sehen hier mehr als 20.000 Geräte, zu viele für eine Summe. Wählen Sie eine kleinere Gruppe',
    FLEET_MEMBERSHIP_UNVERIFIED: 'Die Geräte konnten gerade nicht bestätigt werden. Diese Karte versucht es gleich erneut',
    FLEET_UNKNOWN_UNIT: 'Einige Messwerte haben keine Einheit und lassen sich nicht addieren. Legen Sie eine Einheit für die Messgröße fest',
    FLEET_MIXED_UNITS: 'Diese Geräte melden die Messgröße in verschiedenen Einheiten, eine Summe wäre falsch. Wählen Sie Geräte mit einer gemeinsamen Einheit',
    FLEET_INVALID_VALUE: 'Die Summe liegt außerhalb des darstellbaren Bereichs',
    FLEET_BUSY: 'Für Ihre Organisation läuft gerade eine andere Summe. Diese Karte versucht es gleich erneut',
    FLEET_READ_UNAVAILABLE: 'Die Summe hat zu lange gedauert. Diese Karte versucht es gleich erneut',
    FORBIDDEN: 'Sie haben keinen Zugriff auf die Messwerte dieser Geräte',
    UNSUPPORTED_SERVER: 'Diese Plattformversion kann noch keine Flotte zusammenfassen',
    UNAVAILABLE: 'Die Summe konnte nicht gelesen werden. Diese Karte versucht es gleich erneut',
    CANCELLED: 'Die Summe wurde nicht gelesen',
  },
};

export function fleetTotalStrings(locale: string | undefined = viewerLocale()): FleetTotalStrings {
  const language = locale?.toLowerCase().split('-')[0];
  return language === 'de' ? DE : language === 'es' ? ES : language === 'zh' ? ZH : EN;
}

// The one line that says how many devices stand behind the figure: "48 devices" when it is every
// visible device, "48 of 50 devices, 2 stale" when it is not.
export function coverageLine(strings: FleetTotalStrings, c: { visibleMembers: number; contributing: number; stale: number; missing: number }): string {
  return c.stale === 0 && c.missing === 0 && c.contributing === c.visibleMembers ? strings.devices(c.contributing) : strings.coverage(c.contributing, c.visibleMembers, c.stale, c.missing);
}
