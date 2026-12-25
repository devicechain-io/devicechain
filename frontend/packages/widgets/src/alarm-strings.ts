// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The words the alarm widgets render themselves. The widget packages carry no
// i18n runtime, so this is the one small per-language table, in the manner of fleet-strings.ts;
// option labels are translated in the console's catalogs, not here.

import { viewerLocale } from '@devicechain/widget-sdk';
import { inLanguage, type ByLanguage } from './in-language';

export interface AlarmStrings {
  countUnit: (count: number) => string;
  worst: (severity: string) => string;
  worstLoaded: (severity: string) => string;
  countLabel: (count: number, severity: string | undefined, partialCaption?: string) => string;
  // The tab strip's accessible name.
  tabsLabel: string;
  // The first tab: every alarm in scope.
  all: string;
  // The Type column header, shown on the All tab.
  deviceType: string;
  // A tab's badge, spoken: "3 active alarms, worst Critical".
  activeBadge: (count: number, worst: string) => string;
  // The severity words for the badge description.
  severity: Record<string, string>;
  rows: {
    scrollLabel: string;
    severity: string;
    status: string;
    originator: string;
    alarm: string;
    value: string;
    raised: string;
    actions: string;
    active: string;
    acknowledged: string;
    cleared: string;
    loading: string;
    empty: string;
    noMatches: string;
    noLoadedMatches: string;
    readFailed: string;
    filteredPage: (matches: number, loaded: number, total: number) => string;
    acknowledge: string;
    clear: string;
    acknowledgeAlarm: (key: string) => string;
    clearAlarm: (key: string) => string;
    failed: string;
    drill: (token: string) => string;
    shown: (shown: number, total: number) => string;
  };
  // The severity breakdown (alarm-severity).
  breakdown: {
    // The list's accessible name, spoken before the counts.
    label: string;
    // The caption under the bar: "7 alarms".
    total: (count: number) => string;
    // The caption of a breakdown set to one device type: "7 alarms on pump devices".
    ofType: (count: number, deviceType: string) => string;
    // One list item, spoken: "Critical: 2".
    item: (severity: string, count: number) => string;
    loading: string;
    // The source returned no per-severity counts (it cannot count by severity).
    unsupported: string;
    // The count read failed.
    failed: string;
  };
}

export const ALARM_STRINGS: ByLanguage<AlarmStrings> = {
  en: {
    countUnit: (n) => n === 1 ? 'alarm' : 'alarms',
    worst: (severity) => `worst ${severity}`,
    worstLoaded: (severity) => `worst in loaded alarms: ${severity}`,
    countLabel: (n, severity, partialCaption) => `${n} ${n === 1 ? 'alarm' : 'alarms'}${partialCaption ? `, ${partialCaption}` : severity ? `, worst severity ${severity}` : ''}`,
    tabsLabel: 'Alarms by device type',
    all: 'All',
    deviceType: 'Device type',
    activeBadge: (n, worst) => `${n} active ${n === 1 ? 'alarm' : 'alarms'}, worst ${worst}`,
    severity: { CRITICAL: 'Critical', MAJOR: 'Major', MINOR: 'Minor', WARNING: 'Warning', INDETERMINATE: 'Indeterminate' },
    rows: {
      scrollLabel: 'Alarms',
      severity: 'Severity',
      status: 'Status',
      originator: 'Originator',
      alarm: 'Alarm',
      value: 'Value',
      raised: 'Raised',
      actions: 'Actions',
      active: 'Active',
      acknowledged: 'Acknowledged',
      cleared: 'Cleared',
      loading: 'Loading…',
      empty: 'No alarms',
      acknowledge: 'Ack',
      clear: 'Clear',
      noMatches: 'No alarms match the filters',
      noLoadedMatches: 'No matching alarms in the loaded rows',
      readFailed: 'The alarms could not be read. Any rows shown are from the last successful read.',
      filteredPage: (matches, loaded, total) => `${matches} matching in ${loaded} loaded of ${total} alarms`,
      acknowledgeAlarm: (key) => `Acknowledge alarm ${key}`,
      clearAlarm: (key) => `Clear alarm ${key}`,
      failed: 'Action failed — retry',
      drill: (token) => `Show ${token} in the linked widgets`,
      shown: (shown, total) => `Showing ${shown} of ${total}`,
    },
    breakdown: {
      label: 'Alarms by severity',
      total: (n) => `${n} ${n === 1 ? 'alarm' : 'alarms'}`,
      ofType: (n, type) => `${n} ${n === 1 ? 'alarm' : 'alarms'} on ${type} devices`,
      item: (severity, n) => `${severity}: ${n}`,
      loading: 'Loading alarms…',
      unsupported: 'This data source cannot count alarms by severity.',
      failed: 'The alarm counts could not be read.',
    },
  },
  es: {
    countUnit: (n) => n === 1 ? 'alarma' : 'alarmas',
    worst: (severity) => `la peor: ${severity}`,
    worstLoaded: (severity) => `mayor severidad entre las alarmas cargadas: ${severity}`,
    countLabel: (n, severity, partialCaption) => `${n} ${n === 1 ? 'alarma' : 'alarmas'}${partialCaption ? `, ${partialCaption}` : severity ? `, mayor severidad: ${severity}` : ''}`,
    tabsLabel: 'Alarmas por tipo de dispositivo',
    all: 'Todas',
    deviceType: 'Tipo de dispositivo',
    activeBadge: (n, worst) => `${n} ${n === 1 ? 'alarma activa' : 'alarmas activas'}, la peor: ${worst}`,
    severity: { CRITICAL: 'Crítica', MAJOR: 'Mayor', MINOR: 'Menor', WARNING: 'Advertencia', INDETERMINATE: 'Indeterminada' },
    rows: {
      scrollLabel: 'Alarmas',
      severity: 'Severidad',
      status: 'Estado',
      originator: 'Originador',
      alarm: 'Alarma',
      value: 'Valor',
      raised: 'Generada',
      actions: 'Acciones',
      active: 'Activa',
      acknowledged: 'Reconocida',
      cleared: 'Despejada',
      loading: 'Cargando…',
      empty: 'No hay alarmas',
      acknowledge: 'Reconocer',
      clear: 'Despejar',
      noMatches: 'Ninguna alarma coincide con los filtros',
      noLoadedMatches: 'Ninguna de las alarmas cargadas coincide',
      readFailed: 'No se pudieron leer las alarmas. Las filas visibles proceden de la última lectura correcta.',
      filteredPage: (matches, loaded, total) => `${matches} coincidencias en ${loaded} de ${total} alarmas cargadas`,
      acknowledgeAlarm: (key) => `Reconocer alarma ${key}`,
      clearAlarm: (key) => `Despejar alarma ${key}`,
      failed: 'La acción falló — inténtalo de nuevo',
      drill: (token) => `Mostrar ${token} en los widgets enlazados`,
      shown: (shown, total) => `Mostrando ${shown} de ${total}`,
    },
    breakdown: {
      label: 'Alarmas por severidad',
      total: (n) => `${n} ${n === 1 ? 'alarma' : 'alarmas'}`,
      ofType: (n, type) => `${n} ${n === 1 ? 'alarma' : 'alarmas'} en dispositivos de tipo ${type}`,
      item: (severity, n) => `${severity}: ${n}`,
      loading: 'Cargando alarmas…',
      unsupported: 'Esta fuente de datos no puede contar alarmas por severidad.',
      failed: 'No se pudieron leer los recuentos de alarmas.',
    },
  },
  de: {
    countUnit: (n) => n === 1 ? 'Alarm' : 'Alarme',
    worst: (severity) => `höchster Schweregrad: ${severity}`,
    worstLoaded: (severity) => `höchster Schweregrad der geladenen Alarme: ${severity}`,
    countLabel: (n, severity, partialCaption) => `${n} ${n === 1 ? 'Alarm' : 'Alarme'}${partialCaption ? `, ${partialCaption}` : severity ? `, höchster Schweregrad: ${severity}` : ''}`,
    tabsLabel: 'Alarme nach Gerätetyp',
    all: 'Alle',
    deviceType: 'Gerätetyp',
    activeBadge: (n, worst) => `${n} ${n === 1 ? 'aktiver Alarm' : 'aktive Alarme'}, höchster Schweregrad: ${worst}`,
    severity: { CRITICAL: 'Kritisch', MAJOR: 'Schwerwiegend', MINOR: 'Gering', WARNING: 'Warnung', INDETERMINATE: 'Unbestimmt' },
    rows: {
      scrollLabel: 'Alarme',
      severity: 'Schweregrad',
      status: 'Status',
      originator: 'Verursacher',
      alarm: 'Alarm',
      value: 'Wert',
      raised: 'Ausgelöst',
      actions: 'Aktionen',
      active: 'Aktiv',
      acknowledged: 'Quittiert',
      cleared: 'Zurückgesetzt',
      loading: 'Wird geladen…',
      empty: 'Keine Alarme',
      acknowledge: 'Quittieren',
      clear: 'Zurücksetzen',
      noMatches: 'Keine Alarme entsprechen den Filtern',
      noLoadedMatches: 'Keine passenden Alarme in den geladenen Zeilen',
      readFailed: 'Die Alarme konnten nicht gelesen werden. Angezeigte Zeilen stammen vom letzten erfolgreichen Lesevorgang.',
      filteredPage: (matches, loaded, total) => `${matches} Treffer in ${loaded} geladenen von ${total} Alarmen`,
      acknowledgeAlarm: (key) => `Alarm ${key} quittieren`,
      clearAlarm: (key) => `Alarm ${key} zurücksetzen`,
      failed: 'Aktion fehlgeschlagen – erneut versuchen',
      drill: (token) => `${token} in den verknüpften Widgets anzeigen`,
      shown: (shown, total) => `${shown} von ${total} angezeigt`,
    },
    breakdown: {
      label: 'Alarme nach Schweregrad',
      total: (n) => `${n} ${n === 1 ? 'Alarm' : 'Alarme'}`,
      ofType: (n, type) => `${n} ${n === 1 ? 'Alarm' : 'Alarme'} auf Geräten vom Typ ${type}`,
      item: (severity, n) => `${severity}: ${n}`,
      loading: 'Alarme werden geladen…',
      unsupported: 'Diese Datenquelle kann Alarme nicht nach Schweregrad zählen.',
      failed: 'Die Anzahl der Alarme konnte nicht gelesen werden.',
    },
  },
  'zh-CN': {
    countUnit: () => '条告警',
    worst: (severity) => `最高严重程度：${severity}`,
    worstLoaded: (severity) => `已加载告警的最高严重程度：${severity}`,
    countLabel: (n, severity, partialCaption) => `${n} 条告警${partialCaption ? `，${partialCaption}` : severity ? `，最高严重程度：${severity}` : ''}`,
    tabsLabel: '按设备类型查看告警', all: '全部', deviceType: '设备类型',
    activeBadge: (n, worst) => `${n} 条活动告警，最高严重程度：${worst}`,
    severity: { CRITICAL: '危急', MAJOR: '严重', MINOR: '次要', WARNING: '警告', INDETERMINATE: '未确定' },
    rows: {
      scrollLabel: '告警', severity: '严重程度', status: '状态', originator: '来源', alarm: '告警', value: '值',
      raised: '触发时间', actions: '操作', active: '活动', acknowledged: '已确认', cleared: '已清除',
      loading: '正在加载…', empty: '暂无告警', acknowledge: '确认', clear: '清除',
      noMatches: '没有符合筛选条件的告警',
      noLoadedMatches: '已加载的告警中没有匹配项',
      readFailed: '无法读取告警。当前显示的记录来自上一次成功读取。',
      filteredPage: (matches, loaded, total) => `共 ${total} 条告警，已加载 ${loaded} 条，其中 ${matches} 条匹配`,
      acknowledgeAlarm: (key) => `确认告警 ${key}`, clearAlarm: (key) => `清除告警 ${key}`,
      failed: '操作失败，请重试', drill: (token) => `在关联组件中显示 ${token}`,
      shown: (shown, total) => `显示 ${total} 条中的 ${shown} 条`,
    },
    breakdown: {
      label: '按严重程度查看告警', total: (n) => `${n} 条告警`, ofType: (n, type) => `${type} 类型设备上的 ${n} 条告警`,
      item: (severity, n) => `${severity}：${n}`, loading: '正在加载告警…',
      unsupported: '此数据源无法按严重程度统计告警。', failed: '无法读取告警数量。',
    },
  },
};

export function alarmStrings(locale: string | undefined = viewerLocale()): AlarmStrings {
  return inLanguage(ALARM_STRINGS, locale);
}
